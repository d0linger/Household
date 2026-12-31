//go:build integration

package web

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"household/internal/auth"
	"household/internal/config"
	"household/internal/notification"
	"household/internal/store"
	"household/internal/value"
	"household/internal/webpush"
	"household/internal/worker"
)

func shoppingPushService(t *testing.T, f *integrationFixture, enabled bool) (*webpush.Service, config.Config) {
	t.Helper()
	private, _, err := webpush.GenerateKeys()
	if err != nil {
		t.Fatal("generate controlled fixture key")
	}
	cfg := f.app.Cfg
	cfg.WebPushEnabled = enabled
	cfg.WebPushPrivateKey = private
	cfg.WebPushContact = "mailto:integration@example.org"
	service, err := webpush.New(f.pool, f.app.Auth, f.app.Store, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	return service, cfg
}

func shoppingPushInput(t *testing.T, s *webpush.Service) webpush.RegisterInput {
	t.Helper()
	_, public, err := webpush.GenerateKeys()
	if err != nil {
		t.Fatal("generate controlled receiver")
	}
	return webpush.RegisterInput{DeviceID: value.UUID(), VAPIDKeyID: *s.Configuration().VAPIDKeyID, Subscription: webpush.Receiver{Endpoint: "https://fcm.googleapis.com/controlled-test/" + value.UUID() + "?token=A%2B%2F", Keys: webpush.ReceiverKeys{P256DH: public, Auth: base64.RawURLEncoding.EncodeToString(make([]byte, 16))}}}
}

func shoppingPushWatch(t *testing.T, f *integrationFixture, reader auth.Identity, listID string) store.ShoppingPreferenceView {
	t.Helper()
	generation := f.app.Store.States()["shopping"].Generation
	view, err := f.app.Store.SetShoppingNotificationPreferences(f.ctx, reader, listID, value.UUID(), store.ShoppingPreferenceInput{Generation: generation, Revision: "0", Enabled: true, PushEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func shoppingPushChange(t *testing.T, f *integrationFixture, listID string) {
	t.Helper()
	_, _ = auditCreate(t, f, "shopping", "items", store.Record{"list_id": listID, "name": "Controlled notification fixture", "quantity": "2", "unit_code": "piece"})
}

func TestShoppingPushHTTPReaderRegistrationAndClosedBoundaries(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	f.app.Push = service
	reader := shoppingTestMember(t, f, "push-http-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	token, reader, err := f.app.Auth.Login(f.ctx, reader.Username, integrationPassword, "", "127.0.0.1", "push-http-fixture")
	if err != nil {
		t.Fatal("authenticate the real reader HTTP fixture")
	}
	csrf := f.app.Auth.CSRF(token, "session")
	input := shoppingPushInput(t, service)
	listedNone := ""
	input.Replaces = &listedNone
	body, err := json.Marshal(input)
	if err != nil || !strings.Contains(string(body), `"replaces":"",`) {
		t.Fatal("encode the controlled registration fixture")
	}
	call := func(t *testing.T, method, path, cookie, csrfToken, data string, want int) []byte {
		t.Helper()
		response, raw, requestErr := f.request(method, path, cookie, csrfToken, "application/json", strings.NewReader(data), nil)
		if requestErr != nil || response == nil {
			t.Fatal("actual push HTTP request failed")
		}
		if response.StatusCode != want {
			t.Fatalf("push HTTP status = %d, want %d", response.StatusCode, want)
		}
		return raw
	}
	const endpoint = "/api/v1/core/push/subscriptions"
	call(t, http.MethodGet, "/api/v1/core/push/context", "", "", "", http.StatusUnauthorized)
	call(t, http.MethodPost, endpoint, "", "", string(body), http.StatusUnauthorized)
	call(t, http.MethodPost, endpoint, token, "", string(body), http.StatusForbidden)
	call(t, http.MethodPost, endpoint, token, "wrong-csrf", string(body), http.StatusForbidden)

	for _, bad := range []struct{ name, body string }{
		{"unknown_outer", strings.TrimSuffix(string(body), "}") + `,"extra":true}`},
		{"unknown_receiver", strings.Replace(string(body), `"endpoint":`, `"extra":true,"endpoint":`, 1)},
		{"unknown_key", strings.Replace(string(body), `"p256dh":`, `"extra":true,"p256dh":`, 1)},
		{"duplicate_device", strings.TrimSuffix(string(body), "}") + `,"device_id":"` + input.DeviceID + `"}`},
		{"wrong_case", strings.Replace(string(body), `"device_id":`, `"Device_id":`, 1)},
		{"null_receiver", `{"device_id":"` + input.DeviceID + `","vapid_key_id":"` + input.VAPIDKeyID + `","replaces":"","subscription":null}`},
		{"missing_replaces", strings.Replace(string(body), `"replaces":"",`, "", 1)},
		{"null_replaces", strings.Replace(string(body), `"replaces":""`, `"replaces":null`, 1)},
		{"malformed_replaces", strings.Replace(string(body), `"replaces":""`, `"replaces":"`+strings.Repeat("A", 64)+`"`, 1)},
		{"trailing_document", string(body) + `{}`},
		{"over_8kib", strings.TrimSuffix(string(body), "}") + `,"padding":"` + strings.Repeat("x", 8192) + `"}`},
	} {
		t.Run(bad.name, func(t *testing.T) {
			call(t, http.MethodPost, endpoint, token, csrf, bad.body, http.StatusUnprocessableEntity)
		})
	}
	var before int
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.push_subscriptions WHERE household_id=$1", reader.HouseholdID).Scan(&before); err != nil || before != 0 {
		t.Fatal("rejected HTTP requests changed subscription storage")
	}
	var context webpush.Context
	if err = json.Unmarshal(call(t, http.MethodGet, "/api/v1/core/push/context", token, "", "", http.StatusOK), &context); err != nil || context.Context.UserID != reader.UserID || context.Context.Role != "reader" {
		t.Fatal("Core push HTTP context did not preserve reader authority")
	}
	var accepted webpush.SubscriptionView
	if err = json.Unmarshal(call(t, http.MethodPost, endpoint, token, csrf, string(body), http.StatusOK), &accepted); err != nil || accepted.State != "registered" || accepted.DeviceID != input.DeviceID {
		t.Fatal("actual reader registration did not return its committed connection")
	}
	var own, foreign webpush.Subscriptions
	if err = json.Unmarshal(call(t, http.MethodGet, endpoint, token, "", "", http.StatusOK), &own); err != nil || len(own.Subscriptions) != 1 || own.Subscriptions[0].ID != accepted.ID || own.Subscriptions[0].Revision != accepted.Revision || len(accepted.Revision) != 64 || own.Subscriptions[0].EndpointDigest != accepted.EndpointDigest || len(accepted.EndpointDigest) != 64 {
		t.Fatal("actual own-device HTTP list does not match registration")
	}
	// The page listed no connection for this device, but one exists now: the registration is refused.
	call(t, http.MethodPost, endpoint, token, csrf, string(body), http.StatusConflict)
	if err = json.Unmarshal(call(t, http.MethodGet, endpoint, f.token, "", "", http.StatusOK), &foreign); err != nil || len(foreign.Subscriptions) != 0 {
		t.Fatal("another current household member can see the reader connection")
	}
	path := endpoint + "/" + accepted.ID
	withdrawal := path + "/withdrawal"
	listed := `{"revision":"` + accepted.Revision + `"}`
	call(t, http.MethodPost, withdrawal, f.token, f.app.Auth.CSRF(f.token, "session"), listed, http.StatusNotFound)
	call(t, http.MethodPost, withdrawal, token, "", listed, http.StatusForbidden)
	for _, bad := range []string{`{}`, `{"revision":""}`, `{"revision":"` + strings.ToUpper(accepted.Revision) + `"}`, `{"revision":null}`, `{"revision":"` + accepted.Revision + `","revision":"` + accepted.Revision + `"}`, `{"revision":"` + accepted.Revision + `","extra":1}`, listed + `{}`} {
		call(t, http.MethodPost, withdrawal, token, csrf, bad, http.StatusUnprocessableEntity)
	}
	// There is no DELETE route. The previous release's page sends its withdrawal as a DELETE without a CSRF token and
	// gets the mux's 404, not the 403 that it would take for a lost sign-in; with a token and a revision it is not
	// routed either, so it changes nothing.
	for _, query := range []string{"", "?revision=" + accepted.Revision} {
		call(t, http.MethodDelete, path+query, token, "", "", http.StatusNotFound)
		call(t, http.MethodDelete, path+query, token, csrf, "", http.StatusNotFound)
	}
	var kept webpush.Subscriptions
	if err = json.Unmarshal(call(t, http.MethodGet, endpoint, token, "", "", http.StatusOK), &kept); err != nil || len(kept.Subscriptions) != 1 || kept.Subscriptions[0].State != "registered" || kept.Subscriptions[0].Revision != accepted.Revision {
		t.Fatal("a refused or unrouted withdrawal changed the connection")
	}
	// A withdrawal names the revision it was asked about; any other one refuses it.
	call(t, http.MethodPost, withdrawal, token, csrf, `{"revision":"`+strings.Repeat("0", 64)+`"}`, http.StatusConflict)
	var disabled webpush.Disabled
	if err = json.Unmarshal(call(t, http.MethodPost, withdrawal, token, csrf, listed, http.StatusOK), &disabled); err != nil || disabled.State != "disabled" {
		t.Fatal("actual reader withdrawal was not committed")
	}
	// A registration that was under way from the revision before the withdrawal does not re-enable it.
	renewal := input
	renewal.Replaces = &accepted.Revision
	stale, err := json.Marshal(renewal)
	if err != nil {
		t.Fatal("encode the stale renewal fixture")
	}
	call(t, http.MethodPost, endpoint, token, csrf, string(stale), http.StatusConflict)
	var retired bool
	if err = f.owner.QueryRow(f.ctx, "SELECT disabled_at IS NOT NULL FROM core.push_subscriptions WHERE id=$1 AND household_id=$2 AND user_id=$3", accepted.ID, reader.HouseholdID, reader.UserID).Scan(&retired); err != nil || !retired {
		t.Fatal("HTTP withdrawal did not persist the owned disabled state")
	}
}

func TestShoppingPushOwnReaderDeviceEncryptionAndPrivacy(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	reader := shoppingTestMember(t, f, "push-reader-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	in := shoppingPushInput(t, service)
	view, err := service.Register(f.ctx, reader, in)
	if err != nil {
		t.Fatal(err)
	}
	if view.DeviceID != in.DeviceID || view.State != "registered" {
		t.Fatal("own reader registration did not commit")
	}
	var ciphertext, hash []byte
	if err = f.owner.QueryRow(f.ctx, "SELECT encrypted_subscription,endpoint_hash FROM core.push_subscriptions WHERE id=$1", view.ID).Scan(&ciphertext, &hash); err != nil {
		t.Fatal(err)
	}
	if len(hash) != 32 || len(ciphertext) < 32 || bytes.Contains(ciphertext, []byte(in.Subscription.Endpoint)) || bytes.Contains(ciphertext, []byte(in.Subscription.Keys.Auth)) {
		t.Fatal("push receiver was not privately stored")
	}
	context, err := service.Context(f.ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(context)
	if bytes.Contains(raw, []byte(reader.SessionID)) || bytes.Contains(raw, []byte(in.Subscription.Endpoint)) || context.Context.AuthScope == reader.SessionID {
		t.Fatal("public context leaked a server-only identity or receiver")
	}
	list, err := service.Subscriptions(f.ctx, reader)
	if err != nil || len(list.Subscriptions) != 1 || list.Subscriptions[0].Revision != view.Revision {
		t.Fatal("own connection not available at the revision its registration returned")
	}
	// The list names the endpoint by its digest alone: not the endpoint, and not the stored endpoint hash.
	listed, _ := json.Marshal(list)
	if list.Subscriptions[0].EndpointDigest != view.EndpointDigest || len(view.EndpointDigest) != 64 || view.EndpointDigest == hex.EncodeToString(hash) ||
		bytes.Contains(listed, []byte(in.Subscription.Endpoint)) || bytes.Contains(listed, []byte(hex.EncodeToString(hash))) {
		t.Fatal("own connection list does not name its endpoint by its digest alone")
	}
	st := f.app.Store.States()["shopping"]
	if err = f.app.Store.SetModule(f.ctx, f.identity, "shopping", false, st.Version, value.UUID()); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Context(f.ctx, reader); err != nil {
		t.Fatal("Core personal push context incorrectly depends on Shopping availability")
	}
	if _, err = service.Disable(f.ctx, reader, view.ID, view.Revision); err != nil {
		t.Fatal("own withdrawal incorrectly depends on Shopping availability")
	}
	list, err = service.Subscriptions(f.ctx, reader)
	if err != nil || len(list.Subscriptions) != 1 || list.Subscriptions[0].State != "disabled" {
		t.Fatal("withdrawal not visible")
	}
}

func TestShoppingPushReaderQuotaEndpointOwnershipAndSessionRevocation(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	reader := shoppingTestMember(t, f, "push-owner-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	foreign := shoppingTestMember(t, f, "push-other-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	inputs := []webpush.RegisterInput{}
	views := []webpush.SubscriptionView{}
	for range 5 {
		input := shoppingPushInput(t, service)
		view, err := service.Register(f.ctx, reader, input)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, input)
		views = append(views, view)
	}
	if _, err := service.Register(f.ctx, reader, shoppingPushInput(t, service)); err == nil {
		t.Fatal("sixth active device accepted")
	}
	stolen := shoppingPushInput(t, service)
	stolen.Subscription = inputs[0].Subscription
	stolen.Subscription.Endpoint = strings.Replace(stolen.Subscription.Endpoint, "https://fcm.googleapis.com/", "https://FCM.GOOGLEAPIS.COM:443/", 1)
	if _, err := service.Register(f.ctx, foreign, stolen); !errors.Is(err, store.ErrConflict) {
		t.Fatal("authority alias stole a foreign endpoint")
	}
	if _, err := service.Disable(f.ctx, foreign, views[0].ID, views[0].Revision); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("foreign connection withdrawal accepted")
	}
	var first, second []byte
	if err := f.owner.QueryRow(f.ctx, "SELECT encrypted_subscription FROM core.push_subscriptions WHERE id=$1", views[0].ID).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := f.owner.QueryRow(f.ctx, "SELECT encrypted_subscription FROM core.push_subscriptions WHERE id=$1", views[1].ID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.push_subscriptions SET encrypted_subscription=$2 WHERE id=$1", views[1].ID, first); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Subscriptions(f.ctx, reader); !errors.Is(err, store.ErrConflict) {
		t.Fatal("encrypted row transplantation was trusted")
	}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.push_subscriptions SET encrypted_subscription=$2 WHERE id=$1", views[1].ID, second); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Auth.Logout(f.ctx, reader); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Context(f.ctx, reader); !errors.Is(err, store.ErrForbidden) {
		t.Fatal("revoked registering session remained authorized")
	}
	if _, err := service.Context(f.ctx, foreign); err != nil {
		t.Fatal("unrelated current reader was disabled")
	}
	if err := service.Housekeeping(f.ctx, 100); err != nil {
		t.Fatal(err)
	}
	var active int
	if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.push_subscriptions WHERE user_id=$1 AND disabled_at IS NULL", reader.UserID).Scan(&active); err != nil || active != 0 {
		t.Fatal("revoked device sessions remain active")
	}
}

// A withdrawal and a registration each name the revision of the device's connection that their page listed, so
// whichever commits second refuses instead of undoing the first: a withdrawal disables no renewal it was not asked
// about, and a registration under way re-enables no connection withdrawn meanwhile.
func TestShoppingPushRevisionsOrderWithdrawalsAndRegistrations(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	reader := shoppingTestMember(t, f, "push-revision-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	listed := func(id string) webpush.SubscriptionView {
		t.Helper()
		list, err := service.Subscriptions(f.ctx, reader)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range list.Subscriptions {
			if row.ID == id {
				return row
			}
		}
		t.Fatal("own connection not listed")
		return webpush.SubscriptionView{}
	}
	invalid := func(err error) bool { var refusal store.Invalid; return errors.As(err, &refusal) }
	in := shoppingPushInput(t, service)
	none, malformed := "", strings.Repeat("A", 64)
	in.Replaces = &malformed
	if _, err := service.Register(f.ctx, reader, in); !invalid(err) {
		t.Fatal("a malformed revision was accepted for a registration")
	}
	in.Replaces = &none
	first, err := service.Register(f.ctx, reader, in)
	if err != nil || len(first.Revision) != 64 || listed(first.ID).Revision != first.Revision {
		t.Fatal("a first registration did not name the revision its list shows")
	}
	if _, err = service.Register(f.ctx, reader, in); !errors.Is(err, store.ErrConflict) {
		t.Fatal("a registration that listed no connection replaced an existing one")
	}
	if _, err = service.Disable(f.ctx, reader, first.ID, malformed); !invalid(err) {
		t.Fatal("a malformed revision was accepted for a withdrawal")
	}

	// The registration commits first: the withdrawal asked about the earlier revision refuses.
	in.Replaces = &first.Revision
	renewed, err := service.Register(f.ctx, reader, in)
	if err != nil || renewed.ID != first.ID || renewed.Revision == first.Revision || listed(first.ID).Revision != renewed.Revision {
		t.Fatal("a renewal did not move the connection to a new revision")
	}
	if _, err = service.Disable(f.ctx, reader, first.ID, first.Revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("a withdrawal disabled a renewal it was not asked about")
	}
	if row := listed(first.ID); row.State != "registered" || row.Revision != renewed.Revision {
		t.Fatal("a refused withdrawal changed the connection")
	}

	// The withdrawal commits first: the registration under way from the earlier revision refuses. The id's case does not
	// change the revision it names.
	if _, err = service.Disable(f.ctx, reader, strings.ToUpper(first.ID), renewed.Revision); err != nil {
		t.Fatal(err)
	}
	withdrawn := listed(first.ID)
	if withdrawn.State != "disabled" || withdrawn.Revision == renewed.Revision {
		t.Fatal("a withdrawal did not move the connection to a new revision")
	}
	in.Replaces = &renewed.Revision
	if _, err = service.Register(f.ctx, reader, in); !errors.Is(err, store.ErrConflict) {
		t.Fatal("a registration re-enabled a connection withdrawn while it was under way")
	}
	if _, err = service.Disable(f.ctx, reader, first.ID, withdrawn.Revision); err != nil || listed(first.ID).Revision != withdrawn.Revision {
		t.Fatal("a repeated withdrawal of the listed revision did not stay disabled")
	}
	// A registration decided on the withdrawn state, as listed, reconnects the device.
	in.Replaces = &withdrawn.Revision
	if again, err := service.Register(f.ctx, reader, in); err != nil || again.ID != first.ID || listed(first.ID).State != "registered" {
		t.Fatal("an explicit reconnect of a withdrawn connection was refused")
	}

	// Run concurrently from the same listed revision, exactly one of the two commits and the other refuses.
	racer := shoppingTestMember(t, f, "push-race-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	for round := range 3 {
		device := shoppingPushInput(t, service)
		device.Replaces = &none
		start, err := service.Register(f.ctx, racer, device)
		if err != nil {
			t.Fatal(err)
		}
		device.Replaces = &start.Revision
		results := make(chan error, 2)
		go func() { _, e := service.Disable(f.ctx, racer, start.ID, start.Revision); results <- e }()
		go func() { _, e := service.Register(f.ctx, racer, device); results <- e }()
		committed, refused := 0, 0
		for range 2 {
			switch e := <-results; {
			case e == nil:
				committed++
			case errors.Is(e, store.ErrConflict):
				refused++
			default:
				t.Fatalf("round %d: unexpected outcome %v", round, e)
			}
		}
		if committed != 1 || refused != 1 {
			t.Fatalf("round %d: %d committed and %d refused, want one of each", round, committed, refused)
		}
	}
}

// A withdrawn connection is kept, disabled, for ten minutes before housekeeping deletes it, however old its
// registration, so a registration under way from a list that showed no connection for the device, decided before that
// connection was registered and withdrawn, still finds it and is refused instead of creating it again. An active
// connection is deleted once registered more than 30 days ago.
func TestShoppingPushKeepsAWithdrawnConnectionForTheStaleRegistrationWindow(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	reader := shoppingTestMember(t, f, "push-retention-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	none := ""
	register := func(in webpush.RegisterInput) webpush.SubscriptionView {
		t.Helper()
		in.Replaces = &none
		view, err := service.Register(f.ctx, reader, in)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	withdraw := func(view webpush.SubscriptionView) {
		t.Helper()
		if _, err := service.Disable(f.ctx, reader, view.ID, view.Revision); err != nil {
			t.Fatal(err)
		}
	}
	stored := func(id string) int {
		t.Helper()
		var count int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.push_subscriptions WHERE id=$1", id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	age := func(id, column, by string) {
		t.Helper()
		query := "UPDATE core.push_subscriptions SET disabled_at=disabled_at-$2::interval WHERE id=$1"
		if column == "created_at" {
			query = "UPDATE core.push_subscriptions SET created_at=created_at-$2::interval WHERE id=$1"
		}
		if _, err := f.owner.Exec(f.ctx, query, id, by); err != nil {
			t.Fatal(err)
		}
	}
	housekeeping := func() {
		t.Helper()
		if err := service.Housekeeping(f.ctx, 100); err != nil {
			t.Fatal(err)
		}
	}
	in := shoppingPushInput(t, service)
	connection := register(in)
	withdraw(connection)
	housekeeping()
	if stored(connection.ID) != 1 {
		t.Fatal("housekeeping deleted a connection withdrawn moments ago")
	}
	in.Replaces = &none
	if _, err := service.Register(f.ctx, reader, in); !errors.Is(err, store.ErrConflict) {
		t.Fatal("a registration under way from before the connection created a withdrawn one again")
	}
	if list, err := service.Subscriptions(f.ctx, reader); err != nil || len(list.Subscriptions) != 1 || list.Subscriptions[0].State != "disabled" {
		t.Fatal("a refused registration changed the withdrawn connection")
	}
	age(connection.ID, "disabled_at", "9 minutes")
	housekeeping()
	if stored(connection.ID) != 1 {
		t.Fatal("housekeeping deleted a connection withdrawn less than ten minutes ago")
	}
	age(connection.ID, "disabled_at", "1 minute 1 second")
	housekeeping()
	if stored(connection.ID) != 0 {
		t.Fatal("housekeeping kept a connection withdrawn more than ten minutes ago")
	}

	// A registration more than 30 days old does not shorten the window. Moving created_at leaves the row unreadable,
	// because its sealed registration time no longer matches, but housekeeping reads only active rows.
	old := register(shoppingPushInput(t, service))
	withdraw(old)
	age(old.ID, "created_at", "31 days")
	housekeeping()
	if stored(old.ID) != 1 {
		t.Fatal("housekeeping deleted a connection withdrawn moments ago because of its registration's age")
	}
	age(old.ID, "disabled_at", "10 minutes 1 second")
	housekeeping()
	if stored(old.ID) != 0 {
		t.Fatal("housekeeping kept a connection withdrawn more than ten minutes ago")
	}

	// An active connection registered more than 30 days ago is deleted before housekeeping would read it, and a current
	// one is kept.
	current, expired := register(shoppingPushInput(t, service)), register(shoppingPushInput(t, service))
	age(expired.ID, "created_at", "30 days 1 second")
	housekeeping()
	if stored(current.ID) != 1 || stored(expired.ID) != 0 {
		t.Fatal("housekeeping did not delete exactly the active connection registered more than 30 days ago")
	}
}

// A withdrawal ends the device's category consent. Housekeeping keeps the withdrawn connection for the
// stale-registration window, and a registration that reconnects the device within it reuses the row but turns its
// categories off, so only a new decision starts a new consent interval. The device's own renewal of its active
// connection keeps them.
func TestShoppingPushReconnectingAWithdrawnConnectionTurnsItsCategoriesOff(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	reader := shoppingTestMember(t, f, "push-consent-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	category := func(id string) (bool, *time.Time, int64) {
		t.Helper()
		var enabled bool
		var since *time.Time
		var version int64
		if err := f.owner.QueryRow(f.ctx, "SELECT enabled,enabled_since,version FROM core.notification_device_preferences WHERE subscription_id=$1 AND category='shopping'", id).Scan(&enabled, &since, &version); err != nil {
			t.Fatal(err)
		}
		return enabled, since, version
	}
	none := ""
	in := shoppingPushInput(t, service)
	in.Replaces = &none
	connection, err := service.Register(f.ctx, reader, in)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := service.SaveDevicePreference(f.ctx, reader, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true})
	if err != nil || !saved.Enabled || saved.EnabledSince == nil {
		t.Fatal("enable the device's category", err)
	}
	off, err := service.SaveDevicePreference(f.ctx, reader, connection.ID, webpush.DevicePreference{Category: "pantry"})
	if err != nil || off.Enabled {
		t.Fatal("keep another category off", err)
	}

	renewal := shoppingPushInput(t, service)
	renewal.DeviceID = in.DeviceID
	renewal.Replaces = &connection.Revision
	renewed, err := service.Register(f.ctx, reader, renewal)
	if err != nil || renewed.ID != connection.ID {
		t.Fatal("renew the active connection", err)
	}
	if enabled, since, version := category(connection.ID); !enabled || since == nil || !since.Equal(*saved.EnabledSince) || version != saved.Version {
		t.Fatal("a renewal of an active connection changed its categories")
	}
	// Nor does it touch a category that is off or was never chosen, so decisions on the listed state still apply.
	var stored int
	var pantry int64
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*),coalesce(max(version) FILTER(WHERE category='pantry'),0) FROM core.notification_device_preferences WHERE subscription_id=$1", connection.ID).Scan(&stored, &pantry); err != nil {
		t.Fatal(err)
	}
	if stored != 2 || pantry != off.Version {
		t.Fatal("a renewal of an active connection changed its other categories", stored, pantry)
	}

	if _, err = service.Disable(f.ctx, reader, renewed.ID, renewed.Revision); err != nil {
		t.Fatal(err)
	}
	// The withdrawal itself ends the consent (see TestShoppingPushAWithdrawalEndsItsDeviceConsent).
	if enabled, since, version := category(connection.ID); enabled || since != nil || version != saved.Version+1 {
		t.Fatal("a withdrawal kept the device's category consent")
	}
	if err = service.Housekeeping(f.ctx, 100); err != nil {
		t.Fatal(err)
	}
	list, err := service.Subscriptions(f.ctx, reader)
	if err != nil || len(list.Subscriptions) != 1 || list.Subscriptions[0].State != "disabled" {
		t.Fatal("list the withdrawn connection", err)
	}
	reconnect := shoppingPushInput(t, service)
	reconnect.DeviceID = in.DeviceID
	reconnect.Replaces = &list.Subscriptions[0].Revision
	again, err := service.Register(f.ctx, reader, reconnect)
	if err != nil || again.ID != connection.ID {
		t.Fatal("reconnect the withdrawn connection", err)
	}
	// The reconnect turns the categories off at a new version once more, so a decision read from the withdrawn state does
	// not apply to it either.
	enabled, since, version := category(connection.ID)
	if enabled || since != nil || version != saved.Version+2 {
		t.Fatal("a reconnect after a withdrawal kept the device's category consent")
	}
	if _, err = service.SaveDevicePreference(f.ctx, reader, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true, Version: saved.Version + 1}); !errors.Is(err, store.ErrConflict) {
		t.Fatal("a decision read from the withdrawn state applied to the reconnect", err)
	}
	fresh, err := service.SaveDevicePreference(f.ctx, reader, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true, Version: version})
	if err != nil || fresh.EnabledSince == nil || !fresh.EnabledSince.After(*saved.EnabledSince) {
		t.Fatal("a new decision did not start a new consent interval", err)
	}
}

// shoppingPushConsentEnded fails t unless connection is disabled and every notification category of its device is off
// at a new version: shopping and pantry one version after the decisions saved and off, and the never chosen fuel created
// at version 1 under the device's name.
func shoppingPushConsentEnded(t *testing.T, f *integrationFixture, connection string, saved, off webpush.DevicePreference) {
	t.Helper()
	var disabled bool
	if err := f.owner.QueryRow(f.ctx, "SELECT disabled_at IS NOT NULL FROM core.push_subscriptions WHERE id=$1", connection).Scan(&disabled); err != nil || !disabled {
		t.Fatal("the connection is not disabled", err)
	}
	rows, err := f.owner.Query(f.ctx, "SELECT category,enabled,enabled_since IS NOT NULL,version,name FROM core.notification_device_preferences WHERE subscription_id=$1", connection)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	versions := map[string]int64{}
	fuel := ""
	for rows.Next() {
		var category, name string
		var enabled, since bool
		var version int64
		if err = rows.Scan(&category, &enabled, &since, &version, &name); err != nil {
			t.Fatal(err)
		}
		if enabled || since {
			t.Fatal("a category of the disabled connection is still on", category)
		}
		versions[category] = version
		if category == "fuel" {
			fuel = name
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(versions) != len(notification.Categories()) || versions["shopping"] != saved.Version+1 || versions["pantry"] != off.Version+1 || versions["fuel"] != 1 || fuel != saved.Name {
		t.Fatal("disabling the connection did not end every category at a new version", versions, fuel)
	}
}

// A withdrawal ends the device's category consent in the state it leaves behind, not only through a registration that
// follows it. Housekeeping keeps a withdrawn row for the stale-registration window, and the previous release's
// registration of the same device re-enables such a row (disabled_at=NULL) without touching its categories, so after a
// rollback the categories that the withdrawal left behind are what applies. Every category is off at a new version: none
// is enabled, and a decision prepared before the withdrawal is refused, also once the row is enabled again.
func TestShoppingPushAWithdrawalEndsItsDeviceConsent(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	member := shoppingTestMember(t, f, "push-withdrawn-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	none := ""
	in := shoppingPushInput(t, service)
	in.Replaces = &none
	connection, err := service.Register(f.ctx, member, in)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true, Name: "Küche"})
	if err != nil || !saved.Enabled || saved.EnabledSince == nil {
		t.Fatal("enable the device's category", err)
	}
	off, err := service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "pantry", Name: "Küche"})
	if err != nil || off.Enabled {
		t.Fatal("keep another category off", err)
	}
	// Notifications has listed these categories: shopping on, pantry off, fuel never chosen (version 0). The withdrawal
	// names the connection in upper case, as a request may.
	if _, err = service.Disable(f.ctx, member, strings.ToUpper(connection.ID), connection.Revision); err != nil {
		t.Fatal(err)
	}
	shoppingPushConsentEnded(t, f, connection.ID, saved, off)
	// On this version the category writer refuses a disabled connection, also at the version the withdrawal left.
	if _, err = service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true, Name: "Küche", Version: saved.Version + 1}); !errors.Is(err, store.ErrConflict) {
		t.Fatal("a category save applied to the withdrawn connection", err)
	}
	shoppingPushConsentEnded(t, f, connection.ID, saved, off)
	// The previous release's registration of the same device clears disabled_at and keeps the categories.
	if _, err = f.owner.Exec(f.ctx, "UPDATE core.push_subscriptions SET disabled_at=NULL WHERE id=$1", connection.ID); err != nil {
		t.Fatal(err)
	}
	list, err := service.Subscriptions(f.ctx, member)
	if err != nil || len(list.Subscriptions) != 1 || list.Subscriptions[0].State != "registered" {
		t.Fatal("re-enable the withdrawn row as the previous release does", err)
	}
	var enabled int
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.notification_device_preferences WHERE subscription_id=$1 AND enabled", connection.ID).Scan(&enabled); err != nil || enabled != 0 {
		t.Fatal("a category of the re-enabled row is enabled", enabled, err)
	}
	for _, earlier := range []webpush.DevicePreference{
		{Category: "shopping", Enabled: true, Name: "Küche", Version: saved.Version},
		{Category: "pantry", Enabled: true, Name: "Küche", Version: off.Version},
		{Category: "fuel", Enabled: true, Name: "Küche"},
	} {
		if _, err = service.SaveDevicePreference(f.ctx, member, connection.ID, earlier); !errors.Is(err, store.ErrConflict) {
			t.Fatal("a decision prepared before the withdrawal applied to the re-enabled row", earlier.Category, err)
		}
	}
}

// Every other transition of a connection to disabled ends the device's category consent in the same transaction, as a
// withdrawal does: housekeeping once the connection's sign-in ended, and the registration of another device that retires
// the owner's connection that is no longer current. The push service's gone answers are covered by
// TestShoppingPushControlledGoneAnswerEndsItsDeviceConsent and TestNotificationGoneAnswerEndsItsDeviceConsent.
func TestShoppingPushDisablingAConnectionEndsItsDeviceConsent(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	cases := []struct {
		name    string
		disable func(t *testing.T, member auth.Identity)
	}{
		{name: "housekeeping after its sign-in ended", disable: func(t *testing.T, member auth.Identity) {
			t.Helper()
			if err := f.app.Auth.Logout(f.ctx, member); err != nil {
				t.Fatal(err)
			}
			if err := service.Housekeeping(f.ctx, 100); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a registration that retires the owner's other connection", disable: func(t *testing.T, member auth.Identity) {
			t.Helper()
			if err := f.app.Auth.Logout(f.ctx, member); err != nil {
				t.Fatal(err)
			}
			_, again, err := f.app.Auth.Login(f.ctx, member.Username, integrationPassword, "", "127.0.0.1", "push-disable-test")
			if err != nil {
				t.Fatal("sign in again", err)
			}
			none := ""
			other := shoppingPushInput(t, service)
			other.Replaces = &none
			if _, err = service.Register(f.ctx, again, other); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			member := shoppingTestMember(t, f, "push-disable-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
			none := ""
			in := shoppingPushInput(t, service)
			in.Replaces = &none
			connection, err := service.Register(f.ctx, member, in)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true, Name: "Küche"})
			if err != nil || !saved.Enabled {
				t.Fatal("enable the device's category", err)
			}
			off, err := service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "pantry", Name: "Küche"})
			if err != nil || off.Enabled {
				t.Fatal("keep another category off", err)
			}
			tc.disable(t, member)
			shoppingPushConsentEnded(t, f, connection.ID, saved, off)
		})
	}
}

// A registration that authorizes the device anew starts its category consent afresh, as a new connection does, whether
// or not housekeeping retired the connection first: a reconnect after the owner withdrew the connection, a renewal
// under another sign-in of the account while the first is still current, a reconnect under a new sign-in after the
// first ended, and a renewal in the same sign-in after a role change ended the connection. Every category turns off at
// a new version, so a decision that Notifications prepared before (to enable a category that was on, off or never
// chosen) is refused, and only a decision on the listed state applies. The device's renewal in the same sign-in keeps
// its categories (see the test above).
func TestShoppingPushANewDeviceAuthorizationTurnsItsCategoriesOff(t *testing.T) {
	f := newIntegrationFixture(t)
	service, _ := shoppingPushService(t, f, true)
	signIn := func(t *testing.T, member auth.Identity) auth.Identity {
		t.Helper()
		_, again, err := f.app.Auth.Login(f.ctx, member.Username, integrationPassword, "", "127.0.0.1", "push-authorization-test")
		if err != nil || again.SessionID == member.SessionID {
			t.Fatal("sign in again", err)
		}
		return again
	}
	// listed returns the connection's categories as Notifications lists them, by category.
	listed := func(t *testing.T, member auth.Identity, connection string) (string, map[string]webpush.DevicePreference) {
		t.Helper()
		devices, err := service.DevicePreferences(f.ctx, member)
		if err != nil {
			t.Fatal(err)
		}
		for _, device := range devices {
			if device.ID == connection {
				categories := map[string]webpush.DevicePreference{}
				for _, p := range device.Categories {
					categories[p.Category] = p
				}
				return device.Name, categories
			}
		}
		t.Fatal("list the device's categories")
		return "", nil
	}
	cases := []struct {
		name string
		// next changes the connection, the account or its sign-in and returns the identity of the registration that
		// follows.
		next func(t *testing.T, member auth.Identity, connection webpush.SubscriptionView) auth.Identity
		// ended counts the times next already ended the categories at a new version: a withdrawal does.
		ended int64
	}{
		{name: "a reconnect after a withdrawal", ended: 1, next: func(t *testing.T, member auth.Identity, connection webpush.SubscriptionView) auth.Identity {
			t.Helper()
			if _, err := service.Disable(f.ctx, member, connection.ID, connection.Revision); err != nil {
				t.Fatal(err)
			}
			return member
		}},
		{name: "another sign-in while the first is current", next: func(t *testing.T, member auth.Identity, _ webpush.SubscriptionView) auth.Identity {
			t.Helper()
			return signIn(t, member)
		}},
		{name: "a new sign-in after the first ended, before housekeeping", next: func(t *testing.T, member auth.Identity, _ webpush.SubscriptionView) auth.Identity {
			t.Helper()
			if err := f.app.Auth.Logout(f.ctx, member); err != nil {
				t.Fatal(err)
			}
			return signIn(t, member)
		}},
		{name: "the same sign-in after a role change", next: func(t *testing.T, member auth.Identity, _ webpush.SubscriptionView) auth.Identity {
			t.Helper()
			if _, err := f.owner.Exec(f.ctx, "UPDATE core.memberships SET role='editor' WHERE household_id=$1 AND user_id=$2", member.HouseholdID, member.UserID); err != nil {
				t.Fatal(err)
			}
			changed := member
			changed.Role = "editor"
			return changed
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			member := shoppingTestMember(t, f, "push-authorization-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
			none := ""
			in := shoppingPushInput(t, service)
			in.Replaces = &none
			connection, err := service.Register(f.ctx, member, in)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "shopping", Enabled: true, Name: "Küche"})
			if err != nil || !saved.Enabled || saved.EnabledSince == nil {
				t.Fatal("enable the device's category", err)
			}
			off, err := service.SaveDevicePreference(f.ctx, member, connection.ID, webpush.DevicePreference{Category: "pantry", Name: "Küche"})
			if err != nil || off.Enabled {
				t.Fatal("keep another category off", err)
			}
			// Notifications has listed these categories: shopping on, pantry off, fuel never chosen (version 0).
			next := tc.next(t, member, connection)
			list, err := service.Subscriptions(f.ctx, next)
			if err != nil || len(list.Subscriptions) != 1 || list.Subscriptions[0].ID != connection.ID {
				t.Fatal("list the device's connection", err)
			}
			renewal := shoppingPushInput(t, service)
			renewal.DeviceID = in.DeviceID
			renewal.Replaces = &list.Subscriptions[0].Revision
			renewed, err := service.Register(f.ctx, next, renewal)
			if err != nil || renewed.ID != connection.ID {
				t.Fatal("register the device again", err)
			}
			var enabled bool
			var since *time.Time
			var version int64
			if err = f.owner.QueryRow(f.ctx, "SELECT enabled,enabled_since,version FROM core.notification_device_preferences WHERE subscription_id=$1 AND category='shopping'", connection.ID).Scan(&enabled, &since, &version); err != nil {
				t.Fatal(err)
			}
			if enabled || since != nil || version != saved.Version+1+tc.ended {
				t.Fatal("a new authorization of the device kept its category consent")
			}
			for _, earlier := range []webpush.DevicePreference{
				{Category: "shopping", Enabled: true, Name: "Küche", Version: saved.Version},
				{Category: "pantry", Enabled: true, Name: "Küche", Version: off.Version},
				{Category: "fuel", Enabled: true, Name: "Küche"},
			} {
				if _, err = service.SaveDevicePreference(f.ctx, next, connection.ID, earlier); !errors.Is(err, store.ErrConflict) {
					t.Fatal("a decision prepared before the new authorization applied to it", earlier.Category, err)
				}
			}
			name, categories := listed(t, next, connection.ID)
			if name != "Küche" || len(categories) == 0 {
				t.Fatal("the new authorization lost the device's name", name)
			}
			for category, p := range categories {
				if p.Enabled || p.EnabledSince != nil || p.Version < 1 || p.Name != "Küche" {
					t.Fatal("a category of the new authorization is not off at a new version under the device's name", category, p)
				}
			}
			if categories["pantry"].Version != off.Version+1+tc.ended || categories["fuel"].Version != 1+tc.ended {
				t.Fatal("an earlier decision still matches a category's version", categories["pantry"].Version, categories["fuel"].Version)
			}
			chosen := categories["fuel"]
			chosen.Enabled = true
			fresh, err := service.SaveDevicePreference(f.ctx, next, connection.ID, chosen)
			if err != nil || !fresh.Enabled || fresh.EnabledSince == nil || fresh.Version != 2+tc.ended {
				t.Fatal("a decision on the listed state did not apply", err)
			}
		})
	}
}

func TestShoppingPushWorkerTickContinuesWhenDeliveryNotConfigured(t *testing.T) {
	f := newIntegrationFixture(t)
	ready, cfg := shoppingPushService(t, f, true)
	reader := shoppingTestMember(t, f, "push-tick-"+strings.ReplaceAll(value.UUID(), "-", "")[:10], "reader")
	if _, err := ready.Register(f.ctx, reader, shoppingPushInput(t, ready)); err != nil {
		t.Fatal(err)
	}
	list, _ := auditCreate(t, f, "shopping", "lists", store.Record{"name": "Actual tick list"})
	listID := store.String(list["id"])
	shoppingPushWatch(t, f, reader, listID)
	shoppingPushChange(t, f, listID)
	cfg.WebPushEnabled = false
	disabled, err := webpush.New(f.pool, f.app.Auth, f.app.Store, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.Close()
	w := worker.Worker{Pool: f.pool, Cfg: cfg, Push: disabled, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer func() { _ = w.Close() }()
	if err = w.Tick(f.ctx); err != nil {
		t.Fatal("actual Tick did not progress through notification staging")
	}
	var staged int
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.jobs WHERE kind=$1", store.ShoppingDigestJobKind).Scan(&staged); err != nil || staged != 1 {
		t.Fatal("actual v2 content event was not staged once")
	}
	// Fixture-only due time exposes dispatch without waiting for a civil minute.
	if _, err = f.owner.Exec(f.ctx, "UPDATE core.jobs SET available_at=clock_timestamp()-interval '1 second' WHERE kind=$1", store.ShoppingDigestJobKind); err != nil {
		t.Fatal(err)
	}
	if err = w.Tick(f.ctx); err != nil {
		t.Fatal("actual Tick failed before digest/push/housekeeping completion")
	}
	var notices, unavailable, housekeeping, sent int
	err = f.owner.QueryRow(f.ctx, `SELECT
 (SELECT count(*) FROM core.notifications WHERE user_id=$1 AND kind='shopping_list_changed_v1'),
 (SELECT count(*) FROM core.jobs WHERE kind=$2 AND state='done' AND last_error='push_not_configured'),
 (SELECT count(*) FROM core.jobs WHERE kind='housekeeping' AND state='done'),
 (SELECT count(*) FROM core.rate_limit_buckets WHERE scope='webpush-send-installation-v1')`, reader.UserID, store.ShoppingPushJobKind).Scan(&notices, &unavailable, &housekeeping, &sent)
	if err != nil || notices != 1 || unavailable != 1 || housekeeping < 1 || sent != 0 {
		t.Fatal("disabled optional push blocked in-app delivery or entered the send budget")
	}
}
