//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/backupplan"
	"household/internal/updatecheck"
	"household/internal/value"
	"household/internal/worker"

	"github.com/jackc/pgx/v5"
)

var backupFixtureSnapshot = "0123abcd" + strings.Repeat("e", 56)

func TestArchiveUploadQueuesOnlyAProbeAndExceedsOrdinaryFormLimit(t *testing.T) {
	f := newIntegrationFixture(t)
	directory := t.TempDir()
	t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", directory)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_settings(household_id,service_seen_at)
 VALUES($1,now()) ON CONFLICT(household_id) DO UPDATE SET service_seen_at=now()`, f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	const route = "/api/v1/core/backup/upload"
	response, _, err := f.request("POST", route, f.token, "", "application/octet-stream", strings.NewReader("no csrf"), nil)
	if err != nil || response.StatusCode != 403 {
		t.Fatalf("missing CSRF: %v, %v", response, err)
	}
	// Deliberately above the ordinary 12 MiB limit. The worker, rather than the
	// admission route, authenticates the archive before any restore is possible.
	data := make([]byte, 13<<20)
	copy(data, "age-encryption.org/v1\n")
	response, body, err := f.request("POST", route, f.token, f.app.Auth.CSRF(f.token, "session"), "application/octet-stream", bytes.NewReader(data), nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("archive stage: %v, %s, %v", response, body, err)
	}
	var reply map[string]string
	if err = json.Unmarshal(body, &reply); err != nil || !value.ValidUUID(reply["id"]) {
		t.Fatalf("archive stage receipt: %v, %v", reply, err)
	}
	var snapshot, kind, state string
	if err = f.owner.QueryRow(f.ctx, "SELECT snapshot_reference,kind,state FROM core.backup_jobs WHERE id=$1", reply["id"]).Scan(&snapshot, &kind, &state); err != nil {
		t.Fatal(err)
	}
	if kind != "verify" || state != "requested" {
		t.Fatalf("upload queued %s/%s", kind, state)
	}
	stat, err := os.Stat(filepath.Join(directory, backupplan.ExchangeName("import", snapshot)))
	if err != nil || stat.Size() != int64(len(data)) {
		t.Fatalf("archive staging: %v, %v", stat, err)
	}
	if status, _ := backupForm(f, "/settings/backup/jobs", url.Values{
		"kind": {"restore"}, "target": {"local"}, "snapshot": {snapshot}, "confirmation": {backupplan.RestoreConfirmation(snapshot)},
	}); status != 422 {
		t.Fatalf("unverified upload became eligible for live restore: %d", status)
	}
}

// testLogWriter shows server-side failures of a request in the test output.
type testLogWriter struct{ t *testing.T }

func (w testLogWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

func backupForm(f *integrationFixture, path string, values url.Values) (int, map[string]string) {
	response, body, err := f.request("POST", path, f.token, f.app.Auth.CSRF(f.token, "session"), "application/x-www-form-urlencoded", strings.NewReader(values.Encode()), nil)
	if err != nil {
		return 0, nil
	}
	result := map[string]string{}
	_ = json.Unmarshal(body, &result)
	return response.StatusCode, result
}

// seedBackupRun records a completed local snapshot with the current schema.
func seedBackupRun(t *testing.T, f *integrationFixture, snapshot string, compatible bool) {
	t.Helper()
	schemas := map[string]int{}
	var raw []byte
	rows, err := f.owner.Query(f.ctx, `SELECT 'core',version FROM core.schema_migrations UNION ALL SELECT 'shopping',version FROM shopping.schema_migrations
 UNION ALL SELECT 'fuel',version FROM fuel.schema_migrations UNION ALL SELECT 'recipes',version FROM recipes.schema_migrations
 UNION ALL SELECT 'pantry',version FROM pantry.schema_migrations UNION ALL SELECT 'expenses',version FROM expenses.schema_migrations
 UNION ALL SELECT 'chores',version FROM chores.schema_migrations UNION ALL SELECT 'meters',version FROM meters.schema_migrations
 UNION ALL SELECT 'documents',version FROM documents.schema_migrations UNION ALL SELECT 'mealplan',version FROM mealplan.schema_migrations`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var schema string
		var version int
		if err = rows.Scan(&schema, &version); err != nil {
			t.Fatal(err)
		}
		schemas[schema] = version
	}
	rows.Close()
	if !compatible {
		schemas["core"]--
	}
	raw, _ = json.Marshal(schemas)
	if _, err = f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,finished_at,total_bytes)
 VALUES('complete','0.1.0','/data/backups','local',$1,$2,now(),12345)`, snapshot, raw); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRequestsAreValidatedAndOnlyCancellable(t *testing.T) {
	f := newIntegrationFixture(t)
	f.app.Log = slog.New(slog.NewTextHandler(testLogWriter{t}, &slog.HandlerOptions{Level: slog.LevelError}))
	seedBackupRun(t, f, backupFixtureSnapshot, true)
	old := "ffffffff" + backupFixtureSnapshot[8:]
	seedBackupRun(t, f, old, false)

	status, body := backupForm(f, "/settings/backup/jobs", url.Values{"kind": {"backup"}, "target": {"local"}})
	if status != 200 || !value.ValidUUID(body["id"]) {
		t.Fatalf("backup request: %d %v", status, body)
	}
	backupJob := body["id"]
	if status, _ = backupForm(f, "/settings/backup/jobs", url.Values{"kind": {"backup"}, "target": {"local"}}); status != 422 {
		t.Fatalf("duplicate pending backup request: %d", status)
	}
	for name, values := range map[string]url.Values{
		"unknown kind":        {"kind": {"wipe"}, "target": {"local"}},
		"offsite unavailable": {"kind": {"backup"}, "target": {"both"}},
		"verify no snapshot":  {"kind": {"verify"}, "target": {"local"}},
		"verify unknown":      {"kind": {"verify"}, "target": {"local"}, "snapshot": {"aa" + backupFixtureSnapshot[2:]}},
		"restore wrong text":  {"kind": {"restore"}, "target": {"local"}, "snapshot": {backupFixtureSnapshot}, "confirmation": {"WIEDERHERSTELLEN FFFFFFFF"}},
		"restore old schema":  {"kind": {"restore"}, "target": {"local"}, "snapshot": {old}, "confirmation": {backupplan.RestoreConfirmation(old)}},
		"discard nothing":     {"kind": {"discard_previous"}, "target": {"local"}},
	} {
		if status, _ = backupForm(f, "/settings/backup/jobs", values); status != 422 {
			t.Fatalf("%s: %d", name, status)
		}
	}
	// A restore needs a sign-in confirmed within ten minutes.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.sessions SET reauthenticated_at=now()-interval '1 hour' WHERE id=$1", f.identity.SessionID); err != nil {
		t.Fatal(err)
	}
	restore := url.Values{"kind": {"restore"}, "target": {"local"}, "snapshot": {backupFixtureSnapshot}, "confirmation": {strings.ToLower(backupplan.RestoreConfirmation(backupFixtureSnapshot))}}
	if status, body = backupForm(f, "/settings/backup/jobs", restore); status != 422 || body["code"] != "reauth_required" {
		t.Fatalf("stale restore request: %d %v", status, body)
	}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.sessions SET reauthenticated_at=now() WHERE id=$1", f.identity.SessionID); err != nil {
		t.Fatal(err)
	}
	if status, body = backupForm(f, "/settings/backup/jobs", restore); status != 200 {
		t.Fatalf("fresh restore request: %d %v", status, body)
	}
	restoreJob := body["id"]
	var session, confirmation string
	if err := f.owner.QueryRow(f.ctx, "SELECT requested_session::text,confirmation FROM core.backup_jobs WHERE id=$1 AND state='requested'", restoreJob).Scan(&session, &confirmation); err != nil || session != f.identity.SessionID {
		t.Fatalf("restore request row: %q %v", session, err)
	}
	if status, _ = backupForm(f, "/settings/backup/jobs", restore); status != 422 {
		t.Fatalf("second active restore: %d", status)
	}

	// The web role can create requests and cancel unclaimed ones, nothing else.
	for name, statement := range map[string]string{
		"claim":        "UPDATE core.backup_jobs SET state='running' WHERE id=$1",
		"result":       "UPDATE core.backup_jobs SET state='complete',result_code='ok',finished_at=now() WHERE id=$1",
		"drain column": "UPDATE core.backup_jobs SET app_drained_at=now() WHERE id=$1",
		"delete":       "DELETE FROM core.backup_jobs WHERE id=$1",
	} {
		if _, err := f.pool.Exec(f.ctx, statement, backupJob); err == nil {
			t.Fatalf("web role could %s backup work", name)
		}
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO core.backup_jobs(household_id,kind,target,requested_by,state) VALUES($1,'backup','local',$2,'running')`, f.identity.HouseholdID, f.identity.UserID); err == nil {
		t.Fatal("web role inserted claimed work")
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO core.backup_jobs(household_id,kind,target) VALUES($1,'offsite_test','offsite')`, f.identity.HouseholdID); err == nil {
		t.Fatal("web role inserted work without a requester")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE core.backup_settings SET service_seen_at=now()`); err == nil {
		t.Fatal("web role wrote a service column")
	}
	var drained bool
	if err := f.pool.QueryRow(f.ctx, "SELECT core.acknowledge_backup_drain($1)", restoreJob).Scan(&drained); err != nil || drained {
		t.Fatalf("drain acknowledged for unclaimed restore: %v %v", drained, err)
	}
	if status, _ = backupForm(f, "/settings/backup/jobs/"+backupJob+"/cancel", url.Values{}); status != 200 {
		t.Fatalf("cancel: %d", status)
	}
	if status, _ = backupForm(f, "/settings/backup/jobs/"+backupJob+"/cancel", url.Values{}); status != 409 {
		t.Fatalf("cancel twice: %d", status)
	}
	var actions int
	if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.audit_log WHERE action IN('backup_requested','backup_cancelled')").Scan(&actions); err != nil || actions != 3 {
		t.Fatalf("semantic audit events = %d %v", actions, err)
	}
	// A client that names JSON with a parameter and posts the token as a form
	// field gets JSON, as fail would answer it, not the HTML message page.
	form := url.Values{"kind": {"backup"}, "target": {"local"}, "csrf": {f.app.Auth.CSRF(f.token, "session")}}
	request, err := http.NewRequestWithContext(f.ctx, "POST", f.server.URL+"/settings/backup/jobs", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json; charset=utf-8")
	formResponse, err := f.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	formBody, err := io.ReadAll(formResponse.Body)
	_ = formResponse.Body.Close()
	created := map[string]string{}
	if err != nil || formResponse.StatusCode != 200 || !strings.HasPrefix(formResponse.Header.Get("Content-Type"), "application/json") ||
		json.Unmarshal(formBody, &created) != nil || !value.ValidUUID(created["id"]) {
		t.Errorf("JSON form request: %d %q %.120s %v", formResponse.StatusCode, formResponse.Header.Get("Content-Type"), formBody, err)
	}

	// Other roles see neither the pages nor the API; a job they may not see is
	// forbidden, not missing.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.memberships SET role='editor' WHERE user_id=$1", f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/settings/backup", "/settings/system", "/api/v1/core/backup", "/api/v1/core/backup/jobs/" + backupJob} {
		response, _, err := f.request("GET", path, f.token, "", "", nil, nil)
		if err != nil || response.StatusCode != 403 {
			t.Errorf("editor at %s: %v %v", path, response, err)
		}
	}
	if status, _ = backupForm(f, "/settings/backup/jobs", url.Values{"kind": {"backup"}, "target": {"local"}}); status != 403 {
		t.Fatalf("editor request: %d", status)
	}
	if status, _ = backupForm(f, "/settings/backup/jobs/"+restoreJob+"/cancel", url.Values{}); status != 403 {
		t.Errorf("editor cancel: %d", status)
	}
}

func TestBackupPagesAndSettings(t *testing.T) {
	f := newIntegrationFixture(t)
	seedBackupRun(t, f, backupFixtureSnapshot, true)
	for _, path := range []string{"/settings/backup", "/settings/system"} {
		response, body, err := f.request("GET", path, f.token, "", "", nil, map[string]string{"Accept": "text/html"})
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("%s: %v %v", path, response, err)
		}
		if path == "/settings/backup" && (!strings.Contains(string(body), backupFixtureSnapshot) || !strings.Contains(string(body), "WIEDERHERSTELLEN 0123ABCD")) {
			t.Fatal("backup page lacks the restore point and its confirmation")
		}
	}
	response, body, err := f.request("GET", "/api/v1/core/backup", f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("overview: %v %v", response, err)
	}
	var overview struct {
		SettingsVersion int64            `json:"settings_version"`
		LocalSnapshots  []backupSnapshot `json:"local_snapshots"`
		ServiceOnline   bool             `json:"service_online"`
	}
	if err = json.Unmarshal(body, &overview); err != nil || len(overview.LocalSnapshots) != 1 || !overview.LocalSnapshots[0].Compatible || overview.ServiceOnline {
		t.Fatalf("overview = %+v %v", overview, err)
	}
	settings := url.Values{"version": {"0"}, "local_time": {"02:30"}, "local_interval_hours": {"12"}, "keep_daily": {"10"}, "keep_weekly": {"5"},
		"keep_monthly": {"6"}, "offsite_enabled": {"on"}, "offsite_interval_hours": {"168"}, "offsite_keep_daily": {"3"}, "offsite_keep_weekly": {"2"},
		"offsite_keep_monthly": {"1"}, "probe_interval_days": {"14"}, "probe_target": {"offsite"}}
	if status, result := backupForm(f, "/settings/backup/settings", settings); status != 200 {
		t.Fatalf("save settings: %d %v", status, result)
	}
	if status, _ := backupForm(f, "/settings/backup/settings", settings); status != 409 {
		t.Fatalf("stale settings version: %d", status)
	}
	settings.Set("version", "1")
	settings.Set("local_interval_hours", "5")
	if status, _ := backupForm(f, "/settings/backup/settings", settings); status != 422 {
		t.Fatalf("invalid interval: %d", status)
	}
	var localTime time.Time
	var interval, probe int
	var target string
	if err = f.owner.QueryRow(f.ctx, "SELECT local_time,local_interval_hours,probe_interval_days,probe_target FROM core.backup_settings").Scan(&localTime, &interval, &probe, &target); err != nil ||
		localTime.Format("15:04") != "02:30" || interval != 12 || probe != 14 || target != "offsite" {
		t.Fatalf("stored settings: %s %d %d %s %v", localTime.Format("15:04"), interval, probe, target, err)
	}
	// A failed update lookup is retried at the next hourly tick; the system
	// page says so in both languages.
	updates := updatecheck.New(func() string { return "unknown" })
	updates.Client = &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("offline")
	}}}
	if result := updates.Check(f.ctx, time.Now()); !result.Failed {
		t.Fatalf("update lookup without a network: %+v, want a failure", result)
	}
	f.app.checks.updates = updates
	defer func() { f.app.checks.updates = nil }()
	english, englishToken := policyAccount(t, f, "system-english", "admin", "setup")
	ctx := audit.WithRequest(audit.WithActor(f.ctx, english, f.identity.HouseholdID), value.UUID())
	if _, err = audit.Exec(ctx, f.pool, `INSERT INTO core.user_preferences(household_id,user_id,locale) VALUES($1,$2,'en')
 ON CONFLICT(household_id,user_id) DO UPDATE SET locale=excluded.locale`, f.identity.HouseholdID, english); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ token, want string }{
		{f.token, "GitHub war nicht erreichbar; die Prüfung wird stündlich wiederholt."},
		{englishToken, "GitHub could not be reached; the check is repeated every hour."},
	} {
		response, body, err := f.request("GET", "/settings/system", tc.token, "", "", nil, map[string]string{"Accept": "text/html"})
		if err != nil || response.StatusCode != 200 || !strings.Contains(string(body), tc.want) {
			t.Errorf("system page after a failed update lookup: %v %v, want %q", response, err, tc.want)
		}
	}
}

func TestLiveRestorePausesAndResumesTheApp(t *testing.T) {
	f := newIntegrationFixture(t)
	seedBackupRun(t, f, backupFixtureSnapshot, true)
	job := value.UUID()
	confirmation := backupplan.RestoreConfirmation(backupFixtureSnapshot)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_jobs(id,household_id,kind,target,snapshot_reference,confirmation,state,phase,started_at,heartbeat_at)
 VALUES($1,$2,'restore','local',$3,$4,'awaiting_drain','pausing_app',now(),now())`, job, f.identity.HouseholdID, backupFixtureSnapshot, confirmation); err != nil {
		t.Fatal(err)
	}
	f.app.checkRestore(f.ctx)
	if !f.app.Paused() {
		t.Fatal("app did not pause for the restore")
	}
	var drained bool
	if err := f.owner.QueryRow(f.ctx, "SELECT app_drained_at IS NOT NULL FROM core.backup_jobs WHERE id=$1", job).Scan(&drained); err != nil || !drained {
		t.Fatalf("pause not confirmed: %v %v", drained, err)
	}
	response, body, err := f.request("GET", "/api/v1/core/today", f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 503 || !strings.Contains(string(body), "maintenance") || response.Header.Get("Retry-After") == "" {
		t.Fatalf("paused API: %v %s %v", response, body, err)
	}
	response, body, err = f.request("GET", "/settings", f.token, "", "", nil, map[string]string{"Accept": "text/html"})
	if err != nil || response.StatusCode != 503 || !strings.Contains(string(body), `http-equiv="refresh"`) {
		t.Fatalf("paused page: %v %v", response, err)
	}
	for _, path := range []string{"/health/live", "/maintenance/status"} {
		if response, _, err = f.request("GET", path, "", "", "", nil, nil); err != nil || response.StatusCode != 200 {
			t.Fatalf("%s while paused: %v %v", path, response, err)
		}
	}
	if response, _, err = f.request("GET", "/health/ready", "", "", "", nil, nil); err != nil || response.StatusCode != 503 {
		t.Fatalf("readiness while paused: %v %v", response, err)
	}
	f.app.checkRestore(f.ctx) // still running: stays paused
	if !f.app.Paused() {
		t.Fatal("app resumed during the switch")
	}
	if _, err = f.owner.Exec(f.ctx, "UPDATE core.backup_jobs SET state='complete',result_code='ok',finished_at=now() WHERE id=$1", job); err != nil {
		t.Fatal(err)
	}
	f.app.checkRestore(f.ctx)
	if f.app.Paused() {
		t.Fatal("app did not resume after the restore")
	}
	if response, _, err = f.request("GET", "/api/v1/core/today", f.token, "", "", nil, nil); err != nil || response.StatusCode != 200 {
		t.Fatalf("resumed API: %v %v", response, err)
	}
}

func TestBackupNoticesReachAdministratorsOnce(t *testing.T) {
	f := newIntegrationFixture(t)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,started_at,finished_at,failure_reason)
 VALUES('failed','0.1.0','/data/backups','local',now()-interval '1 hour',now(),'operator backup failed')`); err != nil {
		t.Fatal(err)
	}
	job := value.UUID()
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_jobs(id,household_id,kind,target,snapshot_reference,confirmation,state,result_code,started_at,finished_at)
 VALUES($1,$2,'restore','local',$3,'x','failed','drain_timeout',now(),now())`, job, f.identity.HouseholdID, backupFixtureSnapshot); err != nil {
		t.Fatal(err)
	}
	background := &worker.Worker{Pool: f.pool, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Cfg: f.app.Cfg}
	for range 2 {
		if err := background.BackupNotices(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.owner.Query(f.ctx, "SELECT kind FROM core.notifications WHERE user_id=$1 AND kind LIKE 'backup_%' ORDER BY kind", f.identity.UserID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for rows.Next() {
		var kind string
		_ = rows.Scan(&kind)
		kinds = append(kinds, kind)
	}
	rows.Close()
	if strings.Join(kinds, ",") != "backup_failed,backup_restore_failed" {
		t.Fatalf("notices = %v", kinds)
	}
	response, body, err := f.request("GET", "/notifications", f.token, "", "", nil, map[string]string{"Accept": "text/html"})
	if err != nil || response.StatusCode != 200 || !strings.Contains(string(body), "Die letzte Sicherung ist fehlgeschlagen.") || !strings.Contains(string(body), "/settings/backup") {
		t.Fatalf("notices page: %v %v", response, err)
	}
}

// An offsite file of another version can still be checked and staged for
// download; only its live restore needs this version.
func TestOffsiteArchiveOfAnotherVersionCanBeStagedForDownload(t *testing.T) {
	f := newIntegrationFixture(t)
	f.app.Log = slog.New(slog.NewTextHandler(testLogWriter{t}, &slog.HandlerOptions{Level: slog.LevelError}))
	tag, err := f.owner.Exec(f.ctx, "UPDATE core.backup_settings SET offsite_label='/mnt/offsite'")
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() == 0 {
		if _, err = f.owner.Exec(f.ctx, "INSERT INTO core.backup_settings(household_id,offsite_label) VALUES($1,'/mnt/offsite')", f.identity.HouseholdID); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := backupplan.ArchiveID(time.Now().Add(-48 * time.Hour))
	if _, err = f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,finished_at,total_bytes)
 VALUES('complete','0.0.1','/mnt/offsite','offsite',$1,'{"core":1}',now(),12345)`, snapshot); err != nil {
		t.Fatal(err)
	}
	if status, body := backupForm(f, "/settings/backup/jobs", url.Values{"kind": {"verify"}, "target": {"offsite"}, "snapshot": {snapshot}}); status != 200 {
		t.Fatalf("staging an offsite file of another version: %d %v", status, body)
	}
	restore := url.Values{"kind": {"restore"}, "target": {"offsite"}, "snapshot": {snapshot}, "confirmation": {backupplan.RestoreConfirmation(snapshot)}}
	if status, _ := backupForm(f, "/settings/backup/jobs", restore); status != 422 {
		t.Fatalf("live restore of another version: %d", status)
	}
}

// An upload records its validation as the verification of its new run. That
// is no check of an existing restore point, so the scheduled probe stays
// due; a later trial restore of the imported point counts.
func TestArchiveUploadDoesNotRefreshTheProbe(t *testing.T) {
	f := newIntegrationFixture(t)
	tag, err := f.owner.Exec(f.ctx, "UPDATE core.backup_settings SET probe_target='local',probe_interval_days=7")
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() == 0 {
		if _, err = f.owner.Exec(f.ctx, "INSERT INTO core.backup_settings(household_id,probe_target,probe_interval_days) VALUES($1,'local',7)", f.identity.HouseholdID); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := backupplan.ArchiveID(time.Now().Add(-48 * time.Hour))
	var job string
	if err = f.owner.QueryRow(f.ctx, `INSERT INTO core.backup_jobs(household_id,kind,target,snapshot_reference,requested_by,state,started_at,finished_at,result_code)
 VALUES($1,'verify','local',$3,$2,'complete',now(),now(),'ok') RETURNING id`, f.identity.HouseholdID, f.identity.UserID, snapshot).Scan(&job); err != nil {
		t.Fatal(err)
	}
	if _, err = f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,job_id,snapshot_reference,schema_manifest,started_at,finished_at,verified_at,total_bytes)
 VALUES('complete','0.1.0','/data/backups','local',$1,$2,'{}',now()-interval '2 days',now(),now(),12345)`, job, snapshot); err != nil {
		t.Fatal(err)
	}
	stale := func() bool {
		t.Helper()
		response, body, err := f.request("GET", "/api/v1/core/backup", f.token, "", "", nil, nil)
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("overview: %v %v", response, err)
		}
		var overview struct {
			ProbeStale bool `json:"probe_stale"`
		}
		if err = json.Unmarshal(body, &overview); err != nil {
			t.Fatal(err)
		}
		return overview.ProbeStale
	}
	if !stale() {
		t.Fatal("an upload's validation refreshed the scheduled probe")
	}
	if _, err = f.owner.Exec(f.ctx, "UPDATE core.backup_runs SET verified_at=now()+interval '1 minute' WHERE snapshot_reference=$1", snapshot); err != nil {
		t.Fatal(err)
	}
	if stale() {
		t.Fatal("a trial restore of the imported point did not refresh the probe")
	}
}

// While a backup holds the household barrier (FOR NO KEY UPDATE), foreign-key
// checks stay free: a sign-in still creates its session and audit entries. An
// explicit mutation answers 503 with Retry-After after a short bounded wait
// instead of failing with 500 at the statement timeout, and the same request
// with the same idempotency key succeeds once the barrier is gone.
func TestMutationDuringHouseholdBarrierReturnsBusy(t *testing.T) {
	f := newIntegrationFixture(t)
	csrf := f.app.Auth.CSRF(f.token, "session")
	signIns := func() int {
		t.Helper()
		var count int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.audit_log WHERE actor_user_id=$1 AND action='login_success'", f.identity.UserID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	before := signIns()
	barrier, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = barrier.Rollback(context.WithoutCancel(f.ctx)) }()
	if _, err = barrier.Exec(f.ctx, "SELECT id FROM core.households FOR NO KEY UPDATE"); err != nil {
		t.Fatal(err)
	}

	signIn, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	token, identity, err := f.app.Auth.Login(signIn, "bootstrap", integrationPassword, "", "127.0.0.1", "Barrier sign-in")
	cancel()
	if err != nil || token == "" || identity.UserID != f.identity.UserID {
		t.Fatalf("sign-in during the backup barrier: %v", err)
	}
	if after := signIns(); after != before+1 {
		t.Fatalf("sign-in audit entries during the barrier: %d, want %d", after, before+1)
	}

	key := value.UUID()
	body := `{"data":{"name":"Written after the backup barrier"},"generation":1}`
	started := time.Now()
	response, raw, err := f.request(http.MethodPost, "/api/v1/m/shopping/lists", f.token, csrf, "application/json", strings.NewReader(body), map[string]string{"Idempotency-Key": key})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	var failure struct {
		Error string `json:"error"`
	}
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") == "" || elapsed > 8*time.Second {
		t.Fatalf("mutation behind the barrier: status=%d retry=%q after %s: %s", response.StatusCode, response.Header.Get("Retry-After"), elapsed, raw)
	}
	if err = json.Unmarshal(raw, &failure); err != nil || !strings.Contains(failure.Error, "Sicherung") {
		t.Fatalf("busy response does not explain the backup: %s", raw)
	}

	if err = barrier.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	response, raw, err = f.request(http.MethodPost, "/api/v1/m/shopping/lists", f.token, csrf, "application/json", strings.NewReader(body), map[string]string{"Idempotency-Key": key})
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("retry after the barrier: %v %v %s", response, err, raw)
	}
}

// Backup work holds the repository lock while it copies the upload files its
// database snapshot lists. The worker deletes no upload file meanwhile,
// neither a retired one nor an orphan, and catches up once the lock is free.
func TestFileDeletionWaitsForBackupWork(t *testing.T) {
	f := newIntegrationFixture(t)
	key := value.UUID()
	path := filepath.Join(f.app.Cfg.UploadDir, key)
	if err := os.WriteFile(path, []byte("retired synthetic upload"), 0600); err != nil {
		t.Fatal(err)
	}
	// An orphan is removed only once it is a day old.
	orphan := filepath.Join(f.app.Cfg.UploadDir, value.UUID())
	if err := os.WriteFile(orphan, []byte("orphaned synthetic upload"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO core.file_deletions(storage_key,household_id,attachment_id) VALUES($1,$2,$3)", key, f.identity.HouseholdID, value.UUID()); err != nil {
		t.Fatal(err)
	}
	backup, err := pgx.Connect(f.ctx, os.Getenv("HOUSEHOLD_TEST_OWNER_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = backup.Close(context.WithoutCancel(f.ctx)) }()
	var locked bool
	if err = backup.QueryRow(f.ctx, "SELECT pg_try_advisory_lock($1)", backupplan.RepositoryLock).Scan(&locked); err != nil || !locked {
		t.Fatalf("repository lock: %t %v", locked, err)
	}
	w := &worker.Worker{Pool: f.pool, Cfg: f.app.Cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() { _ = w.Close() })
	pending := func() int {
		t.Helper()
		var count int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.file_deletions WHERE storage_key=$1", key).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if err = w.Tick(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(path); statErr != nil || pending() != 1 {
		t.Fatalf("the worker deleted an upload file during backup work: %v, queued=%d", statErr, pending())
	}
	if _, statErr := os.Stat(orphan); statErr != nil {
		t.Fatalf("the worker deleted an orphan during backup work: %v", statErr)
	}
	if _, err = backup.Exec(f.ctx, "SELECT pg_advisory_unlock($1)", backupplan.RepositoryLock); err != nil {
		t.Fatal(err)
	}
	if err = w.Tick(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) || pending() != 0 {
		t.Fatalf("the worker did not catch up after backup work: %v, queued=%d", statErr, pending())
	}
	if _, statErr := os.Stat(orphan); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the worker did not remove the orphan after backup work: %v", statErr)
	}
}

// A verify or restore request is checked against the whole history of the
// configured repository, not only against the newest restore points the page
// lists; a point of a replaced repository is neither listed nor accepted.
func TestRequestBackupJobFindsSnapshotBeyondOverviewLimit(t *testing.T) {
	f := newIntegrationFixture(t)
	f.app.Log = slog.New(slog.NewTextHandler(testLogWriter{t}, &slog.HandlerOptions{Level: slog.LevelError}))
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_settings(household_id,local_label) VALUES($1,'/data/backups')
 ON CONFLICT(household_id) DO UPDATE SET local_label=excluded.local_label`, f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	seedBackupRun(t, f, backupFixtureSnapshot, true)
	replaced := "eeeeeeee" + backupFixtureSnapshot[8:]
	seedBackupRun(t, f, replaced, true)
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.backup_runs SET started_at=CASE WHEN snapshot_reference=$1 THEN now()-interval '30 days' ELSE now() END,
 repository_reference=CASE WHEN snapshot_reference=$2 THEN '/data/old-backups' ELSE repository_reference END WHERE snapshot_reference IN($1,$2)`, backupFixtureSnapshot, replaced); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,started_at,finished_at)
 SELECT 'complete','0.1.0','/data/backups','local',encode(sha256(convert_to('newer restore point '||g,'UTF8')),'hex'),'{}',now()-g*interval '1 hour',now()-g*interval '1 hour'
 FROM generate_series(1,120) g`); err != nil {
		t.Fatal(err)
	}
	// Each request starts without a pending check, so only the lookup decides.
	cancelPending := func() {
		t.Helper()
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.backup_jobs SET state='cancelled',result_code='cancelled',finished_at=now() WHERE state='requested'"); err != nil {
			t.Fatal(err)
		}
	}
	if status, body := backupForm(f, "/settings/backup/jobs", url.Values{"kind": {"verify"}, "target": {"local"}, "snapshot": {backupFixtureSnapshot}}); status != 200 {
		t.Errorf("verify request for a point older than the listed ones: %d %v", status, body)
	}
	cancelPending()
	restore := url.Values{"kind": {"restore"}, "target": {"local"}, "snapshot": {backupFixtureSnapshot}, "confirmation": {backupplan.RestoreConfirmation(backupFixtureSnapshot)}}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.sessions SET reauthenticated_at=now() WHERE id=$1", f.identity.SessionID); err != nil {
		t.Fatal(err)
	}
	if status, body := backupForm(f, "/settings/backup/jobs", restore); status != 200 {
		t.Errorf("restore request for a point older than the listed ones: %d %v", status, body)
	}
	cancelPending()
	if status, body := backupForm(f, "/settings/backup/jobs", url.Values{"kind": {"verify"}, "target": {"local"}, "snapshot": {replaced}}); status != 422 {
		t.Errorf("verify request for a replaced repository's point: %d %v", status, body)
	}
	response, raw, err := f.request("GET", "/api/v1/core/backup", f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("overview: %v %v", response, err)
	}
	var overview struct {
		Local []struct {
			Snapshot string `json:"snapshot"`
		} `json:"local_snapshots"`
	}
	if err = json.Unmarshal(raw, &overview); err != nil {
		t.Fatal(err)
	}
	for _, item := range overview.Local {
		if item.Snapshot == replaced {
			t.Error("the page offers a restore point of a replaced repository")
		}
	}
}

// Only a trial restore of the probe target's current repository keeps the
// restore probe fresh. An upload's own validation and a check of a replaced
// repository do not, for the in-app notice and the backup page alike.
func TestBackupNoticesIgnoreImportedVerification(t *testing.T) {
	f := newIntegrationFixture(t)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_settings(household_id,probe_target,probe_interval_days,local_label,service_seen_at) VALUES($1,'local',7,'/data/backups',now())
 ON CONFLICT(household_id) DO UPDATE SET probe_target='local',probe_interval_days=7,local_label='/data/backups',service_seen_at=now()`, f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	// A settled household with a backup that was never restore-tested.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.households SET created_at=now()-interval '3 days' WHERE id=$1", f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	seedBackupRun(t, f, backupFixtureSnapshot, true)
	imported := backupplan.ArchiveID(time.Now().Add(-48 * time.Hour))
	var job string
	if err := f.owner.QueryRow(f.ctx, `INSERT INTO core.backup_jobs(household_id,kind,target,snapshot_reference,requested_by,state,started_at,finished_at,result_code)
 VALUES($1,'verify','local',$3,$2,'complete',now(),now(),'ok') RETURNING id`, f.identity.HouseholdID, f.identity.UserID, imported).Scan(&job); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,job_id,snapshot_reference,schema_manifest,started_at,finished_at,verified_at)
 VALUES('complete','0.1.0','/data/backups','local',$1,$2,'{}',now()-interval '2 days',now(),now())`, job, imported); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,started_at,finished_at,verified_at)
 VALUES('complete','0.1.0','/data/old-backups','local',$1,'{}',now()-interval '2 days',now()-interval '2 days',now())`, "dddddddd"+backupFixtureSnapshot[8:]); err != nil {
		t.Fatal(err)
	}
	background := &worker.Worker{Pool: f.pool, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Cfg: f.app.Cfg}
	staleNotice := func() bool {
		t.Helper()
		if err := background.BackupNotices(f.ctx); err != nil {
			t.Fatal(err)
		}
		var notices int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.notifications WHERE user_id=$1 AND kind='backup_probe_stale' AND dismissed_at IS NULL", f.identity.UserID).Scan(&notices); err != nil {
			t.Fatal(err)
		}
		return notices > 0
	}
	stalePage := func() bool {
		t.Helper()
		response, body, err := f.request("GET", "/api/v1/core/backup", f.token, "", "", nil, nil)
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("overview: %v %v", response, err)
		}
		var overview struct {
			ProbeStale bool `json:"probe_stale"`
		}
		if err = json.Unmarshal(body, &overview); err != nil {
			t.Fatal(err)
		}
		return overview.ProbeStale
	}
	if !staleNotice() {
		t.Error("an upload's validation or a replaced repository's check suppressed the stale-probe notice")
	}
	if !stalePage() {
		t.Error("an upload's validation or a replaced repository's check refreshed the probe on the backup page")
	}
	// A trial restore of the current repository refreshes both.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.backup_runs SET verified_at=now() WHERE snapshot_reference=$1", backupFixtureSnapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.notifications SET dismissed_at=now() WHERE kind='backup_probe_stale'"); err != nil {
		t.Fatal(err)
	}
	if staleNotice() || stalePage() {
		t.Error("a trial restore of the current repository did not refresh the probe")
	}
	// A replaced repository that was never tested raises its own notice,
	// although the notice of the earlier untested repository was dismissed.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.backup_settings SET local_label='/data/new-backups'"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,started_at,finished_at)
 VALUES('complete','0.1.0','/data/new-backups','local',$1,'{}',now()-interval '1 hour',now()-interval '1 hour')`, "cccccccc"+backupFixtureSnapshot[8:]); err != nil {
		t.Fatal(err)
	}
	if !staleNotice() {
		t.Error("the never-tested replacement repository raised no stale-probe notice")
	}
}

// An offsite copy that is overdue by its own schedule reaches administrators
// in the app, as an overdue local backup does.
func TestBackupNoticesOffsiteOverdue(t *testing.T) {
	f := newIntegrationFixture(t)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_settings(household_id,offsite_enabled,offsite_interval_hours,offsite_label) VALUES($1,true,24,'/mnt/offsite')
 ON CONFLICT(household_id) DO UPDATE SET offsite_enabled=true,offsite_interval_hours=24,offsite_label='/mnt/offsite'`, f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	// Both repositories had their last copy at the same second.
	copied := time.Now().Add(-96 * time.Hour).Truncate(time.Second)
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,started_at,finished_at)
 VALUES('complete','0.1.0','/mnt/offsite','offsite',$1,'{}',$2,$2)`, backupFixtureSnapshot, copied); err != nil {
		t.Fatal(err)
	}
	background := &worker.Worker{Pool: f.pool, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Cfg: f.app.Cfg}
	overdue := func(want int) {
		t.Helper()
		for range 2 {
			if err := background.BackupNotices(f.ctx); err != nil {
				t.Fatal(err)
			}
		}
		var notices int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.notifications WHERE user_id=$1 AND kind='backup_offsite_overdue'", f.identity.UserID).Scan(&notices); err != nil {
			t.Fatal(err)
		}
		if notices != want {
			t.Fatalf("overdue offsite notices = %d, want %d", notices, want)
		}
	}
	overdue(1)
	// A replaced repository that is overdue as well raises its own notice,
	// even after the first one was dismissed.
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.notifications SET dismissed_at=now() WHERE user_id=$1 AND kind='backup_offsite_overdue'", f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.backup_settings SET offsite_label='/mnt/offsite-new' WHERE household_id=$1", f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,started_at,finished_at)
 VALUES('complete','0.1.0','/mnt/offsite-new','offsite',$1,'{}',$2,$2)`, "eeeeeeee"+backupFixtureSnapshot[8:], copied); err != nil {
		t.Fatal(err)
	}
	overdue(2)
	response, body, err := f.request("GET", "/notifications", f.token, "", "", nil, map[string]string{"Accept": "text/html"})
	if err != nil || response.StatusCode != 200 || !strings.Contains(string(body), "Die externe Sicherungskopie ist überfällig.") {
		t.Fatalf("notices page: %v %v", response, err)
	}
}
