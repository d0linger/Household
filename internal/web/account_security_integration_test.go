//go:build integration

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"household/internal/auth"
)

// Account edges: stored session metadata, concurrent security changes of one
// account, the passkey sign-in generation check and the household scope of
// notification actions.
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
}
