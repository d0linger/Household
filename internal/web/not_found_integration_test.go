//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"

	"household/internal/audit"
	"household/internal/store"
	"household/internal/value"
)

// Not-found states: an unknown address or a missing record answers 404 with
// the application's own page and a way on. Wrong methods keep their 405 and
// the API keeps answering JSON.
func TestNotFoundStates(t *testing.T) {
	f := newIntegrationFixture(t)
	const notFound = "Unter dieser Adresse ist nichts zu finden."
	html := map[string]string{"Accept": "text/html"}
	page := func(t *testing.T, path, token string, headers map[string]string) (int, string) {
		t.Helper()
		response, body, err := f.request(http.MethodGet, path, token, "", "", nil, headers)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, string(body)
	}
	// main returns the page content without the module navigation around it.
	main := func(body string) string {
		start, end := strings.Index(body, `<main id="main"`), strings.Index(body, "</main>")
		if start < 0 || end < start {
			return ""
		}
		return body[start:end]
	}

	t.Run("an unknown address inside the application", func(t *testing.T) {
		status, body := page(t, "/does-not-exist", f.token, html)
		if status != http.StatusNotFound || !strings.Contains(body, notFound) || !strings.Contains(body, `<aside class="sidebar">`) || !strings.Contains(main(body), `href="/"`) {
			t.Errorf("unknown address: status %d, want 404 with the not-found page in the signed-in layout", status)
		}
	})

	t.Run("an unknown address without a session", func(t *testing.T) {
		response, body, err := f.request(http.MethodGet, "/does-not-exist", "", "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusNotFound || !strings.Contains(string(body), notFound) || strings.Contains(string(body), `<aside class="sidebar">`) || response.Header.Get("Set-Cookie") != "" {
			t.Errorf("anonymous unknown address: status %d cookies %q, want a direct 404 in the public layout", response.StatusCode, response.Header.Values("Set-Cookie"))
		}
		// Without a sign-in challenge a language form could only be refused.
		if form := strings.Contains(string(body), `action="/language"`); form || response.Header.Get("Content-Language") == "" {
			t.Errorf("anonymous unknown address: language form %v, Content-Language %q, want no form that is always refused and the page language", form, response.Header.Get("Content-Language"))
		}
	})

	t.Run("an unknown asset address with a session", func(t *testing.T) {
		// Assets are outside the restore drain, so no session is resolved
		// there: the page is the public one.
		for _, path := range []string{"/assets/does-not-exist", "/assets/a/b/c"} {
			if status, body := page(t, path, f.token, html); status != http.StatusNotFound || !strings.Contains(body, notFound) || strings.Contains(body, `<aside class="sidebar">`) {
				t.Errorf("%s with a session: status %d, want a 404 in the public layout", path, status)
			}
		}
	})

	t.Run("an unknown API address", func(t *testing.T) {
		response, body, err := f.request(http.MethodGet, "/api/v1/does-not-exist", f.token, "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusNotFound || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") || !strings.Contains(string(body), `"error"`) {
			t.Errorf("unknown API address: %d %q %s, want a JSON 404", response.StatusCode, response.Header.Get("Content-Type"), body)
		}
	})

	t.Run("a known address with the wrong method keeps 405", func(t *testing.T) {
		response, _, err := f.request(http.MethodGet, "/logout", f.token, "", "", nil, html)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(response.Header.Get("Allow"), http.MethodPost) {
			t.Errorf("GET /logout: %d Allow %q, want 405 naming POST", response.StatusCode, response.Header.Get("Allow"))
		}
	})

	t.Run("a missing record leads back to its module", func(t *testing.T) {
		status, body := page(t, "/m/shopping/lists/"+value.UUID(), f.token, html)
		content := main(body)
		if status != http.StatusNotFound || !strings.Contains(content, notFound) || !strings.Contains(content, `href="/m/shopping`) || strings.Contains(body, "Deine Eingaben wurden nicht übernommen") {
			t.Errorf("missing list: status %d, want 404 with not-found copy and a module link, got content %q", status, content)
		}
	})

	t.Run("a missing cooking record answers 404", func(t *testing.T) {
		missing := value.UUID()
		for _, path := range []string{"/m/recipes/cooking/history/" + missing, "/m/recipes/cooking/history/" + missing + "/stock"} {
			if status, body := page(t, path, f.token, html); status != http.StatusNotFound || !strings.Contains(body, notFound) {
				t.Errorf("%s: status %d, want 404 with the not-found page", path, status)
			}
		}
	})

	t.Run("an existing cooking record still opens", func(t *testing.T) {
		session := cookingStart(t, f, recipeSave(t, f, "", recipeInput(t, f)))
		finish := store.CookingInput{Action: "finish", Generation: f.app.Store.States()["recipes"].Generation, Version: session.Version, ActualServings: "2", CookedOn: session.Today}
		result, err := f.app.Store.MutateCooking(f.ctx, f.identity, session.ID, value.UUID(), value.UUID(), finish)
		if err != nil {
			t.Fatal(err)
		}
		record := store.String(result["record_id"])
		for _, path := range []string{"/m/recipes/cooking/history/" + record, "/m/recipes/cooking/history/" + record + "/stock"} {
			if status, _ := page(t, path, f.token, html); status != http.StatusOK {
				t.Errorf("%s: status %d, want 200 for an existing record", path, status)
			}
		}
	})

	t.Run("English copy", func(t *testing.T) {
		user, token := policyAccount(t, f, "not-found-en", "editor", "setup")
		ctx := audit.WithRequest(audit.WithActor(f.ctx, user, f.identity.HouseholdID), value.UUID())
		if _, err := audit.Exec(ctx, f.pool, `INSERT INTO core.user_preferences(household_id,user_id,locale) VALUES($1,$2,'en')
 ON CONFLICT(household_id,user_id) DO UPDATE SET locale=excluded.locale`, f.identity.HouseholdID, user); err != nil {
			t.Fatal(err)
		}
		const english = "There is nothing at this address."
		if status, body := page(t, "/does-not-exist", token, html); status != http.StatusNotFound || !strings.Contains(body, english) {
			t.Errorf("English signed-in page: status %d, want the English not-found copy", status)
		}
		if status, body := page(t, "/does-not-exist", "", map[string]string{"Accept": "text/html", "Cookie": "household_locale=en"}); status != http.StatusNotFound || !strings.Contains(body, english) {
			t.Errorf("English public page: status %d, want the English not-found copy", status)
		}
	})
}
