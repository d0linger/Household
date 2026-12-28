package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"household/internal/audit"
	"household/internal/auth"
	"household/internal/backupplan"
	"household/internal/buildinfo"
	"household/internal/i18n"
	"household/internal/metrics"
	"household/internal/module"
	"household/internal/store"
	"household/internal/value"
)

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	raw := auth.RandomToken()
	http.SetCookie(w, s.cookie("household_login", raw, 600, time.Time{}))
	s.renderLogin(w, r, raw, "", "", "", http.StatusOK)
}

func (s *Server) renderLogin(w http.ResponseWriter, r *http.Request, binding, username, factor, message string, status int) {
	p := s.page(r, "Anmelden")
	p.View = "login"
	p.CSRF = s.Auth.CSRF(binding, "login")
	p.LoginName = username
	p.LoginFactor = factor
	p.Error = message
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Language", i18n.LanguageTag(requestLocale(r)))
		w.WriteHeader(status)
	}
	s.render(w, r, p)
}

// signInRefused answers every refused first sign-in step alike, whether
// the account is unknown, disabled or the password is wrong. The second
// step has its own message about the code.
const signInRefused = "Benutzername oder Passwort stimmt nicht."

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, store.Invalid{Message: "ungültiges Formular"})
		return
	}
	challenge, err := r.Cookie("household_login")
	if err != nil || len(challenge.Value) != 43 || !s.Auth.ValidCSRF(challenge.Value, "login", r.FormValue("csrf")) {
		s.fail(w, r, store.ErrForbidden)
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	password, code, factor := r.FormValue("password"), r.FormValue("code"), r.FormValue("factor")
	if len(username) > auth.MaxUsernameLength || len(password) > 72 || len(code) > 64 {
		s.renderLogin(w, r, challenge.Value, "", "", signInRefused, http.StatusUnauthorized)
		return
	}
	var raw string
	var id auth.Identity
	if factor == "" {
		raw, id, err = s.Auth.LoginBrowser(r.Context(), username, password, code, s.clientIP(r), r.UserAgent(), challenge.Value)
	} else {
		raw, id, err = s.Auth.FinishLoginFactor(r.Context(), challenge.Value, factor, code, s.clientIP(r), r.UserAgent())
	}
	var required auth.SecondFactorRequired
	switch {
	case errors.As(err, &required):
		http.SetCookie(w, s.cookie("household_login", challenge.Value, int(auth.LoginFactorTTL/time.Second), time.Time{}))
		s.renderLogin(w, r, challenge.Value, "", required.Token, "", http.StatusOK)
	case errors.Is(err, auth.ErrLimited):
		w.Header().Set("Retry-After", "900")
		metrics.Default.Inc("household_login_limited_total")
		s.renderLogin(w, r, challenge.Value, username, factor, err.Error(), http.StatusTooManyRequests)
	case errors.Is(err, auth.ErrCredentials):
		metrics.Default.Inc("household_login_failures_total")
		message := signInRefused
		if factor != "" {
			message = "Der Sicherheitscode ist ungültig oder wurde bereits verwendet."
		}
		s.renderLogin(w, r, challenge.Value, username, factor, message, http.StatusUnauthorized)
	case errors.Is(err, auth.ErrLoginChallenge):
		s.renderLogin(w, r, challenge.Value, "", "", "Anmeldebestätigung abgelaufen. Bitte melde dich erneut an.", http.StatusUnauthorized)
	case err != nil:
		s.fail(w, r, err)
	default:
		s.setCookie(w, raw, id)
		http.SetCookie(w, s.cookie("household_login", "", -1, time.Time{}))
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.Logout(r.Context(), identity(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, s.cookie(s.cookieName(), "", -1, time.Time{}))
	w.Header().Set("Clear-Site-Data", "\"cache\", \"storage\"")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
func (s *Server) passwordPage(w http.ResponseWriter, r *http.Request) {
	p := s.page(r, "Passwort ändern")
	p.View = "password"
	s.render(w, r, p)
}
func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	err := s.Auth.ChangePassword(r.Context(), identity(r), r.FormValue("current"), r.FormValue("next"), s.rejectBreachedPassword)
	if err == nil {
		http.SetCookie(w, s.cookie(s.cookieName(), "", -1, time.Time{}))
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	// A refused attempt keeps the form and shows the error at its field;
	// neither password is written back into the page.
	field, status, message := "", 0, ""
	var rejection auth.Rejection
	switch {
	case errors.Is(err, auth.ErrCredentials):
		field, status, message = "current", http.StatusUnauthorized, "Das aktuelle Passwort stimmt nicht."
	case errors.As(err, &rejection):
		field, status, message = "next", http.StatusUnprocessableEntity, string(rejection)
	}
	if status == 0 || strings.HasPrefix(r.URL.Path, "/api/") || acceptsJSON(r.Header.Values("Accept")) {
		s.fail(w, r, err)
		return
	}
	p := s.page(r, "Passwort ändern")
	p.View = "password"
	p.Error, p.Extra = message, field
	s.renderStatus(w, r, p, status)
}
func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	s.today(w, r)
}

func (s *Server) resolve(r *http.Request) (module.Descriptor, module.Entity, error) {
	m, ok := s.Store.Module(r.PathValue("module"))
	if !ok {
		return module.Descriptor{}, module.Entity{}, store.ErrNotFound
	}
	if _, ok = s.Store.State(m.ID); !ok {
		return m, module.Entity{}, store.ErrNotFound
	}
	e, ok := m.Entity(r.PathValue("entity"))
	if !ok {
		return m, e, store.ErrNotFound
	}
	return m, e, nil
}

func (s *Server) modulePage(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 0 || page > 2000 {
		page = 0
	}
	query := r.URL.Query().Get("q")
	if !value.ValidSearch(query) {
		s.fail(w, r, errInvalidSearch)
		return
	}
	rows, err := s.Store.List(r.Context(), identity(r), m, e, query, 50, page*50)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := s.page(r, m.Title)
	p.Module = m
	p.Entity = e
	if m.ID == "recipes" && e.ID == "recipes" {
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, store.String(row["id"]))
		}
		covers := s.recipeCovers(r.Context(), identity(r), ids)
		for _, row := range rows {
			row["cover"] = covers[store.String(row["id"])]
		}
	}
	p.Records = rows
	p.View = "module"
	p.Page = page
	p.Query = query
	p.Record = prefill(r, e)
	if identity(r).CanWrite() {
		p.References, err = s.references(r, e, p.Record)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if p.Timezone, err = s.entityTimezone(r, e); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.render(w, r, p)
}
func (s *Server) detailPage(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	record, err := s.Store.Get(r.Context(), identity(r), m, e, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := s.page(r, m.Title)
	p.Module = m
	p.Entity = e
	p.Record = record
	p.View = "detail"
	p.Related, err = s.related(r, m, e, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.References, err = s.references(r, e, p.Record)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.Timezone, err = s.entityTimezone(r, e); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, p)
}

func (s *Server) mutation(w http.ResponseWriter, r *http.Request) (store.Mutation, string, error) {
	var in store.Mutation
	key := r.Header.Get("Idempotency-Key")
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := readJSON(w, r, &in); err != nil {
			return in, key, err
		}
	} else {
		in.Data = map[string]json.RawMessage{}
		in.TargetGenerations = map[string]int64{}
		in.Version, _ = strconv.ParseInt(r.FormValue("version"), 10, 64)
		in.Generation, _ = strconv.ParseInt(r.FormValue("generation"), 10, 64)
		key = r.FormValue("idempotency_key")
		for name, values := range r.Form {
			if name == "csrf" || name == "version" || name == "generation" || name == "idempotency_key" {
				continue
			}
			if len(values) != 1 {
				return in, key, store.Invalid{Message: "mehrfaches Formularfeld"}
			}
			if target, ok := strings.CutPrefix(name, "target_generation_"); ok {
				generation, err := strconv.ParseInt(values[0], 10, 64)
				if err != nil {
					return in, key, store.Invalid{Message: "ungültiger Modulstand"}
				}
				for _, needed := range store.ActionTargets(r.PathValue("module"), r.PathValue("entity"), r.PathValue("action")) {
					if needed == target {
						in.TargetGenerations[target] = generation
					}
				}
				continue
			}
			raw, err := json.Marshal(values[0])
			if err != nil {
				return in, key, err
			}
			in.Data[name] = raw
		}
	}
	return in, key, nil
}
func (s *Server) listRecords(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if !value.ValidSearch(r.URL.Query().Get("q")) {
		s.fail(w, r, errInvalidSearch)
		return
	}
	rows, err := s.Store.List(r.Context(), identity(r), m, e, r.URL.Query().Get("q"), 100, offset)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"records": rows, "offset": offset, "has_more": len(rows) == 100})
}
func (s *Server) getRecord(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	record, err := s.Store.Get(r.Context(), identity(r), m, e, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, record)
}
func (s *Server) createRecord(w http.ResponseWriter, r *http.Request) { s.writeRecord(w, r, "") }
func (s *Server) updateRecord(w http.ResponseWriter, r *http.Request) {
	s.writeRecord(w, r, r.PathValue("id"))
}
func (s *Server) writeRecord(w http.ResponseWriter, r *http.Request, rid string) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, key, err := s.mutation(w, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	record, err := s.Store.Write(r.Context(), identity(r), m, e, rid, key, trace(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		http.Redirect(w, r, "/m/"+m.ID+"/"+e.ID, http.StatusSeeOther)
		return
	}
	writeJSON(w, 200, record)
}
func (s *Server) deleteRecord(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, _, err := s.mutation(w, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err = s.Store.Delete(r.Context(), identity(r), m, e, r.PathValue("id"), in.Version, in.Generation, trace(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"deleted": true})
}
func (s *Server) actionRecord(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, key, err := s.mutation(w, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	record, err := s.Store.Action(r.Context(), identity(r), m, e, r.PathValue("id"), r.PathValue("action"), key, trace(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, record)
}

func (s *Server) references(r *http.Request, e module.Entity, selected store.Record) (map[string][]store.Record, error) {
	out := map[string][]store.Record{}
	for _, f := range e.Fields {
		if f.Reference == "" {
			continue
		}
		parts := strings.Split(f.Reference, "/")
		if len(parts) != 2 {
			continue
		}
		if parts[0] == "core" {
			if parts[1] == "memberships" {
				rows, err := s.Pool.Query(r.Context(), `SELECT m.id,u.display_name||CASE WHEN m.inactive_at IS NOT NULL OR u.disabled_at IS NOT NULL THEN ' (nicht mehr aktiv)' ELSE '' END
				 FROM core.memberships m JOIN core.users u ON u.id=m.user_id WHERE m.household_id=$1
				 AND ((m.inactive_at IS NULL AND u.disabled_at IS NULL) OR m.id=nullif($2,'')::uuid)
				 ORDER BY (m.id=nullif($2,'')::uuid) DESC NULLS LAST,u.display_name,m.id LIMIT 100`, identity(r).HouseholdID, store.String(selected[f.Name]))
				if err != nil {
					return nil, err
				}
				list := []store.Record{}
				for rows.Next() {
					var id, name string
					if err = rows.Scan(&id, &name); err != nil {
						rows.Close()
						return nil, err
					}
					list = append(list, store.Record{"id": id, "label": name})
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return nil, err
				}
				out[f.Name] = list
			}
			continue
		}
		m, ok := s.Store.Module(parts[0])
		if !ok {
			continue
		}
		if _, enabled := s.Store.State(m.ID); !enabled {
			continue
		}
		target, ok := m.Entity(parts[1])
		if !ok {
			continue
		}
		var records []store.Record
		var err error
		financialTarget := m.ID == "expenses" && (target.ID == "entries" || target.ID == "entry_lines")
		if financialTarget {
			records, err = s.Store.FinancialReferences(r.Context(), identity(r), target.ID, store.String(selected[f.Name]))
		} else {
			records, err = s.Store.List(r.Context(), identity(r), m, target, "", 100, 0)
		}
		if err != nil {
			return nil, err
		}
		// Editing a record must retain its parent even beyond the first page.
		selectedID := store.String(selected[f.Name])
		found := false
		for _, record := range records {
			found = found || store.String(record["id"]) == selectedID
		}
		if selectedID != "" && !found && value.ValidUUID(selectedID) && !financialTarget {
			record, getErr := s.Store.Get(r.Context(), identity(r), m, target, selectedID)
			if getErr == nil {
				records = append(records, record)
			} else if !errors.Is(getErr, store.ErrNotFound) {
				return nil, getErr
			}
		}
		for _, record := range records {
			label := store.String(record[target.Primary])
			if m.ID == "shopping" && target.ID == "products" {
				label = shoppingProductLabel(record)
			}
			if label == "" {
				label = target.Title + " · " + store.String(record["id"])[:8]
			}
			record["label"] = label
		}
		out[f.Name] = records
	}
	return out, nil
}
func (s *Server) referencesAPI(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !value.ValidSearch(r.URL.Query().Get("q")) {
		s.fail(w, r, errInvalidSearch)
		return
	}
	records, err := s.Store.List(r.Context(), identity(r), m, e, r.URL.Query().Get("q"), 100, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, record := range records {
		record["label"] = record[e.Primary]
		if m.ID == "shopping" && e.ID == "products" {
			record["label"] = shoppingProductLabel(record)
		}
	}
	writeJSON(w, 200, records)
}
func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"user": identity(r), "modules": localizedModules(requestLocale(r), orderedModules(s.Store.Modules, requestModuleOrder(r))), "states": s.Store.States(), "csrf": r.Context().Value(csrfKey), "version": buildinfo.Release(), "locale": requestLocale(r)})
}
func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	p := s.page(r, "Einstellungen")
	p.View = "settings"
	if r.URL.Path == "/settings/modules" {
		p.Title, p.View = "Module", "modules"
	}
	s.render(w, r, p)
}
func (s *Server) setModule(w http.ResponseWriter, r *http.Request) {
	version, _ := strconv.ParseInt(r.FormValue("version"), 10, 64)
	if err := s.Store.SetModule(r.Context(), identity(r), r.PathValue("module"), r.FormValue("enabled") == "true", version, trace(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/modules", http.StatusSeeOther)
}
func (s *Server) preferences(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Theme       *string   `json:"theme"`
		Offline     *bool     `json:"offline"`
		Locale      *string   `json:"locale"`
		ModuleOrder *[]string `json:"module_order"`
	}
	if err := readJSON(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Theme == nil && in.Offline == nil && in.Locale == nil && in.ModuleOrder == nil {
		s.fail(w, r, store.Invalid{Message: "Keine Einstellung ausgewählt"})
		return
	}
	if in.Theme != nil {
		switch *in.Theme {
		case "system", "light", "dark", "pink-system", "pink-light", "pink-dark":
		default:
			s.fail(w, r, store.Invalid{Message: "ungültige Darstellung"})
			return
		}
	}
	if in.Locale != nil && !validLocale(*in.Locale) {
		s.fail(w, r, store.Invalid{Message: "Ungültige Sprache"})
		return
	}
	if in.ModuleOrder != nil && !validModuleOrder(*in.ModuleOrder, s.Store.Modules) {
		s.fail(w, r, store.Invalid{Message: "Ungültige Modulreihenfolge"})
		return
	}
	id := identity(r)
	tx, err := audit.Begin(r.Context(), s.Pool)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(ctx)
	}()
	var savedOrder []string
	err = tx.QueryRow(r.Context(), `INSERT INTO core.user_preferences(household_id,user_id,theme,offline_storage_enabled,locale,module_order)
 VALUES($1,$2,coalesce($3::text,'system'),coalesce($4::boolean,false),$5::text,coalesce($6::text[],'{}'::text[]))
 ON CONFLICT(household_id,user_id) DO UPDATE SET theme=coalesce($3::text,core.user_preferences.theme),
 offline_storage_enabled=coalesce($4::boolean,core.user_preferences.offline_storage_enabled),
 locale=coalesce($5::text,core.user_preferences.locale),
 module_order=coalesce($6::text[],core.user_preferences.module_order),updated_at=now()
 RETURNING module_order`, id.HouseholdID, id.UserID, in.Theme, in.Offline, in.Locale, in.ModuleOrder).Scan(&savedOrder)
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Locale != nil {
		s.localeCookie(w, *in.Locale)
	}
	writeJSON(w, 200, map[string]any{"saved": true, "module_order": savedOrder,
		"effective_module_order": moduleIDs(orderedModules(s.Store.Modules, savedOrder))})
}

func (s *Server) searchRows(r *http.Request) ([]store.Record, error) {
	return s.Store.Search(r.Context(), identity(r), r.URL.Query().Get("q"))
}
func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	rows, err := s.searchRows(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := s.page(r, "Suche")
	p.View = "search"
	p.Query = r.URL.Query().Get("q")
	// Show the module's localized name instead of its technical key.
	locale := requestLocale(r)
	for _, row := range rows {
		if id, ok := row["module"].(string); ok {
			if descriptor, found := s.Store.Module(id); found {
				row["module"] = i18n.Text(locale, descriptor.Short)
				// Name the collection as well, so a list, an item and a product with similar titles differ (F-N24).
				if kind, ok := row["entity"].(string); ok {
					if entity, found := descriptor.Entity(kind); found {
						row["type"] = i18n.Text(locale, entity.Title)
					}
				}
			}
		}
	}
	p.Records = rows
	s.render(w, r, p)
}
func (s *Server) searchAPI(w http.ResponseWriter, r *http.Request) {
	rows, err := s.searchRows(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, rows)
}
func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	p := s.page(r, "Mitteilungen")
	p.View = "notifications"
	records, err := s.notificationRecords(r.Context(), identity(r), requestLocale(r), 100)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Records = records
	s.render(w, r, p)
}
func (s *Server) notificationRecords(ctx context.Context, id auth.Identity, locale string, limit int) ([]store.Record, error) {
	if limit < 1 || limit > 100 {
		limit = 100
	}
	records := []store.Record{}
	// Finance currently publishes no generic notices. Untyped historical rows
	// have no complete recipient/source proof and cannot disclose a private title.
	// Apply the display limit after authority checks so withdrawn Shopping
	// notices cannot crowd valid notices out of the bounded candidate window.
	rows, err := s.Pool.Query(ctx, "SELECT id,title,coalesce(target_path,''),read_at IS NOT NULL,kind FROM core.notifications n WHERE user_id=$1 AND household_id=$2 AND dismissed_at IS NULL AND module_id IS DISTINCT FROM 'expenses' AND (module_id IS NULL OR EXISTS(SELECT 1 FROM core.module_states m WHERE m.household_id=n.household_id AND m.module_id=n.module_id AND m.state='enabled')) ORDER BY created_at DESC LIMIT 100", id.UserID, id.HouseholdID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type candidate struct {
		id, title, target, kind string
		read                    bool
	}
	var candidates []candidate
	for rows.Next() {
		var id, title, target, kind string
		var read bool
		if err = rows.Scan(&id, &title, &target, &read, &kind); err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate{id, title, target, kind, read})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Release the cursor before per-notice authority queries, including with a
	// single-connection pool. New Shopping targets are rebuilt from current state.
	rows.Close()
	for _, notice := range candidates {
		if strings.HasPrefix(notice.kind, "security_") {
			notice.title = securityNoticeTitle(locale, notice.kind)
			notice.target = "/settings/security"
		}
		if strings.HasPrefix(notice.kind, "backup_") {
			// Operational notices belong to administrators only.
			if id.Role != "admin" {
				continue
			}
			notice.title = backupNoticeTitle(locale, notice.kind, notice.title)
			notice.target = "/settings/backup"
		}
		if notice.kind == "shopping_list_changed_v1" {
			projection, projectionErr := s.Store.ShoppingNotificationProjection(ctx, id, notice.id)
			if errors.Is(projectionErr, store.ErrNotFound) || errors.Is(projectionErr, store.ErrForbidden) || errors.Is(projectionErr, store.ErrConflict) {
				continue
			}
			if projectionErr != nil {
				return nil, projectionErr
			}
			notice.id, notice.title, notice.target = projection.ID, projection.Title, projection.TargetPath
		}
		records = append(records, store.Record{"id": notice.id, "title": notice.title, "url": notice.target, "read": notice.read})
		if len(records) == limit {
			break
		}
	}
	return records, nil
}
func (s *Server) readNotification(w http.ResponseWriter, r *http.Request) {
	if !value.ValidUUID(r.PathValue("id")) {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	id := identity(r)
	_, err := audit.Exec(r.Context(), s.Pool, "UPDATE core.notifications SET read_at=coalesce(read_at,now()) WHERE id=$1 AND user_id=$2 AND household_id=$3 AND module_id IS DISTINCT FROM 'expenses'", r.PathValue("id"), id.UserID, id.HouseholdID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/notifications", http.StatusSeeOther)
}

// purgeBackupReference reports whether reference can name a verified backup
// run: its UUID or its full snapshot ID, the two forms the owner purge
// command matches. Anything else could never authorize a purge.
func purgeBackupReference(reference string) bool {
	return value.ValidUUID(reference) || backupplan.ValidSnapshot(reference)
}

func (s *Server) requestPurge(w http.ResponseWriter, r *http.Request) {
	id := identity(r)
	mid := r.PathValue("module")
	if id.Role != "admin" {
		s.fail(w, r, store.ErrForbidden)
		return
	}
	if !id.Recent() {
		s.fail(w, r, auth.ErrRecent)
		return
	}
	if _, ok := s.Store.Module(mid); !ok {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	// Run IDs and snapshot IDs are stored in lower case; pasted IDs may carry
	// surrounding whitespace or upper case.
	reference := strings.ToLower(strings.TrimSpace(r.FormValue("backup_reference")))
	if r.FormValue("confirm") != mid || !purgeBackupReference(reference) {
		s.fail(w, r, store.Invalid{Message: "Modulkennung und geprüften Wiederherstellungspunkt angeben"})
		return
	}
	states := s.Store.States()
	if states[mid].State != "disabled" {
		s.fail(w, r, store.ErrConflict)
		return
	}
	tx, err := audit.Begin(r.Context(), s.Pool)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer rollbackRequest(r, tx)
	// Freshness is rechecked under the session lock: the identity was loaded
	// before the transaction began.
	if err = auth.LockRecentSession(r.Context(), tx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	_, err = tx.Exec(r.Context(), "INSERT INTO core.module_purge_requests(household_id,module_id,expected_generation,requested_by,backup_reference) VALUES($1,$2,$3,$4,$5)", id.HouseholdID, mid, states[mid].Generation, id.UserID, reference)
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := s.page(r, "Löschung angefordert")
	p.View = "message"
	p.Success = "Wartungsanforderung gespeichert. Der Betreiber führt die geprüfte Löschung mit dem Wartungsbefehl aus."
	s.render(w, r, p)
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("module") == "pantry" {
		s.pantryStock(w, r)
		return
	}
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, ok := s.Store.Module(r.PathValue("module"))
	if !ok {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	if _, ok = s.Store.State(m.ID); !ok {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	result := map[string]any{}
	switch m.ID {
	case "expenses":
		months, err := s.Store.ExpenseReport(r.Context(), identity(r))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		result["months"] = months
	// Meters has no legacy summary: consecutive device readings cannot be
	// subtracted across registers, measurement kinds or device periods. The
	// Energy workspace computes consumption per register from its intervals.
	case "fuel":
		rows, err := s.Pool.Query(r.Context(), `SELECT f.id,f.vehicle_id,f.odometer_series_id,f.occurred_on,f.odometer::text,f.quantity::text,f.full_tank,f.previous_fill_missing,f.fuel_type,f.total_minor,v.name,s.reason,s.started_on FROM fuel.fillups f JOIN fuel.vehicles v ON v.household_id=f.household_id AND v.id=f.vehicle_id JOIN fuel.odometer_series s ON s.household_id=f.household_id AND s.id=f.odometer_series_id WHERE f.household_id=$1 ORDER BY f.vehicle_id,f.odometer_series_id,f.occurred_on,f.odometer,f.id LIMIT $2`, identity(r).HouseholdID, store.ReportHistoryLimit+1)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		defer rows.Close()
		list := []store.Record{}
		for rows.Next() {
			if len(list) == store.ReportHistoryLimit {
				s.fail(w, r, store.Invalid{Message: "Diese Auswertung unterstützt höchstens 10.000 Tankvorgänge. Es werden keine unvollständigen Ergebnisse angezeigt; für den vollständigen Datenbestand die Betreiber-Sicherung verwenden."})
				return
			}
			var rid, vehicle, series, odo, quantity, ft, vehicleName, reason string
			var day, seriesStart time.Time
			var full, missing bool
			var amount int64
			if err = rows.Scan(&rid, &vehicle, &series, &day, &odo, &quantity, &full, &missing, &ft, &amount, &vehicleName, &reason, &seriesStart); err != nil {
				s.fail(w, r, err)
				return
			}
			list = append(list, store.Record{"id": rid, "vehicle": vehicle, "series": series, "vehicle_name": vehicleName, "series_label": reason + " · " + seriesStart.Format("02.01.2006"), "date": day.Format("2006-01-02"), "odometer": odo, "quantity": quantity, "full": full, "missing": missing, "fuel_type": ft, "total_minor": amount})
		}
		if err = rows.Err(); err != nil {
			s.fail(w, r, err)
			return
		}
		result["fillups"] = list
		result["consumption"] = store.FuelConsumption(list)
	default:
		result["message"] = "Keine aggregierte Auswertung für dieses Modul"
	}
	writeJSON(w, 200, result)
}
