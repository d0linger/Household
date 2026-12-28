package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"household/internal/auth"
	"household/internal/module"
	"household/internal/store"
)

func TestLanguageSwitchAccessibleNameStartsWithVisibleLabel(t *testing.T) {
	s := serviceWorkerTestServer(t)
	button := regexp.MustCompile(`aria-label="([^"]+)"[^>]*>([^<]+)</button>`)
	for _, locale := range []string{"de", "en"} {
		t.Run(locale, func(t *testing.T) {
			tmpl := s.templates
			if locale == "en" {
				tmpl = s.templatesEN
			}
			var output bytes.Buffer
			if err := tmpl.ExecuteTemplate(&output, "language-control", Page{Locale: locale, ReturnTo: "/"}); err != nil {
				t.Fatal(err)
			}
			match := button.FindStringSubmatch(output.String())
			if len(match) != 3 || !strings.HasPrefix(match[1], match[2]+" ") {
				t.Fatalf("language control must start its accessible name with its visible label: %s", output.String())
			}
		})
	}
}

func TestOfflineShellLanguageControlUsesTheSameShorthand(t *testing.T) {
	s := serviceWorkerTestServer(t)
	link := regexp.MustCompile(`<a href="/offline/recipes\?lang=(de|en)" lang="(de|en)" aria-label="([^"]+)"[^>]*>([^<]+)</a>`)
	for _, locale := range []string{"de", "en"} {
		t.Run(locale, func(t *testing.T) {
			tmpl := s.templates
			if locale == "en" {
				tmpl = s.templatesEN
			}
			var output bytes.Buffer
			page := Page{Locale: locale, ReturnTo: "/offline/recipes", OfflineShell: true}
			if err := tmpl.ExecuteTemplate(&output, "language-control", page); err != nil {
				t.Fatal(err)
			}
			match := link.FindStringSubmatch(output.String())
			if len(match) != 5 || match[1] != match[2] || match[1] == locale || match[4] != strings.ToUpper(match[1]) || !strings.HasPrefix(match[3], match[4]+" ") {
				t.Fatalf("offline shells must offer the DE/EN shorthand with its accessible name: %s", output.String())
			}
		})
	}
}

func TestPagesRenderOneAppearanceControl(t *testing.T) {
	s := serviceWorkerTestServer(t)
	within := func(html, opening string) bool {
		start := strings.Index(html, opening)
		if start < 0 {
			return false
		}
		end := strings.Index(html[start:], "</dialog>")
		return end > 0 && strings.Contains(html[start:start+end], `id="appearance-form"`)
	}
	for _, tc := range []struct {
		name, view, dialog string
		user               auth.Identity
	}{
		{name: "signed in", view: "today", dialog: `<dialog id="more-dialog"`, user: auth.Identity{UserID: "synthetic-user", DisplayName: "Synthetic Person", Role: "reader"}},
		{name: "public", view: "login", dialog: `<dialog id="appearance-dialog"`},
		// A required password change uses the public layout without the navigation tray, so it needs the public dialog.
		{name: "password change", view: "password", dialog: `<dialog id="appearance-dialog"`, user: auth.Identity{UserID: "synthetic-user", DisplayName: "Synthetic Person", Role: "reader", MustChange: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := s.templates.ExecuteTemplate(&output, "page", Page{Locale: "de", ReturnTo: "/", View: tc.view, User: tc.user}); err != nil {
				t.Fatal(err)
			}
			html := output.String()
			if strings.Count(html, `id="appearance-form"`) != 1 || !within(html, tc.dialog) {
				t.Fatalf("%s pages must render the appearance form once, inside %s", tc.name, tc.dialog)
			}
			if public := tc.user.UserID == "" || tc.user.MustChange; public != strings.Contains(html, `class="appearance-trigger"`) {
				t.Fatalf("the appearance dialog trigger belongs only to public pages (public layout: %v)", public)
			}
			if tc.view == "login" && !strings.Contains(html, `<p class="fine login-help">Passwort vergessen? Wende dich an die Person, die Household für euren Haushalt betreibt.</p>`) {
				t.Fatal("login must name who helps with a forgotten password")
			}
		})
	}
}

func TestSidebarAndTrayNameTheRoleInThePageLanguage(t *testing.T) {
	s := serviceWorkerTestServer(t)
	for _, tc := range []struct{ locale, role, want string }{
		{"de", "admin", "Administrator"}, {"de", "editor", "Bearbeiter"}, {"de", "reader", "Leser"},
		{"en", "admin", "Administrator"}, {"en", "editor", "Editor"}, {"en", "reader", "Reader"},
	} {
		t.Run(tc.locale+"/"+tc.role, func(t *testing.T) {
			tmpl := s.templates
			if tc.locale == "en" {
				tmpl = s.templatesEN
			}
			page := Page{Locale: tc.locale, ReturnTo: "/", User: auth.Identity{UserID: "synthetic-user", DisplayName: "Synthetic Person", Role: tc.role}}
			for name, want := range map[string]string{"page": "<small>" + tc.want + "</small>", "navigation-tray": `<p class="tray-role">` + tc.want + "</p>"} {
				var output bytes.Buffer
				if err := tmpl.ExecuteTemplate(&output, name, page); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if !strings.Contains(output.String(), want) {
					t.Fatalf("%s must name the %s role as %q", name, tc.role, tc.want)
				}
			}
		})
	}
}

func TestModuleListCountsOneRecordInTheSingular(t *testing.T) {
	// The record count in the module list header comes from module.html itself, so the test renders that markup.
	source, err := os.ReadFile("templates/module.html")
	if err != nil {
		t.Fatal(err)
	}
	const start = `<p class="muted">{{.Entity.Title}} · `
	header, _, found := strings.Cut(string(source)[strings.Index(string(source), start)+len(start):], "</p>")
	if !strings.Contains(string(source), start) || !found {
		t.Fatal("module.html must keep its record count header")
	}
	s := serviceWorkerTestServer(t)
	for _, tc := range []struct {
		locale string
		count  int
		want   string
	}{
		{"de", 0, "0 Einträge auf dieser Seite"}, {"de", 1, "1 Eintrag auf dieser Seite"}, {"de", 3, "3 Einträge auf dieser Seite"},
		{"en", 0, "0 entries on this page"}, {"en", 1, "1 entry on this page"}, {"en", 3, "3 entries on this page"},
	} {
		set := s.templates
		if tc.locale == "en" {
			set = s.templatesEN
		}
		clone, err := set.Clone()
		if err != nil {
			t.Fatal(err)
		}
		fragment, err := clone.New("record-count-header").Parse(header)
		if err != nil {
			t.Fatal(err)
		}
		data := struct {
			View    string
			Records []store.Record
		}{View: "module", Records: make([]store.Record, tc.count)}
		var output bytes.Buffer
		if err := fragment.Execute(&output, data); err != nil {
			t.Fatalf("%s/%d: %v", tc.locale, tc.count, err)
		}
		if got := output.String(); got != tc.want {
			t.Errorf("%s with %d records: got %q, want %q", tc.locale, tc.count, got, tc.want)
		}
	}
}

func TestLocaleBoundariesAndSafeReturn(t *testing.T) {
	for _, value := range []string{"//evil.test", "https://evil.test", "/\\evil.test", "/%2fexample.test", "settings", "/x%0d%0aLocation:bad", strings.Repeat("a", 2049)} {
		if got := languageReturn(value); got != "/settings" {
			t.Errorf("unsafe return %q accepted: %q", value, got)
		}
	}
	if got := languageReturn("/settings/audit?q=tea&before=123"); got != "/settings/audit?q=tea&before=123" {
		t.Fatal("lost safe filter state", got)
	}
	for _, value := range []string{"en", "de", "fr", "../../en", "EN"} {
		r := httptest.NewRequest(http.MethodGet, "/settings", nil)
		r.AddCookie(&http.Cookie{Name: "household_locale", Value: value})
		want := "de"
		if value == "en" {
			want = "en"
		}
		if got := requestLocale(r); got != want {
			t.Errorf("cookie %q selected %q", value, got)
		}
		r = r.WithContext(context.WithValue(r.Context(), localeKey, "de"))
		if got := requestLocale(r); got != "de" {
			t.Fatal("device cookie overrode account locale")
		}
	}
}

func TestLocalizedMetadataPreservesCanonicalValuesAndConcurrentGerman(t *testing.T) {
	descriptor := module.Descriptor{ID: "chores", Title: "Aufgaben", Short: "Aufgaben", Entities: []module.Entity{{ID: "tasks", Title: "Aufgaben", Fields: []module.Field{{Name: "title", Label: "Name", Kind: "text", Default: "Speichern", Options: []string{"Speichern", "piece"}}}}}}
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			for range 20 {
				en := localizedModule("en", descriptor)
				de := localizedModule("de", descriptor)
				if en.Title == descriptor.Title || de.Title != descriptor.Title {
					t.Error("request locale leaked")
				}
				field := en.Entities[0].Fields[0]
				if en.ID != descriptor.ID || en.Entities[0].ID != "tasks" || field.Default != "Speichern" || field.Options[0] != "Speichern" || field.Name != "title" {
					t.Error("canonical or authored value translated")
				}
			}
		})
	}
	group.Wait()
	if descriptor.Title != "Aufgaben" || descriptor.Entities[0].Title != "Aufgaben" {
		t.Fatal("shared descriptors mutated")
	}
}

func TestFormatMoneyIn(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		minor        any
		want         string
	}{
		// German keeps the established server format byte for byte.
		{"German", "de", "123456", "1234,56 €"},
		{"German negative", "de", "-5", "−0,05 €"},
		// English matches HouseholdI18n.moneyExact in the browser.
		{"English", "en", "123456", "€1,234.56"},
		{"English small", "en", "5", "€0.05"},
		{"English negative", "en", "-5", "-€0.05"},
		{"English millions", "en", json.Number("123456789012"), "€1,234,567,890.12"},
		{"English zero", "en", "0", "€0.00"},
		{"English smallest int64", "en", "-9223372036854775808", "-€92,233,720,368,547,758.08"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatMoneyIn(tc.locale, tc.minor); got != tc.want {
				t.Fatalf("formatMoneyIn(%q, %v) = %q, want %q", tc.locale, tc.minor, got, tc.want)
			}
		})
	}
}

func TestLocalizedMoneyTemplate(t *testing.T) {
	for locale, want := range map[string]string{"de": "1234,56 €", "en": "€1,234.56"} {
		money := localizedTemplateFuncs(locale)["money"].(func(any) string)
		if got := money("123456"); got != want {
			t.Errorf("money in %s = %q, want %q", locale, got, want)
		}
	}
}

func TestLocalizedExactPresentation(t *testing.T) {
	for _, pair := range []struct{ in, want string }{{"1.234,56 €", "1,234.56 €"}, {"9007199254740993,01", "9007199254740993.01"}, {"−0,01 €", "−0.01 €"}} {
		if got := localizedNumeric("en", pair.in); got != pair.want {
			t.Errorf("%q → %q", pair.in, got)
		}
		if got := localizedNumeric("de", pair.in); got != pair.in {
			t.Error("German amount changed")
		}
	}
}
