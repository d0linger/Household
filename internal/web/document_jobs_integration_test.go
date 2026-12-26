//go:build integration

package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/store"
	"household/internal/value"
	"household/internal/worker"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// documentJobQueue saves a document with a PNG original. It returns the worker
// and a function that queues the extraction of that original.
func documentJobQueue(t *testing.T, f *integrationFixture) (*worker.Worker, func() (pid, job string)) {
	t.Helper()
	state := f.app.Store.States()["documents"]
	if state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "documents", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	generation := f.app.Store.States()["documents"].Generation
	raw := json.RawMessage(`{"title":"Document job locks","category":"","issuer":"","notes":"","document_type":"other","fields":{},"reviewed":false}`)
	d, err := f.app.Store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), store.DocumentCommand{Generation: generation, Action: "save", Data: raw})
	if err != nil {
		t.Fatal(err)
	}
	rid := store.String(d["id"])
	root, err := os.OpenRoot(f.app.Cfg.UploadDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	key, aid := value.UUID(), value.UUID()
	var picture bytes.Buffer
	if err = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 20, 10))); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile(key, picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(picture.Bytes())
	ctx := audit.WithRequest(audit.WithActor(f.ctx, f.identity.UserID, f.identity.HouseholdID), value.UUID())
	tx, err := f.app.Store.BeginMutation(ctx, f.identity, "documents", generation)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES($1,$2,'documents',$3,'documents',$4,$5,'Locks.png','image/png',$6,$7,$8)`, aid, f.identity.HouseholdID, generation, rid, key, picture.Len(), hash[:], f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	original, err := store.RegisterDocumentOriginal(ctx, tx, f.identity, rid, aid, "upload", generation, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := f.app.Cfg
	cfg.OCREnabled = false
	w := &worker.Worker{Pool: f.pool, Cfg: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() { _ = w.Close() })
	return w, func() (string, string) {
		t.Helper()
		current, e := f.app.Store.DocumentDetail(f.ctx, f.identity, rid)
		if e != nil {
			t.Fatal(e)
		}
		data, _ := json.Marshal(store.Record{"version_id": original["version_id"]})
		out, e := f.app.Store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), store.DocumentCommand{Generation: generation, Action: "extract", ID: rid, Version: store.Int(current["version"]), Data: data})
		if e != nil {
			t.Fatal(e)
		}
		pid := store.String(out["processing_id"])
		var job string
		if e = f.owner.QueryRow(f.ctx, `SELECT job_id::text FROM documents.processing WHERE id=$1`, pid).Scan(&job); e != nil {
			t.Fatal(e)
		}
		return pid, job
	}
}

// documentJobLocks runs one worker tick against held locks. Every
// transaction it begins is rolled back, and the tick is awaited, before the
// test ends, so a failed check cannot leave the worker blocked.
type documentJobLocks struct {
	t    *testing.T
	f    *integrationFixture
	held []pgx.Tx
	done chan error
}

func (l *documentJobLocks) begin() pgx.Tx {
	l.t.Helper()
	tx, err := l.f.owner.Begin(l.f.ctx)
	if err != nil {
		l.t.Fatal(err)
	}
	l.held = append(l.held, tx)
	return tx
}

func (l *documentJobLocks) tick(w *worker.Worker) {
	l.done = make(chan error, 1)
	go func() { l.done <- w.Tick(l.f.ctx) }()
}

// waitFor returns once a statement of another session waits for a lock that
// tx holds.
func (l *documentJobLocks) waitFor(tx pgx.Tx, what string) {
	l.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var blocked bool
		if err := tx.QueryRow(l.f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks l WHERE NOT l.granted AND pg_backend_pid()=ANY(pg_blocking_pids(l.pid)))`).Scan(&blocked); err != nil {
			l.t.Fatal(err)
		}
		if blocked {
			return
		}
		if time.Now().After(deadline) {
			l.t.Fatal("the worker did not wait for " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// finish rolls back what is still held and returns the tick's result.
func (l *documentJobLocks) finish() error {
	for i := len(l.held) - 1; i >= 0; i-- {
		_ = l.held[i].Rollback(context.WithoutCancel(l.f.ctx))
	}
	l.held = nil
	if l.done == nil {
		return nil
	}
	err := <-l.done
	l.done = nil
	return err
}

// A cancel, a retry, a failed attempt and a lease expiry lock a document job
// before its processing row. The worker locked the processing row first when
// it finished or retired a job, so it could deadlock with any of them.
func TestDocumentJobsWorkerLocksTheJobBeforeItsProcessingRow(t *testing.T) {
	f := newIntegrationFixture(t)
	w, queue := documentJobQueue(t, f)
	states := func(t *testing.T, pid string) (processing, code, job string) {
		t.Helper()
		if err := f.owner.QueryRow(f.ctx, `SELECT p.state,p.status_code,j.state FROM documents.processing p JOIN core.jobs j ON j.id=p.job_id WHERE p.id=$1`, pid).Scan(&processing, &code, &job); err != nil {
			t.Fatal(err)
		}
		return processing, code, job
	}

	t.Run("finish", func(t *testing.T) {
		pid, job := queue()
		l := &documentJobLocks{t: t, f: f}
		defer func() {
			if err := l.finish(); err != nil {
				t.Error(err)
			}
		}()
		// Hold the household's document lock, which the worker takes before
		// it ends the job, and lock the job while the worker waits for it.
		gate := l.begin()
		if _, err := gate.Exec(f.ctx, "SELECT pg_advisory_xact_lock(hashtextextended('household/documents/'||$1::text,0))", f.identity.HouseholdID); err != nil {
			t.Fatal(err)
		}
		l.tick(w)
		l.waitFor(gate, "the household's document lock")
		hold := l.begin()
		if _, err := hold.Exec(f.ctx, `SELECT 1 FROM core.jobs WHERE id=$1 FOR UPDATE`, job); err != nil {
			t.Fatal(err)
		}
		if err := gate.Commit(f.ctx); err != nil {
			t.Fatal(err)
		}
		l.waitFor(hold, "the job")
		probe := l.begin()
		if _, err := probe.Exec(f.ctx, `SELECT 1 FROM documents.processing WHERE id=$1 FOR UPDATE NOWAIT`, pid); err != nil {
			t.Error("the worker holds the processing row while it waits for the job:", err)
		}
		if err := l.finish(); err != nil {
			t.Fatal(err)
		}
		if processing, code, state := states(t, pid); processing != "done" || code != "complete" || state != "done" {
			t.Fatal("finished job", processing, code, state)
		}
	})

	t.Run("retire", func(t *testing.T) {
		pid, job := queue()
		// Hold the worker inside the statement that fails the processing row,
		// then check that it already holds the job.
		if _, err := f.owner.Exec(f.ctx, `CREATE FUNCTION documents.test_hold_processing_end() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_advisory_xact_lock(hashtextextended('test/processing-end/'||NEW.id::text,0)); RETURN NEW; END $$`); err != nil {
			t.Fatal(err)
		}
		if _, err := f.owner.Exec(f.ctx, `CREATE TRIGGER test_hold_processing_end BEFORE UPDATE ON documents.processing FOR EACH ROW WHEN (NEW.state='failed') EXECUTE FUNCTION documents.test_hold_processing_end()`); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			for _, drop := range []string{`DROP TRIGGER test_hold_processing_end ON documents.processing`, `DROP FUNCTION documents.test_hold_processing_end()`} {
				if _, err := f.owner.Exec(context.WithoutCancel(f.ctx), drop); err != nil {
					t.Error(err)
				}
			}
		})
		// The requester must change their password, so the worker retires the
		// job instead of running it.
		if _, err := f.owner.Exec(f.ctx, `UPDATE core.users SET must_change_password=true WHERE id=$1`, f.identity.UserID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := f.owner.Exec(context.WithoutCancel(f.ctx), `UPDATE core.users SET must_change_password=false WHERE id=$1`, f.identity.UserID); err != nil {
				t.Error(err)
			}
		})
		l := &documentJobLocks{t: t, f: f}
		defer func() {
			if err := l.finish(); err != nil {
				t.Error(err)
			}
		}()
		gate := l.begin()
		if _, err := gate.Exec(f.ctx, "SELECT pg_advisory_xact_lock(hashtextextended('test/processing-end/'||$1::text,0))", pid); err != nil {
			t.Fatal(err)
		}
		l.tick(w)
		l.waitFor(gate, "the processing row update")
		probe := l.begin()
		_, err := probe.Exec(f.ctx, `SELECT 1 FROM core.jobs WHERE id=$1 FOR UPDATE NOWAIT`, job)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Error("the worker failed the processing row before it locked the job:", err)
		}
		if err = l.finish(); err != nil {
			t.Fatal(err)
		}
		if processing, code, state := states(t, pid); processing != "failed" || code != "authorization_changed" || state != "failed" {
			t.Fatal("retired job", processing, code, state)
		}
	})
}
