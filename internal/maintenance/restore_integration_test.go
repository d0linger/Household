//go:build integration

package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/config"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

// swapFixture is a disposable live database and its restore stage on the
// test server's superuser connection. Both hold only what the switch code
// touches: a marker row and the restore job. The fixture never renames or
// drops a database outside its own three random names.
type swapFixture struct {
	ctx                   context.Context
	admin                 *pgx.ConnConfig
	raw                   string
	live, stage, previous string
	job                   string
	service               *Service
}

func newSwapFixture(t *testing.T) *swapFixture {
	t.Helper()
	raw := os.Getenv("HOUSEHOLD_TEST_SUPERUSER_URL")
	if raw == "" {
		if os.Getenv("HOUSEHOLD_REQUIRE_INTEGRATION") == "1" {
			t.Fatal("HOUSEHOLD_TEST_SUPERUSER_URL is required for the live restore switch tests")
		}
		t.Skip("HOUSEHOLD_TEST_SUPERUSER_URL is not set")
	}
	admin, err := pgx.ParseConfig(raw)
	if err != nil {
		t.Fatal("parse disposable test server URL")
	}
	// Only the disposable test server (compose.test.yaml on loopback 55434,
	// the CI service, or the compose network) qualifies, with every fallback.
	approved := func(host string, port uint16) bool {
		loopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
		return loopback && (port == 55434 || port == 5432 && os.Getenv("CI") == "true") ||
			host == "db" && port == 5432 && os.Getenv("HOUSEHOLD_REQUIRE_INTEGRATION") == "1"
	}
	if admin.Database != "postgres" || admin.User != "postgres" || !approved(admin.Host, admin.Port) {
		t.Fatal("refusing the live restore switch tests outside the disposable test server's postgres database")
	}
	for _, fallback := range admin.Fallbacks {
		if fallback == nil || fallback.Host != admin.Host || fallback.Port != admin.Port {
			t.Fatal("refusing a fallback endpoint other than the approved test server")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	t.Cleanup(cancel)
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	random := func(n int) string {
		t.Helper()
		suffix, err := randomHex(n)
		if err != nil {
			t.Fatal(err)
		}
		return suffix
	}
	f := &swapFixture{ctx: ctx, admin: admin, raw: raw, job: value.UUID(),
		live:     "household_switch_test_" + random(6),
		stage:    "household_restore_job_" + random(6),
		previous: fmt.Sprintf("household_pre_restore_%d_%s", time.Now().Unix(), random(4))}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		conn, err := pgx.ConnectConfig(cleanup, admin.Copy())
		if err != nil {
			t.Error("connect disposable maintenance database for cleanup")
			return
		}
		defer func() { _ = conn.Close(context.Background()) }()
		for _, name := range []string{f.live, f.stage, f.previous} {
			if _, err := conn.Exec(cleanup, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
				t.Errorf("drop disposable database %s: %v", name, err)
			}
		}
	})
	f.create(t, f.live, "original")
	f.create(t, f.stage, "restored")
	password, _ := mustParseURL(t, raw).User.Password()
	f.service = &Service{Config: config.Config{DatabaseURL: f.url(t, f.live, password), UploadDir: t.TempDir()},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Superuser: password}
	t.Cleanup(f.service.Close)
	return f
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("parse disposable test server URL")
	}
	return u
}

// url is the connection URL of database name with password.
func (f *swapFixture) url(t *testing.T, name, password string) string {
	t.Helper()
	u := mustParseURL(t, f.raw)
	u.User = url.UserPassword(u.User.Username(), password)
	u.Path = "/" + name
	return u.String()
}

func (f *swapFixture) adminConn(t *testing.T, database string) *pgx.Conn {
	t.Helper()
	cfg := f.admin.Copy()
	if database != "" {
		cfg.Database = database
	}
	conn, err := pgx.ConnectConfig(f.ctx, cfg)
	if err != nil {
		t.Fatalf("connect %s: %v", cfg.Database, err)
	}
	return conn
}

func (f *swapFixture) exec(t *testing.T, database, sql string, args ...any) {
	t.Helper()
	conn := f.adminConn(t, database)
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(f.ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// create makes database name with the marker and the restore job.
func (f *swapFixture) create(t *testing.T, name, marker string) {
	t.Helper()
	f.exec(t, "", "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	f.exec(t, name, "CREATE SCHEMA core")
	f.exec(t, name, `CREATE TABLE core.backup_jobs(id uuid PRIMARY KEY,kind text NOT NULL,state text NOT NULL,phase text,
 result_code text,result_snapshot text,previous_database text,finished_at timestamptz,heartbeat_at timestamptz)`)
	f.exec(t, name, "CREATE TABLE core.marker(content text NOT NULL)")
	f.exec(t, name, "INSERT INTO core.marker VALUES($1)", marker)
	f.exec(t, name, "INSERT INTO core.backup_jobs(id,kind,state,phase) VALUES($1,'restore','awaiting_drain','draining')", f.job)
}

// rename moves database from to name to, ending leftover sessions first.
func (f *swapFixture) rename(t *testing.T, from, to string) {
	t.Helper()
	conn := f.adminConn(t, "")
	defer func() { _ = conn.Close(context.Background()) }()
	if err := renameDatabase(f.ctx, conn, from, to); err != nil {
		t.Fatalf("rename %s to %s: %v", from, to, err)
	}
}

func (f *swapFixture) exists(t *testing.T, name string) bool {
	t.Helper()
	conn := f.adminConn(t, "")
	defer func() { _ = conn.Close(context.Background()) }()
	found, err := exists(f.ctx, conn, name)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func (f *swapFixture) allowsConnections(t *testing.T, name string) bool {
	t.Helper()
	conn := f.adminConn(t, "")
	defer func() { _ = conn.Close(context.Background()) }()
	var allowed bool
	if err := conn.QueryRow(f.ctx, "SELECT datallowconn FROM pg_database WHERE datname=$1", name).Scan(&allowed); err != nil {
		t.Fatalf("connection setting of %s: %v", name, err)
	}
	return allowed
}

func (f *swapFixture) marker(t *testing.T, name string) string {
	t.Helper()
	conn := f.adminConn(t, name)
	defer func() { _ = conn.Close(context.Background()) }()
	var content string
	if err := conn.QueryRow(f.ctx, "SELECT content FROM core.marker").Scan(&content); err != nil {
		t.Fatalf("marker of %s: %v", name, err)
	}
	return content
}

func (f *swapFixture) jobResult(t *testing.T, name string) (state, code string) {
	t.Helper()
	conn := f.adminConn(t, name)
	defer func() { _ = conn.Close(context.Background()) }()
	var result *string
	if err := conn.QueryRow(f.ctx, "SELECT state,result_code FROM core.backup_jobs WHERE id=$1", f.job).Scan(&state, &result); err != nil {
		t.Fatalf("restore job in %s: %v", name, err)
	}
	if result != nil {
		code = *result
	}
	return state, code
}

// restoreConn is the superuser connection the restore code works on; watch
// observes the renames sent on it.
func (f *swapFixture) restoreConn(t *testing.T, watch *renameWatch) *pgx.Conn {
	t.Helper()
	cfg := f.admin.Copy()
	cfg.RuntimeParams["application_name"] = "household-restore"
	cfg.Tracer = watch
	conn, err := pgx.ConnectConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

type observedRename struct {
	from, to string
	open     bool
}

// renameWatch records, for every database rename the restore code sends,
// whether the database being renamed still accepted new sessions. A step
// registered for a rename runs once, just before that rename first reaches
// the server; one registered in beforeOpen runs once, just before a database
// of that name is opened for sessions again.
type renameWatch struct {
	ctx        context.Context
	admin      *pgx.ConnConfig
	mu         sync.Mutex
	seen       []observedRename
	before     map[[2]string]func(*pgx.Conn) error
	beforeOpen map[string]func(*pgx.Conn) error
	errs       []error
}

func (f *swapFixture) watch() *renameWatch {
	return &renameWatch{ctx: f.ctx, admin: f.admin, before: map[[2]string]func(*pgx.Conn) error{}, beforeOpen: map[string]func(*pgx.Conn) error{}}
}

func (w *renameWatch) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	rest, ok := strings.CutPrefix(data.SQL, `ALTER DATABASE "`)
	if !ok {
		return ctx
	}
	if name, open := strings.CutSuffix(rest, `" WITH ALLOW_CONNECTIONS true`); open {
		w.runBeforeOpen(name)
		return ctx
	}
	from, to, ok := strings.Cut(rest, `" RENAME TO "`)
	if !ok {
		return ctx
	}
	to = strings.TrimSuffix(to, `"`)
	conn, err := pgx.ConnectConfig(w.ctx, w.admin.Copy())
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		w.errs = append(w.errs, err)
		return ctx
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var open bool
	if err = conn.QueryRow(w.ctx, "SELECT datallowconn FROM pg_database WHERE datname=$1", from).Scan(&open); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		w.errs = append(w.errs, err)
	}
	w.seen = append(w.seen, observedRename{from: from, to: to, open: open})
	if step := w.before[[2]string{from, to}]; step != nil {
		delete(w.before, [2]string{from, to})
		if err = step(conn); err != nil {
			w.errs = append(w.errs, err)
		}
	}
	return ctx
}

func (w *renameWatch) runBeforeOpen(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	step := w.beforeOpen[name]
	if step == nil {
		return
	}
	delete(w.beforeOpen, name)
	conn, err := pgx.ConnectConfig(w.ctx, w.admin.Copy())
	if err != nil {
		w.errs = append(w.errs, err)
		return
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if err = step(conn); err != nil {
		w.errs = append(w.errs, err)
	}
}

func (w *renameWatch) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (w *renameWatch) renames(t *testing.T) []observedRename {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.errs) > 0 {
		t.Fatalf("rename observation failed: %v", errors.Join(w.errs...))
	}
	return append([]observedRename(nil), w.seen...)
}

// A switch and the rollback after it rename databases only while the
// database being renamed refuses new sessions, so a reconnecting app can
// never hold it and fail the rename. After the rollback the original data is
// live again, open for sessions, and the restore job records the rollback.
func TestSwapAndRollbackKeepNewSessionsOut(t *testing.T) {
	f := newSwapFixture(t)
	watch := f.watch()
	conn := f.restoreConn(t, watch)
	moved := filepath.Join(workDirectory(), "pre_restore_switch_test")
	j := restoreJournal{Job: f.job, Phase: "prepared", Live: f.live, Stage: f.stage, Previous: f.previous, Moved: moved, Started: time.Now().UTC()}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	if err := f.service.reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.swap(f.ctx, conn, &j); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if got := f.marker(t, f.live); got != "restored" {
		t.Fatalf("live database after the switch holds %q, want the restored data", got)
	}
	if !f.exists(t, f.previous) || f.exists(t, f.stage) || !f.allowsConnections(t, f.live) {
		t.Fatal("the switch left an unexpected set of databases")
	}
	if read, err := readJournal(); err != nil || read == nil || read.Phase != "swapped" {
		t.Fatalf("journal after the switch: %+v, %v; want phase swapped", read, err)
	}
	// Roll back as `household restore-rollback` does: the restored database
	// moves to a stage name and the previous database becomes live again.
	rollback := restoreJournal{Job: f.job, Phase: "rollback", Live: f.live, Stage: f.stage, Previous: f.previous, Moved: moved, Started: time.Now().UTC()}
	if err := writeJournal(rollback); err != nil {
		t.Fatal(err)
	}
	if err := f.service.finishRollback(f.ctx, conn, rollback); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if got := f.marker(t, f.live); got != "original" {
		t.Fatalf("live database after the rollback holds %q, want the original data", got)
	}
	if !f.exists(t, f.stage) || f.exists(t, f.previous) {
		t.Fatal("the rollback left an unexpected set of databases")
	}
	if !f.allowsConnections(t, f.live) {
		t.Error("the live database refuses sessions after the rollback")
	}
	if read, err := readJournal(); err != nil || read != nil {
		t.Errorf("journal after the rollback: %+v, %v; want none", read, err)
	}
	if state, code := f.jobResult(t, f.live); state != "failed" || code != "rolled_back" {
		t.Errorf("restore job after the rollback is %s/%s, want failed/rolled_back", state, code)
	}
	renamed := map[string]bool{}
	for _, rename := range watch.renames(t) {
		// The stage is never served, so only the live and the previous
		// database must refuse sessions while they are renamed.
		if (rename.from == f.live || rename.from == f.previous) && rename.open {
			t.Errorf("%s was renamed to %s while it accepted new sessions", rename.from, rename.to)
		}
		renamed[rename.from+" > "+rename.to] = true
	}
	for _, want := range []string{f.live + " > " + f.previous, f.stage + " > " + f.live, f.live + " > " + f.stage, f.previous + " > " + f.live} {
		if !renamed[want] {
			t.Errorf("rename %s not observed", want)
		}
	}
}

// A rollback whose first rename fails lets the app back into the live
// database at once instead of leaving it closed until a later recovery; the
// journal stays for that retry.
func TestRollbackReopensTheLiveDatabaseWhenItsRenameFails(t *testing.T) {
	f := newSwapFixture(t)
	// The kept previous database exists and the stage name is free, as after
	// a completed switch.
	f.rename(t, f.stage, f.previous)
	watch := f.watch()
	// Something takes the stage name just before the rename reaches the
	// server, so every attempt fails.
	watch.before[[2]string{f.live, f.stage}] = func(conn *pgx.Conn) error {
		_, err := conn.Exec(f.ctx, "CREATE DATABASE "+pgx.Identifier{f.stage}.Sanitize())
		return err
	}
	conn := f.restoreConn(t, watch)
	rollback := restoreJournal{Job: f.job, Phase: "rollback", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(rollback); err != nil {
		t.Fatal(err)
	}
	if err := f.service.finishRollback(f.ctx, conn, rollback); err == nil {
		t.Fatal("rollback succeeded although its rename failed")
	}
	if got := f.marker(t, f.live); got != "original" {
		t.Fatalf("live database holds %q after the failed rollback, want it unchanged", got)
	}
	if !f.allowsConnections(t, f.live) {
		t.Error("the live database still refuses sessions after the failed rename")
	}
	if read, err := readJournal(); err != nil || read == nil {
		t.Errorf("journal after the failed rollback: %+v, %v; want it kept", read, err)
	}
	if renames := watch.renames(t); len(renames) == 0 || renames[0].open {
		t.Errorf("the live database accepted sessions while it was renamed (%d rename attempts observed)", len(renames))
	}
}

// A rollback whose maintenance connection drops after the live database was
// closed to new sessions reopens it through a fresh connection: the dropped
// connection can run nothing, and the app must not stay locked out until a
// later recovery. The journal stays for that retry.
func TestRollbackReopensTheLiveDatabaseWhenItsConnectionDrops(t *testing.T) {
	f := newSwapFixture(t)
	f.rename(t, f.stage, f.previous)
	watch := f.watch()
	var conn *pgx.Conn
	// The rename is about to reach the server: end the maintenance
	// connection's session, so the rename and every later statement on it fail.
	watch.before[[2]string{f.live, f.stage}] = func(admin *pgx.Conn) error {
		_, err := admin.Exec(f.ctx, "SELECT pg_terminate_backend($1)", conn.PgConn().PID())
		return err
	}
	conn = f.restoreConn(t, watch)
	rollback := restoreJournal{Job: f.job, Phase: "rollback", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(rollback); err != nil {
		t.Fatal(err)
	}
	if err := f.service.finishRollback(f.ctx, conn, rollback); err == nil {
		t.Fatal("rollback succeeded although its connection dropped")
	}
	if !conn.IsClosed() {
		t.Fatal("the maintenance connection survived; the test did not drop it")
	}
	if got := f.marker(t, f.live); got != "original" {
		t.Fatalf("live database holds %q after the failed rollback, want it unchanged", got)
	}
	if !f.allowsConnections(t, f.live) {
		t.Error("the live database still refuses sessions after the connection dropped")
	}
	if read, err := readJournal(); err != nil || read == nil {
		t.Errorf("journal after the failed rollback: %+v, %v; want it kept", read, err)
	}
}

// An undo whose result cannot be recorded keeps the journal, with the cause
// of the failed switch, and the database names already put back. The next
// recovery completes the undo and records that cause, not an interruption.
func TestUndoSwapKeepsTheJournalUntilTheFailureIsRecorded(t *testing.T) {
	f := newSwapFixture(t)
	// The switch closed the live database and moved it aside, then failed
	// to rename the stage into its place.
	f.exec(t, "", "ALTER DATABASE "+pgx.Identifier{f.live}.Sanitize()+" WITH ALLOW_CONNECTIONS false")
	f.rename(t, f.live, f.previous)
	j := restoreJournal{Job: f.job, Phase: "swapping", Live: f.live, Stage: f.stage, Previous: f.previous,
		Directory: filepath.Join(workDirectory(), "restore-switch-test"), Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := os.Mkdir(j.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	// The owner pool cannot be opened again, so the failure cannot be
	// recorded yet.
	correct := f.service.Config.DatabaseURL
	f.service.Config.DatabaseURL = f.url(t, f.live, "synthetic-wrong-password")
	conn := f.restoreConn(t, f.watch())
	cause := fmt.Errorf("rename the stage database: %w", context.DeadlineExceeded)
	err := f.service.undoSwap(f.ctx, conn, j, cause)
	if err == cause || !errors.Is(err, context.DeadlineExceeded) { //nolint:errorlint // identity marks a completed undo
		t.Fatalf("undo without a recorded result returned %v; want the cause joined with the reopen failure", err)
	}
	if got := f.marker(t, f.live); got != "original" || f.exists(t, f.previous) || f.exists(t, f.stage) || !f.allowsConnections(t, f.live) {
		t.Fatalf("undo left live=%q previous=%v stage=%v; want the original database back and open", got, f.exists(t, f.previous), f.exists(t, f.stage))
	}
	var kept map[string]any
	raw, err := os.ReadFile(journalPath())
	if err == nil {
		err = json.Unmarshal(raw, &kept)
	}
	if err != nil || kept["cause"] != "timeout" {
		t.Fatalf("journal after an unrecorded undo: %v, %v; want it kept with cause timeout", kept, err)
	}
	if _, statErr := os.Stat(j.Directory); statErr != nil {
		t.Errorf("restored directory removed before the outcome was recorded: %v", statErr)
	}
	if state, _ := f.jobResult(t, f.live); state != "awaiting_drain" {
		t.Fatalf("restore job is %s although its result could not be recorded", state)
	}
	f.service.Config.DatabaseURL = correct
	if err = f.service.recoverRestoreLocked(f.ctx); err != nil {
		t.Fatalf("recovery of the kept undo: %v", err)
	}
	if state, code := f.jobResult(t, f.live); state != "failed" || code != "timeout" {
		t.Errorf("restore job after recovery is %s/%s, want failed/timeout", state, code)
	}
	if read, err := readJournal(); err != nil || read != nil {
		t.Errorf("journal after recovery: %+v, %v; want none", read, err)
	}
	if _, statErr := os.Stat(j.Directory); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("restored directory after recovery: %v; want it removed", statErr)
	}
}

// A switch whose maintenance connection drops between its two renames puts
// the original database back under the live name and opens it again through
// a fresh connection, instead of leaving the app locked out until a later
// recovery.
func TestSwapUndoesTheSwitchWhenItsConnectionDrops(t *testing.T) {
	f := newSwapFixture(t)
	watch := f.watch()
	var conn *pgx.Conn
	watch.before[[2]string{f.stage, f.live}] = func(admin *pgx.Conn) error {
		_, err := admin.Exec(f.ctx, "SELECT pg_terminate_backend($1)", conn.PgConn().PID())
		return err
	}
	conn = f.restoreConn(t, watch)
	j := restoreJournal{Job: f.job, Phase: "prepared", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	if err := f.service.reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.swap(f.ctx, conn, &j); err == nil {
		t.Fatal("switch succeeded although its connection dropped")
	}
	if !conn.IsClosed() {
		t.Fatal("the maintenance connection survived; the test did not drop it")
	}
	if got := f.marker(t, f.live); got != "original" || f.exists(t, f.previous) || !f.allowsConnections(t, f.live) {
		t.Fatalf("undo left live=%q previous=%v open=%v; want the original database back and open", got, f.exists(t, f.previous), f.allowsConnections(t, f.live))
	}
	if read, err := readJournal(); err != nil || read != nil {
		t.Errorf("journal after a recorded undo: %+v, %v; want none", read, err)
	}
}

// A switch whose maintenance connection drops after the second rename still
// opens the restored database for sessions, through a fresh connection.
func TestSwapOpensTheRestoredDatabaseWhenItsConnectionDrops(t *testing.T) {
	f := newSwapFixture(t)
	watch := f.watch()
	var conn *pgx.Conn
	watch.beforeOpen[f.live] = func(admin *pgx.Conn) error {
		_, err := admin.Exec(f.ctx, "SELECT pg_terminate_backend($1)", conn.PgConn().PID())
		return err
	}
	conn = f.restoreConn(t, watch)
	j := restoreJournal{Job: f.job, Phase: "prepared", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	if err := f.service.reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.swap(f.ctx, conn, &j); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if !conn.IsClosed() {
		t.Fatal("the maintenance connection survived; the test did not drop it")
	}
	if got := f.marker(t, f.live); got != "restored" || !f.allowsConnections(t, f.live) || !f.exists(t, f.previous) {
		t.Fatalf("switch left live=%q open=%v previous=%v; want the restored data open and the original kept", got, f.allowsConnections(t, f.live), f.exists(t, f.previous))
	}
	if read, err := readJournal(); err != nil || read == nil || read.Phase != "swapped" {
		t.Fatalf("journal after the switch: %+v, %v; want phase swapped", read, err)
	}
	watch.renames(t)
}

// A switch whose second rename commits while its connection drops, so that
// the rename reports an error, is completed instead of undone: the restored
// data stays live, open and journaled as switched.
func TestSwapCompletesASwitchWhoseRenameReplyWasLost(t *testing.T) {
	f := newSwapFixture(t)
	watch := f.watch()
	var conn *pgx.Conn
	watch.before[[2]string{f.stage, f.live}] = func(admin *pgx.Conn) error {
		if _, err := admin.Exec(f.ctx, "ALTER DATABASE "+pgx.Identifier{f.stage}.Sanitize()+" RENAME TO "+pgx.Identifier{f.live}.Sanitize()); err != nil {
			return err
		}
		_, err := admin.Exec(f.ctx, "SELECT pg_terminate_backend($1)", conn.PgConn().PID())
		return err
	}
	conn = f.restoreConn(t, watch)
	j := restoreJournal{Job: f.job, Phase: "prepared", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	if err := f.service.reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.swap(f.ctx, conn, &j); err != nil {
		t.Fatalf("switch: %v; want the committed switch completed", err)
	}
	if !conn.IsClosed() {
		t.Fatal("the maintenance connection survived; the test did not drop it")
	}
	if got := f.marker(t, f.live); got != "restored" || !f.allowsConnections(t, f.live) || !f.exists(t, f.previous) || f.exists(t, f.stage) {
		t.Fatalf("switch left live=%q open=%v previous=%v stage=%v; want the restored data open and the original kept", got, f.allowsConnections(t, f.live), f.exists(t, f.previous), f.exists(t, f.stage))
	}
	if read, err := readJournal(); err != nil || read == nil || read.Phase != "swapped" {
		t.Fatalf("journal after the switch: %+v, %v; want phase swapped", read, err)
	}
}

// An undo that finds the switch committed leaves it alone and keeps the
// journal, so recovery completes the switch instead of recording the
// restored data as the failed restore's original.
func TestUndoSwapKeepsTheJournalWhenTheStageCannotBeDropped(t *testing.T) {
	f := newSwapFixture(t)
	f.exec(t, "", "ALTER DATABASE "+pgx.Identifier{f.live}.Sanitize()+" WITH ALLOW_CONNECTIONS false")
	f.rename(t, f.live, f.previous)
	j := restoreJournal{Job: f.job, Phase: "swapping", Live: f.live, Stage: f.stage, Previous: f.previous,
		Directory: filepath.Join(workDirectory(), "restore-switch-test"), Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := os.Mkdir(j.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	// PostgreSQL refuses to drop a database that has a subscription, also
	// WITH (FORCE). This one never connects anywhere.
	f.exec(t, f.stage, "CREATE SUBSCRIPTION keep_stage CONNECTION 'dbname=none' PUBLICATION none WITH (connect=false, enabled=false, create_slot=false, slot_name=NONE)")
	t.Cleanup(func() {
		// Runs before the fixture drops its databases, also after a failure.
		cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		cfg := f.admin.Copy()
		cfg.Database = f.stage
		conn, connErr := pgx.ConnectConfig(cleanup, cfg)
		if connErr != nil {
			return // the stage is gone
		}
		defer func() { _ = conn.Close(context.Background()) }()
		if _, dropErr := conn.Exec(cleanup, "DROP SUBSCRIPTION IF EXISTS keep_stage"); dropErr != nil {
			t.Errorf("drop the test subscription: %v", dropErr)
		}
	})
	cause := fmt.Errorf("rename the stage database: %w", context.DeadlineExceeded)
	err := f.service.undoSwap(f.ctx, f.restoreConn(t, f.watch()), j, cause)
	if err == cause || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "drop the restore stage database") { //nolint:errorlint // identity marks a completed undo
		t.Fatalf("undo with a stage that cannot be dropped returned %v; want the cause joined with the drop failure", err)
	}
	if got := f.marker(t, f.live); got != "original" || !f.allowsConnections(t, f.live) || !f.exists(t, f.stage) {
		t.Fatalf("undo left live=%q open=%v stage=%v; want the original database open and the stage kept", got, f.allowsConnections(t, f.live), f.exists(t, f.stage))
	}
	if state, code := f.jobResult(t, f.live); state != "failed" || code != "timeout" {
		t.Errorf("restore job is %s/%s; want the failure recorded although the stage stays", state, code)
	}
	if read, readErr := readJournal(); readErr != nil || read == nil {
		t.Fatalf("journal after a failed stage drop: %+v, %v; want it kept for the next recovery", read, readErr)
	}
	if _, statErr := os.Stat(j.Directory); statErr != nil {
		t.Errorf("restored directory removed although the stage stays: %v", statErr)
	}
	f.exec(t, f.stage, "DROP SUBSCRIPTION keep_stage")
	if err = f.service.recoverRestoreLocked(f.ctx); err != nil {
		t.Fatalf("recovery of the kept undo: %v", err)
	}
	if f.exists(t, f.stage) {
		t.Error("recovery left the restore stage database")
	}
	if read, readErr := readJournal(); readErr != nil || read != nil {
		t.Errorf("journal after recovery: %+v, %v; want none", read, readErr)
	}
	if state, code := f.jobResult(t, f.live); state != "failed" || code != "timeout" {
		t.Errorf("restore job after recovery is %s/%s, want failed/timeout", state, code)
	}
}

func TestUndoSwapLeavesACommittedSwitchToRecovery(t *testing.T) {
	f := newSwapFixture(t)
	admin := f.adminConn(t, "postgres")
	defer func() { _ = admin.Close(context.Background()) }()
	for _, rename := range [][2]string{{f.live, f.previous}, {f.stage, f.live}} {
		if _, err := admin.Exec(f.ctx, "ALTER DATABASE "+pgx.Identifier{rename[0]}.Sanitize()+" RENAME TO "+pgx.Identifier{rename[1]}.Sanitize()); err != nil {
			t.Fatal(err)
		}
	}
	j := restoreJournal{Job: f.job, Phase: "swapping", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("synthetic lost rename reply")
	err := f.service.undoSwap(f.ctx, f.restoreConn(t, f.watch()), j, cause)
	if !errors.Is(err, errSwitchCommitted) || !errors.Is(err, cause) {
		t.Fatalf("undo of a committed switch returned %v; want the cause joined with errSwitchCommitted", err)
	}
	if got := f.marker(t, f.live); got != "restored" || !f.exists(t, f.previous) {
		t.Fatalf("undo changed the committed switch: live=%q previous=%v", got, f.exists(t, f.previous))
	}
	if read, err := readJournal(); err != nil || read == nil || read.Phase != "swapping" {
		t.Fatalf("journal after the refused undo: %+v, %v; want it kept", read, err)
	}
}

// A switch whose second rename fails puts the original database back under
// the live name, opens it again, records the failure and removes the stage
// and the journal.
func TestSwapUndoesAFailedSecondRename(t *testing.T) {
	f := newSwapFixture(t)
	watch := f.watch()
	// The stage disappears just before it is renamed into place.
	watch.before[[2]string{f.stage, f.live}] = func(conn *pgx.Conn) error {
		_, err := conn.Exec(f.ctx, "DROP DATABASE "+pgx.Identifier{f.stage}.Sanitize()+" WITH (FORCE)")
		return err
	}
	conn := f.restoreConn(t, watch)
	j := restoreJournal{Job: f.job, Phase: "prepared", Live: f.live, Stage: f.stage, Previous: f.previous,
		Moved: filepath.Join(workDirectory(), "pre_restore_switch_test"), Started: time.Now().UTC()}
	if err := writeJournal(j); err != nil {
		t.Fatal(err)
	}
	if err := f.service.reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.swap(f.ctx, conn, &j); err == nil {
		t.Fatal("switch succeeded without its stage")
	}
	if got := f.marker(t, f.live); got != "original" || f.exists(t, f.previous) || f.exists(t, f.stage) || !f.allowsConnections(t, f.live) {
		t.Fatalf("undo left live=%q previous=%v stage=%v; want the original database back and open", got, f.exists(t, f.previous), f.exists(t, f.stage))
	}
	if read, err := readJournal(); err != nil || read != nil {
		t.Errorf("journal after a recorded undo: %+v, %v; want none", read, err)
	}
	if state, code := f.jobResult(t, f.live); state != "failed" || code != "failed" {
		t.Errorf("restore job after the undone switch is %s/%s, want failed/failed", state, code)
	}
}
