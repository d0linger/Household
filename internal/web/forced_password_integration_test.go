//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"household/internal/audit"
	"household/internal/value"
)

// The forced password change: a refused attempt keeps the form with the
// error at its field, the page offers only what is reachable before the
// change, and the account stays held until the password is replaced.
func TestForcedPasswordChangeKeepsTheForm(t *testing.T) {
	f := newIntegrationFixture(t)
	html := map[string]string{"Accept": "text/html"}
	user, token := policyAccount(t, f, "forced-change", "editor", "setup")
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.users SET must_change_password=true WHERE id=$1", user); err != nil {
		t.Fatal(err)
	}
	csrf := f.app.Auth.CSRF(token, "session")
	language := ""
	submit := func(t *testing.T, token, csrf, current, next string) (int, string) {
		t.Helper()
		form := url.Values{"current": {current}, "next": {next}}
		response, body, err := f.request(http.MethodPost, "/change-password", token, csrf, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), html)
		if err != nil {
			t.Fatal(err)
		}
		language = response.Header.Get("Content-Language")
		return response.StatusCode, string(body)
	}

	t.Run("the forced page offers only reachable navigation", func(t *testing.T) {
		response, body, err := f.request(http.MethodGet, "/change-password", token, "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		page := string(body)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("forced page: status %d", response.StatusCode)
		}
		for _, dead := range []string{`<aside class="sidebar">`, `class="mobile-nav"`, `id="more-dialog"`, `href="/search"`, `href="/notifications"`, `href="/settings`, `href="/m/`} {
			if strings.Contains(page, dead) {
				t.Errorf("forced page offers %s, which only leads back to the password change", dead)
			}
		}
		for _, kept := range []string{`action="/change-password"`, `action="/logout"`, `action="/settings/language"`} {
			if !strings.Contains(page, kept) {
				t.Errorf("forced page lacks %s", kept)
			}
		}
	})

	t.Run("a wrong current password keeps the form", func(t *testing.T) {
		const wrong, next = "wrong-current-password-sentinel", "replacement-password-sentinel-4711"
		status, page := submit(t, token, csrf, wrong, next)
		if status != http.StatusUnauthorized || !strings.Contains(page, `action="/change-password"`) || !strings.Contains(page, "Das aktuelle Passwort stimmt nicht.") || !strings.Contains(page, `aria-invalid="true"`) {
			t.Errorf("wrong current password: status %d, want 401 with the form and the error at the current password", status)
		}
		if language == "" {
			t.Error("wrong current password: the page names no Content-Language")
		}
		for _, unwanted := range []string{"Deine Eingaben wurden nicht übernommen", "Sicherheitscode", wrong, next} {
			if strings.Contains(page, unwanted) {
				t.Errorf("wrong current password: the page contains %q", unwanted)
			}
		}
	})

	t.Run("a refused new password keeps the form", func(t *testing.T) {
		status, page := submit(t, token, csrf, integrationPassword, "too short")
		if status != http.StatusUnprocessableEntity || !strings.Contains(page, `action="/change-password"`) || !strings.Contains(page, "mindestens 14 Zeichen") || !strings.Contains(page, `aria-invalid="true"`) {
			t.Errorf("short new password: status %d, want 422 with the form and the error at the new password", status)
		}
		if strings.Contains(page, integrationPassword) || strings.Contains(page, "Deine Eingaben wurden nicht übernommen") {
			t.Error("short new password: the page echoes the password or replaces the form")
		}
	})

	t.Run("English copy", func(t *testing.T) {
		english, englishToken := policyAccount(t, f, "forced-change-en", "editor", "setup")
		ctx := audit.WithRequest(audit.WithActor(f.ctx, english, f.identity.HouseholdID), value.UUID())
		if _, err := audit.Exec(ctx, f.pool, `INSERT INTO core.user_preferences(household_id,user_id,locale) VALUES($1,$2,'en')
 ON CONFLICT(household_id,user_id) DO UPDATE SET locale=excluded.locale`, f.identity.HouseholdID, english); err != nil {
			t.Fatal(err)
		}
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.users SET must_change_password=true WHERE id=$1", english); err != nil {
			t.Fatal(err)
		}
		status, page := submit(t, englishToken, f.app.Auth.CSRF(englishToken, "session"), "wrong-current-password-sentinel", "replacement-password-sentinel-4711")
		if status != http.StatusUnauthorized || !strings.Contains(page, "The current password is incorrect.") {
			t.Errorf("English wrong current password: status %d, want the English field error", status)
		}
	})

	t.Run("the account stays held until the change", func(t *testing.T) {
		response, _, err := f.request(http.MethodGet, "/settings", token, "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		var must bool
		if err = f.owner.QueryRow(f.ctx, "SELECT must_change_password FROM core.users WHERE id=$1", user).Scan(&must); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/change-password" || !must {
			t.Errorf("after refused attempts: %d %q must_change=%v, want the redirect and the flag kept", response.StatusCode, response.Header.Get("Location"), must)
		}
	})

	t.Run("the sign-in error names no code and is the same for every cause", func(t *testing.T) {
		response, _, err := f.request(http.MethodGet, "/login", "", "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		challenge := ""
		for _, cookie := range (&http.Response{Header: response.Header}).Cookies() {
			if cookie.Name == "household_login" {
				challenge = cookie.Value
			}
		}
		if challenge == "" {
			t.Fatal("sign-in page set no challenge cookie")
		}
		notice := func(username string) string {
			form := url.Values{"username": {username}, "password": {"wrong-sign-in-password"}, "csrf": {f.app.Auth.CSRF(challenge, "login")}}
			response, body, err := f.request(http.MethodPost, "/login", "", "", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), map[string]string{"Accept": "text/html", "Cookie": "household_login=" + challenge})
			if err != nil {
				t.Fatal(err)
			}
			page := string(body)
			start := strings.Index(page, `<div class="notice error" role="alert">`)
			end := strings.Index(page[max(start, 0):], "</div>")
			if response.StatusCode != http.StatusUnauthorized || start < 0 || end < 0 {
				t.Fatalf("sign-in as %s: status %d without an error notice", username, response.StatusCode)
			}
			return page[start : start+end]
		}
		unknown, known := notice("nobody-signs-in-here"), notice("forced-change")
		if unknown != known || strings.Contains(known, "Sicherheitscode") || !strings.Contains(known, "Benutzername oder Passwort stimmt nicht.") {
			t.Errorf("sign-in errors: unknown %q, known %q, want one message about the username or password", unknown, known)
		}
	})

	t.Run("a voluntary change keeps the navigation", func(t *testing.T) {
		response, body, err := f.request(http.MethodGet, "/change-password", f.token, "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		page := string(body)
		if response.StatusCode != http.StatusOK || !strings.Contains(page, `<aside class="sidebar">`) || !strings.Contains(page, `id="more-dialog"`) || !strings.Contains(page, `href="/search"`) {
			t.Errorf("voluntary change: status %d, want the full navigation", response.StatusCode)
		}
	})
}
