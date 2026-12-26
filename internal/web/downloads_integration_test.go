//go:build integration

package web

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"household/internal/value"
)

// blockedWriter holds the first body write until release is closed, so a
// test can look at what a handler still holds while it sends.
type blockedWriter struct {
	header  http.Header
	status  int
	body    bytes.Buffer
	once    sync.Once
	writing chan struct{}
	release chan struct{}
}

func (w *blockedWriter) Header() http.Header { return w.header }

func (w *blockedWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *blockedWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	w.once.Do(func() {
		close(w.writing)
		<-w.release
	})
	return w.body.Write(p)
}

// sendHoldsNoGate serves path with f's session straight to the handler and,
// while the handler sends the body, checks that a module change could take
// the store gate. A download that kept its read lock while a slow client
// fetched it would make every module change wait for that client.
func sendHoldsNoGate(t *testing.T, f *integrationFixture, path string) {
	t.Helper()
	request := httptest.NewRequestWithContext(f.ctx, http.MethodGet, f.server.URL+path, nil)
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
	w := &blockedWriter{header: http.Header{}, writing: make(chan struct{}), release: make(chan struct{})}
	handler := f.app.Handler()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(w, request)
	}()
	select {
	case <-w.writing:
	case <-done:
		t.Fatalf("%s answered %d without a body", path, w.status)
	case <-time.After(time.Minute):
		close(w.release)
		t.Fatalf("%s never started its body", path)
	}
	locked := f.app.Store.Gate.TryLock()
	if locked {
		f.app.Store.Gate.Unlock()
	}
	close(w.release)
	<-done
	if w.status != http.StatusOK {
		t.Fatalf("%s answered %d: %s", path, w.status, w.body.String())
	}
	if !locked {
		t.Fatalf("%s held the store gate while it sent the body", path)
	}
}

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

	t.Run("vehicle exports share the export slots", func(t *testing.T) {
		for range cap(exportSlots) {
			exportSlots <- struct{}{}
		}
		response, body, err := f.request(http.MethodGet, "/api/v1/fuel/module/export?pane=history", f.token, "", "", nil, nil)
		for range cap(exportSlots) {
			<-exportSlots
		}
		if err != nil || response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "5" {
			t.Fatalf("vehicle export with every export slot taken: %v %s %v", response, body, err)
		}
	})

	t.Run("finance exports share the export slots", func(t *testing.T) {
		state := f.app.Store.States()["expenses"]
		if err := f.app.Store.SetModule(f.ctx, f.identity, "expenses", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		for range cap(exportSlots) {
			exportSlots <- struct{}{}
		}
		response, body, err := f.request(http.MethodGet, "/api/v1/expenses/finance/export?pane=entries&month=2026-12", f.token, "", "", nil, nil)
		for range cap(exportSlots) {
			<-exportSlots
		}
		if err != nil || response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "5" {
			t.Fatalf("finance export with every export slot taken: %v %s %v", response, body, err)
		}
	})

	t.Run("administrator exports keep a slot of their own", func(t *testing.T) {
		// Members' downloads hold every shared slot; the household and audit
		// exports still answer.
		for range cap(exportSlots) {
			exportSlots <- struct{}{}
		}
		for _, path := range []string{"/api/v1/core/export.zip", "/api/v1/core/audit/export.jsonl"} {
			response, body, err := f.request(http.MethodGet, path, f.token, "", "", nil, nil)
			if err != nil || response.StatusCode != http.StatusOK || len(body) == 0 {
				t.Errorf("%s with every shared export slot taken: %v %d bytes %v", path, response, len(body), err)
			}
		}
		for range cap(exportSlots) {
			<-exportSlots
		}
		// A household archive being sent holds the administrators' slot and no
		// shared one. Another administrator's audit export meanwhile takes a
		// free shared slot, and members still get theirs.
		request := httptest.NewRequestWithContext(f.ctx, http.MethodGet, f.server.URL+"/api/v1/core/export.zip", nil)
		request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
		archive := &blockedWriter{header: http.Header{}, writing: make(chan struct{}), release: make(chan struct{})}
		sent := make(chan struct{})
		go func() {
			defer close(sent)
			f.app.Handler().ServeHTTP(archive, request)
		}()
		select {
		case <-archive.writing:
		case <-sent:
			t.Fatalf("household export answered %d without a body", archive.status)
		case <-time.After(time.Minute):
			close(archive.release)
			t.Fatal("household export never started its body")
		}
		admin, shared := len(adminExportSlots), len(exportSlots)
		response, body, err := f.request(http.MethodGet, "/api/v1/core/audit/export.jsonl", f.token, "", "", nil, nil)
		member, memberBody, memberErr := f.request(http.MethodGet, "/api/v1/m/shopping/stores/export.csv", f.token, "", "", nil, nil)
		close(archive.release)
		<-sent
		if admin != cap(adminExportSlots) || shared != 0 || archive.status != http.StatusOK {
			t.Errorf("household export being sent held %d administrator and %d shared slots and answered %d", admin, shared, archive.status)
		}
		if err != nil || response.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("audit export while a household export was sent: %v %d bytes %v", response, len(body), err)
		}
		if memberErr != nil || member.StatusCode != http.StatusOK || len(memberBody) == 0 {
			t.Errorf("member export while a household export was sent: %v %d bytes %v", member, len(memberBody), memberErr)
		}

		// Only with the administrators' slot and every shared slot taken does
		// an administrator export wait.
		for range cap(adminExportSlots) {
			adminExportSlots <- struct{}{}
		}
		for range cap(exportSlots) {
			exportSlots <- struct{}{}
		}
		response, body, err = f.request(http.MethodGet, "/api/v1/core/audit/export.jsonl", f.token, "", "", nil, nil)
		for range cap(exportSlots) {
			<-exportSlots
		}
		for range cap(adminExportSlots) {
			<-adminExportSlots
		}
		if err != nil || response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "5" {
			t.Errorf("audit export with every slot taken: %v %s %v", response, body, err)
		}
	})

	t.Run("the finance export is sent without the store gate", func(t *testing.T) {
		state := f.app.Store.States()["expenses"]
		if err := f.app.Store.SetModule(f.ctx, f.identity, "expenses", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		sendHoldsNoGate(t, f, "/api/v1/expenses/finance/export?pane=entries&month=2026-12")
	})
}
