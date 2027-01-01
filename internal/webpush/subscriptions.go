package webpush

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"household/internal/auth"
	"household/internal/notification"
	"household/internal/secretbox"
	"household/internal/securityevent"
	"household/internal/store"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

type storedSubscription struct {
	id, household, user, keyID string
	format                     int16
	hash, cipher               []byte
	disabled                   *time.Time
	created                    time.Time
}

func (s *Service) open(row storedSubscription) (envelope, error) {
	var data envelope
	if len(row.cipher) < 32 || len(row.cipher) > maxCipher {
		return data, store.ErrConflict
	}
	raw, err := s.keys.Open(secretbox.Binding{Purpose: "push-subscription", HouseholdID: row.household, UserID: row.user, RecordID: row.id}, secretbox.Stored{Format: row.format, KeyID: row.keyID, Ciphertext: row.cipher})
	if errors.Is(err, secretbox.ErrKeyUnavailable) {
		return data, err
	}
	if err != nil || len(raw) > maxCipher || strictJSON(raw, &data) != nil {
		return data, store.ErrConflict
	}
	validIDs := value.ValidUUID(data.ID) && value.ValidUUID(data.HouseholdID) && value.ValidUUID(data.UserID) && value.ValidUUID(data.DeviceID) && value.ValidUUID(data.SessionID)
	if data.Schema != 1 || !validIDs || data.ID != row.id || data.HouseholdID != row.household || data.UserID != row.user || data.AuthVersion < 1 {
		return envelope{}, store.ErrConflict
	}
	if data.Role != "admin" && data.Role != "editor" && data.Role != "reader" {
		return envelope{}, store.ErrConflict
	}
	identity := auth.Identity{UserID: data.UserID, HouseholdID: data.HouseholdID, SessionID: data.SessionID, AuthVersion: data.AuthVersion, Role: data.Role}
	scope := personal(identity)
	if data.AuthScope != scope.AuthScope || data.SessionScope != scope.SessionScope || !hexDigest(data.VAPIDKeyID) {
		return envelope{}, store.ErrConflict
	}
	validTimes := !data.RegisteredAt.IsZero() && data.ConsentAt.Equal(data.RegisteredAt) && data.RegisteredAt.Equal(row.created) && data.ExpiresAt.After(data.ConsentAt) && data.ExpiresAt.Sub(data.ConsentAt) <= 30*24*time.Hour
	if !validTimes || validateReceiver(data.Subscription) != nil {
		return envelope{}, store.ErrConflict
	}
	hash := sha256.Sum256([]byte(data.Subscription.Endpoint))
	if !equalBytes(row.hash, hash[:]) {
		return envelope{}, store.ErrConflict
	}
	return data, nil
}

// connectionRevision names a stored connection's current registration and whether it is disabled. Every registration
// gives the row a new created_at and clears disabled_at, and every disable sets disabled_at, so a write that names the
// revision the page listed refuses once the connection was renewed, disabled or re-enabled since: a withdrawal then
// disables no registration it was not asked about, and a registration under way re-enables no withdrawn one.
func connectionRevision(rid string, created time.Time, disabled *time.Time) string {
	state := "active"
	if disabled != nil {
		state = strconv.FormatInt(disabled.UnixMicro(), 10)
	}
	sum := sha256.Sum256([]byte("webpush-connection-revision-v1\x00" + rid + "\x00" + strconv.FormatInt(created.UnixMicro(), 10) + "\x00" + state))
	return hex.EncodeToString(sum[:])
}

// deviceCategories names every notification category a device connection can be given in Notifications.
func deviceCategories() []string {
	policies := notification.Categories()
	categories := make([]string, 0, len(policies))
	for _, p := range policies {
		categories = append(categories, p.Category)
	}
	return categories
}

// endDeviceConsent turns every notification category of connection rid off at a new version, in the caller's
// transaction, which holds the connection's row: the stored ones are bumped, also those that were off already, and the
// missing ones are created off at version 1 under the device's name. A category decision that Notifications prepared
// before then no longer matches its version and is refused (409), whichever category it names.
//
// Every transition of a connection to disabled calls it in the same transaction (a withdrawal, housekeeping, a
// registration that retires the owner's other connection, the push service's answer that it is gone), and so does a
// registration that authorizes the device anew. A disabled connection therefore keeps no category consent in its
// stored state: housekeeping keeps it for the stale-registration window, and a writer that re-enables such a row
// without this rule, such as the previous release's registration of the same device, finds every category off.
func endDeviceConsent(ctx context.Context, tx pgx.Tx, rid, household, user string) error {
	_, err := tx.Exec(ctx, `INSERT INTO core.notification_device_preferences(subscription_id,household_id,user_id,category,name)
 SELECT $1::uuid,$2::uuid,$3::uuid,c.category,coalesce((SELECT p.name FROM core.notification_device_preferences p
 WHERE p.subscription_id=$1 AND p.household_id=$2 AND p.user_id=$3 AND p.name<>'' ORDER BY p.category LIMIT 1),'')
 FROM unnest($4::text[]) AS c(category)
 ON CONFLICT(subscription_id,category) DO UPDATE SET enabled=false,enabled_since=NULL,
 version=core.notification_device_preferences.version+1,updated_at=clock_timestamp()`, rid, household, user, deviceCategories())
	return err
}

// endpointDigest names the canonical endpoint a connection addresses, as a page computes it from its current browser
// subscription: SHA-256 over a purpose label, a zero byte and the endpoint, so it differs from the stored endpoint hash.
func endpointDigest(endpoint string) string {
	sum := sha256.Sum256([]byte("webpush-endpoint-match-v1\x00" + endpoint))
	return hex.EncodeToString(sum[:])
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var difference byte
	for i := range a {
		difference |= a[i] ^ b[i]
	}
	return difference == 0
}

func currentEnvelope(ctx context.Context, tx pgx.Tx, data envelope) (bool, error) {
	var current bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM core.sessions s JOIN core.users u ON u.id=s.user_id
 JOIN core.memberships m ON m.user_id=u.id WHERE s.id=$1 AND s.user_id=$2 AND m.household_id=$3
 AND s.revoked_at IS NULL AND s.idle_expires_at>clock_timestamp() AND s.absolute_expires_at>clock_timestamp()
 AND s.auth_version=u.auth_version AND u.auth_version=$4 AND NOT u.must_change_password
 AND u.disabled_at IS NULL AND m.inactive_at IS NULL AND m.role=$5)`, data.SessionID, data.UserID, data.HouseholdID, data.AuthVersion, data.Role).Scan(&current)
	return current, err
}

func (s *Service) ownerRows(ctx context.Context, tx pgx.Tx, id auth.Identity) ([]storedSubscription, error) {
	rows, err := tx.Query(ctx, `SELECT id::text,household_id::text,user_id::text,endpoint_hash,encrypted_subscription,
 encryption_key_id,encryption_format,disabled_at,created_at FROM core.push_subscriptions WHERE household_id=$1 AND user_id=$2
 AND octet_length(encrypted_subscription)<=$3 ORDER BY created_at DESC,id LIMIT 129 FOR UPDATE`, id.HouseholdID, id.UserID, maxCipher)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []storedSubscription{}
	for rows.Next() {
		var row storedSubscription
		if err = rows.Scan(&row.id, &row.household, &row.user, &row.hash, &row.cipher, &row.keyID, &row.format, &row.disabled, &row.created); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(result) > maxHistory {
		return nil, ErrLimited
	}
	var oversized bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM core.push_subscriptions WHERE household_id=$1 AND user_id=$2 AND octet_length(encrypted_subscription)>$3)`, id.HouseholdID, id.UserID, maxCipher).Scan(&oversized); err != nil {
		return nil, err
	}
	if oversized {
		return nil, store.ErrConflict
	}
	return result, nil
}

func (s *Service) Subscriptions(ctx context.Context, id auth.Identity) (Subscriptions, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.begin(ctx, id)
	if err != nil {
		return Subscriptions{}, err
	}
	defer rollback(tx)
	rows, err := s.ownerRows(ctx, tx, id)
	if err != nil {
		return Subscriptions{}, err
	}
	result := Subscriptions{Subscriptions: []SubscriptionView{}}
	for _, row := range rows {
		data, err := s.open(row)
		if err != nil {
			return Subscriptions{}, err
		}
		state := "registered"
		switch {
		case row.disabled != nil:
			state = "disabled"
		case !data.ExpiresAt.After(time.Now()):
			state = "expired"
		case data.VAPIDKeyID != s.vapidID:
			state = "renewal_required"
		default:
			current, err := currentEnvelope(ctx, tx, data)
			if err != nil {
				return Subscriptions{}, err
			}
			if !current {
				state = "expired"
			}
		}
		result.Subscriptions = append(result.Subscriptions, SubscriptionView{ID: row.id, DeviceID: data.DeviceID, State: state, VAPIDKeyID: data.VAPIDKeyID, RegisteredAt: data.RegisteredAt, Revision: connectionRevision(row.id, row.created, row.disabled), EndpointDigest: endpointDigest(data.Subscription.Endpoint)})
	}
	if err = tx.Commit(ctx); err != nil {
		return Subscriptions{}, err
	}
	return result, nil
}

func (s *Service) managementBudget(ctx context.Context, id auth.Identity, scope string, limit int) error {
	tx, err := s.begin(ctx, id)
	if err != nil {
		return err
	}
	defer rollback(tx)
	if _, err = counter(ctx, tx, scope, digest(id.HouseholdID+"/"+id.UserID), limit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) Register(ctx context.Context, id auth.Identity, in RegisterInput) (SubscriptionView, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if s == nil || s.state != "ready" {
		return SubscriptionView{}, ErrUnavailable
	}
	if !value.ValidUUID(in.DeviceID) || strings.ToLower(in.DeviceID) != in.DeviceID || in.VAPIDKeyID != s.vapidID || in.Replaces != nil && *in.Replaces != "" && !hexDigest(*in.Replaces) {
		return SubscriptionView{}, store.Invalid{Message: "Push-Gerät oder Anwendungsschlüssel erneut prüfen"}
	}
	if err := validateReceiver(in.Subscription); err != nil {
		return SubscriptionView{}, err
	}
	canonical, err := canonicalEndpoint(in.Subscription.Endpoint)
	if err != nil {
		return SubscriptionView{}, store.Invalid{Message: "Push-Ziel ist nicht zulässig"}
	}
	in.Subscription.Endpoint = canonical
	if err := s.managementBudget(ctx, id, "webpush-register-v1", 12); err != nil {
		return SubscriptionView{}, err
	}
	tx, err := s.begin(ctx, id)
	if err != nil {
		return SubscriptionView{}, err
	}
	defer rollback(tx)
	var locked bool
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", "webpush-owner-v1/"+id.HouseholdID+"/"+id.UserID).Scan(&locked); err != nil {
		return SubscriptionView{}, err
	}
	if !locked {
		return SubscriptionView{}, store.ErrConflict
	}
	hash := sha256.Sum256([]byte(in.Subscription.Endpoint))
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", "webpush-endpoint-v1/"+digest(in.Subscription.Endpoint)).Scan(&locked); err != nil {
		return SubscriptionView{}, err
	}
	if !locked {
		return SubscriptionView{}, store.ErrConflict
	}
	var existingID, existingHousehold, existingUser string
	err = tx.QueryRow(ctx, `SELECT id::text,household_id::text,user_id::text FROM core.push_subscriptions WHERE endpoint_hash=$1 FOR UPDATE`, hash[:]).Scan(&existingID, &existingHousehold, &existingUser)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return SubscriptionView{}, err
	}
	if err == nil && (existingHousehold != id.HouseholdID || existingUser != id.UserID) {
		return SubscriptionView{}, store.ErrConflict
	}
	rows, err := s.ownerRows(ctx, tx, id)
	if err != nil {
		return SubscriptionView{}, err
	}
	var chosen *storedSubscription
	var chosenData envelope
	chosenRevision := ""
	active := 0
	for i := range rows {
		row := &rows[i]
		data, err := s.open(*row)
		if err != nil {
			return SubscriptionView{}, err
		}
		if data.DeviceID == in.DeviceID {
			if chosen != nil {
				return SubscriptionView{}, store.ErrConflict
			}
			chosen = row
			chosenData = data
			// The revision as stored, before this registration retires a connection that is no longer current.
			chosenRevision = connectionRevision(row.id, row.created, row.disabled)
		}
		current, err := currentEnvelope(ctx, tx, data)
		if err != nil {
			return SubscriptionView{}, err
		}
		if row.disabled == nil && (!current || !data.ExpiresAt.After(time.Now()) || data.VAPIDKeyID != s.vapidID) {
			if _, err = tx.Exec(ctx, "UPDATE core.push_subscriptions SET disabled_at=clock_timestamp() WHERE id=$1", row.id); err != nil {
				return SubscriptionView{}, err
			}
			// This device's own connection is re-authorized below, which ends its consent once in this transaction.
			if data.DeviceID != in.DeviceID {
				if err = endDeviceConsent(ctx, tx, row.id, id.HouseholdID, id.UserID); err != nil {
					return SubscriptionView{}, err
				}
			}
			retired := time.Now()
			row.disabled = &retired
		}
		if row.disabled == nil && data.ExpiresAt.After(time.Now()) && current && data.VAPIDKeyID == s.vapidID && data.DeviceID != in.DeviceID {
			active++
		}
	}
	// A registration acts only on the connection the page listed for this device: none, or that revision. One renewed,
	// disabled or re-enabled since, by another view or another device, refuses it, so a withdrawal that committed while
	// it was under way stays in force.
	if in.Replaces != nil && *in.Replaces != chosenRevision {
		return SubscriptionView{}, store.ErrConflict
	}
	if existingID != "" && (chosen == nil || chosen.id != existingID) {
		return SubscriptionView{}, store.ErrConflict
	}
	if active >= DeviceLimit {
		return SubscriptionView{}, store.Invalid{Message: "Höchstens fünf aktive Push-Geräte. Zuerst ein eigenes Gerät trennen"}
	}
	rid := value.UUID()
	if chosen != nil {
		rid = chosen.id
	}
	var now, absolute time.Time
	if err = tx.QueryRow(ctx, "SELECT clock_timestamp(),absolute_expires_at FROM core.sessions WHERE id=$1", id.SessionID).Scan(&now, &absolute); err != nil {
		return SubscriptionView{}, err
	}
	expires := now.Add(30 * 24 * time.Hour)
	if absolute.Before(expires) {
		expires = absolute
	}
	if !expires.After(now) {
		return SubscriptionView{}, store.ErrForbidden
	}
	scope := personal(id)
	data := envelope{Schema: 1, ID: rid, HouseholdID: id.HouseholdID, UserID: id.UserID, DeviceID: in.DeviceID, SessionID: id.SessionID, AuthVersion: id.AuthVersion, Role: id.Role, SessionScope: scope.SessionScope, AuthScope: scope.AuthScope, RegisteredAt: now, ConsentAt: now, ExpiresAt: expires, VAPIDKeyID: s.vapidID, Subscription: in.Subscription}
	raw, err := json.Marshal(data)
	if err != nil {
		return SubscriptionView{}, errors.New("encode push connection failed")
	}
	sealed, err := s.keys.Seal(secretbox.Binding{Purpose: "push-subscription", HouseholdID: id.HouseholdID, UserID: id.UserID, RecordID: rid}, raw)
	if err != nil {
		return SubscriptionView{}, err
	}
	if len(sealed.Ciphertext) > maxCipher {
		return SubscriptionView{}, store.Invalid{Message: "Push-Verbindung ist zu groß"}
	}
	if chosen == nil {
		_, err = tx.Exec(ctx, `INSERT INTO core.push_subscriptions(id,household_id,user_id,endpoint_hash,encrypted_subscription,encryption_key_id,created_at,encryption_format) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, rid, id.HouseholdID, id.UserID, hash[:], sealed.Ciphertext, sealed.KeyID, now, sealed.Format)
	} else {
		_, err = tx.Exec(ctx, `UPDATE core.push_subscriptions SET endpoint_hash=$4,encrypted_subscription=$5,encryption_key_id=$6,disabled_at=NULL,created_at=$7,encryption_format=$8 WHERE id=$1 AND household_id=$2 AND user_id=$3`, rid, id.HouseholdID, id.UserID, hash[:], sealed.Ciphertext, sealed.KeyID, now, sealed.Format)
	}
	if err != nil {
		return SubscriptionView{}, err
	}
	// A registration that authorizes the device anew records that, and it starts the device's category consent afresh,
	// as a new connection does. Besides a new connection, that is a reconnect of a connection that was disabled before
	// it (withdrawn by its owner, or retired; housekeeping keeps one for the stale-registration window only) or that it
	// retired above, and a renewal under another sign-in or authorization than the one that registered the connection.
	// Their categories turn off, so that neither a reconnect nor a new sign-in extends consent silently: only a new
	// decision in Notifications starts a new consent interval, and queued deliveries for the connection fail their
	// consent check when they are sent. Where such a registration keeps the connection's ID, every category gets a new
	// version, off (endDeviceConsent), so a decision that Notifications prepared before this registration is refused
	// instead of applying to the new authorization. That holds after a withdrawal too, which ended the consent already:
	// a decision read from the withdrawn state does not apply to the reconnect either. A new connection has a new ID,
	// which no decision names yet. A renewal in the same sign-in of a connection that is still current does not
	// authorize the device anew: it keeps the categories and their versions. Like every registration, it sets the
	// envelope's ConsentAt to now (above), so a delivery for an event from before it fails its consent check.
	if chosen == nil || chosen.disabled != nil || chosenData.SessionID != id.SessionID || chosenData.AuthVersion != id.AuthVersion {
		if chosen != nil {
			if err = endDeviceConsent(ctx, tx, rid, id.HouseholdID, id.UserID); err != nil {
				return SubscriptionView{}, err
			}
		}
		if err = securityevent.Record(ctx, tx, id.HouseholdID, id.UserID, "device_authorized"); err != nil {
			return SubscriptionView{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return SubscriptionView{}, err
	}
	return SubscriptionView{ID: rid, DeviceID: in.DeviceID, State: "registered", VAPIDKeyID: s.vapidID, RegisteredAt: now, Revision: connectionRevision(rid, now, nil), EndpointDigest: endpointDigest(in.Subscription.Endpoint)}, nil
}

// Disable withdraws the owner's connection rid only while it is still at revision, the state the withdrawal was asked
// about. One renewed or re-enabled since refuses it (store.ErrConflict), so a registration that committed first is not
// disabled behind its page's back; Register refuses in turn once this withdrawal has committed. Like every transition to
// disabled, the withdrawal ends the device's category consent in the same transaction (endDeviceConsent).
func (s *Service) Disable(ctx context.Context, id auth.Identity, rid, revision string) (Disabled, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !value.ValidUUID(rid) {
		return Disabled{}, store.ErrNotFound
	}
	if !hexDigest(revision) {
		return Disabled{}, store.Invalid{Message: "Push-Gerät oder Anwendungsschlüssel erneut prüfen"}
	}
	if err := s.managementBudget(ctx, id, "webpush-disable-v1", 60); err != nil {
		return Disabled{}, err
	}
	tx, err := s.begin(ctx, id)
	if err != nil {
		return Disabled{}, err
	}
	defer rollback(tx)
	var stored string
	var created time.Time
	var disabled *time.Time
	err = tx.QueryRow(ctx, `SELECT id::text,created_at,disabled_at FROM core.push_subscriptions WHERE id=$1 AND household_id=$2 AND user_id=$3 FOR UPDATE`, rid, id.HouseholdID, id.UserID).Scan(&stored, &created, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return Disabled{}, store.ErrNotFound
	}
	if err != nil {
		return Disabled{}, err
	}
	// The revision names the stored connection, as the list computes it, whatever the case of the id in the request.
	if connectionRevision(stored, created, disabled) != revision {
		return Disabled{}, store.ErrConflict
	}
	tag, err := tx.Exec(ctx, `UPDATE core.push_subscriptions SET disabled_at=coalesce(disabled_at,clock_timestamp()) WHERE id=$1 AND household_id=$2 AND user_id=$3`, rid, id.HouseholdID, id.UserID)
	if err != nil {
		return Disabled{}, err
	}
	if tag.RowsAffected() != 1 {
		return Disabled{}, store.ErrNotFound
	}
	if err = endDeviceConsent(ctx, tx, stored, id.HouseholdID, id.UserID); err != nil {
		return Disabled{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Disabled{}, err
	}
	return Disabled{State: "disabled"}, nil
}
