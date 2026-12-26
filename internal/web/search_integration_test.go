//go:build integration

package web

import (
	"net/url"
	"strings"
	"testing"

	"household/internal/store"
	"household/internal/value"
)

// Every search counts characters against one limit and answers text that
// PostgreSQL cannot store with 422, never with a database error.
func TestSearchTermsShareOneCharacterLimit(t *testing.T) {
	f := newIntegrationFixture(t)
	for _, id := range []string{"shopping", "recipes"} {
		if state := f.app.Store.States()[id]; state.State != "enabled" {
			if err := f.app.Store.SetModule(f.ctx, f.identity, id, true, state.Version, value.UUID()); err != nil {
				t.Fatal(err)
			}
		}
	}
	list, _ := auditCreate(t, f, "shopping", "lists", store.Record{"name": "Suchliste"})
	terms := []struct {
		name, query string
		status      int
	}{
		{"umlauts beyond a 100-byte cut", url.QueryEscape("a" + strings.Repeat("ä", 60)), 200},
		{"limit in umlauts", url.QueryEscape(strings.Repeat("ä", value.SearchLimit)), 200},
		{"one character too long", url.QueryEscape(strings.Repeat("ä", value.SearchLimit+1)), 422},
		{"invalid UTF-8", "%FF", 422},
		{"NUL", "a%00b", 422},
	}
	endpoints := []struct{ name, path, accept string }{
		{"module list page", "/m/shopping/lists?q=", "text/html"},
		{"record list API", "/api/v1/m/shopping/lists?q=", "application/json"},
		{"references API", "/api/v1/core/references/shopping/lists?q=", "application/json"},
		{"reference options", "/api/v1/core/reference-options/shopping/lists?q=", "application/json"},
		{"shopping items", "/api/v1/shopping/lists/" + store.String(list["id"]) + "/items?q=", "application/json"},
		{"global search", "/search?q=", "text/html"},
		{"recipe discovery", "/api/v1/recipes/discover?q=", "application/json"},
		{"audit log", "/api/v1/core/audit?q=", "application/json"},
	}
	for _, endpoint := range endpoints {
		for _, term := range terms {
			t.Run(endpoint.name+"/"+term.name, func(t *testing.T) {
				response, body, err := f.request("GET", endpoint.path+term.query, f.token, "", "", nil, map[string]string{"Accept": endpoint.accept})
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != term.status {
					t.Fatalf("status %d, want %d: %.200s", response.StatusCode, term.status, body)
				}
			})
		}
	}
}
