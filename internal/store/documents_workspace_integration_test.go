//go:build integration

package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/database"
	"household/internal/document"
	"household/internal/value"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func documentNativeCommand(t *testing.T, f *recipeExpansionFixture, action, rid string, version int64, data Record) DocumentCommand {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return DocumentCommand{Generation: f.store.States()["documents"].Generation, Action: action, ID: rid, Version: version, Data: raw}
}
func documentNativeWrite(t *testing.T, f *recipeExpansionFixture, action, rid string, version int64, data Record) Record {
	t.Helper()
	out, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, action, rid, version, data))
	if err != nil {
		t.Fatal(action, err)
	}
	return out
}
func documentNativeMetadata(title string) Record {
	return Record{"title": title, "category": "", "issuer": "", "notes": "", "document_type": "invoice", "fields": Record{"total_minor": 1299, "currency": "EUR"}, "reviewed": false}
}

func TestDocumentsNativeReviewAtomicBatchAndRoleFences(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	a := documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("First invoice"))
	b := documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Second invoice"))
	ids := []Record{{"id": a["id"], "version": a["version"]}, {"id": b["id"], "version": 999}}
	_, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "batch_apply", "", 0, Record{"items": ids, "category": "Changed"}))
	if !errors.Is(err, ErrConflict) {
		t.Fatal("stale batch", err)
	}
	actual, err := f.store.DocumentDetail(f.ctx, f.identity, String(a["id"]))
	if err != nil || actual["category"] != "" {
		t.Fatal("partial batch committed", actual, err)
	}
	ids[1]["version"] = b["version"]
	preview := documentNativeWrite(t, f, "batch_preview", "", 0, Record{"items": ids, "category": "Changed"})
	if preview["applied"] != false {
		t.Fatal(preview)
	}
	documentNativeWrite(t, f, "batch_apply", "", 0, Record{"items": ids, "category": "Changed"})
	actual, err = f.store.DocumentDetail(f.ctx, f.identity, String(a["id"]))
	if err != nil || actual["category"] != "Changed" {
		t.Fatal(actual, err)
	}
	reader := f.identity
	reader.Role = "reader"
	_, err = f.store.DocumentWrite(f.ctx, reader, value.UUID(), value.UUID(), documentNativeCommand(t, f, "save", "", 0, documentNativeMetadata("Forbidden")))
	if !errors.Is(err, ErrForbidden) {
		t.Fatal("reader wrote", err)
	}
	stale := f.identity
	stale.AuthVersion++
	if _, err = f.store.DocumentContext(f.ctx, stale); err == nil {
		t.Fatal("stale read identity accepted")
	}
}

func TestDocumentsNativeDurableCommandConcurrencyAndGeneration(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	command := documentNativeCommand(t, f, "save", "", 0, documentNativeMetadata("Once only"))
	key := value.UUID()
	results := make(chan Record, 2)
	problems := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			out, err := f.store.DocumentWrite(f.ctx, f.identity, key, value.UUID(), command)
			results <- out
			problems <- err
		})
	}
	wg.Wait()
	close(results)
	close(problems)
	for err := range problems {
		if err != nil {
			t.Fatal(err)
		}
	}
	first := ""
	for out := range results {
		if first == "" {
			first = String(out["id"])
		} else if first != String(out["id"]) {
			t.Fatal("duplicate command created another document")
		}
	}
	command.Generation++
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, key, value.UUID(), command); !errors.Is(err, ErrConflict) {
		t.Fatal("old receipt crossed generation", err)
	}
}

func documentMigrateEnergyPredecessor(t *testing.T, ctx context.Context, url string, owner *pgxpool.Pool) {
	t.Helper()
	energyMigrateChorePredecessor(t, ctx, url, owner)
	for _, step := range []struct {
		schema  string
		version uint
	}{{"meters", 2}, {"core", 33}, {"fuel", 10}, {"pantry", 16}, {"mealplan", 11}} {
		recipeExpansionMigrateTo(t, url, step.schema, step.version)
	}
}

func TestDocumentsNativePopulatedCore33UpgradeAndExactReadiness(t *testing.T) {
	f := newRecipeExpansionFixtureForMigration(t, documentMigrateEnergyPredecessor)
	rid, aid := value.UUID(), value.UUID()
	raw := []byte("%PDF-1.4\nlegacy exact original\n")
	sum := sha256.Sum256(raw)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO documents.documents(id,household_id,title,created_by) VALUES($1,$2,'Preserved original',$3)`, rid, f.identity.HouseholdID, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES($1,$2,'documents',1,'documents',$3,$4,'Legacy.pdf','application/pdf',$5,$6,$7)`, aid, f.identity.HouseholdID, rid, value.UUID(), len(raw), sum[:], f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(f.ctx, f.ownerURL); err != nil {
		t.Fatal(err)
	}
	if err := database.Ready(f.ctx, f.app); err != nil {
		t.Fatal(err)
	}
	var exact bool
	var policies, tables int
	if err := f.owner.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM documents.profiles p JOIN documents.file_versions v ON v.id=p.current_version_id WHERE p.document_id=$1 AND v.original_sha256=$2 AND v.source='legacy'),(SELECT count(*) FROM core.audit_policies),(SELECT count(*) FROM pg_tables WHERE schemaname='documents' AND tablename<>'schema_migrations')`, rid, sum[:]).Scan(&exact, &policies, &tables); err != nil || !exact || policies != 165 || tables != 15 {
		t.Fatal(exact, policies, tables, err)
	}
	if _, err := f.owner.Exec(f.ctx, `ALTER TABLE documents.profiles ADD COLUMN unreviewed_drift text`); err != nil {
		t.Fatal(err)
	}
	if err := database.Ready(f.ctx, f.app); err == nil {
		t.Fatal("catalog drift passed readiness")
	}
}

func TestDocumentsNativeDeadlinesViewsRulesAndOriginalBindings(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	d := documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Manual invoice"))
	rid := String(d["id"])
	deadline := documentNativeWrite(t, f, "deadline", rid, Int(d["version"]), Record{"deadline_id": "", "deadline_version": 0, "kind": "return", "due_on": "2026-12-01", "label": "Return item", "remind_days": 7, "source": "Printed receipt", "confirmed": true, "cancelled": false})
	if deadline["deadline_id"] == nil {
		t.Fatal(deadline)
	}
	rule := documentNativeWrite(t, f, "rule_save", "", 0, Record{"name": "Invoice rule", "contains_text": "Manual", "document_type": "warranty", "issuer": "Unwanted overwrite", "category": "Automatic", "enabled": true})
	current, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	documentNativeWrite(t, f, "rule_apply", "", 0, Record{"rule_id": rule["id"], "rule_version": 1, "items": []Record{{"id": rid, "version": current["version"]}}})
	current, err = f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil || current["document_type"] != "invoice" || current["issuer"] != "" {
		t.Fatal("manual fields overwritten", current, err)
	}
	documentNativeWrite(t, f, "view", "", 0, Record{"name": "Returns", "filters": Record{"document_type": "invoice", "due_before": "2026-12-31"}})
	context, err := f.store.DocumentContext(f.ctx, f.identity)
	if err != nil || len(context["views"].([]Record)) != 1 {
		t.Fatal(context, err)
	}
	if _, err = f.app.Exec(f.ctx, `DELETE FROM documents.documents WHERE id=$1`, rid); err == nil {
		t.Fatal("runtime deleted original record")
	}
}

func TestDocumentsNativeOriginalVersionScanJobCancelRetryAndSearch(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	d := documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Invoice source"))
	rid := String(d["id"])
	sum := sha256.Sum256([]byte("%PDF-1.4 original"))
	aid := value.UUID()
	ctx := audit.WithRequest(audit.WithActor(f.ctx, f.identity.UserID, f.identity.HouseholdID), value.UUID())
	tx, err := f.store.BeginMutation(ctx, f.identity, "documents", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES($1,$2,'documents',1,'documents',$3,$4,'Source.pdf','application/pdf',17,$5,$6)`, aid, f.identity.HouseholdID, rid, value.UUID(), sum[:], f.identity.UserID); err != nil {
		rollback(tx)
		t.Fatal(err)
	}
	original, err := RegisterDocumentOriginal(ctx, tx, f.identity, rid, aid, "upload", 1, true)
	if err != nil {
		rollback(tx)
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	vid := String(original["version_id"])
	if _, err = f.app.Exec(f.ctx, `UPDATE documents.file_versions SET ordinal=99 WHERE id=$1`, vid); err == nil {
		t.Fatal("original identity changed")
	}
	if _, err = f.owner.Exec(f.ctx, `UPDATE documents.file_versions SET extracted_text='Hausversicherung unverwechselbarer Suchbegriff',text_provider='pdf_text',page_count=3 WHERE id=$1`, vid); err != nil {
		t.Fatal(err)
	}
	// Explicit current selection refreshes the actual shared full-text projection.
	current, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	documentNativeWrite(t, f, "current", rid, Int(current["version"]), Record{"version_id": vid})
	found, err := f.store.DocumentLibrary(f.ctx, f.identity, document.Filters{Search: "unverwechselbarer"})
	if err != nil || len(found["items"].([]Record)) != 1 {
		t.Fatal("authorized actual full text", found, err)
	}
	current, err = f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	pages := []Record{{"version_id": vid, "page_number": 3}, {"version_id": vid, "page_number": 1}}
	preview := documentNativeWrite(t, f, "scan_preview", rid, Int(current["version"]), Record{"label": "Reviewed ordered split", "pages": pages})
	if preview["originals_preserved"] != true {
		t.Fatal(preview)
	}
	queued := documentNativeWrite(t, f, "scan_process", rid, Int(current["version"]), Record{"label": "Reviewed ordered split", "pages": pages})
	pid := String(queued["processing_id"])
	current, err = f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	documentNativeWrite(t, f, "cancel", rid, Int(current["version"]), Record{"processing_id": pid})
	var state, jobState string
	if err = f.owner.QueryRow(f.ctx, `SELECT p.state,j.state FROM documents.processing p JOIN core.jobs j ON j.id=p.job_id WHERE p.id=$1`, pid).Scan(&state, &jobState); err != nil || state != "cancelled" || jobState != "paused" {
		t.Fatal("cancel fences actual job", state, jobState, err)
	}
	current, err = f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	documentNativeWrite(t, f, "retry", rid, Int(current["version"]), Record{"processing_id": pid})
	if err = f.owner.QueryRow(f.ctx, `SELECT p.state,j.state FROM documents.processing p JOIN core.jobs j ON j.id=p.job_id WHERE p.id=$1`, pid).Scan(&state, &jobState); err != nil || state != "pending" || jobState != "pending" {
		t.Fatal("explicit retry", state, jobState, err)
	}
	// Regression: a retry passes the same admission checks as a new request, so
	// it cannot duplicate an extraction that is already queued for the version.
	fresh := func() int64 {
		detail, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
		if err != nil {
			t.Fatal(err)
		}
		return Int(detail["version"])
	}
	first := String(documentNativeWrite(t, f, "extract", rid, fresh(), Record{"version_id": vid})["processing_id"])
	documentNativeWrite(t, f, "cancel", rid, fresh(), Record{"processing_id": first})
	documentNativeWrite(t, f, "extract", rid, fresh(), Record{"version_id": vid})
	_, err = f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "retry", rid, fresh(), Record{"processing_id": first}))
	var invalid Invalid
	if !errors.As(err, &invalid) || invalid.Message != "Diese Dateiversion wird bereits verarbeitet" {
		t.Fatal("retry duplicated a queued extraction", err)
	}
	if err = f.owner.QueryRow(f.ctx, `SELECT state FROM documents.processing WHERE id=$1`, first).Scan(&state); err != nil || state != "cancelled" {
		t.Fatal("refused retry changed the request", state, err)
	}
}

// Regression: a no-op archive request keeps the version, unarchiving never adds
// a second pending reminder for a deadline edited while archived, and a
// cancellation keeps a stored due date that predates the range check.
func TestDocumentsNativeArchiveNoOpRemindersAndLegacyDeadlineCancel(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	d := documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Archive invoice"))
	rid := String(d["id"])
	version := func() int64 {
		detail, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
		if err != nil {
			t.Fatal(err)
		}
		return Int(detail["version"])
	}
	before := version()
	documentNativeWrite(t, f, "archive", rid, before, Record{"archived": false})
	if after := version(); after != before {
		t.Fatal("a no-op archive request changed the document version", before, after)
	}
	due := time.Now().UTC().AddDate(0, 2, 0).Format(time.DateOnly)
	deadline := documentNativeWrite(t, f, "deadline", rid, version(), Record{"deadline_id": "", "deadline_version": 0, "kind": "return", "due_on": due, "label": "Return item", "remind_days": 7, "source": "Printed receipt", "confirmed": true, "cancelled": false})
	deadlineID := String(deadline["deadline_id"])
	documentNativeWrite(t, f, "archive", rid, version(), Record{"archived": true})
	documentNativeWrite(t, f, "deadline", rid, version(), Record{"deadline_id": deadlineID, "deadline_version": 1, "kind": "return", "due_on": due, "label": "Return item edited", "remind_days": 7, "source": "Printed receipt", "confirmed": true, "cancelled": false})
	var pending int
	if err := f.owner.QueryRow(f.ctx, `SELECT count(*) FROM core.reminders WHERE module_id='documents' AND state='pending' AND dedupe_key LIKE $1`, "document-deadline/"+deadlineID+"/%").Scan(&pending); err != nil || pending != 0 {
		t.Fatal("an archived document must not get a pending reminder", pending, err)
	}
	documentNativeWrite(t, f, "archive", rid, version(), Record{"archived": false})
	if err := f.owner.QueryRow(f.ctx, `SELECT count(*) FROM core.reminders WHERE module_id='documents' AND state='pending' AND dedupe_key LIKE $1`, "document-deadline/"+deadlineID+"/%").Scan(&pending); err != nil || pending != 1 {
		t.Fatal("unarchiving must not add a second pending reminder", pending, err)
	}
	if _, err := f.owner.Exec(f.ctx, `UPDATE documents.deadlines SET due_on='2201-01-01' WHERE id=$1`, deadlineID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == "23514" || pgErr.Code == "22008") {
			t.Skip("the schema itself refuses dates after 2200:", err)
		}
		t.Fatal("legacy deadline fixture", err)
	}
	cancel := Record{"deadline_id": deadlineID, "deadline_version": 2, "kind": "return", "due_on": "2202-01-01", "label": "Return item edited", "remind_days": 7, "source": "Printed receipt", "confirmed": true, "cancelled": true}
	// A changed out-of-range date is refused, also while cancelling.
	_, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "deadline", rid, version(), cancel))
	var invalid Invalid
	if !errors.As(err, &invalid) || invalid.Message != "Fristdatum prüfen" {
		t.Fatal("a cancellation must not store a changed, unvalidated date", err)
	}
	// The stored legacy date itself can be cancelled.
	cancel["due_on"] = "2201-01-01"
	documentNativeWrite(t, f, "deadline", rid, version(), cancel)
	var cancelled bool
	if err = f.owner.QueryRow(f.ctx, `SELECT cancelled_at IS NOT NULL AND due_on='2201-01-01' FROM documents.deadlines WHERE id=$1`, deadlineID).Scan(&cancelled); err != nil || !cancelled {
		t.Fatal("the legacy deadline was not cancelled with its stored date", err)
	}
}

// Saved views took searches of up to 200 characters while the library takes
// value.SearchLimit, so selecting such a view failed every time. Saving uses
// the library rule now. A view saved before keeps its stored filters in the
// listing, and its applied filters hold the part of its search that the
// library accepts, marked as shortened, so the workspace can say so instead
// of searching with the shorter term silently. The household quota of 100
// views and 100 rules refuses only new ones: a view saved under the user's
// own existing name and an updated rule need no room.
func TestDocumentsNativeViewSearchFollowsTheLibraryLimit(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	long := strings.Repeat("ä", value.SearchLimit+1)
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "view", "", 0, Record{"name": "Too long", "filters": Record{"search": long}})); err == nil {
		t.Fatal("a view with a search the library rejects was saved")
	}
	documentNativeWrite(t, f, "view", "", 0, Record{"name": "At the limit", "filters": Record{"search": long[:len(long)-len("ä")]}})
	old := strings.Repeat("ö", 150)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO documents.saved_views(household_id,user_id,name,filters) VALUES($1,$2,'Saved before',jsonb_build_object('search',$3::text,'document_type','invoice'))`, f.identity.HouseholdID, f.identity.UserID, old); err != nil {
		t.Fatal(err)
	}
	context, err := f.store.DocumentContext(f.ctx, f.identity)
	if err != nil {
		t.Fatal(err)
	}
	searches, storedSearches, shortened := map[string]string{}, map[string]string{}, map[string]bool{}
	var appliedBefore map[string]any
	for _, view := range context["views"].([]Record) {
		name := String(view["name"])
		applied, _ := view["applied_filters"].(map[string]any)
		filters, _ := view["filters"].(map[string]any)
		searches[name], _ = applied["search"].(string)
		storedSearches[name], _ = filters["search"].(string)
		shortened[name], _ = view["search_shortened"].(bool)
		if name == "Saved before" {
			appliedBefore = applied
			if filters["document_type"] != "invoice" {
				t.Fatal("listing the view changed its stored filters", filters)
			}
		}
	}
	// A workspace opened before applied_filters existed reads filters. It gets
	// the stored search, which the library refuses as it did before, and not
	// a shorter search without notice.
	if storedSearches["Saved before"] != old {
		t.Fatalf("the older view lists a stored search of %d characters, want %d", len([]rune(storedSearches["Saved before"])), len([]rune(old)))
	}
	if searches["At the limit"] != long[:len(long)-len("ä")] || storedSearches["At the limit"] != searches["At the limit"] {
		t.Fatal("a search at the limit was changed", len([]rune(searches["At the limit"])), len([]rune(storedSearches["At the limit"])))
	}
	if searches["Saved before"] != old[:value.SearchLimit*len("ö")] || appliedBefore["document_type"] != "invoice" {
		t.Fatalf("the older view applies %d characters and %v, want %d and its other filters", len([]rune(searches["Saved before"])), appliedBefore, value.SearchLimit)
	}
	if !shortened["Saved before"] || shortened["At the limit"] {
		t.Fatal("the listing does not mark exactly the view whose search it shortened", shortened)
	}
	// Adopting the shortened search saves the view under its name again, also
	// when the household holds 100 views; only a new name needs room.
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO documents.saved_views(household_id,user_id,name,filters) SELECT $1,$2,'Filler '||g,'{}'::jsonb FROM generate_series(1,98) g`, f.identity.HouseholdID, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	adopted := Record{"name": "Saved before", "filters": Record{"search": searches["Saved before"], "document_type": "invoice"}}
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "view", "", 0, adopted)); err != nil {
		t.Fatal("saving a view under its existing name in a household with 100 views was refused:", err)
	}
	quota := func(err error) bool {
		var invalid Invalid
		return errors.As(err, &invalid) && invalid.Message == "Höchstens 100 gespeicherte Ansichten beziehungsweise Regeln pro Haushalt"
	}
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "view", value.UUID(), 0, Record{"name": "One too many", "filters": Record{}})); !quota(err) {
		t.Fatal("a view under a new name was saved in a household with 100 views:", err)
	}
	// Only the user's own views count as existing names: another member's view
	// of the same name does not make room for this user's new view.
	uid, member := value.UUID(), value.UUID()
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.users(id,username,display_name,password_hash,must_change_password)
 SELECT $1,$2,'Second viewer',password_hash,false FROM core.users WHERE id=$3`, uid, "document-viewer-"+uid, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.memberships(id,household_id,user_id,role) VALUES($1,$2,$3,'editor')`, member, f.identity.HouseholdID, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `DELETE FROM documents.saved_views WHERE household_id=$1 AND user_id=$2 AND name='Filler 98'`, f.identity.HouseholdID, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO documents.saved_views(household_id,user_id,name,filters) VALUES($1,$2,'Shared name','{}'::jsonb)`, f.identity.HouseholdID, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "view", "", 0, Record{"name": "Shared name", "filters": Record{}})); !quota(err) {
		t.Fatal("another member's view of the same name made room for a new view in a household with 100 views:", err)
	}
	var count int
	var stored string
	if err := f.owner.QueryRow(f.ctx, `SELECT count(*), max(filters->>'search') FILTER (WHERE name='Saved before') FROM documents.saved_views WHERE household_id=$1`, f.identity.HouseholdID).Scan(&count, &stored); err != nil {
		t.Fatal(err)
	}
	if count != 100 || stored != searches["Saved before"] {
		t.Fatalf("the household holds %d views and the adopted view searches %d characters, want 100 and %d", count, len([]rune(stored)), value.SearchLimit)
	}
	// A rule is updated by its id, also when the household holds 100 rules;
	// only a new rule needs room.
	rule := documentNativeWrite(t, f, "rule_save", "", 0, Record{"name": "Kept rule", "contains_text": "Rechnung", "document_type": "invoice", "issuer": "", "category": "", "enabled": true})
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO documents.rules(household_id,name,contains_text,document_type,created_by) SELECT $1,'Filler rule '||g,'Filler '||g,'other',$2 FROM generate_series(1,99) g`, f.identity.HouseholdID, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "rule_save", String(rule["id"]), 1, Record{"name": "Kept rule", "contains_text": "Rechnung 2027", "document_type": "invoice", "issuer": "", "category": "", "enabled": true})); err != nil {
		t.Fatal("updating a rule in a household with 100 rules was refused:", err)
	}
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "rule_save", "", 0, Record{"name": "One rule too many", "contains_text": "Neu", "document_type": "other", "issuer": "", "category": "", "enabled": true})); !quota(err) {
		t.Fatal("a new rule was saved in a household with 100 rules:", err)
	}
	var rules int
	var contains string
	if err := f.owner.QueryRow(f.ctx, `SELECT count(*), max(contains_text) FILTER (WHERE id=$2) FROM documents.rules WHERE household_id=$1`, f.identity.HouseholdID, String(rule["id"])).Scan(&rules, &contains); err != nil {
		t.Fatal(err)
	}
	if rules != 100 || contains != "Rechnung 2027" {
		t.Fatalf("the household holds %d rules and the updated rule matches %q, want 100 and %q", rules, contains, "Rechnung 2027")
	}
}

// documentNativeOriginal registers a three-page PDF original for document rid
// and returns its file version.
func documentNativeOriginal(t *testing.T, f *recipeExpansionFixture, rid string) string {
	t.Helper()
	sum := sha256.Sum256([]byte("%PDF-1.4 original " + rid))
	aid := value.UUID()
	ctx := audit.WithRequest(audit.WithActor(f.ctx, f.identity.UserID, f.identity.HouseholdID), value.UUID())
	tx, err := f.store.BeginMutation(ctx, f.identity, "documents", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES($1,$2,'documents',1,'documents',$3,$4,'Source.pdf','application/pdf',17,$5,$6)`, aid, f.identity.HouseholdID, rid, value.UUID(), sum[:], f.identity.UserID); err != nil {
		rollback(tx)
		t.Fatal(err)
	}
	original, err := RegisterDocumentOriginal(ctx, tx, f.identity, rid, aid, "upload", 1, true)
	if err != nil {
		rollback(tx)
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	vid := String(original["version_id"])
	if _, err = f.owner.Exec(f.ctx, `UPDATE documents.file_versions SET page_count=3 WHERE id=$1`, vid); err != nil {
		t.Fatal(err)
	}
	return vid
}

// documentNativeVersion returns the current version of document rid.
func documentNativeVersion(t *testing.T, f *recipeExpansionFixture, rid string) int64 {
	t.Helper()
	detail, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	return Int(detail["version"])
}

func TestDocumentsNativeViewLimitTextLengthsAndScanPages(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	write := func(t *testing.T, action, rid string, version int64, data Record) error {
		t.Helper()
		_, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, action, rid, version, data))
		return err
	}
	invalid := func(err error, message string) bool {
		var problem Invalid
		return errors.As(err, &problem) && problem.Message == message
	}
	filters := Record{"document_type": "invoice"}

	// Lengths counted bytes, so text with umlauts failed long before the 100
	// and 200 characters the tables allow (G077, G128.6).
	t.Run("view names count characters", func(t *testing.T) {
		if err := write(t, "view", "", 0, Record{"name": strings.Repeat("ä", 60), "filters": filters}); err != nil {
			t.Fatal("view name of 60 characters", err)
		}
		if err := write(t, "view", "", 0, Record{"name": strings.Repeat("ä", 101), "filters": filters}); !invalid(err, "Ansichtsname prüfen") {
			t.Fatal("view name of 101 characters", err)
		}
	})
	t.Run("scan labels count characters", func(t *testing.T) {
		rid := String(documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Scan label source"))["id"])
		pages := []Record{{"version_id": documentNativeOriginal(t, f, rid), "page_number": 1}}
		if err := write(t, "scan_preview", rid, documentNativeVersion(t, f, rid), Record{"label": strings.Repeat("ä", 60), "pages": pages}); err != nil {
			t.Fatal("scan label of 60 characters", err)
		}
		if err := write(t, "scan_preview", rid, documentNativeVersion(t, f, rid), Record{"label": strings.Repeat("ä", 101), "pages": pages}); !invalid(err, "Scanbezeichnung prüfen") {
			t.Fatal("scan label of 101 characters", err)
		}
	})
	t.Run("batch fields count characters", func(t *testing.T) {
		rid := String(documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Batch source"))["id"])
		items := []Record{{"id": rid, "version": documentNativeVersion(t, f, rid)}}
		if err := write(t, "batch_preview", "", 0, Record{"items": items, "issuer": strings.Repeat("ä", 150), "category": strings.Repeat("ö", 200)}); err != nil {
			t.Fatal("batch issuer of 150 and category of 200 characters", err)
		}
		if err := write(t, "batch_preview", "", 0, Record{"items": items, "issuer": strings.Repeat("ä", 201)}); !invalid(err, "1 bis 50 Dokumente und begrenzte Änderungen auswählen") {
			t.Fatal("batch issuer of 201 characters", err)
		}
	})

	// At 100 saved views, saving an existing view again was refused as if it
	// added a view (G077).
	t.Run("an existing view saves at the limit", func(t *testing.T) {
		var count int
		if err := f.owner.QueryRow(f.ctx, `SELECT count(*) FROM documents.saved_views WHERE household_id=$1`, f.identity.HouseholdID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		for i := count; i < 100; i++ {
			documentNativeWrite(t, f, "view", "", 0, Record{"name": fmt.Sprintf("View %03d", i), "filters": filters})
		}
		if err := write(t, "view", "", 0, Record{"name": "View 099", "filters": Record{"document_type": "warranty"}}); err != nil {
			t.Fatal("saving an existing view at the limit", err)
		}
		if err := write(t, "view", "", 0, Record{"name": "View 100", "filters": filters}); !invalid(err, "Höchstens 100 gespeicherte Ansichten beziehungsweise Regeln pro Haushalt") {
			t.Fatal("a 101st view", err)
		}
		var stored string
		if err := f.owner.QueryRow(f.ctx, `SELECT filters->>'document_type' FROM documents.saved_views WHERE household_id=$1 AND name='View 099'`, f.identity.HouseholdID).Scan(&stored); err != nil || stored != "warranty" {
			t.Fatal("the existing view was not replaced", stored, err)
		}
	})

	// A scan of one document accepted pages of another document of the
	// household (G128.7).
	t.Run("scan pages belong to the document", func(t *testing.T) {
		own := String(documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Scan target"))["id"])
		documentNativeOriginal(t, f, own)
		other := String(documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Other document"))["id"])
		foreign := documentNativeOriginal(t, f, other)
		pages := []Record{{"version_id": foreign, "page_number": 1}}
		if err := write(t, "scan_preview", own, documentNativeVersion(t, f, own), Record{"label": "Foreign pages", "pages": pages}); !errors.Is(err, ErrNotFound) {
			t.Fatal("scan with pages of another document", err)
		}
	})
}

func TestDocumentsNativeJobControlLocksTheJobFirstAndKeepsEndedJobs(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	queued := func(t *testing.T, title string) (rid, pid, job string) {
		t.Helper()
		rid = String(documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata(title))["id"])
		vid := documentNativeOriginal(t, f, rid)
		pid = String(documentNativeWrite(t, f, "extract", rid, documentNativeVersion(t, f, rid), Record{"version_id": vid})["processing_id"])
		if err := f.owner.QueryRow(f.ctx, `SELECT job_id::text FROM documents.processing WHERE id=$1`, pid).Scan(&job); err != nil {
			t.Fatal(err)
		}
		return rid, pid, job
	}
	states := func(t *testing.T, pid string) (processing, job string) {
		t.Helper()
		if err := f.owner.QueryRow(f.ctx, `SELECT p.state,j.state FROM documents.processing p JOIN core.jobs j ON j.id=p.job_id WHERE p.id=$1`, pid).Scan(&processing, &job); err != nil {
			t.Fatal(err)
		}
		return processing, job
	}

	// The worker ends a job by locking the job and then its processing row.
	// A cancel locked the processing row and then waited for the job, so the
	// two could deadlock (D-N05).
	t.Run("cancel waits for the job before the processing row", func(t *testing.T) {
		rid, pid, job := queued(t, "Lock order")
		command := documentNativeCommand(t, f, "cancel", rid, documentNativeVersion(t, f, rid), Record{"processing_id": pid})
		worker, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = worker.Rollback(context.WithoutCancel(f.ctx)) }()
		var xid string
		if err = worker.QueryRow(f.ctx, `UPDATE core.jobs SET state='failed',finished_at=clock_timestamp() WHERE id=$1 RETURNING pg_current_xact_id()::xid::text`, job).Scan(&xid); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), command)
			done <- err
		}()
		deadline := time.Now().Add(20 * time.Second)
		for {
			var waiting bool
			if err = f.owner.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='transactionid' AND transactionid::text=$1 AND NOT granted)`, xid).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the cancel did not wait for the job")
			}
			time.Sleep(20 * time.Millisecond)
		}
		probe, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = probe.Exec(f.ctx, `SELECT 1 FROM documents.processing WHERE id=$1 FOR UPDATE NOWAIT`, pid)
		_ = probe.Rollback(f.ctx)
		if err != nil {
			t.Fatal("the waiting cancel holds the processing row", err)
		}
		if _, err = worker.Exec(f.ctx, `UPDATE documents.processing SET state='failed',status_code='worker_failed',updated_at=clock_timestamp() WHERE job_id=$1`, job); err != nil {
			t.Fatal(err)
		}
		if err = worker.Commit(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err = <-done; !errors.Is(err, ErrConflict) {
			t.Fatal("cancel of a job that failed meanwhile", err)
		}
		if processing, state := states(t, pid); processing != "failed" || state != "failed" {
			t.Fatal("the failed job changed", processing, state)
		}
	})

	// A cancel revived a job that had ended behind it (G024).
	t.Run("an ended job is not revived", func(t *testing.T) {
		rid, pid, job := queued(t, "Ended job")
		if _, err := f.owner.Exec(f.ctx, `UPDATE core.jobs SET state='done',finished_at=clock_timestamp() WHERE id=$1`, job); err != nil {
			t.Fatal(err)
		}
		_, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "cancel", rid, documentNativeVersion(t, f, rid), Record{"processing_id": pid}))
		if !errors.Is(err, ErrConflict) {
			t.Fatal("cancel of an ended job", err)
		}
		if processing, state := states(t, pid); processing != "pending" || state != "done" {
			t.Fatal("the ended job changed", processing, state)
		}
	})
}

// Regression (CodeRabbit round 2 on #53): an edit checked earlier values
// against fields it read before the document lock. An edit that removed such
// a value and committed in between, with the version the waiting edit names,
// let the waiting edit bring the removed value back. The fields are read under
// the lock now, so the value counts as new and has to meet the limits.
func TestDocumentsNativeKeepOnlyValuesOfTheLockedVersion(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	rid := String(documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Earlier invoice"))["id"])
	if _, err := f.owner.Exec(f.ctx, `UPDATE documents.profiles SET fields='{"total_minor":5000000000000,"currency":"EUR"}' WHERE document_id=$1`, rid); err != nil {
		t.Fatal(err)
	}
	detail, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
	if err != nil {
		t.Fatal(err)
	}
	metadata := documentNativeMetadata("Earlier invoice kept")
	metadata["fields"] = Record{"total_minor": 5000000000000, "currency": "EUR"}
	command := documentNativeCommand(t, f, "save", rid, Int(detail["version"])+1, metadata)
	// The other edit holds the document row while the waiting edit starts.
	other, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(other)
	if _, err = other.Exec(f.ctx, `SELECT id FROM documents.documents WHERE id=$1 FOR UPDATE`, rid); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, time.Minute)
	defer cancel()
	saved := make(chan error, 1)
	go func() {
		_, e := f.store.DocumentWrite(ctx, f.identity, value.UUID(), value.UUID(), command)
		saved <- e
	}()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for waiting := false; !waiting; {
		if err = f.owner.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE NOT granted AND locktype='transactionid')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if !waiting {
			select {
			case <-poll.C:
			case <-ctx.Done():
				t.Fatal("the waiting edit never waited for the document row:", ctx.Err())
			}
		}
	}
	if _, err = other.Exec(f.ctx, `UPDATE documents.profiles SET fields='{"currency":"EUR"}' WHERE document_id=$1`, rid); err != nil {
		t.Fatal(err)
	}
	if _, err = other.Exec(f.ctx, `UPDATE documents.documents SET version=version+1 WHERE id=$1`, rid); err != nil {
		t.Fatal(err)
	}
	if err = other.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	var invalid Invalid
	if err = <-saved; !errors.As(err, &invalid) {
		t.Fatalf("an edit brought back an earlier total that another edit had removed: %v, want a refusal", err)
	}
	var total *string
	if err = f.owner.QueryRow(f.ctx, `SELECT fields->>'total_minor' FROM documents.profiles WHERE document_id=$1`, rid).Scan(&total); err != nil || total != nil {
		t.Fatalf("stored total after the refused edit: %v %v", total, err)
	}
}

// Regression: values saved before document totals and dates took the finance
// limits stay usable. An edit may keep a stored earlier total or date
// unchanged, a changed one meets the limits, and a due-date filter, as saved
// views hold it, accepts every date PostgreSQL can compare.
func TestDocumentsNativeKeepEarlierFieldsAndFilters(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	d := documentNativeWrite(t, f, "save", "", 0, documentNativeMetadata("Earlier invoice"))
	rid := String(d["id"])
	// The earlier rules accepted totals up to 9e15 minor units and any date.
	if _, err := f.owner.Exec(f.ctx, `UPDATE documents.profiles SET fields='{"total_minor":5000000000000,"currency":"EUR","issued_on":"1850-06-01"}' WHERE document_id=$1`, rid); err != nil {
		t.Fatal(err)
	}
	save := func(title string, fields Record) error {
		detail, err := f.store.DocumentDetail(f.ctx, f.identity, rid)
		if err != nil {
			t.Fatal(err)
		}
		metadata := documentNativeMetadata(title)
		metadata["fields"] = fields
		_, err = f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "save", rid, Int(detail["version"]), metadata))
		return err
	}
	if err := save("Earlier invoice renamed", Record{"total_minor": 5000000000000, "currency": "EUR", "issued_on": "1850-06-01"}); err != nil {
		t.Errorf("an edit that keeps the stored total and date was refused: %v", err)
	} else {
		var title, total, issued string
		if err = f.owner.QueryRow(f.ctx, `SELECT d.title,p.fields->>'total_minor',p.fields->>'issued_on' FROM documents.documents d JOIN documents.profiles p ON p.document_id=d.id WHERE d.id=$1`, rid).Scan(&title, &total, &issued); err != nil ||
			title != "Earlier invoice renamed" || total != "5000000000000" || issued != "1850-06-01" {
			t.Errorf("stored after the edit: %q %q %q %v", title, total, issued, err)
		}
	}
	for _, changed := range []Record{
		{"total_minor": 5000000000001, "currency": "EUR", "issued_on": "1850-06-01"},
		{"total_minor": 5000000000000, "currency": "EUR", "issued_on": "1850-06-02"},
	} {
		var invalid Invalid
		if err := save("Earlier invoice changed", changed); !errors.As(err, &invalid) {
			t.Errorf("a changed value outside the finance limits (%v) was not refused: %v", changed, err)
		}
	}
	for _, due := range []string{"2201-01-01", "0001-01-01"} {
		if _, err := f.store.DocumentLibrary(f.ctx, f.identity, document.Filters{DueBefore: due}); err != nil {
			t.Errorf("due-date filter %s: %v", due, err)
		}
	}
	if _, err := f.store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), documentNativeCommand(t, f, "view", "", 0, Record{"name": "Far deadlines", "filters": Record{"due_before": "2300-01-01"}})); err != nil {
		t.Errorf("a view with a due date after 2200: %v", err)
	}
	var invalid Invalid
	if _, err := f.store.DocumentLibrary(f.ctx, f.identity, document.Filters{DueBefore: "0000-01-01"}); !errors.As(err, &invalid) {
		t.Errorf("due-date filter in year zero, which PostgreSQL refuses: %v, want a refusal", err)
	}
}
