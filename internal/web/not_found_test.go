package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"household/internal/auth"
)

// Only the mux's own 404 for GET and HEAD becomes the application's answer;
// routed requests, wrong methods, path redirects and other methods behave as
// the plain mux does.
func TestUnknownPagesOnlyReplaceTheMuxNotFound(t *testing.T) {
	t.Parallel()
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	var seen string
	mux.HandleFunc("GET /known", func(w http.ResponseWriter, r *http.Request) { seen = r.Pattern })
	mux.HandleFunc("POST /only-post", func(http.ResponseWriter, *http.Request) {})
	h := s.unknownPages(mux)
	for _, tc := range []struct {
		name, method, path string
		status             int // 0: any redirect to /known
		contentType, allow string
	}{
		{"unknown GET", http.MethodGet, "/unknown", http.StatusNotFound, "application/json", ""},
		{"unknown HEAD", http.MethodHead, "/unknown", http.StatusNotFound, "application/json", ""},
		{"wrong method", http.MethodGet, "/only-post", http.StatusMethodNotAllowed, "text/plain", http.MethodPost},
		{"path to clean", http.MethodGet, "/x/../known", 0, "", ""},
		{"unknown POST", http.MethodPost, "/unknown", http.StatusNotFound, "text/plain", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, "http://localhost"+tc.path, nil)
			request.Header.Set("Accept", "application/json")
			response := httptest.NewRecorder()
			h.ServeHTTP(response, request)
			if tc.status == 0 {
				if response.Code/100 != 3 || response.Header().Get("Location") != "/known" {
					t.Errorf("%s %s = %d Location %q, want the mux's redirect to /known", tc.method, tc.path, response.Code, response.Header().Get("Location"))
				}
				return
			}
			if response.Code != tc.status || !strings.HasPrefix(response.Header().Get("Content-Type"), tc.contentType) || response.Header().Get("Allow") != tc.allow {
				t.Errorf("%s %s = %d %q Allow %q, want %d %q Allow %q", tc.method, tc.path, response.Code, response.Header().Get("Content-Type"), response.Header().Get("Allow"), tc.status, tc.contentType, tc.allow)
			}
		})
	}
	request := httptest.NewRequest(http.MethodGet, "http://localhost/known", nil)
	h.ServeHTTP(httptest.NewRecorder(), request)
	if seen != "GET /known" || request.Pattern != "GET /known" {
		t.Errorf("routed request: handler saw %q, caller sees %q, want the pattern on the same request", seen, request.Pattern)
	}
}

// Exempt paths such as /assets/ skip the restore drain, so an unknown address
// there answers the public page even with a session cookie: resolving the
// session would read, and could renew, it in the database while a live
// restore waits for the requests it counts.
func TestUnknownPagesResolveNoSessionOnExemptPaths(t *testing.T) {
	t.Parallel()
	// Without Auth, looking up a well-formed session token panics.
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := s.maintenanceGate(s.unknownPages(http.NewServeMux()))
	for _, path := range []string{"/assets/unknown", "/assets/a/b/c"} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
			request = request.WithContext(context.WithValue(request.Context(), admissionKey, &admission{}))
			request.AddCookie(&http.Cookie{Name: s.cookieName(), Value: auth.RandomToken()})
			request.Header.Set("Accept", "application/json")
			response := httptest.NewRecorder()
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Fatalf("GET %s resolved the session: %v", path, p)
					}
				}()
				h.ServeHTTP(response, request)
			}()
			if response.Code != http.StatusNotFound || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
				t.Errorf("GET %s = %d %q, want the public 404", path, response.Code, response.Header().Get("Content-Type"))
			}
		})
	}
}

func TestNotFoundModule(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{"/m/shopping/lists/x": "shopping", "/m/fuel": "fuel", "/does-not-exist": "", "/api/v1/m/shopping/lists": ""} {
		if got := notFoundModule(path); got != want {
			t.Errorf("notFoundModule(%q) = %q, want %q", path, got, want)
		}
	}
}
