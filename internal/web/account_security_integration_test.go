//go:build integration

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/auth"
	"household/internal/secretbox"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
)

// Account edges: stored session metadata, concurrent security changes of one
// account, the passkey sign-in generation check, the household scope of
// notification actions and a session that ends while a request runs.
func TestAccountSecurityEdgeCases(t *testing.T) {
	f := newIntegrationFixture(t)

	t.Run("session metadata is always storable", func(t *testing.T) {
		policyAccount(t, f, "session-metadata", "editor", "setup")
		long := "Agent: " + strings.Repeat("ä", 300) // byte 512 starts a character
		for _, tc := range []struct{ name, ip, ua, network, agent string }{
			{"IPv6 network and a long user agent", "2001:db8:1234:5678::1", long, "2001:db8:1234:5600::/56", long[:511]},
			{"IPv4 network and invalid UTF-8", "192.0.2.77", "Agent\xff\xfe/1.0", "192.0.2.0/24", "Agent/1.0"},
			{"mapped IPv4 network", "::ffff:192.0.2.77", "Agent", "192.0.2.0/24", "Agent"},
		} {
			token, _, err := f.app.Auth.Login(f.ctx, "session-metadata", integrationPassword, "", tc.ip, tc.ua)
			if err != nil {
				t.Errorf("%s: sign-in failed: %v", tc.name, err)
				continue
			}
			var network, agent string
			if err = f.owner.QueryRow(f.ctx, "SELECT coalesce(ip_prefix::text,''),user_agent FROM core.sessions WHERE token_hash=$1",
				auth.HashToken(token)).Scan(&network, &agent); err != nil {
				t.Fatal(err)
			}
			if network != tc.network || agent != tc.agent {
				t.Errorf("%s: stored %q and %q, want %q and %q", tc.name, network, agent, tc.network, tc.agent)
			}
		}
	})

	t.Run("concurrent password changes of one account", func(t *testing.T) {
		user, first := policyAccount(t, f, "concurrent-change", "editor", "first device")
		second, _, err := f.app.Auth.Login(f.ctx, "concurrent-change", integrationPassword, "", "127.0.0.1", "second device")
		if err != nil {
			t.Fatal(err)
		}
		// A share lock on the account holds both changes at their first
		// exclusive lock, so they overlap however fast either one runs.
		holder, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Rollback(f.ctx) }()
		if _, err = holder.Exec(f.ctx, "SELECT id FROM core.users WHERE id=$1 FOR SHARE", user); err != nil {
			t.Fatal(err)
		}
		statuses := make(chan int, 2)
		for i, token := range []string{first, second} {
			go func() {
				form := url.Values{"current": {integrationPassword}, "next": {"replacement passphrase " + string(rune('a'+i))}}
				response, _, err := f.request(http.MethodPost, "/change-password", token, f.app.Auth.CSRF(token, "session"),
					"application/x-www-form-urlencoded", strings.NewReader(form.Encode()), nil)
				if err != nil {
					statuses <- 0
					return
				}
				statuses <- response.StatusCode
			}()
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			// pg_locks, unlike pg_stat_activity, shows other roles' waits.
			var waiting int
			if err = f.owner.QueryRow(f.ctx, "SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted").Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the two password changes never waited together (%d waiting)", waiting)
			}
		}
		if err = holder.Rollback(f.ctx); err != nil {
			t.Fatal(err)
		}
		got := []int{<-statuses, <-statuses}
		slices.Sort(got)
		// One change wins; the other finds its session ended by it. A deadlock
		// between the two would answer 409 instead.
		if !slices.Equal(got, []int{http.StatusSeeOther, http.StatusUnauthorized}) {
			t.Fatalf("concurrent password changes answered %v, want one 303 and one 401", got)
		}
	})

	t.Run("logout and signing out the other sessions of one account", func(t *testing.T) {
		_, first := policyAccount(t, f, "logout-others", "editor", "first device")
		second, _, err := f.app.Auth.Login(f.ctx, "logout-others", integrationPassword, "", "127.0.0.1", "second device")
		if err != nil {
			t.Fatal(err)
		}
		session := func(token string) string {
			var id string
			if err := f.owner.QueryRow(f.ctx, "SELECT id::text FROM core.sessions WHERE token_hash=$1", auth.HashToken(token)).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return id
		}
		// Logout locks every session of the account in id order, so the
		// device that logs out holds its own row when it reaches the other
		// one. The other device signs out the remaining sessions; when it
		// share-locked only its own row first, the two waited for each other.
		leaving, staying := first, second
		if session(first) > session(second) {
			leaving, staying = second, first
		}
		holder, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Rollback(f.ctx) }()
		if _, err = holder.Exec(f.ctx, "SELECT id FROM core.sessions WHERE id=$1 FOR SHARE", session(staying)); err != nil {
			t.Fatal(err)
		}
		waiting := func(want int) {
			t.Helper()
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				var n int
				if err := f.owner.QueryRow(f.ctx, "SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted").Scan(&n); err != nil {
					t.Fatal(err)
				}
				if n == want {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d requests waiting, want %d", n, want)
				}
			}
		}
		post := func(path, token string, status chan<- int) {
			response, _, err := f.request(http.MethodPost, path, token, f.app.Auth.CSRF(token, "session"), "application/x-www-form-urlencoded", strings.NewReader(""), nil)
			if err != nil {
				status <- 0
				return
			}
			status <- response.StatusCode
		}
		logout, others := make(chan int, 1), make(chan int, 1)
		go post("/logout", leaving, logout)
		waiting(1)
		go post("/settings/security/sessions/revoke-others", staying, others)
		waiting(2)
		if err = holder.Rollback(f.ctx); err != nil {
			t.Fatal(err)
		}
		// A deadlock between the two would answer 409 to one of them.
		if got := []int{<-logout, <-others}; !slices.Equal(got, []int{http.StatusSeeOther, http.StatusSeeOther}) {
			t.Fatalf("logout and signing out the other sessions answered %v, want 303 and 303", got)
		}
	})

	t.Run("passkey sign-in trusts the account generation, not clocks", func(t *testing.T) {
		user, token := policyAccount(t, f, "passkey-clock", "editor", "setup")
		id, err := f.app.Auth.Resolve(f.ctx, token, false)
		if err != nil {
			t.Fatal(err)
		}
		device := newSecurityAuthenticator(t, user)
		start, err := f.app.Auth.BeginPasskey(f.ctx, id, "register", token, "127.0.0.1", "Clock device")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = f.app.Auth.FinishPasskey(f.ctx, id, "register", token, "127.0.0.1", "test", start["challenge_id"].(string), device.register(t, securityChallenge(t, start))); err != nil {
			t.Fatal(err)
		}
		signIn := func(counter uint32, between func()) error {
			binding := auth.RandomToken()
			start, err := f.app.Auth.BeginPasskey(f.ctx, auth.Identity{}, "login", binding, "127.0.0.1", "")
			if err != nil {
				t.Fatal(err)
			}
			between()
			proof := device.assert(t, securityChallenge(t, start), "http://localhost:8100", 0x05, counter)
			_, _, err = f.app.Auth.FinishPasskey(f.ctx, auth.Identity{}, "login", binding, "127.0.0.1", "test", start["challenge_id"].(string), proof)
			return err
		}
		// A database clock ahead of the application makes the last password
		// change look newer than the ceremony, although nothing changed.
		if err = signIn(1, func() {
			if _, err := f.owner.Exec(f.ctx, "UPDATE core.users SET password_changed_at=now()+interval '1 minute' WHERE id=$1", user); err != nil {
				t.Fatal(err)
			}
		}); err != nil {
			t.Errorf("clock skew rejected a valid passkey sign-in: %v", err)
		}
		// A real password change between begin and finish is still refused.
		if err = signIn(2, func() {
			if err := f.app.Auth.ChangePassword(f.ctx, id, integrationPassword, "replacement passphrase for passkeys"); err != nil {
				t.Fatal(err)
			}
		}); !errors.Is(err, auth.ErrCredentials) {
			t.Errorf("a password change during the ceremony was accepted: %v", err)
		}
	})

	t.Run("passkey challenges keep the start time the previous release checks", func(t *testing.T) {
		// The previous release refuses a passkey sign-in whose challenge
		// started before the account's last password change and reads the
		// start from the stored challenge. A ceremony begun by this release
		// and finished by that one after a rollback must carry it.
		user, _ := policyAccount(t, f, "passkey-rollback", "editor", "setup")
		// An hour back, so the comparison below cannot depend on the clocks.
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.users SET password_changed_at=now()-interval '1 hour' WHERE id=$1", user); err != nil {
			t.Fatal(err)
		}
		before := time.Now()
		start, err := f.app.Auth.BeginPasskey(f.ctx, auth.Identity{}, "login", auth.RandomToken(), "127.0.0.1", "")
		if err != nil {
			t.Fatal(err)
		}
		after := time.Now()
		var rowID string
		var payload []byte
		var stored secretbox.Stored
		if err = f.owner.QueryRow(f.ctx, "SELECT id,payload,encryption_format,encryption_key_id FROM core.auth_challenges WHERE token_hash=$1 AND purpose='passkey-login'",
			auth.HashToken(start["challenge_id"].(string))).Scan(&rowID, &payload, &stored.Format, &stored.KeyID); err != nil {
			t.Fatal(err)
		}
		var envelope map[string][]byte
		if err = json.Unmarshal(payload, &envelope); err != nil {
			t.Fatal(err)
		}
		stored.Ciphertext = envelope["sealed"]
		raw, err := f.app.Auth.OpenRecord(secretbox.Binding{Purpose: "passkey-login", RecordID: rowID}, stored)
		if err != nil {
			t.Fatal(err)
		}
		var previous struct{ StartedAt time.Time } // the field the previous release reads
		if err = json.Unmarshal(raw, &previous); err != nil {
			t.Fatal(err)
		}
		if previous.StartedAt.Before(before) || previous.StartedAt.After(after) {
			t.Fatalf("stored challenge start = %v, want the time of BeginPasskey (%v to %v)", previous.StartedAt, before, after)
		}
		var changed time.Time
		if err = f.owner.QueryRow(f.ctx, "SELECT password_changed_at FROM core.users WHERE id=$1", user).Scan(&changed); err != nil {
			t.Fatal(err)
		}
		if changed.After(previous.StartedAt) {
			t.Errorf("the previous release would refuse the sign-in: password changed %v, challenge started %v", changed, previous.StartedAt)
		}
	})

	t.Run("notification actions stay in the household", func(t *testing.T) {
		own := value.UUID()
		if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.notifications(id,household_id,user_id,kind,title,dedupe_key)
 VALUES($1,$2,$3,'test','Scope check',$4)`, own, f.identity.HouseholdID, f.identity.UserID, "scope-check/"+own); err != nil {
			t.Fatal(err)
		}
		state := func() (read, dismissed bool) {
			if err := f.owner.QueryRow(f.ctx, "SELECT read_at IS NOT NULL,dismissed_at IS NOT NULL FROM core.notifications WHERE id=$1", own).Scan(&read, &dismissed); err != nil {
				t.Fatal(err)
			}
			return read, dismissed
		}
		// An installation holds one household, so the same account seen from
		// another household's identity stands in for a second household.
		outsider := f.identity
		outsider.HouseholdID = value.UUID()
		for _, tc := range []struct {
			action  string
			handler http.HandlerFunc
		}{{"read", f.app.readNotification}, {"dismiss", f.app.dismissNotification}} {
			request := httptest.NewRequest(http.MethodPost, "/notifications/"+own+"/"+tc.action, nil)
			request.Header.Set("Accept", "application/json")
			request.SetPathValue("id", own)
			ctx := context.WithValue(f.ctx, identityKey, outsider)
			recorder := httptest.NewRecorder()
			tc.handler(recorder, request.WithContext(audit.WithActor(ctx, outsider.UserID, outsider.HouseholdID)))
			if recorder.Code != http.StatusSeeOther {
				t.Errorf("%s from another household: status %d %s, want 303 without a change", tc.action, recorder.Code, recorder.Body)
			}
		}
		if read, dismissed := state(); read || dismissed {
			t.Errorf("another household's identity changed the notification: read %v, dismissed %v", read, dismissed)
		}
		csrf := f.app.Auth.CSRF(f.token, "session")
		for _, action := range []string{"read", "dismiss"} {
			response, body, err := f.request(http.MethodPost, "/notifications/"+own+"/"+action, f.token, csrf, "application/x-www-form-urlencoded", nil, nil)
			if err != nil || response.StatusCode != http.StatusSeeOther {
				t.Fatalf("%s own notification: %v %s %v", action, response, body, err)
			}
		}
		if read, dismissed := state(); !read || !dismissed {
			t.Errorf("own notification: read %v, dismissed %v, want both", read, dismissed)
		}
	})

	t.Run("a session that ends under the lock answers 401", func(t *testing.T) {
		_, token := policyAccount(t, f, "ended-session", "editor", "setup")
		id, err := f.app.Auth.Resolve(f.ctx, token, false)
		if err != nil {
			t.Fatal(err)
		}
		// The request resolved the session; it ends before the handler locks it.
		if err = f.app.Auth.RevokeSession(f.ctx, id, id.SessionID, "session_revoked"); err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, "/api/v1/pantry/extensions/context", nil)
		request.Header.Set("Accept", "application/json")
		recorder := httptest.NewRecorder()
		f.app.pantryExtensionsContextAPI(recorder, request.WithContext(context.WithValue(f.ctx, identityKey, id)))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("pantry context for an ended session: status %d %s, want 401 as on every other route", recorder.Code, recorder.Body)
		}
	})
}

// Passkey ceremonies lock the user row FOR UPDATE and re-authentication
// share-locks it before it updates its session. Logout, password and
// second-factor changes and operator recovery lock every session of the
// account before the user. Each subtest holds a row the first change needs
// once it took its first locks, queues the second change behind it and
// releases the row. When the first change took the user row before its own
// session, the two waited for each other and PostgreSQL ended one of them as
// a deadlock (SQLSTATE 40P01, answered 409).
func TestSecurityChangesLockTheSessionBeforeTheUser(t *testing.T) {
	f := newIntegrationFixture(t)
	identity := func(t *testing.T, token string) auth.Identity {
		t.Helper()
		id, err := f.app.Auth.Resolve(f.ctx, token, false)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	account := func(t *testing.T, name string) (user, first, second string) {
		t.Helper()
		user, first = policyAccount(t, f, name, "editor", "first device")
		second, _, err := f.app.Auth.Login(f.ctx, name, integrationPassword, "", "127.0.0.1", "second device")
		if err != nil {
			t.Fatal(err)
		}
		return user, first, second
	}
	addPasskey := func(t *testing.T, user, token string) *securityAuthenticator {
		t.Helper()
		id := identity(t, token)
		device := newSecurityAuthenticator(t, user)
		start, err := f.app.Auth.BeginPasskey(f.ctx, id, "register", token, "127.0.0.1", "First device key")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = f.app.Auth.FinishPasskey(f.ctx, id, "register", token, "127.0.0.1", "test", start["challenge_id"].(string), device.register(t, securityChallenge(t, start))); err != nil {
			t.Fatal(err)
		}
		return device
	}
	hold := func(t *testing.T, query string, args ...any) pgx.Tx {
		t.Helper()
		holder, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = holder.Rollback(f.ctx) })
		if _, err = holder.Exec(f.ctx, query, args...); err != nil {
			t.Fatal(err)
		}
		return holder
	}
	waiting := func(t *testing.T) int {
		t.Helper()
		var n int
		// pg_locks, unlike pg_stat_activity, shows other roles' waits.
		if err := f.owner.QueryRow(f.ctx, "SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// overlap starts first and waits until it queues behind holder, starts
	// second and waits until it queues as well (or finished without the held
	// row), then releases the row and returns both results.
	overlap := func(t *testing.T, holder pgx.Tx, first, second func() error) (error, error) {
		t.Helper()
		results := []chan error{make(chan error, 1), make(chan error, 1)}
		await := func(want int, finished chan error) {
			t.Helper()
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if waiting(t) == want || len(finished) > 0 {
					return
				}
				if len(results[0]) > 0 {
					t.Fatalf("the first change finished without waiting for the held row: %v", <-results[0])
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d transactions waiting, want %d", waiting(t), want)
				}
			}
		}
		go func() { results[0] <- first() }()
		await(1, nil)
		go func() { results[1] <- second() }()
		await(2, results[1])
		if err := holder.Rollback(f.ctx); err != nil {
			t.Fatal(err)
		}
		errs := make([]error, 2)
		for i, result := range results {
			select {
			case errs[i] = <-result:
			case <-time.After(30 * time.Second):
				t.Fatalf("change %d did not finish", i+1)
			}
		}
		return errs[0], errs[1]
	}
	deadlock := func(errs ...error) bool {
		for _, err := range errs {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
				return true
			}
		}
		return false
	}
	credentials := "SELECT id FROM core.passkey_credentials WHERE user_id=$1 FOR SHARE"

	t.Run("adding a passkey while another device logs out", func(t *testing.T) {
		user, leaving, adding := account(t, "lock-order-begin")
		addPasskey(t, user, adding)
		adder, leaver := identity(t, adding), identity(t, leaving)
		begin, logout := overlap(t, hold(t, credentials, user),
			func() error {
				_, err := f.app.Auth.BeginPasskey(f.ctx, adder, "register", adding, "127.0.0.1", "Second device key")
				return err
			},
			func() error { return f.app.Auth.Logout(f.ctx, leaver) })
		if begin != nil || logout != nil {
			t.Fatalf("starting a passkey: %v; logging out: %v; want both to succeed (deadlock: %v)", begin, logout, deadlock(begin, logout))
		}
	})

	t.Run("passkey re-authentication while another device changes the password", func(t *testing.T) {
		user, changing, confirming := account(t, "lock-order-reauth")
		addPasskey(t, user, confirming)
		confirmer, changer := identity(t, confirming), identity(t, changing)
		begin, change := overlap(t, hold(t, credentials, user),
			func() error {
				_, err := f.app.Auth.BeginPasskey(f.ctx, confirmer, "reauth", confirming, "127.0.0.1", "")
				return err
			},
			func() error {
				return f.app.Auth.ChangePassword(f.ctx, changer, integrationPassword, "replacement passphrase for the lock order")
			})
		if begin != nil || change != nil {
			t.Fatalf("starting a re-authentication: %v; changing the password: %v; want both to succeed (deadlock: %v)", begin, change, deadlock(begin, change))
		}
	})

	t.Run("finishing a passkey re-authentication while another device signs out the others", func(t *testing.T) {
		user, staying, confirming := account(t, "lock-order-finish")
		device := addPasskey(t, user, confirming)
		confirmer, stayer := identity(t, confirming), identity(t, staying)
		start, err := f.app.Auth.BeginPasskey(f.ctx, confirmer, "reauth", confirming, "127.0.0.1", "")
		if err != nil {
			t.Fatal(err)
		}
		proof := device.assert(t, securityChallenge(t, start), "http://localhost:8100", 0x05, 1)
		finish, others := overlap(t, hold(t, credentials, user),
			func() error {
				_, _, err := f.app.Auth.FinishPasskey(f.ctx, confirmer, "reauth", confirming, "127.0.0.1", "test", start["challenge_id"].(string), proof)
				return err
			},
			func() error { return f.app.Auth.RevokeOtherSessions(f.ctx, stayer) })
		if finish != nil || others != nil {
			t.Fatalf("finishing the re-authentication: %v; signing out the others: %v; want both to succeed (deadlock: %v)", finish, others, deadlock(finish, others))
		}
	})

	t.Run("finishing a new passkey while another device logs out", func(t *testing.T) {
		user, leaving, adding := account(t, "lock-order-register")
		addPasskey(t, user, adding)
		adder, leaver := identity(t, adding), identity(t, leaving)
		start, err := f.app.Auth.BeginPasskey(f.ctx, adder, "register", adding, "127.0.0.1", "Second device key")
		if err != nil {
			t.Fatal(err)
		}
		attestation := newSecurityAuthenticator(t, user).register(t, securityChallenge(t, start))
		finish, logout := overlap(t, hold(t, credentials, user),
			func() error {
				_, _, err := f.app.Auth.FinishPasskey(f.ctx, adder, "register", adding, "127.0.0.1", "test", start["challenge_id"].(string), attestation)
				return err
			},
			func() error { return f.app.Auth.Logout(f.ctx, leaver) })
		if finish != nil || logout != nil {
			t.Fatalf("finishing the passkey: %v; logging out: %v; want both to succeed (deadlock: %v)", finish, logout, deadlock(finish, logout))
		}
	})

	// Re-authentication updates its own session. Share-locking it first and
	// upgrading later deadlocked with a passkey ceremony of the same device
	// that holds the session and waits for the user row.
	t.Run("password re-authentication while the same device starts a passkey", func(t *testing.T) {
		user, token := policyAccount(t, f, "lock-order-password", "editor", "only device")
		id := identity(t, token)
		secret, _, err := f.app.Auth.SetupTOTP(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		recovery, err := f.app.Auth.EnableTOTP(f.ctx, id, code)
		if err != nil {
			t.Fatal(err)
		}
		id = identity(t, token)
		confirm, begin := overlap(t, hold(t, "SELECT 1 FROM core.totp_credentials WHERE user_id=$1 FOR UPDATE", user),
			func() error { return f.app.Auth.Reauthenticate(f.ctx, id, integrationPassword, recovery[0]) },
			func() error {
				_, err := f.app.Auth.BeginPasskey(f.ctx, id, "register", token, "127.0.0.1", "Same device key")
				return err
			})
		if confirm != nil || begin != nil {
			t.Fatalf("re-authenticating: %v; starting a passkey: %v; want both to succeed (deadlock: %v)", confirm, begin, deadlock(confirm, begin))
		}
	})

	// Operator recovery ends every session of the account; it locks them
	// before the user row like the account's own security changes.
	t.Run("operator recovery while a device starts a passkey", func(t *testing.T) {
		_, _, adding := account(t, "lock-order-recovery")
		// The maintenance role's own pool: the fixture's owner pool is small
		// and also serves the holder and the lock polling.
		maintenance, err := pgxpool.NewWithConfig(f.ctx, f.owner.Config().Copy())
		if err != nil {
			t.Fatal(err)
		}
		// Registered before hold, so a failed subtest releases the held row
		// first: Close waits for the recovery's connection, which waits for
		// that row.
		t.Cleanup(maintenance.Close)
		operator, err := auth.New(maintenance, f.app.Cfg)
		if err != nil {
			t.Fatal(err)
		}
		adder := identity(t, adding)
		recovered, begin := overlap(t, hold(t, "SELECT id FROM core.sessions WHERE id=$1 FOR SHARE", adder.SessionID),
			func() error {
				return operator.RecoverPassword(f.ctx, "lock-order-recovery", "Recovered passphrase for the lock order")
			},
			func() error {
				_, err := f.app.Auth.BeginPasskey(f.ctx, adder, "register", adding, "127.0.0.1", "Recovery device key")
				return err
			})
		// The passkey step either finishes first or finds its session ended.
		if recovered != nil || begin != nil && !errors.Is(begin, auth.ErrSession) {
			t.Fatalf("recovering the account: %v; starting a passkey: %v; want recovery and no deadlock (deadlock: %v)", recovered, begin, deadlock(recovered, begin))
		}
	})
}
