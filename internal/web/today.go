package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"household/internal/i18n"
	"household/internal/store"
	"household/internal/value"
)

type todayItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Meta  string `json:"meta,omitempty"`
	Image string `json:"image,omitempty"`
	Minor string `json:"minor,omitempty"`
	Read  bool   `json:"read,omitempty"`
	// Overdue marks an open task due before the household day; the meta names the date.
	Overdue bool `json:"overdue,omitempty"`
	// Open tasks only: the facts a direct completion on Today needs (decision 1).
	// Pointers keep a zero count and an unmet prerequisite in the JSON.
	Version          *int64 `json:"version,omitempty"`
	RequiredOpen     *int64 `json:"required_open,omitempty"`
	PrerequisitesMet *bool  `json:"prerequisites_met,omitempty"`
}

type todaySection struct {
	Title string      `json:"title,omitempty"`
	URL   string      `json:"url,omitempty"`
	State string      `json:"state"`
	Items []todayItem `json:"items"`
	More  bool        `json:"more"`
	// Generation is the chores data generation that completions of open tasks must carry.
	Generation int64 `json:"generation,omitempty"`
}

type todayResponse struct {
	// User and Household name the account the answer is for, so a page loaded for another account notices a sign-in
	// elsewhere on the device and shows or sends nothing of its own account's state.
	User          string       `json:"user"`
	Household     string       `json:"household"`
	Day           string       `json:"day"`
	Timezone      string       `json:"timezone"`
	Notifications todaySection `json:"notifications"`
	Cooking       todaySection `json:"cooking"`
	Meals         todaySection `json:"meals"`
	Completed     todaySection `json:"completed"`
	Shopping      todaySection `json:"shopping"`
	Finances      todaySection `json:"finances"`
	Tasks         todaySection `json:"tasks"`
}

func (s *Server) today(w http.ResponseWriter, r *http.Request) {
	p := s.page(r, "Heute")
	p.View = "today"
	s.render(w, r, p)
}

func newTodaySection(state string) todaySection {
	return todaySection{State: state, Items: []todayItem{}}
}

// todayAPI is a read-only, network-only overview. Each independently bounded
// section may fail without hiding the other sections or retaining old values.
func (s *Server) todayAPI(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	w.Header().Set("Cache-Control", "private, no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	id, locale := identity(r), requestLocale(r)
	out := todayResponse{User: id.UserID, Household: id.HouseholdID, Notifications: newTodaySection("error"), Cooking: newTodaySection("disabled"), Meals: newTodaySection("disabled"), Tasks: newTodaySection("disabled")}
	clock, stopClock := context.WithTimeout(ctx, 2*time.Second)
	err := s.Store.Pool.QueryRow(clock, `SELECT timezone,(CURRENT_TIMESTAMP AT TIME ZONE timezone)::date::text FROM core.households WHERE id=$1`, id.HouseholdID).Scan(&out.Timezone, &out.Day)
	stopClock()
	if err != nil {
		out.Day, out.Timezone = "", ""
	}
	noticesCtx, stopNotices := context.WithTimeout(ctx, 2*time.Second)
	notices, err := s.notificationRecords(noticesCtx, id, locale, 7)
	stopNotices()
	if err == nil {
		out.Notifications = todayNotices(notices)
	}
	out.Completed, out.Shopping, out.Finances = newTodaySection("disabled"), newTodaySection("disabled"), newTodaySection("disabled")
	if _, enabled := s.Store.State("shopping"); enabled {
		sectionCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		out.Shopping = s.todayShopping(sectionCtx, id, locale)
		stop()
	}
	if _, enabled := s.Store.State("expenses"); enabled {
		sectionCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		out.Finances = s.todayFinances(sectionCtx, id, locale, "")
		stop()
	}
	if _, enabled := s.Store.State("chores"); enabled {
		out.Completed.State = "error"
		if out.Day != "" {
			sectionCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			completed, readErr := s.Store.TodayCompletedTasks(sectionCtx, id, out.Day)
			stop()
			if readErr == nil {
				out.Completed = todayTasks(completed, locale)
				for i := range out.Completed.Items {
					out.Completed.Items[i].Meta = i18n.Text(locale, "Erledigt")
					out.Completed.Items[i].Overdue = false
					out.Completed.Items[i].Read = true
				}
			}
		}
		out.Tasks.State = "error"
		sectionCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		tasks, readErr := s.Store.ChoreTasks(sectionCtx, id, store.ChoreQuery{Scope: "mine", State: "open", Limit: 6})
		stop()
		if readErr == nil {
			out.Tasks = todayTasks(tasks, locale)
			withCompletionFacts(&out.Tasks, tasks, id.MembershipID)
		}
	}
	if _, enabled := s.Store.State("recipes"); enabled {
		out.Cooking.State = "error"
		sectionCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		sessions, readErr := s.Store.CookingSessions(sectionCtx, id)
		stop()
		if readErr == nil {
			out.Cooking = todayCooking(sessions)
		}
	}
	if _, enabled := s.Store.State("mealplan"); enabled {
		out.Meals.State = "error"
		if out.Day != "" {
			sectionCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			meals, readErr := s.Store.TodayMeals(sectionCtx, id, out.Day, 7)
			if readErr == nil {
				out.Meals = todayMeals(meals, out.Day, locale)
				recipes := make([]string, 0, len(meals))
				for _, meal := range meals {
					if meal.RecipeID != "" {
						recipes = append(recipes, meal.RecipeID)
					}
				}
				covers := s.recipeCovers(sectionCtx, id, recipes)
				for i := range out.Meals.Items {
					for _, meal := range meals {
						if out.Meals.Items[i].ID == meal.ID {
							out.Meals.Items[i].Image = covers[meal.RecipeID]
							break
						}
					}
				}
			}
			stop()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func todaySafeURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.Contains(raw, "\\") || strings.ContainsFunc(raw, unicode.IsControl) || parsed.Host != "" || parsed.Scheme != "" {
		return "/notifications"
	}
	return raw
}

func todayNotices(records []store.Record) todaySection {
	out := newTodaySection("ready")
	for _, record := range records {
		if len(out.Items) == 6 {
			out.More = true
			break
		}
		read, _ := record["read"].(bool)
		out.Items = append(out.Items, todayItem{ID: store.String(record["id"]), Title: store.String(record["title"]), URL: todaySafeURL(store.String(record["url"])), Read: read})
	}
	return out
}

func todayCooking(records []store.Record) todaySection {
	out := newTodaySection("ready")
	for _, record := range records {
		id := store.String(record["id"])
		if !value.ValidUUID(id) {
			continue
		}
		if len(out.Items) == 3 {
			out.More = true
			break
		}
		out.Items = append(out.Items, todayItem{ID: id, Title: store.String(record["title"]), URL: "/m/recipes/cooking/" + id})
	}
	return out
}

func todayMeals(meals []store.PlanningTodayMeal, day, locale string) todaySection {
	out := newTodaySection("ready")
	for _, meal := range meals {
		if !value.ValidUUID(meal.ID) || !value.ValidUUID(meal.PlanID) {
			continue
		}
		if len(out.Items) == 6 {
			out.More = true
			break
		}
		slot := map[string]string{"breakfast": "Frühstück", "lunch": "Mittagessen", "dinner": "Abendessen", "snack": "Zwischenmahlzeit"}[meal.Slot]
		meta := i18n.Text(locale, slot)
		if meal.Status == "cooked" {
			meta += " · " + i18n.Text(locale, "Gekocht")
		}
		query := url.Values{"week": {day}, "meal": {meal.ID}}
		out.Items = append(out.Items, todayItem{ID: meal.ID, Title: meal.Title, URL: "/m/mealplan/workspace/" + meal.PlanID + "?" + query.Encode(), Meta: meta})
	}
	return out
}

func todayTasks(data store.Record, locale string) todaySection {
	out := newTodaySection("ready")
	items, ok := data["items"].([]store.Record)
	location, err := time.LoadLocation(store.String(data["timezone"]))
	if !ok || err != nil {
		return newTodaySection("error")
	}
	for _, task := range items {
		occurrence, ok := task["occurrence"].(map[string]any)
		if !ok {
			continue
		}
		id := store.String(occurrence["id"])
		due, err := time.Parse(time.RFC3339Nano, store.String(occurrence["due_at"]))
		if !value.ValidUUID(id) || err != nil {
			continue
		}
		if len(out.Items) == 6 {
			out.More = true
			break
		}
		meta := i18n.Text(locale, "Heute fällig")
		localDue := due.In(location)
		overdue := localDue.Format(time.DateOnly) < store.String(data["today"])
		if overdue {
			layout := "02.01.2006"
			if i18n.Normalize(locale) == "en" {
				layout = "2 Jan 2006"
			}
			meta = i18n.Text(locale, "Überfällig") + " · " + localDue.Format(layout)
		}
		if ready, ok := task["prerequisites_met"].(bool); ok && !ready {
			meta += " · " + i18n.Text(locale, "Voraussetzung offen")
		}
		out.Items = append(out.Items, todayItem{ID: id, Title: store.String(task["title"]), URL: "/m/chores/workspace/work/" + id, Meta: meta, Overdue: overdue})
	}
	out.More = out.More || store.String(data["next_cursor"]) != ""
	return out
}

// withCompletionFacts adds version, open required checklist items and the
// prerequisite state to each open task, so Today can offer a direct completion
// only where the work view would accept one. Missing facts stay absent, which
// the client treats as "not completable". Tasks the completion would refuse for
// other reasons (archived series, an occurrence due after its series was
// paused, a live claim by another member) get no version, so Today links them
// to the work view instead. Like the completion, a pause holds only occurrences
// due after it; an unreadable time counts as held.
func withCompletionFacts(section *todaySection, data store.Record, membership string) {
	if section.State != "ready" {
		return
	}
	if generation, ok := todayInteger(data["generation"]); ok {
		section.Generation = generation
	}
	facts := map[string]store.Record{}
	items, _ := data["items"].([]store.Record)
	for _, task := range items {
		if occurrence, ok := task["occurrence"].(map[string]any); ok {
			facts[store.String(occurrence["id"])] = task
		}
	}
	for i := range section.Items {
		task, ok := facts[section.Items[i].ID]
		if !ok {
			continue
		}
		occurrence, _ := task["occurrence"].(map[string]any)
		detail, _ := task["detail"].(map[string]any)
		active, _ := task["series_active"].(bool)
		paused, _ := task["series_paused"].(bool)
		claimed, _ := task["claim_active"].(bool)
		if paused {
			due, dueErr := time.Parse(time.RFC3339Nano, store.String(occurrence["due_at"]))
			pausedAt, pausedErr := time.Parse(time.RFC3339Nano, store.String(task["paused_at"]))
			paused = dueErr != nil || pausedErr != nil || due.After(pausedAt)
		}
		if !active || paused || claimed && store.String(detail["claimed_by"]) != membership {
			continue
		}
		if version, ok := todayInteger(occurrence["version"]); ok {
			section.Items[i].Version = &version
		}
		if open, ok := todayInteger(task["required_remaining"]); ok {
			section.Items[i].RequiredOpen = &open
		}
		if met, ok := task["prerequisites_met"].(bool); ok {
			section.Items[i].PrerequisitesMet = &met
		}
	}
}

// todayInteger accepts the whole numbers JSON decoding yields.
func todayInteger(value any) (int64, bool) {
	switch number := value.(type) {
	case int64:
		return number, true
	case int:
		return int64(number), true
	case float64:
		if number != float64(int64(number)) {
			return 0, false
		}
		return int64(number), true
	case json.Number:
		parsed, err := number.Int64()
		return parsed, err == nil
	}
	return 0, false
}
