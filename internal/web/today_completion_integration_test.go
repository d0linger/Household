//go:build integration

package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"household/internal/chores"
	"household/internal/store"
	"household/internal/value"
)

// Today carries exactly the facts a direct completion needs (decision 1): the
// chores generation, the occurrence version, open required checklist items and
// the prerequisite state. Completed tasks carry none of them, and the facts are
// enough for the work API to accept the completion.
func TestTodayOpenTasksCarryCompletionFacts(t *testing.T) {
	f := newIntegrationFixture(t)
	state := f.app.Store.States()["chores"]
	if state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "chores", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		state = f.app.Store.States()["chores"]
	}
	var day string
	if err := f.owner.QueryRow(f.ctx, `SELECT (clock_timestamp() AT TIME ZONE 'Europe/Vienna')::date::text`).Scan(&day); err != nil {
		t.Fatal(err)
	}
	in := store.ChoreSeriesInput{ChoreCommand: store.ChoreCommand{Generation: state.Generation}, Title: "Today completion facts", Schedule: chores.Schedule{Kind: "once", StartsOn: day, Timezone: "Europe/Vienna"}, AssignmentKind: "fixed", AssigneeID: f.identity.MembershipID}
	preview, err := f.app.Store.PreviewChoreSeries(f.ctx, f.identity, in)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := json.Marshal(preview["normalized"])
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(normalized, &in); err != nil {
		t.Fatal(err)
	}
	if _, err = f.app.Store.SaveChoreSeries(f.ctx, f.identity, value.UUID(), value.UUID(), in); err != nil {
		t.Fatal(err)
	}
	type item struct {
		ID               string `json:"id"`
		Title            string `json:"title"`
		Version          *int64 `json:"version"`
		RequiredOpen     *int64 `json:"required_open"`
		PrerequisitesMet *bool  `json:"prerequisites_met"`
	}
	type section struct {
		State      string `json:"state"`
		Generation int64  `json:"generation"`
		Items      []item `json:"items"`
	}
	read := func() (tasks, completed section) {
		t.Helper()
		response, raw, err := f.request(http.MethodGet, "/api/v1/core/today", f.token, "", "", nil, map[string]string{"Accept": "application/json"})
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("today: %v %s", err, raw)
		}
		var body struct{ Tasks, Completed section }
		if err = json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		return body.Tasks, body.Completed
	}
	tasks, _ := read()
	var open *item
	for i := range tasks.Items {
		if tasks.Items[i].Title == "Today completion facts" {
			open = &tasks.Items[i]
		}
	}
	if tasks.State != "ready" || tasks.Generation != state.Generation || open == nil {
		t.Fatalf("open task missing or section without generation: %+v", tasks)
	}
	if open.Version == nil || open.RequiredOpen == nil || *open.RequiredOpen != 0 || open.PrerequisitesMet == nil || !*open.PrerequisitesMet {
		t.Fatalf("open task lacks completion facts: %+v", *open)
	}
	body, err := json.Marshal(map[string]any{"generation": tasks.Generation, "version": *open.Version, "action": "complete", "actual_minutes": nil})
	if err != nil {
		t.Fatal(err)
	}
	response, raw, err := f.request(http.MethodPost, "/api/v1/chores/occurrences/"+open.ID, f.token, f.app.Auth.CSRF(f.token, "session"), "application/json", bytes.NewReader(body), map[string]string{"Idempotency-Key": value.UUID()})
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("completion with Today's facts: %d %s", response.StatusCode, raw)
	}
	// The completed task must be found: a check that only looks at matching items passes when it is missing.
	_, completed := read()
	var done *item
	for i := range completed.Items {
		if completed.Items[i].ID == open.ID {
			done = &completed.Items[i]
		}
	}
	if completed.State != "ready" || done == nil {
		t.Fatalf("completed task missing from Today's completed section: %+v", completed)
	}
	for _, other := range completed.Items {
		if other.Version != nil || other.RequiredOpen != nil || other.PrerequisitesMet != nil {
			t.Fatalf("completed tasks must not offer completion facts: %+v", other)
		}
	}
}
