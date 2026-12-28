package maintenance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"household/internal/value"
)

// The journal survives a restart unchanged, and a journal that names
// databases outside live restore maintenance is refused before recovery acts
// on any of them.
func TestRestoreJournalRoundTripAndNameChecks(t *testing.T) {
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	if j, err := readJournal(); err != nil || j != nil {
		t.Fatalf("missing journal: %+v, %v; want none", j, err)
	}
	valid := restoreJournal{Job: value.UUID(), Phase: "swapping", Live: "household", Stage: "household_restore_job_0123456789ab",
		Previous: "household_pre_restore_1767000000_0a1b2c3d", Directory: "/work/restore-1", Moved: "/work/pre_restore_1",
		Snapshot: "snapshot", Target: "local", Started: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), Cause: "timeout"}
	if err := writeJournal(valid); err != nil {
		t.Fatal(err)
	}
	if j, err := readJournal(); err != nil || j == nil || *j != valid {
		t.Fatalf("journal read back as %+v, %v; want %+v", j, err, valid)
	}
	for name, change := range map[string]func(*restoreJournal){
		"stage outside the stage names":       func(j *restoreJournal) { j.Stage = "household" },
		"previous outside the previous names": func(j *restoreJournal) { j.Previous = "household_restore_job_0123456789ab" },
		"no live database":                    func(j *restoreJournal) { j.Live = "" },
		"live database with a reserved name":  func(j *restoreJournal) { j.Live = "household_restore" },
	} {
		t.Run(name, func(t *testing.T) {
			j := valid
			change(&j)
			if err := writeJournal(j); err != nil {
				t.Fatal(err)
			}
			if read, err := readJournal(); err == nil {
				t.Fatalf("journal %+v accepted", read)
			}
		})
	}
	if err := os.WriteFile(journalPath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if j, err := readJournal(); err == nil {
		t.Fatalf("unreadable journal accepted as %+v", j)
	}
	removeJournal()
	if pending, err := PendingRestore(); err != nil || pending {
		t.Fatalf("removed journal still pending: %v, %v", pending, err)
	}
}

// A recovery records the cause an interrupted undo journaled, and an
// interruption when the journal holds none or a value the job record cannot
// store.
func TestJournalCause(t *testing.T) {
	for _, tc := range []struct{ name, cause, want string }{
		{"journaled cause", "timeout", "timeout"},
		{"no cause", "", "interrupted"},
		{"success is no failure cause", "ok", "interrupted"},
		{"not a result code", "Timeout!", "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResultCode(journalCause(restoreJournal{Cause: tc.cause})); got != tc.want {
				t.Fatalf("cause %q recorded as %q, want %q", tc.cause, got, tc.want)
			}
		})
	}
}

// A restored manifest larger than a manifest of the restored files can be is
// refused instead of being read whole; one within the bound reads back.
func TestRestoredManifestIsBounded(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "manifest.json")
	padding := bytes.Repeat([]byte(" "), archiveMetadataLimit+manifestEntryLimit)
	if err := os.WriteFile(path, append([]byte(`{"version":"synthetic"}`), padding...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := restoredManifest(directory); err == nil || !strings.Contains(err.Error(), "metadata limit") {
		t.Fatalf("oversized restored manifest: %v, want the metadata limit", err)
	}
	// A restic snapshot has no attachment limit: the same manifest fits a
	// snapshot that restored enough files for it to list.
	for i := range 8 {
		if err := os.WriteFile(filepath.Join(directory, fmt.Sprintf("file-%d", i)), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if manifest, err := restoredManifest(directory); err != nil || manifest.Version != "synthetic" {
		t.Fatalf("large manifest of a larger snapshot: version %q, %v", manifest.Version, err)
	}
}

// reconcileUploads leaves files that match the restored metadata, copies the
// restored files in, moves every other UUID-named file aside for a rollback
// and leaves other names alone.
func TestReconcileUploadsMatchesTheRestoredMetadata(t *testing.T) {
	uploads, staged, moved := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "moved")
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(name, content string) File {
		sum := sha256.Sum256([]byte(content))
		return File{Key: name, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
	}
	kept, changed, missing, extra := value.UUID(), value.UUID(), value.UUID(), value.UUID()
	write(uploads, kept, "kept attachment")
	write(uploads, changed, "newer local content")
	write(uploads, extra, "uploaded after the snapshot")
	write(uploads, "notes.txt", "not an upload")
	write(staged, kept, "kept attachment")
	write(staged, changed, "restored content")
	write(staged, missing, "restored attachment")
	files := []File{entry(kept, "kept attachment"), entry(changed, "restored content"), entry(missing, "restored attachment")}
	if err := reconcileUploads(uploads, staged, moved, files); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]map[string]string{
		uploads: {kept: "kept attachment", changed: "restored content", missing: "restored attachment", "notes.txt": "not an upload"},
		moved:   {changed: "newer local content", extra: "uploaded after the snapshot"},
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
			content, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil || string(content) != want[e.Name()] {
				t.Errorf("%s/%s holds %q, %v; want %q", filepath.Base(dir), e.Name(), content, err, want[e.Name()])
			}
		}
		if len(names) != len(want) {
			t.Errorf("%s holds %v, want %d files", filepath.Base(dir), names, len(want))
		}
	}
	// A restored file whose content differs from its metadata is never
	// accepted.
	corrupt := value.UUID()
	write(staged, corrupt, "tampered")
	if err := reconcileUploads(uploads, staged, moved, append(slices.Clone(files), entry(corrupt, "original"))); err == nil {
		t.Fatal("restored file with other content accepted")
	}
	if err := reconcileUploads(uploads, staged, moved, []File{{Key: "../outside", Size: 1, SHA256: "00"}}); err == nil {
		t.Fatal("invalid storage key accepted")
	}
}
