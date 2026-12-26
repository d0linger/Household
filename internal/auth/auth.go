// Package auth provides PostgreSQL-backed authentication and session management.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"household/internal/audit"
	"household/internal/config"
	"household/internal/secretbox"
	"household/internal/securityevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrCredentials = errors.New("ungültige Anmeldedaten oder Sicherheitscode")
	ErrSession     = errors.New("sitzung abgelaufen")
	ErrLimited     = errors.New("zu viele Versuche; bitte später erneut versuchen")
)

// Rejection is a refusal the user can correct; its message is safe to display.
type Rejection string

func (r Rejection) Error() string { return string(r) }

type Identity struct {
	UserID          string    `json:"id"`
	HouseholdID     string    `json:"household_id"`
	MembershipID    string    `json:"membership_id"`
	Username        string    `json:"username"`
	DisplayName     string    `json:"display_name"`
	Role            string    `json:"role"`
	MustChange      bool      `json:"must_change_password"`
	AuthVersion     int64     `json:"-"`
	SessionID       string    `json:"session_id"`
	CreatedAt       time.Time `json:"-"`
	AuthenticatedAt time.Time `json:"-"`
	ExpiresAt       time.Time `json:"-"`
	Renewed         bool      `json:"-"`
	// SecondFactor reports that this session was established or re-confirmed
	// with a second factor (TOTP, a recovery code or a passkey), not only a password.
	SecondFactor bool `json:"-"`
}

func (i Identity) CanWrite() bool { return i.Role == "admin" || i.Role == "editor" }
func (i Identity) Recent() bool {
	when := i.AuthenticatedAt
	if when.IsZero() {
		when = i.CreatedAt
	}
	age := time.Since(when)
	return age >= 0 && age < 10*time.Minute
}

type Service struct {
	pool        *pgxpool.Pool
	cfg         config.Config
	dummy       []byte
	bcryptSlots chan struct{}
	keys        *secretbox.Keyring
}

func New(pool *pgxpool.Pool, cfg config.Config) (*Service, error) {
	dummy, err := bcrypt.GenerateFromPassword([]byte(RandomToken()), 12)
	if err != nil {
		return nil, fmt.Errorf("create timing equalizer: %w", err)
	}
	keys, err := cfg.Keyring()
	if err != nil {
		return nil, fmt.Errorf("initialize secret encryption: %w", err)
	}
	return &Service{pool: pool, cfg: cfg, dummy: dummy, bcryptSlots: make(chan struct{}, 4), keys: keys}, nil
}

func RandomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("cryptographic random source unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func HashToken(raw string) []byte { h := sha256.Sum256([]byte(raw)); return h[:] }

func PasswordValid(password string) bool { return len([]rune(password)) >= 14 && len(password) <= 72 }

func (s *Service) Bootstrap(ctx context.Context, modules []string, enabled map[string]bool) error {
	ctx = audit.WithSystem(ctx, "bootstrap")
	tx, err := audit.Begin(ctx, s.pool)
	if err != nil {
		return fmt.Errorf("begin bootstrap: %w", err)
	}
	defer rollback(ctx, tx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(726241906)"); err != nil {
		return fmt.Errorf("lock bootstrap: %w", err)
	}
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM core.users").Scan(&count); err != nil {
		return fmt.Errorf("inspect bootstrap: %w", err)
	}
	if count == 0 {
		if !UsernameValid(s.cfg.AdminUsername) {
			return errors.New("initial admin username must be a valid handle or email address")
		}
		if !PasswordValid(s.cfg.AdminPassword) {
			return errors.New("initial admin password requires 14 characters and at most 72 bytes")
		}
		hash, e := bcrypt.GenerateFromPassword([]byte(s.cfg.AdminPassword), 12)
		if e != nil {
			return fmt.Errorf("hash bootstrap password: %w", e)
		}
		var hh, uid string
		if err = tx.QueryRow(ctx, "INSERT INTO core.households(name) VALUES($1) RETURNING id", s.cfg.HouseholdName).Scan(&hh); err != nil {
			return fmt.Errorf("create household: %w", err)
		}
		if err = tx.QueryRow(ctx, "INSERT INTO core.users(username,display_name,password_hash) VALUES($1,$2,$3) RETURNING id", s.cfg.AdminUsername, "Administrator", string(hash)).Scan(&uid); err != nil {
			return fmt.Errorf("create bootstrap admin: %w", err)
		}
		if _, err = tx.Exec(ctx, "INSERT INTO core.memberships(household_id,user_id,role) VALUES($1,$2,'admin')", hh, uid); err != nil {
			return fmt.Errorf("create administrator membership: %w", err)
		}
	}
	for _, id := range modules {
		if _, err = tx.Exec(ctx, "INSERT INTO core.module_installations(module_id,schema_name,last_seen_build) VALUES($1,$1,'0.1.0') ON CONFLICT(module_id) DO UPDATE SET last_seen_build=excluded.last_seen_build", id); err != nil {
			return fmt.Errorf("register module: %w", err)
		}
		state := "disabled"
		if enabled[id] {
			state = "enabled"
		}
		if _, err = tx.Exec(ctx, "INSERT INTO core.module_states(household_id,module_id,state) SELECT id,$1,$2 FROM core.households ON CONFLICT DO NOTHING", id, state); err != nil {
			return fmt.Errorf("initialize module: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// factorFailureLimit bounds wrong second-factor codes per account and window,
// independently of the password-calibrated login budgets.
const (
	factorFailureLimit  = 10
	factorFailureWindow = 15 * time.Minute
	// factorAccountingTimeout bounds counting one wrong code after the request.
	factorAccountingTimeout = 10 * time.Second
	// factorRecoveryTimeout bounds the rollback and pool retry after a failed write.
	factorRecoveryTimeout = 5 * time.Second
)

func (s *Service) limitSubject(scope, subject string) []byte {
	mac := hmac.New(sha256.New, []byte(s.cfg.RateSecret))
	mac.Write([]byte(scope + "\x00" + subject))
	return mac.Sum(nil)
}

// factorBudget refuses a second-factor check once the account has used its
// failure budget for the current window. It only reads, inside the caller's
// transaction, so it neither takes a second pool connection nor counts attempts.
func (s *Service) factorBudget(ctx context.Context, tx pgx.Tx, user string) error {
	// Lock the second factor first. Concurrent checks for this account then read
	// the budget only after the previous check committed its failure count.
	// Only an enabled credential is locked, like verifyFactor: a pending
	// enrollment keeps its own lock order with session revocation.
	locked, err := tx.Exec(ctx, "SELECT 1 FROM core.totp_credentials WHERE user_id=$1 AND enabled_at IS NOT NULL FOR UPDATE", user)
	if err != nil {
		return fmt.Errorf("lock second factor: %w", err)
	}
	// Without an enabled second factor there is nothing to guess, and failures
	// counted before a factor reset must not refuse a correct password.
	if locked.RowsAffected() == 0 {
		return nil
	}
	var count int
	err = tx.QueryRow(ctx, `SELECT coalesce(max(attempt_count),0) FROM core.rate_limit_buckets
	 WHERE scope='totp-failure' AND subject_hash=$1 AND window_start=to_timestamp(floor(extract(epoch FROM clock_timestamp())/$2)*$2)`,
		s.limitSubject("totp-failure", user), factorFailureWindow.Seconds()).Scan(&count)
	if err != nil {
		return fmt.Errorf("read second-factor budget: %w", err)
	}
	if count >= factorFailureLimit {
		return ErrLimited
	}
	return nil
}

// failFactor counts one wrong second-factor code inside tx and commits it, so
// the count is durable before the second-factor lock from factorBudget is
// released. tx must hold no other writes: verifyFactor writes nothing when it
// rejects a code. Only when counting in tx fails, so the transaction certainly
// did not commit, is the failure counted on the pool instead. A failed commit
// has an unknown outcome and is never counted a second time.
func (s *Service) failFactor(ctx context.Context, tx pgx.Tx, user string) {
	// It outlives a disconnected request, but never holds authentication
	// capacity (the caller's bcrypt slot) indefinitely.
	durable, cancel := context.WithTimeout(context.WithoutCancel(ctx), factorAccountingTimeout)
	defer cancel()
	err := s.limit(durable, tx, "totp-failure", user, factorFailureLimit, factorFailureWindow)
	if err == nil || errors.Is(err, ErrLimited) {
		if err = tx.Commit(durable); err != nil {
			slog.Default().Error("commit second-factor failure", "error", err)
		}
		return
	}
	// The write failed inside the transaction, so nothing was committed. Roll
	// back and count on the pool within a fresh, short recovery budget: the
	// first attempt may have used up the whole accounting timeout.
	recovery, cancelRecovery := context.WithTimeout(context.WithoutCancel(ctx), factorRecoveryTimeout)
	defer cancelRecovery()
	_ = tx.Rollback(recovery)
	if err = s.limit(recovery, s.pool, "totp-failure", user, factorFailureLimit, factorFailureWindow); err != nil && !errors.Is(err, ErrLimited) {
		slog.Default().Error("record second-factor failure", "error", err)
	}
}

// rowQuerier is satisfied by both the pool and a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Service) Limit(ctx context.Context, scope, subject string, limit int, window time.Duration) error {
	return s.limit(ctx, s.pool, scope, subject, limit, window)
}

func (s *Service) limit(ctx context.Context, q rowQuerier, scope, subject string, limit int, window time.Duration) error {
	mac := hmac.New(sha256.New, []byte(s.cfg.RateSecret))
	mac.Write([]byte(scope + "\x00" + subject))
	var count int
	err := q.QueryRow(ctx, `WITH w AS (SELECT to_timestamp(floor(extract(epoch FROM clock_timestamp())/$3)*$3) AS start_at)
	 INSERT INTO core.rate_limit_buckets(scope,subject_hash,window_start,window_end) SELECT $1,$2,start_at,start_at+make_interval(secs=>$3) FROM w
	 ON CONFLICT(scope,subject_hash,window_start) DO UPDATE SET attempt_count=core.rate_limit_buckets.attempt_count+1,updated_at=now()
	 RETURNING attempt_count`, scope, mac.Sum(nil), window.Seconds()).Scan(&count)
	if err != nil {
		return fmt.Errorf("enforce persistent rate limit: %w", err)
	}
	if count > limit {
		return ErrLimited
	}
	return nil
}

func (s *Service) Login(ctx context.Context, username, password, code, ip, ua string) (string, Identity, error) {
	return s.login(ctx, username, password, code, ip, ua, "")
}

// LoginBrowser starts password sign-in and returns a SecondFactorRequired error
// when the browser needs to ask for a code from a verified account.
func (s *Service) LoginBrowser(ctx context.Context, username, password, code, ip, ua, binding string) (string, Identity, error) {
	return s.login(ctx, username, password, code, ip, ua, binding)
}

func (s *Service) login(ctx context.Context, username, password, code, ip, ua, binding string) (token string, result Identity, loginErr error) {
	if err := s.Limit(ctx, "login-network", ip, 100, 15*time.Minute); err != nil {
		return "", Identity{}, err
	}
	// The exact-address budget alone is free to evade by rotating addresses inside
	// one IPv6 /56 (or IPv4 /24), and unknown account names always start a fresh
	// account budget, so the client network as a whole is bounded as well.
	if err := s.Limit(ctx, "login-network-prefix", networkPrefix(ip), 300, 15*time.Minute); err != nil {
		return "", Identity{}, err
	}
	// The tight budget is per account and client network, so one network cannot
	// lock the owner out from another; the account-wide cap is a distributed backstop.
	account := strings.ToLower(username)
	if err := s.Limit(ctx, "login-account-network", account+"\x00"+networkPrefix(ip), 20, time.Hour); err != nil {
		return "", Identity{}, err
	}
	if err := s.Limit(ctx, "login-account", account, 500, time.Hour); err != nil {
		return "", Identity{}, err
	}
	// Only credential attempts admitted by both durable limits create an event.
	// Submitted credentials, account names and network addresses never enter it.
	defer func() {
		if errors.Is(loginErr, ErrCredentials) {
			if err := s.securityEvent(audit.WithSystem(ctx, "system"), "", "users", "login_failed", nil); err != nil {
				loginErr = fmt.Errorf("record rejected login: %w", err)
			}
		}
	}()
	select {
	case s.bcryptSlots <- struct{}{}:
		defer func() { <-s.bcryptSlots }()
	case <-ctx.Done():
		return "", Identity{}, ctx.Err()
	}
	var uid, hash string
	var disabled *time.Time
	err := s.pool.QueryRow(ctx, "SELECT id,password_hash,disabled_at FROM core.users WHERE username_key=lower($1)", username).Scan(&uid, &hash, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password))
		return "", Identity{}, ErrCredentials
	}
	if err != nil {
		return "", Identity{}, fmt.Errorf("load login account: %w", err)
	}
	if len(password) > 72 || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil || disabled != nil {
		return "", Identity{}, ErrCredentials
	}
	tx, err := audit.Begin(ctx, s.pool)
	if err != nil {
		return "", Identity{}, err
	}
	defer rollback(ctx, tx)
	ctx, currentHash, version, err := lockLoginAccount(ctx, tx, uid)
	if err != nil {
		return "", Identity{}, err
	}
	if !hmac.Equal([]byte(hash), []byte(currentHash)) {
		return "", Identity{}, ErrCredentials
	}
	if binding != "" && strings.TrimSpace(code) == "" {
		var enabled bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM core.totp_credentials WHERE user_id=$1 AND enabled_at IS NOT NULL)", uid).Scan(&enabled); err != nil {
			return "", Identity{}, err
		}
		if enabled {
			token, err := startLoginFactor(ctx, tx, uid, version, binding)
			if err != nil {
				return "", Identity{}, err
			}
			if err = tx.Commit(ctx); err != nil {
				return "", Identity{}, err
			}
			return "", Identity{}, SecondFactorRequired{Token: token}
		}
	}
	if err = s.factorBudget(ctx, tx, uid); err != nil {
		return "", Identity{}, err
	}
	factored, err := s.verifyFactor(ctx, tx, uid, code)
	if err != nil {
		if errors.Is(err, ErrCredentials) {
			s.failFactor(ctx, tx, uid)
		}
		return "", Identity{}, err
	}
	return s.commitPasswordLogin(ctx, tx, uid, ip, ua, factored)
}

func (s *Service) commitPasswordLogin(ctx context.Context, tx pgx.Tx, uid, ip, ua string, factored bool) (string, Identity, error) {
	raw, err := s.createSession(ctx, tx, uid, ip, ua, factored)
	if err != nil {
		return "", Identity{}, err
	}
	if err = audit.Event(ctx, tx, "core", "users", uid, "login_success", nil); err != nil {
		return "", Identity{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", Identity{}, err
	}
	identity, err := s.Resolve(ctx, raw, false)
	return raw, identity, err
}

// networkPrefix groups a client address with its /24 (IPv4) or /56 (IPv6)
// neighbours, the typical span one household or attacker controls.
func networkPrefix(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	bits := 56
	if addr.Unmap().Is4() {
		addr, bits = addr.Unmap(), 24
	}
	prefix, err := addr.Prefix(bits)
	if err != nil {
		return ip
	}
	return prefix.String()
}

// sessionNetwork is the client network stored with a session: the IPv4 /24 or
// IPv6 /56 that also scopes the sign-in limits, or "" for an unparsable address.
func sessionNetwork(ip string) string {
	if _, err := netip.ParseAddr(ip); err != nil {
		return ""
	}
	return networkPrefix(ip)
}

// sessionUserAgent makes a user agent storable as text: invalid UTF-8 and NUL
// bytes are dropped and the rest is cut to 512 bytes on a character boundary.
func sessionUserAgent(ua string) string {
	ua = strings.ReplaceAll(strings.ToValidUTF8(ua, ""), "\x00", "")
	if len(ua) <= 512 {
		return ua
	}
	cut := 512
	for !utf8.RuneStart(ua[cut]) {
		cut--
	}
	return ua[:cut]
}

// createSession starts a session; secondFactor records whether the sign-in
// verified a second factor or a passkey.
func (s *Service) createSession(ctx context.Context, tx pgx.Tx, uid, ip, ua string, secondFactor bool) (string, error) {
	ua = sessionUserAgent(ua)
	raw := RandomToken()
	var id string
	prefix := sessionNetwork(ip)
	err := tx.QueryRow(ctx, `INSERT INTO core.sessions(user_id,token_hash,auth_version,idle_expires_at,absolute_expires_at,user_agent,ip_prefix,second_factor)
	 SELECT id,$2,auth_version,now()+make_interval(secs=>$3),now()+make_interval(secs=>$4),$5,nullif($6,'')::inet,$7 FROM core.users WHERE id=$1 AND disabled_at IS NULL RETURNING id`, uid, HashToken(raw), s.cfg.SessionIdle.Seconds(), s.cfg.SessionAbsolute.Seconds(), ua, prefix, secondFactor).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	s.noteDevice(ctx, tx, uid, ua)
	return raw, nil
}

func (s *Service) Resolve(ctx context.Context, raw string, renew bool) (Identity, error) {
	if len(raw) != 43 {
		return Identity{}, ErrSession
	}
	var i Identity
	err := s.pool.QueryRow(ctx, `SELECT u.id,m.household_id,m.id,u.username,u.display_name,m.role,u.must_change_password,u.auth_version,s.id,s.created_at,s.idle_expires_at,s.reauthenticated_at,s.second_factor
	 FROM core.sessions s JOIN core.users u ON u.id=s.user_id JOIN core.memberships m ON m.user_id=u.id
	 WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.idle_expires_at>now() AND s.absolute_expires_at>now()
	 AND s.auth_version=u.auth_version AND u.disabled_at IS NULL AND m.inactive_at IS NULL`, HashToken(raw)).Scan(&i.UserID, &i.HouseholdID, &i.MembershipID, &i.Username, &i.DisplayName, &i.Role, &i.MustChange, &i.AuthVersion, &i.SessionID, &i.CreatedAt, &i.ExpiresAt, &i.AuthenticatedAt, &i.SecondFactor)
	if errors.Is(err, pgx.ErrNoRows) {
		return Identity{}, ErrSession
	}
	if err != nil {
		return Identity{}, fmt.Errorf("resolve session: %w", err)
	}
	if renew && time.Until(i.ExpiresAt) < s.cfg.SessionIdle/2 {
		err = s.pool.QueryRow(ctx, "UPDATE core.sessions SET idle_expires_at=least(now()+make_interval(secs=>$2),absolute_expires_at),last_seen_at=now() WHERE id=$1 AND revoked_at IS NULL AND idle_expires_at>now() RETURNING idle_expires_at", i.SessionID, s.cfg.SessionIdle.Seconds()).Scan(&i.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return Identity{}, ErrSession
		}
		if err != nil {
			return Identity{}, fmt.Errorf("renew session: %w", err)
		}
		i.Renewed = true
	}
	return i, nil
}

func (s *Service) CSRF(raw, kind string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.CSRFSecret))
	mac.Write([]byte(kind + "\x00" + raw))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (s *Service) ValidCSRF(raw, kind, token string) bool {
	return len(token) == 43 && hmac.Equal([]byte(s.CSRF(raw, kind)), []byte(token))
}

func (s *Service) Logout(ctx context.Context, id Identity) error {
	return s.RevokeSession(ctx, id, id.SessionID, "logout")
}

// ChangePassword replaces the password after the change budget and the
// current password passed. checks run then, before the new hash is stored,
// so an outside lookup (the breach check) costs the same budget and never
// answers for a caller who does not know the current password.
func (s *Service) ChangePassword(ctx context.Context, id Identity, current, next string, checks ...func(context.Context, string) error) error {
	ctx = audit.WithActor(ctx, id.UserID, id.HouseholdID)
	if err := s.Limit(ctx, "password-change", id.UserID, 10, time.Hour); err != nil {
		return err
	}
	select {
	case s.bcryptSlots <- struct{}{}:
		defer func() { <-s.bcryptSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if !PasswordValid(next) || next == current {
		return Rejection("neues Passwort: mindestens 14 Zeichen, höchstens 72 Bytes, vom bisherigen verschieden")
	}
	var old string
	if err := s.pool.QueryRow(ctx, "SELECT password_hash FROM core.users WHERE id=$1", id.UserID).Scan(&old); err != nil {
		return fmt.Errorf("load password: %w", err)
	}
	if len(current) > 72 || bcrypt.CompareHashAndPassword([]byte(old), []byte(current)) != nil {
		return ErrCredentials
	}
	for _, check := range checks {
		if err := check(ctx, next); err != nil {
			return err
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), 12)
	if err != nil {
		return fmt.Errorf("hash replacement password: %w", err)
	}
	tx, err := audit.Begin(ctx, s.pool)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)
	if err = lockAccountRows(ctx, tx, id, true); err != nil {
		return err
	}
	if err = LockSession(ctx, tx, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, "UPDATE core.users SET password_hash=$2,must_change_password=false,auth_version=auth_version+1,password_changed_at=now(),updated_at=now() WHERE id=$1 AND password_hash=$3", id.UserID, string(hash), old)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrCredentials
	}
	_, err = tx.Exec(ctx, "UPDATE core.sessions SET revoked_at=now() WHERE user_id=$1", id.UserID)
	if err != nil {
		return err
	}
	if err = audit.Event(ctx, tx, "core", "users", id.UserID, "password_changed", nil); err != nil {
		return err
	}
	if err = securityevent.Record(ctx, tx, id.HouseholdID, id.UserID, "password_changed"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) SealRecord(binding secretbox.Binding, data []byte) (secretbox.Stored, error) {
	return s.keys.Seal(binding, data)
}
func (s *Service) OpenRecord(binding secretbox.Binding, data secretbox.Stored) ([]byte, error) {
	return s.keys.Open(binding, data)
}

func (s *Service) SetupTOTP(ctx context.Context, id Identity) (string, string, error) {
	ctx = audit.WithActor(ctx, id.UserID, id.HouseholdID)
	if err := s.Limit(ctx, "totp-setup", id.UserID, 10, time.Hour); err != nil {
		return "", "", err
	}
	if !id.Recent() {
		return "", "", ErrRecent
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Household", AccountName: id.Username})
	if err != nil {
		return "", "", err
	}
	tx, err := audit.Begin(ctx, s.pool)
	if err != nil {
		return "", "", err
	}
	defer rollback(ctx, tx)
	if err = LockRecentSession(ctx, tx, id); err != nil {
		return "", "", err
	}
	sealed, err := s.SealRecord(secretbox.Binding{Purpose: "totp", UserID: id.UserID, RecordID: id.UserID}, []byte(key.Secret()))
	if err != nil {
		return "", "", err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO core.totp_credentials(user_id,encrypted_secret,encryption_key_id,encryption_format)
 VALUES($1,$2,$3,$4) ON CONFLICT(user_id) DO UPDATE SET encrypted_secret=excluded.encrypted_secret,
 encryption_key_id=excluded.encryption_key_id,encryption_format=excluded.encryption_format
 WHERE core.totp_credentials.enabled_at IS NULL`, id.UserID, sealed.Ciphertext, sealed.KeyID, sealed.Format)
	if err != nil {
		return "", "", err
	}
	if tag.RowsAffected() != 1 {
		return "", "", Rejection("zweiter Faktor ist bereits aktiv")
	}
	if err = audit.Event(ctx, tx, "core", "users", id.UserID, "totp_setup", nil); err != nil {
		return "", "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

func (s *Service) EnableTOTP(ctx context.Context, id Identity, code string) ([]string, error) {
	ctx = audit.WithActor(ctx, id.UserID, id.HouseholdID)
	if err := s.Limit(ctx, "totp-enable", id.UserID, 10, 15*time.Minute); err != nil {
		return nil, err
	}
	if !id.Recent() {
		return nil, ErrRecent
	}
	tx, err := audit.Begin(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	if err = lockAccountRows(ctx, tx, id, false); err != nil {
		return nil, err
	}
	if err = LockRecentSession(ctx, tx, id); err != nil {
		return nil, err
	}
	var encrypted secretbox.Stored
	var enabled *time.Time
	err = tx.QueryRow(ctx, "SELECT CASE WHEN octet_length(encrypted_secret)<=4096 THEN encrypted_secret END,encryption_key_id,encryption_format,enabled_at FROM core.totp_credentials WHERE user_id=$1 FOR UPDATE", id.UserID).Scan(&encrypted.Ciphertext, &encrypted.KeyID, &encrypted.Format, &enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Rejection("zuerst einen zweiten Faktor einrichten")
	}
	if err != nil {
		return nil, err
	}
	if enabled != nil {
		return nil, Rejection("zweiter Faktor ist bereits aktiv")
	}
	secret, err := s.OpenRecord(secretbox.Binding{Purpose: "totp", UserID: id.UserID, RecordID: id.UserID}, encrypted)
	if err != nil {
		return nil, err
	}
	counter, valid := factorCounter(string(secret), code, time.Now())
	if !valid {
		return nil, ErrCredentials
	}
	if _, err = tx.Exec(ctx, "UPDATE core.totp_credentials SET enabled_at=now(),last_accepted_counter=$2 WHERE user_id=$1", id.UserID, counter); err != nil {
		return nil, err
	}
	// The session that set up the account's first factor has just proven it
	// with a valid code. An account that already has a passkey keeps needing
	// that passkey (or a later TOTP confirmation) to verify the session.
	if _, err = tx.Exec(ctx, `UPDATE core.sessions SET second_factor=true WHERE id=$1 AND user_id=$2
 AND NOT EXISTS(SELECT 1 FROM core.passkey_credentials WHERE user_id=$2)`, id.SessionID, id.UserID); err != nil {
		return nil, err
	}
	codes := []string{}
	for range 8 {
		code := hex.EncodeToString(HashToken(RandomToken())[:10])
		if _, err = tx.Exec(ctx, "INSERT INTO core.recovery_codes(user_id,code_hash) VALUES($1,$2)", id.UserID, HashToken(code)); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	if _, err = tx.Exec(ctx, "UPDATE core.sessions SET revoked_at=now() WHERE user_id=$1 AND id<>$2", id.UserID, id.SessionID); err != nil {
		return nil, err
	}
	if err = audit.Event(ctx, tx, "core", "users", id.UserID, "totp_enabled", nil); err != nil {
		return nil, err
	}
	if err = securityevent.Record(ctx, tx, id.HouseholdID, id.UserID, "totp_enabled"); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return codes, nil
}

func factorCounter(secret, code string, now time.Time) (int64, bool) {
	if len(code) != 6 {
		return 0, false
	}
	center := now.Unix() / 30
	for _, offset := range []int64{0, -1, 1} {
		counter := center + offset
		expected, err := totp.GenerateCodeCustom(secret, time.Unix(counter*30, 0), totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err == nil && hmac.Equal([]byte(code), []byte(expected)) {
			return counter, true
		}
	}
	return 0, false
}

// verifyFactor checks the second factor of an account that has one. It reports
// whether a factor was verified; an account without one passes unverified.
func (s *Service) verifyFactor(ctx context.Context, tx pgx.Tx, user, code string) (bool, error) {
	var encrypted secretbox.Stored
	var last *int64
	err := tx.QueryRow(ctx, "SELECT CASE WHEN octet_length(encrypted_secret)<=4096 THEN encrypted_secret END,encryption_key_id,encryption_format,last_accepted_counter FROM core.totp_credentials WHERE user_id=$1 AND enabled_at IS NOT NULL FOR UPDATE", user).Scan(&encrypted.Ciphertext, &encrypted.KeyID, &encrypted.Format, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	secret, err := s.OpenRecord(secretbox.Binding{Purpose: "totp", UserID: user, RecordID: user}, encrypted)
	if err != nil {
		return false, fmt.Errorf("decrypt second factor: %w", err)
	}
	counter, valid := factorCounter(string(secret), code, time.Now())
	if valid && (last == nil || counter > *last) {
		_, err = tx.Exec(ctx, "UPDATE core.totp_credentials SET last_accepted_counter=$2 WHERE user_id=$1", user, counter)
	} else {
		var used string
		err = tx.QueryRow(ctx, "UPDATE core.recovery_codes SET consumed_at=now() WHERE user_id=$1 AND code_hash=$2 AND consumed_at IS NULL RETURNING id", user, HashToken(strings.ToLower(strings.TrimSpace(code)))).Scan(&used)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrCredentials
		}
		if err == nil {
			err = audit.Event(ctx, tx, "core", "users", user, "recovery_code_used", nil)
		}
		if err == nil {
			err = securityevent.RecordAccount(ctx, tx, user, "recovery_code_used")
		}
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// lockAccountRows takes the row locks of a security change that updates the
// user's sessions and, with user, the user row, before LockSession validates
// the session. LockSession only share-locks those rows; two changes that
// share-lock a row and then both update it deadlock. Every change that
// updates a session other than its own (logout and single revokes, password
// and second-factor changes, signing out the other sessions, removing a
// passkey) takes these locks first. The order matches LockSession:
// household, sessions (by id), then the user. Changes that lock the user
// row first take their own session with lockOwnSession, and operator
// recovery locks the sessions before the user too, so no transaction holds
// the user row while it waits for a session.
func lockAccountRows(ctx context.Context, tx pgx.Tx, id Identity, user bool) error {
	if _, err := tx.Exec(ctx, "SELECT id FROM core.households WHERE id=$1 FOR SHARE", id.HouseholdID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SELECT id FROM core.sessions WHERE user_id=$1 ORDER BY id FOR NO KEY UPDATE", id.UserID); err != nil {
		return err
	}
	if !user {
		return nil
	}
	_, err := tx.Exec(ctx, "SELECT id FROM core.users WHERE id=$1 FOR NO KEY UPDATE", id.UserID)
	return err
}

// lockOwnSession takes the household barrier and then the caller's own
// session row, for a change that locks the user row (passkey ceremonies lock
// it FOR UPDATE) or a second factor before LockSession validates the
// session. Without it such a change held the user row while LockSession
// waited for the session, and a change that had taken the sessions with
// lockAccountRows waited for the user row: a deadlock. update locks the row
// for the caller's own later session update instead of share-locking it and
// upgrading. A missing session locks nothing; LockSession then reports it.
func lockOwnSession(ctx context.Context, tx pgx.Tx, id Identity, update bool) error {
	if _, err := tx.Exec(ctx, "SELECT id FROM core.households WHERE id=$1 FOR SHARE", id.HouseholdID); err != nil {
		return err
	}
	query := "SELECT id FROM core.sessions WHERE id=$1 AND user_id=$2 FOR SHARE"
	if update {
		query = "SELECT id FROM core.sessions WHERE id=$1 AND user_id=$2 FOR NO KEY UPDATE"
	}
	_, err := tx.Exec(ctx, query, id.SessionID, id.UserID)
	return err
}

// LockSession linearizes account, membership, and session changes with mutations.
// Every caller takes the household barrier before authentication row locks.
func LockSession(ctx context.Context, tx pgx.Tx, id Identity) error {
	if _, err := tx.Exec(ctx, "SELECT id FROM core.households WHERE id=$1 FOR SHARE", id.HouseholdID); err != nil {
		return err
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT true FROM core.sessions s JOIN core.users u ON u.id=s.user_id JOIN core.memberships m ON m.user_id=u.id WHERE s.id=$1 AND s.user_id=$2 AND m.household_id=$3 AND s.revoked_at IS NULL AND s.idle_expires_at>now() AND s.absolute_expires_at>now() AND s.auth_version=u.auth_version AND u.auth_version=$5 AND u.disabled_at IS NULL AND m.inactive_at IS NULL AND m.role=$4 FOR SHARE OF s,u,m`, id.SessionID, id.UserID, id.HouseholdID, id.Role, id.AuthVersion).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSession
	}
	return err
}

func (s *Service) HashPassword(ctx context.Context, user, password string) ([]byte, error) {
	if !PasswordValid(password) {
		return nil, errors.New("invalid password length")
	}
	if err := s.Limit(ctx, "password-hash", user, 10, time.Hour); err != nil {
		return nil, err
	}
	select {
	case s.bcryptSlots <- struct{}{}:
		defer func() { <-s.bcryptSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return bcrypt.GenerateFromPassword([]byte(password), 12)
}

// rollback releases an unfinished transaction; after Commit it is a no-op.
func rollback(ctx context.Context, tx pgx.Tx) { _ = tx.Rollback(ctx) }

func (s *Service) RecoverPassword(ctx context.Context, username, password string, resetFactor ...bool) error {
	ctx = audit.WithSystem(ctx, "operator")
	var role string
	if err := s.pool.QueryRow(ctx, "SELECT current_user").Scan(&role); err != nil {
		return err
	}
	if role != "household_owner" {
		return errors.New("account recovery requires the maintenance role")
	}
	if !PasswordValid(password) {
		return errors.New("invalid replacement password")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	tx, err := audit.Begin(ctx, s.pool)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)
	if _, err = tx.Exec(ctx, "SELECT id FROM core.households FOR SHARE"); err != nil {
		return err
	}
	var uid string
	if err = tx.QueryRow(ctx, "SELECT id FROM core.users WHERE username_key=lower($1)", username).Scan(&uid); err != nil {
		return err
	}
	// Sessions before the user row, as lockAccountRows takes them.
	if _, err = tx.Exec(ctx, "SELECT id FROM core.sessions WHERE user_id=$1 ORDER BY id FOR NO KEY UPDATE", uid); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, "UPDATE core.users SET password_hash=$2,must_change_password=true,auth_version=auth_version+1,disabled_at=NULL WHERE id=$1 RETURNING id", uid, string(hash)).Scan(&uid)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE core.sessions SET revoked_at=now() WHERE user_id=$1", uid); err != nil {
		return err
	}
	reset := len(resetFactor) > 0 && resetFactor[0]
	if reset {
		if _, err = tx.Exec(ctx, "DELETE FROM core.passkey_credentials WHERE user_id=$1", uid); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "DELETE FROM core.totp_credentials WHERE user_id=$1", uid); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "DELETE FROM core.recovery_codes WHERE user_id=$1", uid); err != nil {
			return err
		}
	}
	if err = audit.Event(ctx, tx, "core", "users", uid, "operator_password_recovery", map[string]any{"mfa_reset": reset}); err != nil {
		return err
	}
	if err = securityevent.RecordAccount(ctx, tx, uid, "password_changed"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
