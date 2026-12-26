package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"household/internal/config"
)

// A handler can end its part in the restore drain before it returns, for
// example before sending a prepared download; the gate releases only once
// and passes the request on unchanged, so the request log keeps its route.
func TestMaintenanceGateReleasesAdmissionEarlyOnce(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{Cfg: config.Config{Origin: "http://localhost"}, Log: slog.New(slog.NewJSONHandler(&logs, nil))}
	var inside, released int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/core/export.zip", func(w http.ResponseWriter, r *http.Request) {
		inside = s.maintenance.admitted.Load()
		releaseAdmission(r)
		released = s.maintenance.admitted.Load()
		releaseAdmission(r)
		w.WriteHeader(http.StatusNoContent)
	})
	s.middleware(s.maintenanceGate(mux)).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/core/export.zip", nil))
	if inside != 1 || released != 0 || s.maintenance.admitted.Load() != 0 {
		t.Fatalf("admissions: %d while handling, %d after the early release, %d at the end; want 1, 0, 0", inside, released, s.maintenance.admitted.Load())
	}
	if !strings.Contains(logs.String(), `"route":"GET /api/v1/core/export.zip"`) {
		t.Fatalf("the request log lost the route: %s", logs.String())
	}
	// Outside the gate (no admission in the context) the call does nothing.
	releaseAdmission(httptest.NewRequest(http.MethodGet, "/", nil))
	if s.maintenance.admitted.Load() != 0 {
		t.Fatal("release without an admission changed the drain count")
	}
}
