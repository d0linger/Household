package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"household/internal/modules"
	"household/internal/store"
)

func TestChoreClosedJSONRejectsAmbiguousAndOversizedCommands(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid", `{"generation":1,"version":0,"name":"Küche","position":0,"archived":false}`, true},
		{"duplicate", `{"generation":1,"version":0,"name":"A","name":"B"}`, false},
		{"case", `{"generation":1,"version":0,"Name":"A"}`, false},
		{"unknown", `{"generation":1,"version":0,"sql":"DELETE"}`, false},
		{"missing-generation", `{"version":0,"name":"A"}`, false},
		{"null-version", `{"generation":1,"version":null,"name":"A"}`, false},
		{"trailing", `{"generation":1,"version":0} {}`, false},
		{"oversize", `{"generation":1,"version":0,"name":"` + strings.Repeat("a", 64<<10) + `"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/v1/chores/areas", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			var command store.ChoreAreaInput
			err := readChoreJSON(httptest.NewRecorder(), request, &command)
			if (err == nil) != tc.valid {
				t.Fatal("closed JSON result", err)
			}
		})
	}
}

func TestChoreRoutesPreserveCalendarSecretInPatternOnly(t *testing.T) {
	s := &Server{}
	mux := http.NewServeMux()
	s.registerChoreRoutes(mux)
	for _, tc := range []struct{ method, path, pattern string }{{"GET", "/calendar/chores/private.ics", "GET /calendar/chores/{token}"}, {"GET", "/api/v1/chores/series/abc", "GET /api/v1/chores/series/{id}"}, {"POST", "/api/v1/chores/series/preview", "POST /api/v1/chores/series/preview"}, {"GET", "/m/chores/workspace/series/new", "GET /m/chores/workspace/series/{id}"}} {
		_, pattern := mux.Handler(httptest.NewRequest(tc.method, tc.path, nil))
		if pattern != tc.pattern {
			t.Fatalf("route %s resolved as %s", tc.path, pattern)
		}
	}
}

// A chores feed URL is a capability. Whatever answers it, a calendar or a
// refusal, must not be indexed or archived, like the meal plan feed.
func TestChoreCalendarIsNeverIndexed(t *testing.T) {
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: store.New(nil, modules.Registry())}
	const robots = "noindex, nofollow, noarchive"
	for _, token := range []string{strings.Repeat("a", 43) + ".ics", "short.ics"} {
		request := httptest.NewRequest(http.MethodGet, "/calendar/chores/"+token, nil)
		request.SetPathValue("token", token)
		response := httptest.NewRecorder()
		s.choreCalendarFeed(response, request)
		if response.Code != http.StatusNotFound || response.Header().Get("X-Robots-Tag") != robots {
			t.Errorf("feed %s: status %d, X-Robots-Tag %q", token, response.Code, response.Header().Get("X-Robots-Tag"))
		}
	}
	response := httptest.NewRecorder()
	s.writeChoreCalendar(response, httptest.NewRequest(http.MethodGet, "/m/chores/calendar.ics", nil), nil, true)
	if response.Code != http.StatusOK || response.Header().Get("X-Robots-Tag") != robots {
		t.Errorf("calendar download: status %d, X-Robots-Tag %q", response.Code, response.Header().Get("X-Robots-Tag"))
	}
}
