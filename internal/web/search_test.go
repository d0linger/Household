package web

import (
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"household/internal/value"
)

// Every search field must stop where the server stops, so that no term the
// browser allows is rejected as too long. maxlength counts UTF-16 code units,
// which are never fewer than the characters value.ValidSearch counts.
func TestSearchFieldsUseTheSharedLimit(t *testing.T) {
	t.Parallel()
	limit := strconv.Itoa(value.SearchLimit)
	read := func(t *testing.T, pattern string) map[string]string {
		t.Helper()
		names, err := fs.Glob(files, pattern)
		if err != nil || len(names) == 0 {
			t.Fatalf("no embedded files match %s: %v", pattern, err)
		}
		out := make(map[string]string, len(names))
		for _, name := range names {
			raw, err := fs.ReadFile(files, name)
			if err != nil {
				t.Fatal(err)
			}
			out[path.Base(name)] = string(raw)
		}
		return out
	}
	t.Run("templates", func(t *testing.T) {
		t.Parallel()
		input := regexp.MustCompile(`<input\b[^>]*>`)
		maxlength := regexp.MustCompile(`\bmaxlength="([0-9]+)"`)
		fields := 0
		for name, source := range read(t, "templates/*.html") {
			for _, tag := range input.FindAllString(source, -1) {
				if !strings.Contains(tag, `type="search"`) {
					continue
				}
				fields++
				if match := maxlength.FindStringSubmatch(tag); match == nil || match[1] != limit {
					t.Errorf("%s: search field without maxlength %s: %s", name, limit, tag)
				}
			}
		}
		if fields == 0 {
			t.Fatal("no template search fields found")
		}
	})
	t.Run("scripts", func(t *testing.T) {
		t.Parallel()
		typed := regexp.MustCompile(`\.type\s*=\s*'search'`)
		bounded := regexp.MustCompile(`(\w+)\.type\s*=\s*'search'\s*;\s*(\w+)\.maxLength\s*=\s*([0-9]+)`)
		option := regexp.MustCompile(`'search',\{maxLength:([0-9]+)\}`)
		// The document library, target and rule searches are text controls built by a helper.
		documentSearch := regexp.MustCompile(`'(?:search',values\.search|target_search'|rule_search')\)`)
		documentLimit := regexp.MustCompile(`search\.control\.maxLength=([0-9]+)`)
		fields := 0
		for name, source := range read(t, "static/*.js") {
			if strings.HasPrefix(name, "i18n") {
				continue
			}
			matches := bounded.FindAllStringSubmatch(source, -1)
			if len(matches) != len(typed.FindAllString(source, -1)) {
				t.Errorf("%s: a search field has no maxLength right after its type", name)
			}
			for _, match := range matches {
				fields++
				if match[1] != match[2] || match[3] != limit {
					t.Errorf("%s: search field limit %s on %s, want %s", name, match[3], match[1], limit)
				}
			}
			for _, match := range option.FindAllStringSubmatch(source, -1) {
				fields++
				if match[1] != limit {
					t.Errorf("%s: search field limit %s, want %s", name, match[1], limit)
				}
			}
			if name == "documents-workspace.js" {
				limits := documentLimit.FindAllStringSubmatch(source, -1)
				if want := len(documentSearch.FindAllString(source, -1)); want != 3 || len(limits) != want {
					t.Errorf("%s: %d document searches, %d limits", name, want, len(limits))
				}
				for _, match := range limits {
					fields++
					if match[1] != limit {
						t.Errorf("%s: document search limit %s, want %s", name, match[1], limit)
					}
				}
			}
		}
		if fields == 0 {
			t.Fatal("no script search fields found")
		}
	})
}
