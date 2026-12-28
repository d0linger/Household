//go:build unix

package maintenance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"household/internal/config"
	"household/internal/value"
)

// Recovery never reports success while another process holds the restore
// lock: that process may be in the middle of a restore or rollback, so the
// operator must not be told that an interrupted one was completed.
func TestRecoverRestoreReportsABusyRestoreLock(t *testing.T) {
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	unlock, err := acquireRestoreLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	service := &Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err = service.RecoverRestore(context.Background()); !errors.Is(err, errRestoreBusy) {
		t.Fatalf("recovery behind a held restore lock: %v, want errRestoreBusy", err)
	}
}

// A backup service that cannot open the live database while another process
// restores neither claims a recovery nor hides why it could not start.
func TestNewServiceDoesNotClaimABusyRecovery(t *testing.T) {
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	t.Setenv(config.SecretsDirVariable, "")
	for _, name := range []string{"HOUSEHOLD_ALERT_NTFY_URL", "HOUSEHOLD_ALERT_NTFY_TOKEN", "HOUSEHOLD_ALERT_WEBHOOK_URL", "HOUSEHOLD_ALERT_SMTP_PASSWORD"} {
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", "")
	}
	for _, name := range []string{"HOUSEHOLD_ALERT_SMTP_ADDRESS", "HOUSEHOLD_ALERT_SMTP_USER", "HOUSEHOLD_ALERT_SMTP_FROM", "HOUSEHOLD_ALERT_SMTP_TO", "HOUSEHOLD_ALERT_NAME"} {
		t.Setenv(name, "")
	}
	if err := writeJournal(restoreJournal{Job: value.UUID(), Phase: "swapping", Live: "household", Stage: "household_restore_job_0123456789ab", Started: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireRestoreLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Nothing listens on port 1, so the live database cannot be opened.
	cfg := config.Config{DatabaseURL: "postgres://household_owner:synthetic@127.0.0.1:1/household?sslmode=disable"}
	service, err := NewService(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
	if err == nil {
		recovered := service.Recovered
		service.Close()
		t.Fatalf("service started without its database (recovered=%v)", recovered)
	}
	if !errors.Is(err, errRestoreBusy) {
		t.Fatalf("start during another restore: %v, want errRestoreBusy among the causes", err)
	}
}
