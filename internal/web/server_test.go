package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"household/internal/auth"
	"household/internal/config"
	"household/internal/modules"
	"household/internal/store"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestHandlerRoutesAndHeaders(t *testing.T) {
	t.Parallel()
	s := &Server{Cfg: config.Config{Origin: "http://localhost:8100"}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: store.New(nil, modules.Registry())}
	handler := s.Handler()
	for _, tc := range []struct {
		name, host, origin, method string
		status                     int
	}{{"liveness", "localhost:8100", "", "GET", 200}, {"cross origin", "localhost:8100", "https://evil.invalid", "POST", 403}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest(tc.method, "http://localhost:8100/health/live", nil)
			request.Host = tc.host
			if tc.origin != "" {
				request.Header.Set("Origin", tc.origin)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("got status %d", response.Code)
			}
			if !strings.Contains(response.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || response.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("security headers missing")
			}
		})
	}
	request := httptest.NewRequest(http.MethodGet, "http://evil.invalid/login", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 400 {
		t.Fatal("unrecognized Host accepted")
	}
}
func TestAcceptsJSON(t *testing.T) {
	tests := []struct {
		name    string
		headers []string
		want    bool
	}{
		{name: "no header"},
		{name: "html only", headers: []string{"text/html,application/xhtml+xml"}},
		{name: "json", headers: []string{"application/json"}, want: true},
		{name: "json with parameters", headers: []string{"application/json; charset=utf-8"}, want: true},
		{name: "json among others", headers: []string{"text/html, application/json;q=0.9"}, want: true},
		{name: "json refused with q=0", headers: []string{"text/html, application/json;q=0"}},
		{name: "json refused with q=0.0", headers: []string{"application/json; q=0.0"}},
		{name: "json in a second header", headers: []string{"text/html", "application/json"}, want: true},
		{name: "case-insensitive media type", headers: []string{"Application/JSON"}, want: true},
		{name: "similar but different type", headers: []string{"application/json-patch+json"}},
		{name: "unreadable range is skipped", headers: []string{"application/json;;q=bad, text/html"}},
		{name: "comma inside a quoted parameter", headers: []string{`application/json; profile="a,b"`}, want: true},
		{name: "escaped quote inside a quoted parameter", headers: []string{`text/html; x="a\",b", application/json`}, want: true},
		{name: "quoted comma does not hide a refusal", headers: []string{`application/json; profile="a,b"; q=0`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := acceptsJSON(tt.headers); got != tt.want {
				t.Fatalf("acceptsJSON(%q) = %v, want %v", tt.headers, got, tt.want)
			}
		})
	}
}

func TestFail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path, message, retry, presetRetry string
		err                                     error
		status                                  int
	}{
		{"busy module gate", "/settings/modules/pantry", "erneut versuchen", "5", "", fmt.Errorf("toggle module: %w", store.ErrBusy), http.StatusServiceUnavailable},
		{"rate limit default interval", "/login", "", "900", "", auth.ErrLimited, http.StatusTooManyRequests},
		{"rate limit keeps the caller's interval", "/api/v1/m/notes/notes/x/attachments", "", "30", "30", auth.ErrLimited, http.StatusTooManyRequests},
		{"correctable auth refusal", "/change-password", "mindestens 14 Zeichen", "", "", fmt.Errorf("change: %w", auth.Rejection("neues Passwort: mindestens 14 Zeichen")), http.StatusUnprocessableEntity},
		// PostgreSQL rejects NUL and invalid UTF-8 in text (22021) and \u0000 in
		// jsonb (22P05). That is a correctable request, not a server failure.
		{"text with NUL or invalid UTF-8", "/api/v1/documents/library", "ungültige Zeichen", "", "", fmt.Errorf("library: %w", &pgconn.PgError{Code: "22021"}), http.StatusUnprocessableEntity},
		{"json with an unsupported escape", "/api/v1/documents/commands", "ungültige Zeichen", "", "", fmt.Errorf("view: %w", &pgconn.PgError{Code: "22P05"}), http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			s := &Server{Log: slog.New(slog.NewTextHandler(&logs, nil))}
			request := httptest.NewRequest(http.MethodPost, "http://localhost:8100"+tc.path, nil)
			request.Header.Set("Accept", "application/json")
			response := httptest.NewRecorder()
			if tc.presetRetry != "" {
				response.Header().Set("Retry-After", tc.presetRetry)
			}
			s.fail(response, request, tc.err)
			if response.Code != tc.status || response.Header().Get("Retry-After") != tc.retry || !strings.Contains(response.Body.String(), tc.message) {
				t.Fatalf("fail = %d %q %s", response.Code, response.Header().Get("Retry-After"), response.Body)
			}
			if logs.Len() != 0 {
				t.Fatalf("an expected refusal was logged as a failure: %s", logs.String())
			}
		})
	}
}
func TestFailAnswersInTheCallersLanguage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		{"unexpected failure", "Operation failed; please try again", errors.New("connection reset")},
		{"missing permission", "Not permitted", fmt.Errorf("edit: %w", store.ErrForbidden)},
		{"lock not available", "Changed at the same time; please load the current values and review them", &pgconn.PgError{Code: "55P03"}},
		{"deadlock", "Changed at the same time; please load the current values and review them", &pgconn.PgError{Code: "40P01"}},
		{"modules in use", "Modules are in use; please try again in a few seconds", store.ErrBusy},
		{"integrity rule", "The data conflicts with existing entries or an integrity rule", &pgconn.PgError{Code: "23505"}},
		{"not found", "Not found", store.ErrNotFound},
		{"sign-in required", "Sign-in required", auth.ErrSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			request := httptest.NewRequest(http.MethodGet, "http://localhost:8100/api/v1/core/notifications", nil)
			request.AddCookie(&http.Cookie{Name: "household_locale", Value: "en"})
			response := httptest.NewRecorder()
			s.fail(response, request, tc.err)
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error != tc.want {
				t.Fatalf("fail answered %q (%v), want %q", body.Error, err, tc.want)
			}
		})
	}
}
func TestReadJSON(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, input string
		valid       bool
	}{{"single", `{"name":"x"}`, true}, {"trailing whitespace", "{\"name\":\"x\"}\n", true}, {"trailing garbage", `{"name":"x"}garbage`, false}, {"two documents", `{"name":"x"}{}`, false}, {"unknown", `{"other":true}`, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest("POST", "/", strings.NewReader(tc.input))
			var v struct {
				Name string `json:"name"`
			}
			err := readJSON(httptest.NewRecorder(), request, &v)
			if (err == nil) != tc.valid {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestUploadJobsAddedCountsEveryQueuedJob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind         string
		capture, ocr bool
		want         int
	}{
		{"application/pdf", false, true, 0},
		{"application/pdf", true, true, 0},
		{"image/png", false, true, 1},
		{"image/png", true, false, 1},
		{"image/jpeg", true, true, 2},
	} {
		if got := uploadJobsAdded(tc.kind, tc.capture, tc.ocr); got != tc.want {
			t.Errorf("uploadJobsAdded(%s, capture=%v, ocr=%v) = %d, want %d", tc.kind, tc.capture, tc.ocr, got, tc.want)
		}
	}
}

type unlockCounter struct{ unlocked int }

func (u *unlockCounter) RUnlock() { u.unlocked++ }

func TestGatedLookupReleasesTheGateOnPanic(t *testing.T) {
	t.Parallel()
	gate := &unlockCounter{}
	func() {
		defer func() { _ = recover() }()
		_, _ = gatedLookup(context.Background(), gate, func(context.Context) (int, error) { panic("lookup failed") })
	}()
	if gate.unlocked != 1 {
		t.Fatal("a panicking feed lookup must release the module gate", gate.unlocked)
	}
	if got, err := gatedLookup(context.Background(), gate, func(ctx context.Context) (int, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("lookup must run with the feed budget")
		}
		return 7, nil
	}); got != 7 || err != nil || gate.unlocked != 2 {
		t.Fatal("lookup result or release", got, err, gate.unlocked)
	}
}

func TestReadinessProbeStopsWaitingWhenCanceled(t *testing.T) {
	// Not parallel: it sets the package-level readiness hook.
	t.Cleanup(func() { readinessHook = nil })
	// run holds the probe at stage, cancels it there, then lets it continue.
	run := func(t *testing.T, s *Server, stage string) bool {
		t.Helper()
		reached, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		readinessHook = func(at string) {
			if at == stage {
				once.Do(func() { close(reached) })
				<-release
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan bool, 1)
		go func() { done <- s.databaseReady(ctx) }()
		select {
		case <-reached:
		case <-time.After(2 * time.Second):
			cancel()
			close(release)
			<-done
			t.Fatal("the probe never reached", stage)
		}
		cancel()
		close(release)
		select {
		case ready := <-done:
			readinessHook = nil
			return ready
		case <-time.After(2 * time.Second):
			t.Fatal("a canceled probe kept waiting")
		}
		return false
	}
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.readiness.once.Do(func() { s.readiness.slot = make(chan struct{}, 1) })
	// A passed contract verdict and a fresh ready cache: only the cancellation
	// can make these probes report not ready.
	s.readiness.verdict.Store(&contractVerdict{passed: true, at: time.Now()})
	s.readiness.checkSchemas = func(context.Context) error {
		t.Error("a fresh cached result must be shared, not checked again")
		return nil
	}
	s.readiness.inspectContracts = func(context.Context) error {
		t.Error("a probe must never run the contract inspection")
		return nil
	}
	s.readiness.checked, s.readiness.ready = time.Now(), true
	// Canceled while waiting for a slot another probe holds.
	s.readiness.slot <- struct{}{}
	if run(t, s, "waiting") {
		t.Fatal("a probe canceled while waiting must not report ready")
	}
	<-s.readiness.slot
	// Canceled right after acquiring the slot, with a fresh ready cache.
	s.readiness.checked, s.readiness.ready = time.Now(), true
	if run(t, s, "acquired") {
		t.Fatal("a probe canceled after acquiring the slot must not report the cached result")
	}
	if !s.databaseReady(context.Background()) {
		t.Fatal("a fresh cached result must be shared")
	}
}

func TestReadinessProbeSharesItsSchemaCheckAndLogsAFailureOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &lockedBuffer{}
		s := &Server{Log: slog.New(slog.NewTextHandler(logs, nil))}
		// Probes run one after another here, so plain variables suffice.
		checks, failure := 0, error(nil)
		s.readiness.checkSchemas = func(context.Context) error {
			checks++
			return failure
		}
		s.readiness.inspectContracts = func(context.Context) error {
			t.Error("a probe must never run the contract inspection")
			return nil
		}
		incompatible := errors.New("incompatible schema core")
		failure = incompatible
		probe := func() bool { return s.databaseReady(t.Context()) }
		if probe() || checks != 0 {
			t.Fatal("a probe without a contract verdict must answer without a schema check", checks)
		}
		s.readiness.verdict.Store(&contractVerdict{passed: true, at: time.Now()})
		if first, second := probe(), probe(); first || second || checks != 1 {
			t.Fatal("a failed schema check must withdraw readiness and be shared for the TTL", checks)
		}
		synctest.Sleep(readinessTTL)
		if probe() || checks != 2 {
			t.Fatal("an expired result must be checked again", checks)
		}
		if got := strings.Count(logs.String(), "readiness: schema check failed"); got != 1 || !strings.Contains(logs.String(), "incompatible schema core") {
			t.Fatalf("a lasting schema failure must be logged once with its reason, got %d: %s", got, logs.String())
		}
		failure = nil
		synctest.Sleep(readinessTTL)
		if !probe() || checks != 3 {
			t.Fatal("a passed schema check must restore readiness", checks)
		}
		// A withdrawn contract verdict wins over a fresh cached schema result.
		s.readiness.verdict.Store(&contractVerdict{})
		if probe() || checks != 3 {
			t.Fatal("a failed contract verdict must withdraw readiness at once", checks)
		}
		s.readiness.verdict.Store(&contractVerdict{passed: true, at: time.Now()})
		failure = incompatible
		synctest.Sleep(readinessTTL)
		if probe() || strings.Count(logs.String(), "readiness: schema check failed") != 2 {
			t.Fatalf("a new schema failure after a pass must be logged again: %s", logs.String())
		}
		// A contract verdict withdrawn while the schema check runs wins too.
		failure = nil
		s.readiness.checkSchemas = func(context.Context) error {
			s.readiness.verdict.Store(&contractVerdict{})
			return nil
		}
		synctest.Sleep(readinessTTL)
		if probe() {
			t.Fatal("a verdict withdrawn during the schema check must withdraw readiness")
		}
	})
}

func TestReadyRouteNeedsAPassedVerdictAndNoPauseOrShutdown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		verdict        *contractVerdict
		pause, stopped bool
		status         int
	}{
		{"ready", &contractVerdict{passed: true, at: time.Now()}, false, false, http.StatusOK},
		{"no completed inspection", nil, false, false, http.StatusServiceUnavailable},
		{"failed inspection", &contractVerdict{}, false, false, http.StatusServiceUnavailable},
		{"live restore pause", &contractVerdict{passed: true, at: time.Now()}, true, false, http.StatusServiceUnavailable},
		{"shutdown", &contractVerdict{passed: true, at: time.Now()}, false, true, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			s.readiness.checkSchemas = func(context.Context) error { return nil }
			s.readiness.inspectContracts = func(context.Context) error {
				t.Error("a probe must never run the contract inspection")
				return nil
			}
			if tc.verdict != nil {
				s.readiness.verdict.Store(tc.verdict)
			}
			s.maintenance.active.Store(tc.pause)
			if tc.stopped {
				s.Stop()
			}
			response := httptest.NewRecorder()
			s.ready(response, httptest.NewRequest(http.MethodGet, "http://localhost:8100/health/ready", nil))
			want := `"status":"unavailable"`
			if tc.status == http.StatusOK {
				want = `"status":"ready"`
			}
			if response.Code != tc.status || !strings.Contains(response.Body.String(), want) {
				t.Fatalf("ready = %d %s, want %d %s", response.Code, response.Body.String(), tc.status, want)
			}
		})
	}
}

func TestFeedFailureNeverEchoesTheCapabilityURL(t *testing.T) {
	t.Parallel()
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, err := range []error{store.ErrBusy, store.ErrNotFound, auth.ErrLimited, fmt.Errorf("lookup: %w", io.ErrUnexpectedEOF)} {
		const token = "SECRETcapabilitytoken0123456789abcdefghijk.ics"
		request := httptest.NewRequest(http.MethodGet, "http://localhost:8100/calendar/chores/"+token, nil)
		request.Header.Set("Accept", "text/html")
		response := httptest.NewRecorder()
		s.feedFailure(response, request, err)
		if strings.Contains(response.Body.String(), "SECRETcapability") || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("%v: feed failure echoed the capability URL or rendered HTML: %q", err, response.Body.String())
		}
	}
}

func TestFeedFailureKeepsTheEventCapActionable(t *testing.T) {
	t.Parallel()
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	request := httptest.NewRequest(http.MethodGet, "http://localhost:8100/calendar/chores/x.ics", nil)
	response := httptest.NewRecorder()
	s.feedFailure(response, request, store.Invalid{Message: "Höchstens 2000 Termine je Kalender; Zeitraum oder Bereich einschränken"})
	if response.Code != http.StatusUnprocessableEntity || response.Header().Get("Retry-After") != "" || !strings.Contains(response.Body.String(), "2000") {
		t.Fatal("the event cap must be a 422 instruction, not a retryable 503", response.Code, response.Body.String())
	}
}
