//go:build integration

package web

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"household/internal/value"
	"household/internal/worker"
)

func sweepWorker(t *testing.T, f *integrationFixture) *worker.Worker {
	t.Helper()
	w := &worker.Worker{Pool: f.pool, Cfg: f.app.Cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func writeSweepFile(t *testing.T, path string, modified time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
}

// A worker that stopped during a document job left the job's tool work
// directory in the upload directory for good (G091). The file sweep removes
// one that has not changed for six hours and keeps fresh work directories
// and other directories.
func TestFileSweepRemovesStaleDocumentWorkDirectories(t *testing.T) {
	f := newIntegrationFixture(t)
	w := sweepWorker(t, f)
	old := time.Now().Add(-7 * time.Hour)
	kept := map[string]bool{"document-work-1234567": false, "document-work-7654321": true, "operator-notes": true}
	for name := range kept {
		path := filepath.Join(f.app.Cfg.UploadDir, name)
		if err := os.MkdirAll(path, 0o750); err != nil {
			t.Fatal(err)
		}
		writeSweepFile(t, filepath.Join(path, "page-1.png"), old)
		modified := old
		if name == "document-work-7654321" {
			modified = time.Now()
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("file sweep", err)
	}
	for name, want := range kept {
		if _, err := os.Stat(filepath.Join(f.app.Cfg.UploadDir, name)); (err == nil) != want {
			t.Errorf("%s: kept=%v, want %v (%v)", name, err == nil, want, err)
		}
	}
}

// One tombstone whose file could not be removed rolled back the whole batch
// and ended the sweep before the orphan scan, every time (G124). It is now
// put back for an hour while the other tombstones and the scan go on.
func TestFileSweepRetriesAFailedTombstoneLaterAndGoesOn(t *testing.T) {
	f := newIntegrationFixture(t)
	w := sweepWorker(t, f)
	dir := f.app.Cfg.UploadDir
	failing, retired, orphan := value.UUID(), value.UUID(), value.UUID()
	// A directory with content where the tombstone expects a file cannot be
	// removed with the file.
	if err := os.MkdirAll(filepath.Join(dir, failing), 0o750); err != nil {
		t.Fatal(err)
	}
	writeSweepFile(t, filepath.Join(dir, failing, "content"), time.Now())
	writeSweepFile(t, filepath.Join(dir, retired), time.Now())
	writeSweepFile(t, filepath.Join(dir, orphan), time.Now().Add(-25*time.Hour))
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.file_deletions(storage_key,household_id,attachment_id,available_at)
 VALUES($1,$3,$4,now()-interval '2 minutes'),($2,$3,$5,now()-interval '1 minute')`, failing, retired, f.identity.HouseholdID, value.UUID(), value.UUID()); err != nil {
		t.Fatal(err)
	}
	if err := w.Tick(f.ctx); err == nil {
		t.Fatal("the failed tombstone was not reported")
	}
	if _, err := os.Stat(filepath.Join(dir, retired)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the tombstone behind the failed one kept its file", err)
	}
	if _, err := os.Stat(filepath.Join(dir, orphan)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the orphan scan did not run", err)
	}
	if _, err := os.Stat(filepath.Join(dir, failing, "content")); err != nil {
		t.Error("the failed tombstone's content changed", err)
	}
	var queued, later bool
	if err := f.owner.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM core.file_deletions WHERE storage_key=$2),
 coalesce((SELECT available_at>now()+interval '50 minutes' FROM core.file_deletions WHERE storage_key=$1),false)`, failing, retired).Scan(&queued, &later); err != nil {
		t.Fatal(err)
	}
	if queued || !later {
		t.Fatalf("retired tombstone still queued=%v, failed tombstone put back=%v", queued, later)
	}
}
