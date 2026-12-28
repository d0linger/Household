//go:build linux

package maintenance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"household/internal/backupplan"
	"household/internal/config"
)

// An S3 offsite copy is staged on the work volume. A source larger than its
// free space is refused before staging starts, not after the volume filled.
func TestOffsiteArchiveCopyNeedsRoomToStage(t *testing.T) {
	// /dev/shm is a small tmpfs in containers; a sparse source larger than
	// its free space stays within the archive size limit.
	work, err := os.MkdirTemp("/dev/shm", "household-work-")
	if err != nil {
		t.Skipf("no small work volume: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	free, known := freeBytes(work)
	size := int64(free) + 1<<30 // #nosec G115 -- tmpfs free space is far below the int64 range
	if !known || size > backupplan.ArchiveLimit {
		t.Skipf("work volume free space %d (known %v) needs a source beyond the archive limit", free, known)
	}
	t.Setenv("HOUSEHOLD_BACKUP_WORK", work)
	t.Setenv(config.SecretsDirVariable, "")
	t.Setenv("RESTIC_REPOSITORY", "/data/backups")
	t.Setenv("RESTIC_PASSWORD", "test backup file encryption key")
	t.Setenv("RESTIC_PASSWORD_FILE", "")
	local, err := config.LocalBackupTarget()
	if err != nil {
		t.Fatal(err)
	}
	local.Repository = t.TempDir()
	id := backupplan.ArchiveID(time.Now())
	directory := backupplan.ArchiveDirectory(local.Repository)
	if err = os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	source, err := os.Create(filepath.Join(directory, backupplan.ArchiveName(id))) // #nosec G304 -- the test's own temporary repository
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(source.Truncate(size), source.Close()); err != nil {
		t.Fatal(err)
	}
	// Nothing listens there: the refusal must come before any upload.
	offsite := config.BackupTarget{Kind: "offsite", Repository: "s3:http://127.0.0.1:1/synthetic-bucket/household"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err = sendArchive(ctx, local, offsite, id); !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("staging a %d-byte copy with %d bytes free: %v, want ErrInsufficientSpace", size, free, err)
	}
	staged, err := filepath.Glob(filepath.Join(work, "archive-copy-*"))
	if err != nil || len(staged) != 0 {
		t.Fatalf("a refused copy left staging directories %v (%v)", staged, err)
	}
}
