package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"household/internal/store"
	"household/internal/webpush"
)

func TestShoppingExtensionGenerationRequiresOneCanonicalSafeInteger(t *testing.T) {
	for _, raw := range []string{"generation=1", "generation=9007199254740991"} {
		if _, err := shoppingExtensionGeneration(raw); err != nil {
			t.Fatalf("valid generation rejected: %s", raw)
		}
	}
	for _, raw := range []string{"", "generation=0", "generation=-1", "generation=01", "generation=%2B1", "generation=1.0", "generation=9007199254740992", "generation=1&generation=1", "generation=1&other=1", "generation=%zz"} {
		if _, err := shoppingExtensionGeneration(raw); err == nil {
			t.Fatalf("noncanonical generation accepted: %s", raw)
		}
	}
}

func TestShoppingClosedJSONRejectsAmbiguityAndBounds(t *testing.T) {
	cases := []struct {
		name, body, contentType string
		limit                   int64
		wantError               bool
	}{
		{name: "closed object", body: `{"generation":1,"revision":"0","enabled":true,"push_enabled":false,"mute_for_seconds":0}`},
		{name: "duplicate", body: `{"enabled":true,"enabled":false}`, wantError: true},
		{name: "escaped duplicate", body: `{"enabled":true,"\u0065nabled":false}`, wantError: true},
		{name: "wrong case", body: `{"Enabled":true}`, wantError: true},
		{name: "unknown", body: `{"user_id":"foreign"}`, wantError: true},
		{name: "trailing", body: `{} {}`, wantError: true},
		{name: "null", body: `null`, wantError: true},
		{name: "array", body: `[]`, wantError: true},
		{name: "wrong scalar type", body: `{"generation":"1"}`, wantError: true},
		{name: "missing boolean", body: `{"generation":1,"revision":"0","enabled":true,"mute_for_seconds":0}`, wantError: true},
		{name: "null boolean", body: `{"generation":1,"revision":"0","enabled":true,"push_enabled":null,"mute_for_seconds":0}`, wantError: true},
		{name: "oversized", body: `{"revision":"` + strings.Repeat("1", 200) + `"}`, limit: 100, wantError: true},
		{name: "wrong media", body: `{}`, contentType: "text/plain", wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest("PUT", "/api/v1/shopping/lists/example/notification-preferences", strings.NewReader(tc.body))
			contentType := tc.contentType
			if contentType == "" {
				contentType = "application/json; charset=utf-8"
			}
			request.Header.Set("Content-Type", contentType)
			limit := tc.limit
			if limit == 0 {
				limit = 2048
			}
			var input store.ShoppingPreferenceInput
			err := readShoppingExtensionJSON(httptest.NewRecorder(), request, &input, limit)
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v; expected error=%v", err, tc.wantError)
			}
		})
	}
}

// A withdrawal's body names exactly one revision; Disable refuses an empty or malformed one.
func TestPushWithdrawalJSONIsClosed(t *testing.T) {
	revision := strings.Repeat("0a", 32)
	read := func(contentType, body string) (pushWithdrawalInput, error) {
		r := httptest.NewRequest("POST", "/api/v1/core/push/subscriptions/s/withdrawal", strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		var input pushWithdrawalInput
		return input, readShoppingExtensionJSON(httptest.NewRecorder(), r, &input, 256)
	}
	if input, err := read("application/json", `{"revision":"`+revision+`"}`); err != nil || input.Revision != revision {
		t.Fatalf("valid revision rejected or changed: %q %v", input.Revision, err)
	}
	for _, tc := range []struct{ name, contentType, body string }{
		{"form", "application/x-www-form-urlencoded", "revision=" + revision},
		{"null", "application/json", `{"revision":null}`},
		{"number", "application/json", `{"revision":1}`},
		{"duplicate", "application/json", `{"revision":"` + revision + `","revision":"` + revision + `"}`},
		{"unknown", "application/json", `{"revision":"` + revision + `","id":"s"}`},
		{"wrong_case", "application/json", `{"Revision":"` + revision + `"}`},
		{"trailing", "application/json", `{"revision":"` + revision + `"}{}`},
		{"array", "application/json", `[{"revision":"` + revision + `"}]`},
		{"over_limit", "application/json", `{"revision":"` + strings.Repeat("0", 256) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := read(tc.contentType, tc.body); err == nil {
				t.Fatalf("ambiguous or unbounded withdrawal accepted: %s", tc.body)
			}
		})
	}
}

// A registration names the revision its page listed, "" where it listed none; the closed reader requires the member and
// refuses null, so no page registers without that check.
func TestShoppingPushJSONRequiresReplaces(t *testing.T) {
	read := func(replaces string) (webpush.RegisterInput, error) {
		body := `{"device_id":"d","vapid_key_id":"k",` + replaces + `"subscription":{"endpoint":"e","keys":{"p256dh":"p","auth":"a"}}}`
		r := httptest.NewRequest("POST", "/api/v1/core/push/subscriptions", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		var input webpush.RegisterInput
		return input, readShoppingExtensionJSON(httptest.NewRecorder(), r, &input, 8192)
	}
	for _, replaces := range []string{``, `"replaces":null,`, `"replaces":1,`} {
		if _, err := read(replaces); err == nil {
			t.Fatalf("registration without a listed revision accepted: %s", replaces)
		}
	}
	for _, want := range []string{"", strings.Repeat("0a", 32)} {
		input, err := read(`"replaces":"` + want + `",`)
		if err != nil || input.Replaces == nil || *input.Replaces != want {
			t.Fatalf("listed revision %q not read: %v", want, err)
		}
	}
}

func TestShoppingPushJSONRejectsNestedUnknownAndDuplicateKeys(t *testing.T) {
	for _, body := range []string{
		`{"subscription":{"endpoint":"first","endpoint":"second"}}`,
		`{"subscription":{"keys":{"auth":"a","Auth":"b"}}}`,
		`{"subscription":{"keys":{"auth":"a","private_key":"b"}}}`,
		`{"subscription":[]}`,
	} {
		r := httptest.NewRequest("POST", "/api/v1/core/push/subscriptions", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		var input webpush.RegisterInput
		if readShoppingExtensionJSON(httptest.NewRecorder(), r, &input, 8192) == nil {
			t.Fatal("ambiguous or unknown nested receiver data accepted")
		}
	}
}
