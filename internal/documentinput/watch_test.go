package documentinput

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// writeReadyFile writes a ready file of size bytes; settled files carry a
// modification time past the settling period.
func writeReadyFile(t *testing.T, dir, name string, size int, settled bool) {
	t.Helper()
	data := make([]byte, size)
	copy(data, "%PDF-1.4\n")
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if settled {
		past := time.Now().Add(-time.Minute)
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
}

// Ten files of up to 10 MiB each were read into memory in one poll, up to
// 100 MiB (G094). A poll now stops at a file boundary within 30 MiB.
func TestWatchBoundsTheBatchBytes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		writeReadyFile(t, dir, name+".ready.pdf", 9<<20, true)
	}
	rows, cursor, err := Watch(t.Context(), dir, Cursor{})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"a.ready.pdf", "b.ready.pdf", "c.ready.pdf"}) || cursor.After != "c.ready.pdf" {
		t.Fatalf("first poll rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	rows, cursor, err = Watch(t.Context(), dir, cursor)
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"d.ready.pdf", "e.ready.pdf"}) || cursor.After != "" {
		t.Fatalf("second poll rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}

// The cursor wrapped only after a poll that found nothing, so a name sorting
// before it waited while later names kept arriving (G094). A short batch
// that ran to the end now wraps at once.
func TestWatchWrapsAfterAShortBatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeReadyFile(t, dir, "scan-2.ready.pdf", 64, true)
	rows, cursor, err := Watch(t.Context(), dir, Cursor{After: "scan-1.ready.pdf"})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"scan-2.ready.pdf"}) || cursor.After != "" {
		t.Fatalf("short batch rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	writeReadyFile(t, dir, "manual.ready.pdf", 64, true)
	writeReadyFile(t, dir, "scan-3.ready.pdf", 64, true)
	// The next poll starts from the first name and so reaches a name that
	// sorts before the old cursor. Having seen every name, it keeps its
	// cursor, and only the following empty poll wraps.
	rows, cursor, err = Watch(t.Context(), dir, cursor)
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"manual.ready.pdf", "scan-2.ready.pdf", "scan-3.ready.pdf"}) || cursor.After != "scan-3.ready.pdf" {
		t.Fatalf("after the wrap rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	rows, cursor, err = Watch(t.Context(), dir, cursor)
	if err != nil || len(rows) != 0 || cursor.After != "" {
		t.Fatalf("empty poll rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}

// A full batch, or one stopped by a file that may still be written, keeps
// its cursor so the next poll continues after the last file it read.
func TestWatchKeepsTheCursorAfterAnIncompleteBatch(t *testing.T) {
	t.Parallel()
	full := t.TempDir()
	for _, name := range []string{"f00", "f01", "f02", "f03", "f04", "f05", "f06", "f07", "f08", "f09", "f10"} {
		writeReadyFile(t, full, name+".ready.pdf", 64, true)
	}
	rows, cursor, err := Watch(t.Context(), full, Cursor{})
	if err != nil || len(rows) != 10 || cursor.After != "f09.ready.pdf" {
		t.Fatalf("full batch rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	rows, cursor, err = Watch(t.Context(), full, cursor)
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"f10.ready.pdf"}) || cursor.After != "" {
		t.Fatalf("rest rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	settling := t.TempDir()
	writeReadyFile(t, settling, "a.ready.pdf", 64, true)
	writeReadyFile(t, settling, "b.ready.pdf", 64, false)
	rows, cursor, err = Watch(t.Context(), settling, Cursor{})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"a.ready.pdf"}) || cursor.After != "a.ready.pdf" || cursor.Settling != "b.ready.pdf" {
		t.Fatalf("settling rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}
