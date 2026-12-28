//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/store"
	"household/internal/value"
	"household/internal/worker"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	fuelContractGerman  = "Fahrzeugmodul vorübergehend nicht verfügbar: Datenbankvertrag wird geprüft."
	fuelContractEnglish = "The vehicle module is temporarily unavailable: the database contract is being checked."
)

// fuelContractTrace records the statements of a traced worker pool together
// with every read of the contract verdict, which always holds.
type fuelContractTrace struct {
	mu      sync.Mutex
	entries []fuelContractTraceEntry
}

// fuelContractTraceEntry is one statement, or a read of the verdict when conn
// is nil.
type fuelContractTraceEntry struct {
	conn *pgx.Conn
	data pgx.TraceQueryStartData
}

func (l *fuelContractTrace) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, fuelContractTraceEntry{conn: conn, data: data})
	return ctx
}

func (*fuelContractTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (l *fuelContractTrace) verdict() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, fuelContractTraceEntry{})
	return true
}

// after lists what follows the first statement that matches, up to the end of
// its transaction: the statements of its connection and, as "verdict", every
// read of the verdict meanwhile.
func (l *fuelContractTrace) after(match func(pgx.TraceQueryStartData) bool) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var conn *pgx.Conn
	var out []string
	for _, entry := range l.entries {
		switch {
		case conn == nil:
			if entry.conn != nil && match(entry.data) {
				conn = entry.conn
			}
		case entry.conn == nil:
			out = append(out, "verdict")
		case entry.conn == conn:
			statement := strings.ToLower(strings.TrimSpace(entry.data.SQL))
			out = append(out, statement)
			if statement == "commit" || statement == "rollback" {
				return out
			}
		}
	}
	return out
}

// fuelContractUpload posts one synthetic picture to a Fuel vehicle through the
// generic attachment route; capture also stages a Core capture of it.
func fuelContractUpload(t *testing.T, f *integrationFixture, vehicle string, capture bool) (*integrationResponse, []byte) {
	t.Helper()
	var picture, body bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "synthetic-contract-photo.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(picture.Bytes()); err != nil {
		t.Fatal(err)
	}
	for field, text := range map[string]string{"csrf": f.app.Auth.CSRF(f.token, "session"),
		"generation": strconv.FormatInt(f.app.Store.States()["fuel"].Generation, 10), "capture": strconv.FormatBool(capture)} {
		if err = writer.WriteField(field, text); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	response, raw, err := f.request(http.MethodPost, "/api/v1/m/fuel/vehicles/"+vehicle+"/attachments", f.token, "", writer.FormDataContentType(), &body, nil)
	if err != nil {
		t.Fatal(err)
	}
	return response, raw
}

// fuelContractRefused checks one refused Fuel request: 503, the retry and
// cache headers, and the localized message as JSON or on the error page.
func fuelContractRefused(t *testing.T, name string, response *integrationResponse, body []byte, page bool, message string) {
	t.Helper()
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "60" || response.Header.Get("Cache-Control") != "private, no-store" {
		t.Errorf("%s: %d with Retry-After %q and Cache-Control %q, want 503, 60 and private, no-store",
			name, response.StatusCode, response.Header.Get("Retry-After"), response.Header.Get("Cache-Control"))
		return
	}
	if page {
		if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/html") || !bytes.Contains(body, []byte(message)) {
			t.Errorf("%s: the error page lacks the localized refusal %q", name, message)
		}
		return
	}
	var problem struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &problem); err != nil || problem.Error != message {
		t.Errorf("%s: JSON refusal %q (%v), want %q", name, problem.Error, err, message)
	}
}

// fuelContractCoreCounts counts the Core rows a Fuel upload or capture adds.
func fuelContractCoreCounts(t *testing.T, f *integrationFixture) [3]int {
	t.Helper()
	var counts [3]int
	if err := f.owner.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM core.attachments WHERE household_id=$1),
 (SELECT count(*) FROM core.jobs WHERE household_id=$1),(SELECT count(*) FROM core.capture_jobs WHERE household_id=$1)`,
		f.identity.HouseholdID).Scan(&counts[0], &counts[1], &counts[2]); err != nil {
		t.Fatal(err)
	}
	return counts
}

// TestFuelContractRefusesEveryFuelRouteUntilAnInspectionPasses withdraws the
// contract verdict through the readiness inspection hook. Every Fuel route,
// the generic module routes for Fuel and Core files of Fuel then answer 503
// before they read or write Fuel data, while the rest of Household keeps
// serving. The real inspection then opens Fuel again, and the review taken
// before the refusal still executes once.
func TestFuelContractRefusesEveryFuelRouteUntilAnInspectionPasses(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, series := fuelModuleNativeVehicle(t, f)
	vid, sid := store.String(vehicle["id"]), store.String(series["id"])
	observation, _, _ := fuelModuleNativeApply(t, f, "observation.save", vid, "", 0, store.Record{
		"odometer_series_id": sid, "observed_on": "2026-01-05", "reading": "50",
	}, nil)
	uploaded, _ := fuelContractUpload(t, f, vid, true)
	capture := strings.TrimPrefix(uploaded.Header.Get("Location"), "/capture/")
	if uploaded.StatusCode != http.StatusSeeOther || !value.ValidUUID(capture) {
		t.Fatal("actual Fuel capture upload", uploaded.StatusCode, uploaded.Header.Get("Location"))
	}
	var attachment string
	if err := f.pool.QueryRow(f.ctx, "SELECT source_attachment_id FROM core.capture_jobs WHERE id=$1", capture).Scan(&attachment); err != nil {
		t.Fatal(err)
	}
	// A signed review taken while the contract holds; it executes only after
	// the refusal.
	command := fuelModuleNativeCommand(t, f, "fillup.save", vid, "", 0, fuelModuleWriteFillData(sid, "2026-01-10", "100", "10", "2000"), nil)
	key := value.UUID()
	status, preview, _ := fuelModuleNativeHTTP(t, f, http.MethodPost, "/api/v1/fuel/module/preview", command, key)
	review := store.String(preview["review"])
	if status != http.StatusOK || review == "" {
		t.Fatalf("signed preview status=%d error=%s", status, store.String(preview["error"]))
	}

	f.app.readiness.inspectContracts = func(context.Context) error { return errors.New("synthetic broken fuel contract") }
	f.app.inspectContractsOnce(f.ctx, contractRetry)
	if f.app.contractsPassed() {
		t.Fatal("a failed contract inspection kept the verdict")
	}
	before, core := fuelModuleWriteSnapshot(t, f), fuelContractCoreCounts(t, f)
	csrf := f.app.Auth.CSRF(f.token, "session")
	generation := f.app.Store.States()["fuel"].Generation
	operation := "/api/v1/fuel/module/operations/" + key + "?generation=" + strconv.FormatInt(generation, 10)
	missing := value.UUID()
	type route struct {
		method, path string
		body         any
		page         bool
		key          string
	}
	routes := []route{
		{http.MethodGet, "/m/fuel/overview", nil, true, ""},
		{http.MethodGet, "/api/v1/fuel/overview", nil, false, ""},
		{http.MethodGet, "/m/fuel/workspace/overview", nil, true, ""},
		{http.MethodGet, "/api/v1/fuel/module?pane=overview", nil, false, ""},
		{http.MethodGet, "/api/v1/fuel/module/records/vehicles/" + vid, nil, false, ""},
		{http.MethodGet, "/api/v1/fuel/module/export?pane=history", nil, false, ""},
		{http.MethodPost, "/api/v1/fuel/module/preview", command, false, value.UUID()},
		{http.MethodPost, "/api/v1/fuel/module/execute", store.Record{"review": review}, false, key},
		{http.MethodGet, operation, nil, false, ""},
		{http.MethodPost, "/api/v1/fuel/module/operations/" + key + "/abandon", store.Record{"generation": generation}, false, ""},
		{http.MethodGet, "/m/fuel/odometer_observations/" + observation.RecordID, nil, true, ""},
		{http.MethodGet, "/m/fuel/manage", nil, true, ""},
		{http.MethodGet, "/api/v1/core/references/fuel/vehicles", nil, false, ""},
		{http.MethodGet, "/api/v1/core/reference-options/fuel/vehicles", nil, false, ""},
		{http.MethodGet, "/api/v1/core/reference-options/fuel/vehicles/" + vid, nil, false, ""},
		{http.MethodGet, "/m/fuel/vehicles", nil, true, ""},
		{http.MethodGet, "/m/fuel/reports", nil, true, ""},
		{http.MethodGet, "/m/fuel/vehicles/" + vid, nil, true, ""},
		{http.MethodGet, "/api/v1/m/fuel/vehicles", nil, false, ""},
		{http.MethodPost, "/api/v1/m/fuel/vehicles", store.Record{"data": store.Record{"name": "SYNTHETIC refused vehicle"}, "generation": generation}, false, value.UUID()},
		{http.MethodGet, "/api/v1/m/fuel/vehicles/" + vid, nil, false, ""},
		{http.MethodPatch, "/api/v1/m/fuel/vehicles/" + vid, store.Record{"data": store.Record{"name": "SYNTHETIC refused rename"}, "version": 1, "generation": generation}, false, value.UUID()},
		{http.MethodDelete, "/api/v1/m/fuel/vehicles/" + vid, store.Record{"version": 1, "generation": generation}, false, value.UUID()},
		{http.MethodPost, "/api/v1/m/fuel/fillups/" + missing + "/actions/expense", store.Record{"data": store.Record{}, "generation": generation}, false, value.UUID()},
		{http.MethodGet, "/api/v1/m/fuel/reports/summary", nil, false, ""},
		{http.MethodGet, "/api/v1/m/fuel/fillups/export.csv", nil, false, ""},
		{http.MethodPost, "/api/v1/m/fuel/fillups/import", store.Record{}, false, value.UUID()},
		{http.MethodPost, "/api/v1/core/imports/fuel/fillups/" + missing + "/confirm", store.Record{}, false, value.UUID()},
		{http.MethodGet, "/api/v1/m/fuel/vehicles/" + vid + "/attachments", nil, false, ""},
		{http.MethodGet, "/attachments/" + attachment, nil, true, ""},
		{http.MethodGet, "/attachments/" + attachment + "/preview", nil, true, ""},
		{http.MethodGet, "/capture/" + capture, nil, true, ""},
	}
	for _, entity := range []string{"charging_sessions", "trips", "vehicle_costs", "maintenance_plans", "maintenance_events"} {
		routes = append(routes, route{http.MethodGet, "/m/fuel/" + entity + "/" + missing, nil, true, ""})
	}
	for _, r := range routes {
		var body io.Reader
		contentType, token, headers := "", "", map[string]string{}
		if r.body != nil {
			raw, err := json.Marshal(r.body)
			if err != nil {
				t.Fatal(err)
			}
			body, contentType = bytes.NewReader(raw), "application/json"
		}
		if r.method != http.MethodGet {
			token = csrf
		}
		if r.page {
			headers["Accept"] = "text/html"
		}
		if r.key != "" {
			headers["Idempotency-Key"] = r.key
		}
		response, raw, err := f.request(r.method, r.path, f.token, token, contentType, body, headers)
		if err != nil {
			t.Fatal(r.method, r.path, err)
		}
		fuelContractRefused(t, r.method+" "+r.path, response, raw, r.page, fuelContractGerman)
	}
	refused, raw := fuelContractUpload(t, f, vid, false)
	fuelContractRefused(t, "Fuel upload", refused, raw, false, fuelContractGerman)
	english := map[string]string{"Cookie": f.app.cookieName() + "=" + f.token + "; household_locale=en"}
	response, raw, err := f.request(http.MethodGet, "/api/v1/fuel/module?pane=overview", "", "", "", nil, english)
	if err != nil {
		t.Fatal(err)
	}
	fuelContractRefused(t, "English API refusal", response, raw, false, fuelContractEnglish)
	english["Accept"] = "text/html"
	if response, raw, err = f.request(http.MethodGet, "/m/fuel/workspace/overview", "", "", "", nil, english); err != nil {
		t.Fatal(err)
	}
	fuelContractRefused(t, "English page refusal", response, raw, true, fuelContractEnglish)
	// The refusal follows authentication and concerns Fuel only.
	if response, _, err = f.request(http.MethodGet, "/api/v1/fuel/module?pane=overview", "", "", "", nil, nil); err != nil || response.StatusCode != http.StatusUnauthorized {
		t.Error("an unauthenticated Fuel request must still be refused as unauthenticated", err)
	}
	if response, _, err = f.request(http.MethodGet, "/api/v1/m/shopping/lists", f.token, "", "", nil, nil); err != nil || response.StatusCode != http.StatusOK {
		t.Error("a Shopping list must stay available while Fuel is refused", err)
	}
	fuelModuleWriteUnchanged(t, f, before)
	if after := fuelContractCoreCounts(t, f); after != core {
		t.Errorf("refused Fuel requests added Core attachments, jobs or captures: %v, before %v", after, core)
	}

	// The real inspection passes on the fixture database and opens Fuel again.
	f.app.readiness.inspectContracts = nil
	f.app.inspectContractsOnce(f.ctx, contractRetry)
	if !f.app.contractsPassed() {
		t.Fatal("the real contract inspection did not pass on the fixture database")
	}
	for _, r := range []struct {
		path     string
		page     bool
		answer   int
		location string
	}{
		{"/api/v1/fuel/module?pane=overview", false, http.StatusOK, ""},
		{"/api/v1/m/fuel/vehicles", false, http.StatusOK, ""},
		{"/m/fuel/workspace/overview", true, http.StatusOK, ""},
		// A fact page opens its record in the workspace.
		{"/m/fuel/odometer_observations/" + observation.RecordID, true, http.StatusSeeOther, "/m/fuel/workspace/odometer?"},
		{"/attachments/" + attachment, true, http.StatusOK, ""},
		{"/capture/" + capture, true, http.StatusOK, ""},
	} {
		headers := map[string]string{}
		if r.page {
			headers["Accept"] = "text/html"
		}
		response, _, err := f.request(http.MethodGet, r.path, f.token, "", "", nil, headers)
		if err != nil || response.StatusCode != r.answer || !strings.HasPrefix(response.Header.Get("Location"), r.location) {
			t.Errorf("%s after a passed inspection: %v %v, want %d", r.path, response, err, r.answer)
		}
	}
	answer, result, _ := fuelModuleNativeHTTP(t, f, http.MethodPost, "/api/v1/fuel/module/execute", store.Record{"review": review}, key)
	if answer != http.StatusOK || store.String(result["operation_id"]) == "" {
		t.Fatalf("the review taken before the refusal: status=%d error=%s", answer, store.String(result["error"]))
	}
	if answer, result, _ = fuelModuleNativeHTTP(t, f, http.MethodGet, operation, nil, ""); answer != http.StatusOK {
		t.Errorf("operation status after a passed inspection: %d %s", answer, store.String(result["error"]))
	}
	var fills int
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*) FROM fuel.fillups WHERE household_id=$1 AND vehicle_id=$2", f.identity.HouseholdID, vid).Scan(&fills); err != nil || fills != 1 {
		t.Fatal("the refused and the accepted execution must create exactly one fill-up", fills, err)
	}
}

// TestFuelContractHoldsBackFuelWorkerSteps ticks the real worker with the
// contract hook false and then true: Fuel notifications, segment projections
// and capture proposals wait for a current pass, and no Fuel table changes
// while they wait. A notification scan whose verdict is withdrawn before it
// commits stages nothing.
func TestFuelContractHoldsBackFuelWorkerSteps(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, series := fuelModuleNativeVehicle(t, f)
	vid, sid := store.String(vehicle["id"]), store.String(series["id"])
	today := fuelModuleReadNativeDay(t, f)
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -2), "100", "5", "500", "SYNTHETIC anchor")
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -1), "200", "5", "500", "SYNTHETIC closing")
	attachment := fuelModuleCaptureUpload(t, f, vid)
	f.app.Store.FuelOCREnabled = true
	job := fuelModuleCaptureStage(t, f, vid, sid, attachment)
	type fuelWork struct {
		capture, segments string
		scans             int
		phase             string
	}
	observe := func() fuelWork {
		t.Helper()
		var work fuelWork
		if err := f.owner.QueryRow(f.ctx, `SELECT (SELECT state FROM fuel.capture_jobs WHERE id=$2),
 (SELECT status FROM fuel.segment_state WHERE household_id=$1 AND vehicle_id=$3),
 (SELECT count(*) FROM core.jobs WHERE household_id=$1 AND kind='fuel_notification_scan_v1'),
 coalesce((SELECT payload->>'phase' FROM core.jobs WHERE household_id=$1 AND kind='fuel_notification_scan_v1'),'')`,
			f.identity.HouseholdID, job.RecordID, vid).Scan(&work.capture, &work.segments, &work.scans, &work.phase); err != nil {
			t.Fatal(err)
		}
		return work
	}
	fuelTables := func() map[string]string {
		t.Helper()
		tables := map[string]string{}
		for relation, digest := range fuelModuleWriteSnapshot(t, f) {
			if strings.HasPrefix(relation, "fuel.") {
				tables[relation] = digest
			}
		}
		return tables
	}
	tick := func(contracts bool) {
		t.Helper()
		background := &worker.Worker{Pool: f.pool, Cfg: f.app.Cfg, Log: f.app.Log, Contracts: func() bool { return contracts }}
		defer func() { _ = background.Close() }()
		if err := background.Tick(f.ctx); err != nil {
			t.Fatal("actual worker tick", err)
		}
	}
	before, tables := observe(), fuelTables()
	if before.capture != "queued" || before.segments == "ready" || before.scans != 0 {
		t.Fatal("test requires a queued capture, a stale projection and no Fuel notification scan", before)
	}
	tick(false)
	if got := observe(); got != before {
		t.Fatalf("Fuel work ran while the contract was not known to hold: %+v, before %+v", got, before)
	}
	for relation, digest := range fuelTables() {
		if tables[relation] != digest {
			t.Errorf("a held-back tick changed %s", relation)
		}
	}
	// The scan's start asks once and finds a pass; the verdict is withdrawn
	// when it asks again before its commit.
	asked := 0
	f.app.Store.FuelContracts = func() bool { asked++; return asked == 1 }
	staged, err := f.app.Store.StageFuelNotifications(f.ctx, 50)
	f.app.Store.FuelContracts = nil
	if err != nil || staged != 0 || asked != 2 {
		t.Fatal("a notification scan whose verdict was withdrawn before its commit", staged, asked, err)
	}
	if got := observe(); got != before {
		t.Fatalf("a notification scan committed after the verdict was withdrawn: %+v, before %+v", got, before)
	}
	tick(true)
	// Recognition is disabled in the fixture, so the proposal is published as
	// failed; the projection and the notification scan advanced.
	if got := observe(); got.capture != "failed" || got.segments != "ready" || got.scans != 1 || got.phase != "maintenance" {
		t.Fatalf("Fuel work did not run with a current pass: %+v", got)
	}
}

// TestFuelContractHoldsBackCoreCapturesOfFuelFiles runs Core capture jobs of
// Fuel files through the real worker, each stage with its own upload. While
// the verdict is withdrawn the worker claims no Fuel capture but still runs a
// recipe capture; a verdict withdrawn once a Fuel capture is leased publishes
// nothing, with recognition disabled and enabled; and the failure recovery
// leaves a failed Fuel capture extracting, also when the verdict is withdrawn
// between its update of the capture and its commit, in housekeeping and when
// a last attempt fails, while the rest of that recovery still commits. With a
// current pass each Fuel capture is published as before.
func TestFuelContractHoldsBackCoreCapturesOfFuelFiles(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, _ := fuelModuleNativeVehicle(t, f)
	vid := store.String(vehicle["id"])
	// The upload queues a Core capture job only while recognition is enabled.
	f.app.Cfg.OCREnabled = true
	upload := func() (string, string) {
		t.Helper()
		uploaded, _ := fuelContractUpload(t, f, vid, true)
		capture := strings.TrimPrefix(uploaded.Header.Get("Location"), "/capture/")
		if uploaded.StatusCode != http.StatusSeeOther || !value.ValidUUID(capture) {
			t.Fatal("actual Fuel capture upload", uploaded.StatusCode, uploaded.Header.Get("Location"))
		}
		var job string
		if err := f.owner.QueryRow(f.ctx, `SELECT id FROM core.jobs WHERE dedupe_key='capture/'||$1::text AND kind='capture_ocr' AND module_id='fuel'`, capture).Scan(&job); err != nil {
			t.Fatal("the upload must queue a Core capture job of the Fuel file", err)
		}
		return capture, job
	}
	type coreCapture struct {
		capture, job string
		attempts     int
		leased       bool
	}
	read := func(capture, job string) coreCapture {
		t.Helper()
		var c coreCapture
		if err := f.owner.QueryRow(f.ctx, `SELECT c.state,j.state,j.attempts,coalesce(j.lease_until>clock_timestamp(),false)
 FROM core.capture_jobs c,core.jobs j WHERE c.id=$1 AND j.id=$2`, capture, job).Scan(&c.capture, &c.job, &c.attempts, &c.leased); err != nil {
			t.Fatal(err)
		}
		return c
	}
	tickErr := func(recognition bool, contracts func() bool) error {
		cfg := f.app.Cfg
		cfg.OCREnabled = recognition
		background := &worker.Worker{Pool: f.pool, Cfg: cfg, Log: f.app.Log, Contracts: contracts}
		defer func() { _ = background.Close() }()
		return background.Tick(f.ctx)
	}
	tick := func(recognition bool, contracts func() bool) {
		t.Helper()
		if err := tickErr(recognition, contracts); err != nil {
			t.Fatal("actual worker tick", err)
		}
	}
	never := func() bool { return false }
	always := func() bool { return true }
	// untilLeased holds while the job waits and is withdrawn once the worker
	// has leased it.
	untilLeased := func(job string) func() bool {
		return func() bool {
			var state string
			if err := f.owner.QueryRow(f.ctx, "SELECT state FROM core.jobs WHERE id=$1", job).Scan(&state); err != nil {
				t.Error(err)
				return false
			}
			return state != "running"
		}
	}
	expire := func(job string) {
		t.Helper()
		// Owner-only fault injection stands in for the 60 seconds a held lease
		// takes to run out.
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1", job); err != nil {
			t.Fatal(err)
		}
	}
	// untilLocked holds until an uncommitted update of the worker locks the
	// capture: the verdict is withdrawn after the failure recovery updated a
	// Fuel capture and before it commits.
	untilLocked := func(capture string) func() bool {
		return func() bool {
			var id string
			err := f.owner.QueryRow(f.ctx, "SELECT id FROM core.capture_jobs WHERE id=$1 FOR UPDATE SKIP LOCKED", capture).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return false
			}
			if err != nil {
				t.Error(err)
				return false
			}
			return true
		}
	}
	housekeeping := func() string {
		t.Helper()
		var id string
		if err := f.owner.QueryRow(f.ctx, `INSERT INTO core.jobs(household_id,kind,dedupe_key) VALUES($1,'housekeeping','housekeeping/fixture/'||gen_random_uuid()::text) RETURNING id`, f.identity.HouseholdID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// withdrawnOnceLocked holds until an uncommitted update of the worker locks
	// the job and stays withdrawn from then on: the verdict is withdrawn after
	// the claim's update and before it commits.
	withdrawnOnceLocked := func(job string) func() bool {
		withdrawn := false
		return func() bool {
			if withdrawn {
				return false
			}
			var id string
			err := f.owner.QueryRow(f.ctx, "SELECT id FROM core.jobs WHERE id=$1 FOR UPDATE SKIP LOCKED", job).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				withdrawn = true
				return false
			}
			if err != nil {
				t.Error(err)
				return false
			}
			return true
		}
	}
	// traced runs one tick on a pool that records the worker's statements and
	// its reads of the verdict, which always holds.
	traced := func(recognition bool) (*fuelContractTrace, error) {
		t.Helper()
		trace := &fuelContractTrace{}
		config := f.pool.Config()
		config.ConnConfig.Tracer = trace
		pool, err := pgxpool.NewWithConfig(f.ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		cfg := f.app.Cfg
		cfg.OCREnabled = recognition
		background := &worker.Worker{Pool: pool, Cfg: cfg, Log: f.app.Log, Contracts: trace.verdict}
		defer func() { _ = background.Close() }()
		return trace, background.Tick(f.ctx)
	}
	fuelReview := func(data pgx.TraceQueryStartData) bool {
		return strings.HasPrefix(data.SQL, "UPDATE core.capture_jobs c SET state='review'") && len(data.Args) == 4 && data.Args[3] == true
	}
	held := coreCapture{capture: "extracting", job: "running", attempts: 1, leased: true}

	// While the verdict is withdrawn the Fuel capture waits unclaimed, and a
	// recipe capture runs.
	capture, job := upload()
	recipeJob, recipeCapture := seedCaptureWork(t, f, f.app.Store.States()["recipes"].Generation, "extracting", "pending", 0, false)
	tick(false, never)
	if got := read(capture, job); got != (coreCapture{capture: "extracting", job: "pending"}) {
		t.Errorf("a Core capture of a Fuel file was claimed while the verdict was withdrawn: %+v", got)
	}
	if got := read(recipeCapture, recipeJob); got.capture != "review" || got.attempts != 1 {
		t.Errorf("the recipe capture must keep running while Fuel captures wait: %+v", got)
	}
	tick(false, always)
	if got := read(capture, job); got.capture != "review" || got.job != "paused" || got.attempts != 1 {
		t.Errorf("the Fuel capture was not published once the verdict held: %+v", got)
	}

	// The verdict holds at the claim and is withdrawn once the job is leased:
	// with recognition disabled nothing is published.
	capture, job = upload()
	tick(false, untilLeased(job))
	if got := read(capture, job); got != held {
		t.Errorf("a Fuel capture was published after the verdict was withdrawn: %+v", got)
	}
	expire(job)
	tick(false, always)
	if got := read(capture, job); got.capture != "review" || got.job != "paused" || got.attempts != 2 {
		t.Errorf("the held Fuel capture was not published by a later attempt with a current pass: %+v", got)
	}

	// The verdict holds when the claim starts and is withdrawn before it
	// commits: the claim charges no attempt and takes no lease, and the tick
	// claims a recipe capture instead.
	capture, job = upload()
	recipeJob, recipeCapture = seedCaptureWork(t, f, f.app.Store.States()["recipes"].Generation, "extracting", "pending", 0, false)
	// Owner-only fault injection orders the claims: the Fuel capture is due first.
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.jobs SET available_at=clock_timestamp()-CASE WHEN id=$1 THEN interval '2 seconds' ELSE interval '1 second' END
 WHERE id IN($1,$2)`, job, recipeJob); err != nil {
		t.Fatal(err)
	}
	tick(false, withdrawnOnceLocked(job))
	if got := read(capture, job); got != (coreCapture{capture: "extracting", job: "pending"}) {
		t.Errorf("a claim of a Fuel capture committed after the verdict was withdrawn: %+v", got)
	}
	if got := read(recipeCapture, recipeJob); got.capture != "review" || got.attempts != 1 {
		t.Errorf("the held claim must not end the claims of other kinds in the tick: %+v", got)
	}
	tick(false, always)
	if got := read(capture, job); got.capture != "review" || got.job != "paused" || got.attempts != 1 {
		t.Errorf("the Fuel capture whose claim was held was not published with its first attempt: %+v", got)
	}

	// The same with recognition enabled: its result is not published.
	capture, job = upload()
	tick(true, untilLeased(job))
	if got := read(capture, job); got != held {
		t.Errorf("a recognized Fuel capture was published after the verdict was withdrawn: %+v", got)
	}
	expire(job)
	tick(true, always)
	if got := read(capture, job); got.capture != "review" || got.job != "done" || got.attempts != 2 {
		t.Errorf("the held recognized Fuel capture was not published by a later attempt with a current pass: %+v", got)
	}

	// The failure recovery leaves a failed Fuel capture extracting while the
	// verdict is withdrawn and reviews it once the verdict holds.
	capture, job = upload()
	// Owner-only fault injection leaves the job as an expired last attempt.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.jobs SET state='failed',attempts=max_attempts,finished_at=clock_timestamp() WHERE id=$1", job); err != nil {
		t.Fatal(err)
	}
	housekeeping()
	tick(false, never)
	if got := read(capture, job); got.capture != "extracting" {
		t.Errorf("the failure recovery reviewed a Fuel capture while the verdict was withdrawn: %+v", got)
	}
	housekeeping()
	tick(false, always)
	if got := read(capture, job); got.capture != "review" {
		t.Errorf("the failure recovery did not review the failed Fuel capture once the verdict held: %+v", got)
	}

	// The verdict is withdrawn between housekeeping's update of a failed Fuel
	// capture and its commit: the Fuel capture stays extracting, while a
	// failed recipe capture is reviewed and the housekeeping job ends.
	capture, job = upload()
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.jobs SET state='failed',attempts=max_attempts,finished_at=clock_timestamp() WHERE id=$1", job); err != nil {
		t.Fatal(err)
	}
	recipeJob, recipeCapture = seedCaptureWork(t, f, f.app.Store.States()["recipes"].Generation, "extracting", "failed", 5, false)
	recovery := housekeeping()
	tick(false, untilLocked(capture))
	if got := read(capture, job); got.capture != "extracting" {
		t.Errorf("housekeeping reviewed a Fuel capture after the verdict was withdrawn: %+v", got)
	}
	if got := read(recipeCapture, recipeJob); got.capture != "review" {
		t.Errorf("the held Fuel capture must not hold back the recovery of other captures: %+v", got)
	}
	var recoveryState string
	if err := f.owner.QueryRow(f.ctx, "SELECT state FROM core.jobs WHERE id=$1", recovery).Scan(&recoveryState); err != nil || recoveryState != "done" {
		t.Errorf("the held Fuel capture must not hold back the housekeeping job: %q, %v", recoveryState, err)
	}
	housekeeping()
	tick(false, always)
	if got := read(capture, job); got.capture != "review" {
		t.Errorf("housekeeping did not review the held Fuel capture with a current pass: %+v", got)
	}

	// The same when a last attempt fails: the job failure is recorded and the
	// Fuel capture stays extracting until housekeeping finds a current pass.
	capture, job = upload()
	// Owner-only fault injection: a malformed storage key fails the attempt
	// before recognition, as in seedCaptureWork, and this is the last one.
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.jobs SET attempts=max_attempts-1,payload=jsonb_set(payload,'{storage_key}','"invalid-fixture-key"') WHERE id=$1`, job); err != nil {
		t.Fatal(err)
	}
	if err := tickErr(true, untilLocked(capture)); err == nil {
		t.Error("the malformed storage key must fail the last attempt")
	}
	if got := read(capture, job); got != (coreCapture{capture: "extracting", job: "failed", attempts: 5}) {
		t.Errorf("the failed last attempt reviewed a Fuel capture after the verdict was withdrawn: %+v", got)
	}
	housekeeping()
	tick(false, always)
	if got := read(capture, job); got.capture != "review" {
		t.Errorf("housekeeping did not review the Fuel capture of the failed attempt with a current pass: %+v", got)
	}

	// The failure recovery reads the verdict as the last step before its
	// commit, in housekeeping and after a failed last attempt: no savepoint
	// release or other statement runs between the two.
	capture, job = upload()
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.jobs SET state='failed',attempts=max_attempts,finished_at=clock_timestamp() WHERE id=$1", job); err != nil {
		t.Fatal(err)
	}
	housekeeping()
	trace, err := traced(false)
	if err != nil {
		t.Fatal("actual worker tick", err)
	}
	if got := trace.after(fuelReview); !slices.Equal(got, []string{"verdict", "commit"}) {
		t.Errorf("housekeeping must commit right after the verdict it reads for a Fuel capture review: %q", got)
	}
	if got := read(capture, job); got.capture != "review" {
		t.Errorf("the traced housekeeping did not review the failed Fuel capture: %+v", got)
	}
	capture, job = upload()
	if _, err = f.owner.Exec(f.ctx, `UPDATE core.jobs SET attempts=max_attempts-1,payload=jsonb_set(payload,'{storage_key}','"invalid-fixture-key"') WHERE id=$1`, job); err != nil {
		t.Fatal(err)
	}
	if trace, err = traced(true); err == nil {
		t.Error("the malformed storage key must fail the last attempt")
	}
	if got := trace.after(fuelReview); !slices.Equal(got, []string{"verdict", "commit"}) {
		t.Errorf("a failed last attempt must commit right after the verdict it reads for a Fuel capture review: %q", got)
	}
	if got := read(capture, job); got != (coreCapture{capture: "review", job: "failed", attempts: 5}) {
		t.Errorf("the traced failed last attempt did not review its Fuel capture: %+v", got)
	}
}

// TestFuelCaptureReusesOnlyRecognizedCoreText stages Fuel captures from files
// whose Core capture is in manual review. The message of a Core capture that
// recognized nothing, with recognition disabled or failed, is not reused as
// OCR text, even where an older version set a confidence on it, so the Fuel
// capture asks for recognition; text the recognizer produced is still reused.
func TestFuelCaptureReusesOnlyRecognizedCoreText(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, series := fuelModuleNativeVehicle(t, f)
	vid, sid := store.String(vehicle["id"]), store.String(series["id"])
	// The upload queues a Core capture job only while recognition is enabled.
	f.app.Cfg.OCREnabled = true
	f.app.Store.FuelOCREnabled = true
	upload := func() (string, string) {
		t.Helper()
		uploaded, _ := fuelContractUpload(t, f, vid, true)
		capture := strings.TrimPrefix(uploaded.Header.Get("Location"), "/capture/")
		if uploaded.StatusCode != http.StatusSeeOther || !value.ValidUUID(capture) {
			t.Fatal("actual Fuel capture upload", uploaded.StatusCode, uploaded.Header.Get("Location"))
		}
		var attachment string
		if err := f.owner.QueryRow(f.ctx, `SELECT source_attachment_id FROM core.capture_jobs WHERE id=$1`, capture).Scan(&attachment); err != nil {
			t.Fatal(err)
		}
		return capture, attachment
	}
	tick := func(recognition bool) {
		t.Helper()
		cfg := f.app.Cfg
		cfg.OCREnabled = recognition
		background := &worker.Worker{Pool: f.pool, Cfg: cfg, Log: f.app.Log}
		defer func() { _ = background.Close() }()
		if err := background.Tick(f.ctx); err != nil {
			t.Fatal("actual worker tick", err)
		}
	}
	reviewed := func(capture string) {
		t.Helper()
		var state, text string
		if err := f.owner.QueryRow(f.ctx, `SELECT state,coalesce(source_text,'') FROM core.capture_jobs WHERE id=$1`, capture).Scan(&state, &text); err != nil || state != "review" {
			t.Fatal("test requires a Core capture in manual review", state, text, err)
		}
	}
	stage := func(attachment string) (string, string) {
		t.Helper()
		result := fuelModuleCaptureStage(t, f, vid, sid, attachment)
		var state, text string
		if err := f.owner.QueryRow(f.ctx, `SELECT state,source_text FROM fuel.capture_jobs WHERE id=$1`, result.RecordID).Scan(&state, &text); err != nil {
			t.Fatal(err)
		}
		return state, text
	}

	// Recognition disabled: the Core capture keeps a manual-review message.
	capture, attachment := upload()
	tick(false)
	reviewed(capture)
	if state, text := stage(attachment); state != "queued" || text != "" {
		t.Errorf("a Fuel capture reused the message of a Core capture with recognition disabled: %s %q", state, text)
	}

	// Recognition fails: it leaves its message without a confidence. The job
	// reads a file that is no image, so recognition fails with and without a
	// recognizer in the test environment.
	capture, attachment = upload()
	unreadable := value.UUID()
	// Owner-only fault injection: the capture job reads a file that is no image.
	if err := os.WriteFile(filepath.Join(f.app.Cfg.UploadDir, unreadable), []byte("SYNTHETIC no image"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.jobs SET payload=jsonb_set(payload,'{storage_key}',to_jsonb($2::text))
 WHERE dedupe_key='capture/'||$1::text AND kind='capture_ocr' AND module_id='fuel'`, capture, unreadable); err != nil {
		t.Fatal(err)
	}
	tick(true)
	reviewed(capture)
	var confident bool
	var message string
	if err := f.owner.QueryRow(f.ctx, `SELECT confidence IS NOT NULL,source_text FROM core.capture_jobs WHERE id=$1`, capture).Scan(&confident, &message); err != nil ||
		confident || message != store.CaptureRecognitionFailedText {
		t.Errorf("a failed recognition must leave its message without a confidence: %t %q %v", confident, message, err)
	}
	if state, text := stage(attachment); state != "queued" || text != "" {
		t.Errorf("a Fuel capture reused the message of a Core capture whose recognition failed: %s %q", state, text)
	}

	// An older version also set a confidence on the failure message: it is
	// not reused either.
	capture, attachment = upload()
	tick(false)
	reviewed(capture)
	// Owner-only fault injection stands in for the Core capture an older
	// version left after a failed recognition.
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.capture_jobs SET source_text=$2,confidence='{"requires_review":true}' WHERE id=$1`, capture, store.CaptureRecognitionFailedText); err != nil {
		t.Fatal(err)
	}
	if state, text := stage(attachment); state != "queued" || text != "" {
		t.Errorf("a Fuel capture reused the failure message an older version left with a confidence: %s %q", state, text)
	}

	// Text the recognizer produced is reused.
	capture, attachment = upload()
	tick(false)
	reviewed(capture)
	// Owner-only fault injection stands in for a recognizer that read the file.
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.capture_jobs SET source_text='Kilometerstand: 1234 km',confidence='{"requires_review":true}' WHERE id=$1`, capture); err != nil {
		t.Fatal(err)
	}
	if state, text := stage(attachment); state != "review" || text != "Kilometerstand: 1234 km" {
		t.Errorf("a Fuel capture must reuse the text the recognizer produced: %s %q", state, text)
	}
}

// TestFuelContractCaptureRechecksTheVerdictBeforePublishing withdraws the
// verdict before a capture job's claim commits, which charges no attempt, and
// after the job was leased: once through the worker, once while recognition
// runs, once while the result is published. Nothing is published until a
// later attempt finds a current pass; each attempt held after its claim costs
// one of the job's five. A verdict withdrawn before an expiry commits leaves
// the job as it was.
func TestFuelContractCaptureRechecksTheVerdictBeforePublishing(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, series := fuelModuleNativeVehicle(t, f)
	vid, sid := store.String(vehicle["id"]), store.String(series["id"])
	attachment := fuelModuleCaptureUpload(t, f, vid)
	f.app.Store.FuelOCREnabled = true
	job := fuelModuleCaptureStage(t, f, vid, sid, attachment)
	type captureState struct {
		state, text, suggestions, code string
		attempts, transitions          int
		leased                         bool
	}
	read := func() (captureState, error) {
		var c captureState
		err := f.owner.QueryRow(f.ctx, `SELECT state,source_text,suggestions::text,coalesce(error_code,''),attempts,
 (SELECT count(*) FROM fuel.capture_transitions),lease_token IS NOT NULL FROM fuel.capture_jobs WHERE id=$1`, job.RecordID).
			Scan(&c.state, &c.text, &c.suggestions, &c.code, &c.attempts, &c.transitions, &c.leased)
		return c, err
	}
	staged, err := read()
	if err != nil || staged.state != "queued" || staged.attempts != 0 || staged.transitions != 0 {
		t.Fatal("test requires a queued capture job", staged, err)
	}
	held := func(attempts int) {
		t.Helper()
		c, err := read()
		if err != nil || c.state != "running" || !c.leased || c.attempts != attempts || c.text != staged.text ||
			c.suggestions != staged.suggestions || c.code != "" || c.transitions != 0 {
			t.Fatalf("a proposal was published although the verdict was withdrawn: %+v, staged %+v, %v", c, staged, err)
		}
	}
	expire := func() {
		t.Helper()
		// Owner-only fault injection stands in for the 45 seconds a held lease
		// takes to run out.
		if _, err := f.owner.Exec(f.ctx, `UPDATE fuel.capture_jobs SET lease_until=clock_timestamp()-interval '1 second',version=version+1 WHERE id=$1`, job.RecordID); err != nil {
			t.Fatal(err)
		}
	}
	recognizer := func(recognized *int) func(context.Context, store.FuelCaptureSource) (string, error) {
		return func(context.Context, store.FuelCaptureSource) (string, error) {
			*recognized++
			return "Kilometerstand: 1234 km", nil
		}
	}

	// The verdict holds when the housekeeping starts and is withdrawn before
	// the claim commits: no attempt is charged and nothing is recognized.
	claimAsked, recognized := 0, 0
	f.app.Store.FuelContracts = func() bool { claimAsked++; return claimAsked == 1 }
	if err := f.app.Store.FuelModuleCaptureHousekeeping(f.ctx, true, recognizer(&recognized)); err != nil {
		t.Fatal("capture housekeeping with a verdict withdrawn at the claim", err)
	}
	if got, err := read(); err != nil || got != staged || recognized != 0 || claimAsked != 2 {
		t.Fatalf("a claim committed after the verdict was withdrawn: %+v, staged %+v, recognized %d, asked %d, %v", got, staged, recognized, claimAsked, err)
	}
	f.app.Store.FuelContracts = nil

	// The worker's verdict holds when its tick starts and is withdrawn once
	// the job is leased.
	background := &worker.Worker{Pool: f.pool, Cfg: f.app.Cfg, Log: f.app.Log, Contracts: func() bool {
		c, err := read()
		if err != nil {
			t.Error(err)
			return false
		}
		return c.state != "running"
	}}
	defer func() { _ = background.Close() }()
	if err := background.Tick(f.ctx); err != nil {
		t.Fatal("actual worker tick", err)
	}
	held(1)

	// The verdict is withdrawn while recognition runs.
	expire()
	holds := true
	f.app.Store.FuelContracts = func() bool { return holds }
	recognized = 0
	err = f.app.Store.FuelModuleCaptureHousekeeping(f.ctx, true, func(context.Context, store.FuelCaptureSource) (string, error) {
		recognized++
		holds = false
		return "Kilometerstand: 1234 km", nil
	})
	if err != nil || recognized != 1 {
		t.Fatal("capture housekeeping with a withdrawn verdict", recognized, err)
	}
	held(2)

	// The verdict holds through the claim and recognition and is withdrawn
	// while the result is published: the publication is rolled back.
	expire()
	asked := 0
	f.app.Store.FuelContracts = func() bool { asked++; return asked <= 3 }
	if err = f.app.Store.FuelModuleCaptureHousekeeping(f.ctx, true, func(context.Context, store.FuelCaptureSource) (string, error) {
		return "Kilometerstand: 1234 km", nil
	}); err != nil {
		t.Fatal("capture housekeeping with a verdict withdrawn at publication", err)
	}
	held(3)
	if asked != 4 {
		t.Fatalf("the start, the claim, the end of recognition and the publication must each ask for the verdict once: asked %d times", asked)
	}

	// A later attempt with a current pass publishes its proposal.
	expire()
	holds = true
	f.app.Store.FuelContracts = func() bool { return holds }
	if err = f.app.Store.FuelModuleCaptureHousekeeping(f.ctx, true, func(context.Context, store.FuelCaptureSource) (string, error) {
		return "Kilometerstand: 1234 km", nil
	}); err != nil {
		t.Fatal(err)
	}
	var state, reading string
	var attempts int
	if err = f.owner.QueryRow(f.ctx, `SELECT state,suggestions->'values'->>'odometer',attempts FROM fuel.capture_jobs WHERE id=$1`, job.RecordID).
		Scan(&state, &reading, &attempts); err != nil || state != "review" || reading != "1234" || attempts != 4 {
		t.Fatal("the proposal was not published once the verdict held again", state, reading, attempts, err)
	}

	// A job whose attempts are used up is expired: the verdict is withdrawn
	// before the expiry commits, and the job stays queued.
	spent := fuelModuleCaptureStage(t, f, vid, sid, attachment)
	// Owner-only fault injection: the job used up its five attempts.
	if _, err = f.owner.Exec(f.ctx, `UPDATE fuel.capture_jobs SET attempts=5,version=version+1 WHERE id=$1`, spent.RecordID); err != nil {
		t.Fatal(err)
	}
	expiryAsked := 0
	recognized = 0
	f.app.Store.FuelContracts = func() bool { expiryAsked++; return expiryAsked == 1 }
	if err = f.app.Store.FuelModuleCaptureHousekeeping(f.ctx, true, recognizer(&recognized)); err != nil {
		t.Fatal("capture housekeeping with a verdict withdrawn at the expiry", err)
	}
	if err = f.owner.QueryRow(f.ctx, `SELECT state FROM fuel.capture_jobs WHERE id=$1`, spent.RecordID).Scan(&state); err != nil || state != "queued" || expiryAsked != 2 {
		t.Fatal("an expiry committed after the verdict was withdrawn", state, expiryAsked, err)
	}
	f.app.Store.FuelContracts = nil
	if err = f.app.Store.FuelModuleCaptureHousekeeping(f.ctx, true, recognizer(&recognized)); err != nil {
		t.Fatal(err)
	}
	if err = f.owner.QueryRow(f.ctx, `SELECT state FROM fuel.capture_jobs WHERE id=$1`, spent.RecordID).Scan(&state); err != nil || state != "expired" || recognized != 0 {
		t.Fatal("the spent job was not expired once the verdict held", state, recognized, err)
	}
}

// TestFuelContractHoldsBackSegmentProjections runs the projection
// housekeeping with the store's contract verdict false and then true. While
// it is false, a queued rebuild is not claimed, a due ready projection is not
// invalidated and a stale projection without a job is not scheduled; a verdict
// withdrawn while segments are built commits nothing, and neither does one
// withdrawn before the invalidation or scheduling commits, before a job's
// retargeting commits or before a failed build is recorded. With a current
// pass each of them runs as before.
func TestFuelContractHoldsBackSegmentProjections(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, series := fuelModuleNativeVehicle(t, f)
	vid, sid := store.String(vehicle["id"]), store.String(series["id"])
	today := fuelModuleReadNativeDay(t, f)
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -3), "100", "5", "500", "SYNTHETIC anchor")
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -2), "200", "5", "500", "SYNTHETIC closing")
	type projection struct {
		status         string
		source, built  int64
		jobs, segments int
		leased         bool
	}
	read := func() projection {
		t.Helper()
		var p projection
		if err := f.owner.QueryRow(f.ctx, `SELECT s.status,s.source_version,s.built_version,
 (SELECT count(*) FROM fuel.segment_jobs j WHERE j.household_id=s.household_id AND j.vehicle_id=s.vehicle_id),
 (SELECT count(*) FROM fuel.consumption_segments c WHERE c.household_id=s.household_id AND c.vehicle_id=s.vehicle_id AND c.source_version=s.source_version),
 EXISTS(SELECT 1 FROM fuel.segment_jobs j WHERE j.household_id=s.household_id AND j.vehicle_id=s.vehicle_id AND j.lease_until IS NOT NULL)
 FROM fuel.segment_state s WHERE s.household_id=$1 AND s.vehicle_id=$2`, f.identity.HouseholdID, vid).
			Scan(&p.status, &p.source, &p.built, &p.jobs, &p.segments, &p.leased); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tables := func() map[string]string {
		t.Helper()
		digests := map[string]string{}
		for _, relation := range []string{"segment_state", "segment_jobs", "consumption_segments"} {
			var digest string
			// Fixture-only owner observation of the derived Fuel tables.
			if err := f.owner.QueryRow(f.ctx, `SELECT encode(sha256(convert_to(coalesce(jsonb_agg(to_jsonb(r) ORDER BY to_jsonb(r)::text)::text,'[]'),'UTF8')),'hex') FROM `+
				pgx.Identifier{"fuel", relation}.Sanitize()+` r`).Scan(&digest); err != nil {
				t.Fatal(err)
			}
			digests[relation] = digest
		}
		return digests
	}
	holds := false
	f.app.Store.FuelContracts = func() bool { return holds }
	held := func(stage string, limit int) {
		t.Helper()
		before := tables()
		if err := f.app.Store.FuelModuleHousekeeping(f.ctx, limit); err != nil {
			t.Fatal(stage, err)
		}
		for relation, digest := range tables() {
			if before[relation] == "" || digest != before[relation] {
				t.Errorf("%s: projection housekeeping changed %s without a current contract pass", stage, relation)
			}
		}
	}
	housekeeping := func() projection {
		t.Helper()
		holds = true
		if err := f.app.Store.FuelModuleHousekeeping(f.ctx, 8); err != nil {
			t.Fatal(err)
		}
		holds = false
		return read()
	}
	inject := func(statement string) {
		t.Helper()
		// Owner-only fault injection stands in for the passage of time.
		if _, err := f.owner.Exec(f.ctx, statement, f.identity.HouseholdID, vid); err != nil {
			t.Fatal(err)
		}
	}

	// A fill-up queued a rebuild: segment work claims nothing.
	if queued := read(); queued.status != "pending" || queued.jobs != 1 || queued.leased || queued.segments != 0 {
		t.Fatal("test requires a queued rebuild", queued)
	}
	held("queued rebuild", 8)
	built := housekeeping()
	if built.status != "ready" || built.built != built.source || built.jobs != 0 || built.segments == 0 {
		t.Fatal("a queued rebuild with a current pass", built)
	}

	// A ready projection whose cutoff lies before the fill-ups is due: it is
	// not invalidated.
	inject(`UPDATE fuel.segment_state SET checkpoint=jsonb_set(checkpoint,'{as_of}','"2000-01-01"') WHERE household_id=$1 AND vehicle_id=$2`)
	held("due ready projection", 8)
	if got := housekeeping(); got.source != built.source+1 || got.status != "ready" || got.built != got.source || got.jobs != 0 {
		t.Fatal("a due ready projection with a current pass", got, built)
	}

	// A stale projection without a job is not scheduled.
	inject(`UPDATE fuel.segment_state SET built_version=built_version-1 WHERE household_id=$1 AND vehicle_id=$2`)
	held("stale projection without a job", 8)
	if got := housekeeping(); got.status != "ready" || got.built != got.source || got.jobs != 0 {
		t.Fatal("a stale projection with a current pass", got)
	}

	// The verdict holds for the housekeeping, its two bookkeeping steps and
	// the claim and is withdrawn before the built segments commit.
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -1), "300", "5", "500", "SYNTHETIC later")
	queued := read()
	asked := 0
	f.app.Store.FuelContracts = func() bool { asked++; return asked <= 4 }
	held("verdict withdrawn while segments were built", 1)
	if asked != 5 {
		t.Fatalf("the housekeeping, its two bookkeeping steps, the claim and the commit must each ask for the verdict once: asked %d times", asked)
	}
	if got := read(); got != queued {
		t.Fatalf("a build was committed after the verdict was withdrawn: %+v, before %+v", got, queued)
	}
	f.app.Store.FuelContracts = func() bool { return holds }
	rebuilt := housekeeping()
	if rebuilt.status != "ready" || rebuilt.source != queued.source || rebuilt.built != rebuilt.source || rebuilt.jobs != 0 {
		t.Fatal("the rebuild after the verdict returned", rebuilt, queued)
	}

	// withdrawnAfter holds for the first n reads of the verdict and is
	// withdrawn from then on; each stage checks how often it was read.
	withdrawnAfter := func(n int) *int {
		count := 0
		f.app.Store.FuelContracts = func() bool { count++; return count <= n }
		return &count
	}
	// The verdict holds when the housekeeping starts and is withdrawn before
	// its invalidation of a due ready projection commits.
	inject(`UPDATE fuel.segment_state SET checkpoint=jsonb_set(checkpoint,'{as_of}','"2000-01-01"') WHERE household_id=$1 AND vehicle_id=$2`)
	count := withdrawnAfter(1)
	held("due ready projection withdrawn before its invalidation committed", 8)
	if *count != 2 {
		t.Fatalf("the housekeeping and its invalidation must each ask for the verdict once: asked %d times", *count)
	}
	f.app.Store.FuelContracts = func() bool { return holds }
	if got := housekeeping(); got.source != rebuilt.source+1 || got.status != "ready" || got.built != got.source || got.jobs != 0 {
		t.Fatal("the due ready projection after the verdict returned", got, rebuilt)
	}

	// The same before the scheduling of a stale projection commits.
	inject(`UPDATE fuel.segment_state SET built_version=built_version-1 WHERE household_id=$1 AND vehicle_id=$2`)
	count = withdrawnAfter(2)
	held("stale projection withdrawn before its scheduling committed", 8)
	if *count != 3 {
		t.Fatalf("the housekeeping, its invalidation and its scheduling must each ask for the verdict once: asked %d times", *count)
	}
	f.app.Store.FuelContracts = func() bool { return holds }
	if got := housekeeping(); got.status != "ready" || got.built != got.source || got.jobs != 0 {
		t.Fatal("the stale projection after the verdict returned", got)
	}

	// A queued job whose projection moved on is retargeted before it is
	// built: the verdict is withdrawn before that retargeting commits.
	fuelModuleReadNativeFill(t, f, vid, sid, today, "400", "5", "500", "SYNTHETIC retarget")
	inject(`UPDATE fuel.segment_state SET source_version=source_version+1 WHERE household_id=$1 AND vehicle_id=$2`)
	moved := read()
	count = withdrawnAfter(4)
	held("job retargeting withdrawn before its commit", 8)
	if *count != 5 {
		t.Fatalf("the housekeeping, its two bookkeeping steps, the claim and the retargeting must each ask for the verdict once: asked %d times", *count)
	}
	f.app.Store.FuelContracts = func() bool { return holds }
	if got := housekeeping(); got.status != "ready" || got.source != moved.source || got.built != got.source || got.jobs != 0 {
		t.Fatal("the retargeted rebuild after the verdict returned", got, moved)
	}

	// A build fails because the household is locked, and the verdict is
	// withdrawn before the failure is recorded: the job stays as it was.
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -10), "50", "5", "500", "SYNTHETIC failure")
	failing := read()
	lock, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Owner-only fault injection: the build's NOWAIT household lock fails.
	if _, err = lock.Exec(f.ctx, "SELECT id FROM core.households WHERE id=$1 FOR UPDATE", f.identity.HouseholdID); err != nil {
		_ = lock.Rollback(f.ctx)
		t.Fatal(err)
	}
	before := tables()
	count = withdrawnAfter(4)
	buildErr := f.app.Store.FuelModuleHousekeeping(f.ctx, 1)
	if err = lock.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if buildErr == nil {
		t.Error("the build must fail while the household is locked")
	}
	if *count != 5 {
		t.Errorf("the housekeeping, its two bookkeeping steps, the claim and the failure record must each ask for the verdict once: asked %d times", *count)
	}
	for relation, digest := range tables() {
		if digest != before[relation] {
			t.Errorf("a failed build recorded its failure in %s after the verdict was withdrawn", relation)
		}
	}
	f.app.Store.FuelContracts = func() bool { return holds }
	if got := housekeeping(); got.status != "ready" || got.source != failing.source || got.built != got.source || got.jobs != 0 {
		t.Fatal("the rebuild after the failed attempt and the returned verdict", got, failing)
	}

	// A build fails while a fill-up save holds the projection's state, which
	// the save's trigger locks before the job: the failure record waits for
	// the state without holding the job, so it cannot deadlock with the save,
	// and it commits once the save has.
	fuelModuleReadNativeFill(t, f, vid, sid, today.AddDate(0, 0, -20), "25", "5", "500", "SYNTHETIC lock order")
	ordered := read()
	f.app.Store.FuelContracts = func() bool { return true }
	save, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = save.Rollback(f.ctx) }()
	// Owner-only fault injection: the household lock fails the build, and the
	// projection's state is locked as by the trigger of a save.
	if _, err = save.Exec(f.ctx, "SELECT id FROM core.households WHERE id=$1 FOR UPDATE", f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	if _, err = save.Exec(f.ctx, "SELECT vehicle_id FROM fuel.segment_state WHERE household_id=$1 AND vehicle_id=$2 FOR UPDATE", f.identity.HouseholdID, vid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.app.Store.FuelModuleHousekeeping(f.ctx, 1) }()
	waiting := false
	for deadline := time.Now().Add(20 * time.Second); !waiting && err == nil && time.Now().Before(deadline); {
		if err = save.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks l WHERE NOT l.granted AND pg_backend_pid()=ANY(pg_blocking_pids(l.pid)))`).Scan(&waiting); err == nil && !waiting {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if err != nil || !waiting {
		_ = save.Rollback(f.ctx)
		t.Fatal("the failure record must wait for the state the save holds", err, <-done)
	}
	// The trigger of the save takes the job next.
	var job string
	err = save.QueryRow(f.ctx, "SELECT vehicle_id FROM fuel.segment_jobs WHERE household_id=$1 AND vehicle_id=$2 FOR UPDATE SKIP LOCKED", f.identity.HouseholdID, vid).Scan(&job)
	if errors.Is(err, pgx.ErrNoRows) {
		t.Error("the failure record held the job while it waited for the state: the save's trigger would deadlock with it")
	} else if err != nil {
		t.Error(err)
	}
	if err = save.Commit(f.ctx); err != nil {
		t.Error("the save must commit", err)
	}
	if buildErr := <-done; buildErr == nil {
		t.Error("the build must fail while the household is locked")
	}
	var state string
	var attempts int
	if err = f.owner.QueryRow(f.ctx, "SELECT state,attempts FROM fuel.segment_jobs WHERE household_id=$1 AND vehicle_id=$2", f.identity.HouseholdID, vid).Scan(&state, &attempts); err != nil || state != "failed" || attempts != 1 {
		t.Errorf("the failure record must commit after the save: %q %d %v", state, attempts, err)
	}
	inject(`UPDATE fuel.segment_jobs SET next_attempt_at=clock_timestamp() WHERE household_id=$1 AND vehicle_id=$2`)
	f.app.Store.FuelContracts = func() bool { return holds }
	if got := housekeeping(); got.status != "ready" || got.source != ordered.source || got.built != got.source || got.jobs != 0 {
		t.Fatal("the rebuild after the recorded failure", got, ordered)
	}
}
