package web

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"household/internal/auth"
	"household/internal/store"
)

func TestTodayCompletionFactsKeepZeroAndUnmetValues(t *testing.T) {
	section := todaySection{State: "ready", Items: []todayItem{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}, {ID: "f"}, {ID: "g"}, {ID: "h"}, {ID: "i"}, {ID: "j"}}}
	open := func(id string, version any, extra store.Record) store.Record {
		task := store.Record{"occurrence": map[string]any{"id": id, "version": version}, "series_active": true, "series_paused": false, "claim_active": false, "detail": map[string]any{}}
		for key, value := range extra {
			task[key] = value
		}
		return task
	}
	data := store.Record{"generation": float64(7), "items": []store.Record{
		open("a", float64(3), store.Record{"required_remaining": float64(0), "prerequisites_met": true, "claim_active": true, "detail": map[string]any{"claimed_by": "me"}}),
		open("b", json.Number("4"), store.Record{"required_remaining": json.Number("2"), "prerequisites_met": false}),
		open("c", 1.5, nil),
		open("d", float64(1), store.Record{"required_remaining": float64(0), "prerequisites_met": true, "claim_active": true, "detail": map[string]any{"claimed_by": "someone else"}}),
		open("e", float64(1), store.Record{"required_remaining": float64(0), "prerequisites_met": true, "series_paused": true, "paused_at": "2026-12-20T08:00:00+00:00", "occurrence": map[string]any{"id": "e", "version": float64(1), "due_at": "2026-12-21T08:00:00+00:00"}}),
		open("f", float64(1), store.Record{"required_remaining": float64(0), "prerequisites_met": true, "series_active": false}),
		{"occurrence": map[string]any{"id": "g", "version": float64(1)}, "required_remaining": float64(0), "prerequisites_met": true},
		open("h", float64(1), store.Record{"required_remaining": float64(0), "prerequisites_met": true, "series_paused": true, "paused_at": "not a time", "occurrence": map[string]any{"id": "h", "version": float64(1), "due_at": "2026-12-19T08:00:00+00:00"}}),
		open("i", float64(5), store.Record{"required_remaining": float64(0), "prerequisites_met": true, "series_paused": true, "paused_at": "2026-12-20T08:00:00.123456+00:00", "occurrence": map[string]any{"id": "i", "version": float64(5), "due_at": "2026-12-20T08:00:00.123456+00:00"}}),
		open("j", float64(6), store.Record{"required_remaining": float64(1), "prerequisites_met": false, "series_paused": true, "paused_at": "2026-12-20T08:00:00+00:00", "occurrence": map[string]any{"id": "j", "version": float64(6), "due_at": "2026-12-19T08:00:00+00:00"}}),
	}}
	withCompletionFacts(&section, data, "me")
	if section.Generation != 7 {
		t.Fatalf("generation = %d", section.Generation)
	}
	a, b, c := section.Items[0], section.Items[1], section.Items[2]
	if a.Version == nil || *a.Version != 3 || a.RequiredOpen == nil || *a.RequiredOpen != 0 || a.PrerequisitesMet == nil || !*a.PrerequisitesMet {
		t.Fatalf("simple task facts: %+v", a)
	}
	if b.Version == nil || *b.Version != 4 || b.RequiredOpen == nil || *b.RequiredOpen != 2 || b.PrerequisitesMet == nil || *b.PrerequisitesMet {
		t.Fatalf("blocked task facts: %+v", b)
	}
	if c.Version != nil || c.RequiredOpen != nil || c.PrerequisitesMet != nil {
		t.Fatalf("unknown facts must stay absent: %+v", c)
	}
	// Found by review: like the completion, a pause holds only occurrences due after it; one due at or before the pause
	// stays completable.
	if due := section.Items[8]; due.Version == nil || *due.Version != 5 || due.RequiredOpen == nil || *due.RequiredOpen != 0 || due.PrerequisitesMet == nil || !*due.PrerequisitesMet {
		t.Fatalf("an occurrence due at the series pause keeps its completion facts: %+v", due)
	}
	if before := section.Items[9]; before.Version == nil || *before.Version != 6 || before.RequiredOpen == nil || *before.RequiredOpen != 1 || before.PrerequisitesMet == nil || *before.PrerequisitesMet {
		t.Fatalf("an occurrence due before the series pause keeps its completion facts: %+v", before)
	}
	for _, refused := range section.Items[3:8] {
		if refused.Version != nil || refused.RequiredOpen != nil || refused.PrerequisitesMet != nil {
			t.Fatalf("a task the completion would refuse must not look completable: %+v", refused)
		}
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var shown map[string]any
	if err = json.Unmarshal(raw, &shown); err != nil {
		t.Fatal(err)
	}
	if shown["required_open"] != float64(0) || shown["prerequisites_met"] != true {
		t.Fatalf("zero counts must stay in the JSON: %s", raw)
	}
	// Found by review: unmet prerequisites stay an explicit false in the JSON, distinct from unknown ones (absent).
	raw, err = json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	shown = map[string]any{}
	if err = json.Unmarshal(raw, &shown); err != nil {
		t.Fatal(err)
	}
	if met, ok := shown["prerequisites_met"]; !ok || met != false || shown["required_open"] != float64(2) {
		t.Fatalf("unmet prerequisites must stay false in the JSON: %s", raw)
	}
	raw, err = json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	shown = map[string]any{}
	if err = json.Unmarshal(raw, &shown); err != nil {
		t.Fatal(err)
	}
	if _, ok := shown["prerequisites_met"]; ok {
		t.Fatalf("unknown prerequisites must stay absent from the JSON: %s", raw)
	}
	failed := todaySection{State: "error", Items: []todayItem{{ID: "a"}}}
	withCompletionFacts(&failed, data, "me")
	if failed.Generation != 0 || failed.Items[0].Version != nil {
		t.Fatalf("a failed section must not gain facts: %+v", failed)
	}
}

// Only writers get direct completion controls on Today; the server still
// refuses a reader's write, the flag only keeps the controls away (decision 1).
func TestTodayMarksOnlyWritersForDirectCompletion(t *testing.T) {
	s := serviceWorkerTestServer(t)
	for role, want := range map[string]string{"reader": "false", "editor": "true", "admin": "true"} {
		var output bytes.Buffer
		if err := s.templates.ExecuteTemplate(&output, "page", Page{Locale: "de", ReturnTo: "/", View: "today", User: auth.Identity{UserID: "synthetic-user", DisplayName: "Synthetic Person", Role: role}}); err != nil {
			t.Fatal(err)
		}
		html := output.String()
		if !strings.Contains(html, `<section id="today" class="today" aria-labelledby="today-greeting" data-can-write="`+want+`">`) {
			t.Fatalf("%s: Today must carry data-can-write=%q", role, want)
		}
		if !strings.Contains(html, `<p id="today-task-status" class="today-task-status sr-only" role="status" aria-live="polite"></p>`) {
			t.Fatalf("%s: Today needs its own region for completion announcements", role)
		}
	}
}
