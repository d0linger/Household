package web

import (
	"net/http"
	"strings"

	"household/internal/store"
)

// unknownPages answers GET and HEAD requests that no route serves with the
// application's not-found page. Everything else reaches the mux unchanged:
// a wrong method keeps its 405 and Allow header, other methods keep the
// plain 404, and the mux still sets r.Pattern for the request log.
func (s *Server) unknownPages(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			// An empty pattern also stands for a 405 or a redirect to the
			// cleaned path, so only the mux's own 404 becomes the page.
			if h, pattern := mux.Handler(r); pattern == "" {
				probe := &statusProbe{header: http.Header{}}
				h.ServeHTTP(probe, r)
				if probe.status == http.StatusNotFound {
					s.unknownPath(w, r)
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// unknownPath answers an address no route serves. The API answers JSON. A
// request without a session gets the public page directly, so probes such
// as /favicon.ico never pass through the sign-in page and its challenge
// cookie. So does a request outside the restore drain, an unknown address
// below an exempt path such as /assets/: resolving its session would read,
// and could renew, it in the database while a live restore waits only for
// the requests it counts. A session passes the usual checks and sees its own
// layout.
func (s *Server) unknownPath(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(s.cookieName()); err != nil || strings.HasPrefix(r.URL.Path, "/api/") || !admitted(r) {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	s.require(func(w http.ResponseWriter, r *http.Request) { s.fail(w, r, store.ErrNotFound) }).ServeHTTP(w, r)
}

// notFoundModule names the module a missing page belongs to, so the page
// can lead back to it. The template offers the link only for an enabled
// module of the signed-in navigation.
func notFoundModule(path string) string {
	rest, ok := strings.CutPrefix(path, "/m/")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

// statusProbe records the status of a mux-internal handler (not found,
// method not allowed or a redirect) and discards its body.
type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header { return p.header }

func (p *statusProbe) WriteHeader(status int) {
	if p.status == 0 {
		p.status = status
	}
}

func (p *statusProbe) Write(b []byte) (int, error) {
	p.WriteHeader(http.StatusOK)
	return len(b), nil
}
