package web

import (
	"household/internal/audit"
	"household/internal/store"
	"household/internal/value"
	"net/http"
)

func (s *Server) dismissNotification(w http.ResponseWriter, r *http.Request) {
	if !value.ValidUUID(r.PathValue("id")) {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	id := identity(r)
	if _, err := audit.Exec(r.Context(), s.Pool, "UPDATE core.notifications SET dismissed_at=now() WHERE id=$1 AND user_id=$2 AND household_id=$3 AND dismissed_at IS NULL AND module_id IS DISTINCT FROM 'expenses'", r.PathValue("id"), id.UserID, id.HouseholdID); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/notifications", http.StatusSeeOther)
}
