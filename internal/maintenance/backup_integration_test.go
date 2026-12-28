//go:build integration

package maintenance

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/backupplan"
	"household/internal/config"
	"household/internal/database"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

// backupFixture seeds what a backup inventories: a household, its uploader and
// ready attachments with their files.
type backupFixture struct {
	restoreBarcodeFixture
	household, user, uploads string
}

func newBackupFixture(t *testing.T) backupFixture {
	t.Helper()
	f := backupFixture{restoreBarcodeFixture: newRestoreBarcodeFixture(t), household: value.UUID(), user: value.UUID(), uploads: t.TempDir()}
	ctx := audit.WithRequest(audit.WithSystem(f.ctx, "bootstrap"), value.UUID())
	tx, err := audit.Begin(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackCrypto(tx)
	if _, err = tx.Exec(ctx, "INSERT INTO core.households(id,name) VALUES($1,'Synthetic backup snapshot household')", f.household); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "INSERT INTO core.users(id,username,display_name,password_hash,must_change_password) VALUES($1,'backup-fixture','Synthetic backup account','synthetic-non-login-hash',false)", f.user); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return f
}

// addAttachment writes a ready attachment's file and inserts its row in tx,
// which must already hold the household barrier like a domain mutation.
func (f backupFixture) addAttachment(t *testing.T, ctx context.Context, tx pgx.Tx, content string) string {
	t.Helper()
	key := value.UUID()
	if err := os.WriteFile(filepath.Join(f.uploads, key), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(content))
	if _, err := tx.Exec(ctx, `INSERT INTO core.attachments(household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by)
 VALUES($1,'documents',1,'documents',$2,$3,'synthetic.txt','text/plain',$4,$5,$6)`, f.household, value.UUID(), key, len(content), digest[:], f.user); err != nil {
		t.Fatal(err)
	}
	return key
}

// mutation begins a transaction that holds the household barrier as
// store.BeginMutation does, waiting at most wait for it.
func (f backupFixture) mutation(t *testing.T, ctx context.Context, wait string) (pgx.Tx, error) {
	t.Helper()
	tx, err := audit.Begin(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "SELECT set_config('lock_timeout',$1,true)", wait); err != nil {
		rollbackCrypto(tx)
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "SELECT id FROM core.households WHERE id=$1 FOR SHARE", f.household); err != nil {
		rollbackCrypto(tx)
		return nil, err
	}
	// A test that stops before it commits must not leave the transaction
	// holding a pool connection, or the fixture's pool would wait for it on
	// close; a rollback after the commit does nothing.
	t.Cleanup(func() { rollbackCrypto(tx) })
	return tx, nil
}

func randomSecret(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// pausedDump installs a pg_dump stand-in that reports its start and waits for
// release before it writes a synthetic dump. Only the portable backup path,
// which never reads the dump back, runs with it.
func pausedDump(t *testing.T) (started, release string) {
	t.Helper()
	tools := t.TempDir()
	started, release = filepath.Join(tools, "started"), filepath.Join(tools, "release")
	script := "#!/bin/sh\nset -eu\nfile=\nfor argument; do case \"$argument\" in --file=*) file=${argument#--file=};; esac; done\n" +
		": > '" + started + "'\nwhile [ ! -e '" + release + "' ]; do sleep 0.05; done\nprintf 'synthetic dump' > \"$file\"\n"
	if err := os.WriteFile(filepath.Join(tools, "pg_dump"), []byte(script), 0o700); err != nil { // #nosec G306 -- private test tool
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	return started, release
}

func waitFor(t *testing.T, done <-chan error, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !check() {
		select {
		case err := <-done:
			t.Fatalf("backup ended before %s: %v", what, err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The backup snapshot starts behind the household barrier: a mutation that
// holds the barrier while the backup waits is in the snapshot. The barrier
// ends before pg_dump runs, so mutations continue during the dump and the
// upload copy, while the repository lock keeps the worker from deleting
// upload files. The archive holds exactly the files of the snapshot.
func TestBackupSnapshotBarrierEndsBeforeTheDump(t *testing.T) {
	f := newBackupFixture(t)
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	t.Setenv("HOUSEHOLD_BACKUP_FORMAT", "")
	t.Setenv("RESTIC_REPOSITORY", t.TempDir())
	t.Setenv("RESTIC_PASSWORD", "test backup file encryption key")
	t.Setenv("RESTIC_PASSWORD_FILE", "")
	t.Setenv("HOUSEHOLD_BACKUP_OFFSITE_REPOSITORY", "")
	started, release := pausedDump(t)
	local, err := config.LocalBackupTarget()
	if err != nil {
		t.Fatal(err)
	}
	ownerURL := os.Getenv("HOUSEHOLD_TEST_OWNER_URL")
	cfg := config.Config{DatabaseURL: ownerURL, UploadDir: f.uploads, EncryptionKey: randomSecret(t), CSRFSecret: randomSecret(t), RateSecret: randomSecret(t)}
	service, err := database.Open(f.ctx, ownerURL, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	ctx := audit.WithRequest(audit.WithSystem(f.ctx, "operator"), value.UUID())

	seed, err := f.mutation(t, ctx, "2s")
	if err != nil {
		t.Fatal(err)
	}
	before := f.addAttachment(t, ctx, seed, "attachment before the backup")
	if err = seed.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	inFlight, err := f.mutation(t, ctx, "2s")
	if err != nil {
		t.Fatal(err)
	}
	waited := f.addAttachment(t, ctx, inFlight, "attachment of the mutation the barrier waits for")

	type outcome struct {
		snapshot string
		err      error
	}
	result := make(chan outcome, 1)
	done := make(chan error, 1)
	// A failed assertion must not leave the backup waiting on the fake dump
	// while its pool closes. Cleanups run after the test context ended, which
	// stops the backup's statements; this one also releases the dump and
	// waits for the backup before the pool closes.
	stopped := make(chan struct{})
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0600)
		<-stopped
	})
	go func() {
		defer close(stopped)
		lock, lockErr := holdRepository(ctx, service)
		if lockErr != nil {
			done <- lockErr
			result <- outcome{err: lockErr}
			return
		}
		snapshot, _, backupErr := backupLocked(ctx, service, cfg, local, backupplan.Settings{}, lock, "", false)
		lock.release()
		done <- backupErr
		result <- outcome{snapshot: snapshot, err: backupErr}
	}()
	waitFor(t, done, "the backup barrier", func() bool {
		var waiting bool
		if err := f.owner.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'
 AND query LIKE 'SELECT id FROM core.households FOR%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting
	})
	if err = inFlight.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, done, "pg_dump", func() bool {
		_, statErr := os.Stat(started)
		return statErr == nil
	})

	after := ""
	if during, mutationErr := f.mutation(t, ctx, "2s"); mutationErr != nil {
		t.Errorf("a mutation waited for the backup barrier during pg_dump: %v", mutationErr)
	} else {
		after = f.addAttachment(t, ctx, during, "attachment written during the dump")
		if err = during.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	probe, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var free bool
	err = probe.QueryRow(f.ctx, "SELECT pg_try_advisory_xact_lock_shared($1)", backupplan.RepositoryLock).Scan(&free)
	rollbackCrypto(probe)
	if err != nil || free {
		t.Errorf("file deletion could start during the backup: free=%t %v", free, err)
	}
	// Module changes and member security changes lock the household row FOR
	// UPDATE with a short lock timeout; the dump must not hold them up.
	rowLock, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rowLock.Exec(f.ctx, "SET LOCAL lock_timeout='2s'")
	if err == nil {
		_, err = rowLock.Exec(f.ctx, "SELECT id FROM core.households FOR UPDATE")
	}
	rollbackCrypto(rowLock)
	if err != nil {
		t.Errorf("a household row lock waited for the dump: %v", err)
	}
	if err = os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	finished := <-result
	if finished.err != nil || !backupplan.ValidSnapshot(finished.snapshot) {
		t.Fatalf("backup: %q %v", finished.snapshot, finished.err)
	}

	encrypted, err := os.ReadFile(filepath.Join(backupplan.ArchiveDirectory(local.Repository), backupplan.ArchiveName(finished.snapshot)))
	if err != nil {
		t.Fatal(err)
	}
	restored := t.TempDir()
	if err = extractArchive(f.ctx, bytes.NewReader(encrypted), local.ArchivePassword(), restored); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(restored, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, file := range manifest.Files {
		keys = append(keys, file.Key)
		content, readErr := os.ReadFile(filepath.Join(restored, "uploads", file.Key))
		digest := sha256.Sum256(content)
		if readErr != nil || hex.EncodeToString(digest[:]) != file.SHA256 {
			t.Errorf("archived file %s: %v", file.Key, readErr)
		}
	}
	want := []string{before, waited}
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Errorf("snapshot files %v, want %v (written during the dump: %q)", keys, want, after)
	}
}

// A backup whose lock session ended while it ran may have lost module rows to
// a purge or listed files to the worker, so it fails instead of completing.
func TestBackupFailsWhenItsRepositoryLockEnds(t *testing.T) {
	f := newBackupFixture(t)
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	t.Setenv("HOUSEHOLD_BACKUP_FORMAT", "")
	t.Setenv("RESTIC_REPOSITORY", t.TempDir())
	t.Setenv("RESTIC_PASSWORD", "test backup file encryption key")
	t.Setenv("RESTIC_PASSWORD_FILE", "")
	t.Setenv("HOUSEHOLD_BACKUP_OFFSITE_REPOSITORY", "")
	started, release := pausedDump(t)
	local, err := config.LocalBackupTarget()
	if err != nil {
		t.Fatal(err)
	}
	ownerURL := os.Getenv("HOUSEHOLD_TEST_OWNER_URL")
	cfg := config.Config{DatabaseURL: ownerURL, UploadDir: f.uploads, EncryptionKey: randomSecret(t), CSRFSecret: randomSecret(t), RateSecret: randomSecret(t)}
	service, err := database.Open(f.ctx, ownerURL, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	ctx := audit.WithRequest(audit.WithSystem(f.ctx, "operator"), value.UUID())
	done := make(chan error, 1)
	// A failed assertion must not leave the backup waiting on the fake dump
	// while its pool closes. Cleanups run after the test context ended, which
	// stops the backup's statements; this one also releases the dump and
	// waits for the backup before the pool closes.
	stopped := make(chan struct{})
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0600)
		<-stopped
	})
	go func() {
		defer close(stopped)
		lock, lockErr := holdRepository(ctx, service)
		if lockErr != nil {
			done <- lockErr
			return
		}
		defer lock.release()
		_, _, backupErr := backupLocked(ctx, service, cfg, local, backupplan.Settings{}, lock, "", false)
		done <- backupErr
	}()
	waitFor(t, done, "pg_dump", func() bool {
		_, statErr := os.Stat(started)
		return statErr == nil
	})
	var ended int
	if err = f.owner.QueryRow(f.ctx, `SELECT count(*) FROM (SELECT pg_terminate_backend(pid) FROM pg_stat_activity
 WHERE datname=current_database() AND pid<>pg_backend_pid() AND query=$1) ended`, repositoryTryLock).Scan(&ended); err != nil || ended != 1 {
		t.Fatalf("ended lock sessions = %d, %v; want the backup's one", ended, err)
	}
	// Purge now gets the repository lock, but the snapshot transaction still
	// holds the snapshot lock, so purge cannot truncate under the dump.
	waiting, stopWaiting := context.WithTimeout(f.ctx, 3*time.Second)
	err = Purge(waiting, f.owner, value.UUID())
	stopWaiting()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("purge during the dump returned %v; want it to wait for the backup's snapshot", err)
	}
	if err = os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, errRepositoryLockLost) {
		t.Fatalf("backup after its lock ended returned %v; want %v", err, errRepositoryLockLost)
	}
	var complete, failed int
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*) FILTER (WHERE state='complete'),count(*) FILTER (WHERE state='failed') FROM core.backup_runs").Scan(&complete, &failed); err != nil {
		t.Fatal(err)
	}
	if complete != 0 || failed != 1 {
		t.Fatalf("backup runs complete=%d failed=%d; want the run failed", complete, failed)
	}
}
