//go:build integration && unix

package maintenance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"household/internal/config"
	"household/internal/value"
)

// A backup service that finds an interrupted restore while another process
// holds the restore lock, and then reaches the live database after all,
// remembers the busy recovery, so restore-rollback cannot turn it into a new
// rollback once the other process has finished.
func TestNewServiceKeepsABusyRecoveryWhenTheDatabaseReturns(t *testing.T) {
	ownerURL := os.Getenv("HOUSEHOLD_TEST_OWNER_URL")
	if ownerURL == "" {
		if os.Getenv("HOUSEHOLD_REQUIRE_INTEGRATION") == "1" {
			t.Fatal("the isolated PostgreSQL owner URL is required")
		}
		t.Skip("no isolated PostgreSQL test database")
	}
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	if err := writeJournal(restoreJournal{Job: value.UUID(), Phase: "rollback", Live: "household", Stage: "household_restore_job_0123456789ab", Started: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireRestoreLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// The first open failed; by the time the start looks at the journal, the
	// live database is reachable again.
	service := &Service{Config: config.Config{DatabaseURL: ownerURL}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
	if err = service.recoverOpen(ctx, errors.New("synthetic failed first open")); err != nil {
		t.Fatalf("start after the database returned: %v", err)
	}
	defer service.Close()
	if service.Recovered || !service.RecoveryBusy {
		t.Fatalf("recovered=%v busy=%v after another process held the restore lock, want only busy", service.Recovered, service.RecoveryBusy)
	}
	// The other process finishes its rollback and removes the journal.
	removeJournal()
	if resumed, rollbackErr := service.ResumeOrRollback(ctx); !resumed || !errors.Is(rollbackErr, errRestoreBusy) {
		t.Fatalf("restore-rollback after the busy recovery ended: resumed=%v, %v; want no new rollback", resumed, rollbackErr)
	}
}
