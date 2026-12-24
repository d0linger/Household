//go:build integration

package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"household/internal/value"
)

// Prepared downloads get a fresh write deadline when they are sent, so the
// time spent building them no longer uses up the server write timeout, and
// document archives share the bounded export slots.
func TestPreparedDownloads(t *testing.T) {
	f := newIntegrationFixture(t)

	t.Run("outlive a write timeout spent while building", func(t *testing.T) {
		server := httptest.NewUnstartedServer(f.app.Handler())
		// Shorter than any database round trip: a response that keeps the
		// server deadline has missed it before its first byte.
		server.Config.WriteTimeout = time.Millisecond
		server.Start()
		defer server.Close()
		origin, err := url.Parse(f.server.URL)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/api/v1/m/shopping/stores/export.csv", "/api/v1/core/export.zip", "/api/v1/core/audit/export.jsonl"} {
			request, err := http.NewRequestWithContext(f.ctx, http.MethodGet, server.URL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Host = origin.Host // the configured origin; only the listener differs
			request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
			response, err := server.Client().Do(request)
			if err != nil {
				t.Errorf("%s: %v", path, err)
				continue
			}
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK || len(body) == 0 || response.ContentLength != int64(len(body)) {
				t.Errorf("%s: status %d, %d of %d bytes: %v", path, response.StatusCode, len(body), response.ContentLength, err)
			}
		}
	})

	t.Run("document archives share the export slots", func(t *testing.T) {
		state := f.app.Store.States()["documents"]
		if err := f.app.Store.SetModule(f.ctx, f.identity, "documents", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		for range cap(exportSlots) {
			exportSlots <- struct{}{}
		}
		response, body, err := f.request(http.MethodGet, "/api/v1/documents/export.zip?ids="+value.UUID(), f.token, "", "", nil, nil)
		for range cap(exportSlots) {
			<-exportSlots
		}
		if err != nil || response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "5" {
			t.Fatalf("document export with every export slot taken: %v %s %v", response, body, err)
		}
	})
}
