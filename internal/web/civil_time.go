package web

import (
	"net/http"
	"slices"

	"household/internal/module"
)

// entityTimezone returns the household time zone for entity forms with date-time
// fields. The browser shows and reads those values as household wall-clock time;
// entities without such fields skip the lookup.
func (s *Server) entityTimezone(r *http.Request, e module.Entity) (string, error) {
	if !slices.ContainsFunc(e.Fields, func(f module.Field) bool { return f.Kind == "time" }) {
		return "", nil
	}
	return s.Store.HouseholdTimezone(r.Context(), identity(r).HouseholdID)
}
