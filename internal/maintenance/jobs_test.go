package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"household/internal/alerts"
	"household/internal/config"
)

// The backup service refuses relative backup directories before it reads its
// restore journal or opens the database: every process resolves them against
// its own working directory, so the service and the operator commands would
// not share the restore lock and journal, and a relative exchange folder would
// be replaced by the default without a word.
func TestNewServiceRejectsRelativeBackupDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(config.SecretsDirVariable, "")
	for _, name := range []string{"HOUSEHOLD_ALERT_NTFY_URL", "HOUSEHOLD_ALERT_NTFY_TOKEN", "HOUSEHOLD_ALERT_WEBHOOK_URL", "HOUSEHOLD_ALERT_SMTP_PASSWORD"} {
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", "")
	}
	for _, name := range []string{"HOUSEHOLD_ALERT_SMTP_ADDRESS", "HOUSEHOLD_ALERT_SMTP_USER", "HOUSEHOLD_ALERT_SMTP_FROM", "HOUSEHOLD_ALERT_SMTP_TO", "HOUSEHOLD_ALERT_NAME"} {
		t.Setenv(name, "")
	}
	// Nothing listens on port 1, so past the check the service fails as well,
	// but without naming the directory.
	cfg := config.Config{DatabaseURL: "postgres://household_owner:synthetic@127.0.0.1:1/household?sslmode=disable"}
	for _, variable := range []string{"HOUSEHOLD_BACKUP_WORK", "HOUSEHOLD_BACKUP_EXCHANGE"} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
			t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", t.TempDir())
			t.Setenv(variable, filepath.Join("relative", "backup"))
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			service, err := NewService(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
			if err == nil {
				service.Close()
			}
			if err == nil || !strings.Contains(err.Error(), variable) {
				t.Fatalf("backup service with a relative %s: %v", variable, err)
			}
		})
	}
}

// A restore whose switch committed but did not complete is reported as
// pending, not failed: recovery completes it while the app stays paused.
func TestRestoreAlertDistinguishesADeferredCompletion(t *testing.T) {
	type delivery struct {
		Title    string `json:"title"`
		Message  string `json:"message"`
		Critical bool   `json:"critical"`
	}
	received := make(chan delivery, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d delivery
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			t.Error(err)
		}
		received <- d
	}))
	defer server.Close()
	service := &Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Alerts: &alerts.Sender{Config: alerts.Config{WebhookURL: server.URL, Installation: "Test"}, Client: server.Client()}}
	tests := []struct {
		name, title string
		err         error
	}{
		{"failed restore", "Test: Wiederherstellung fehlgeschlagen", errors.New("synthetic failure")},
		{"committed switch left to recovery", "Test: Wiederherstellung noch nicht abgeschlossen", errors.Join(errResultDeferred, errors.New("synthetic failure"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service.alert(context.Background(), Job{ID: "job", Kind: "restore", Target: "local"}, tt.err)
			var got delivery
			select {
			case got = <-received:
			default:
				// alert returns after the delivery; nothing arrived.
				t.Fatal("the alert was not delivered")
			}
			if got.Title != tt.title || !got.Critical {
				t.Fatalf("alert %q (critical=%v), want %q as critical", got.Title, got.Critical, tt.title)
			}
		})
	}
}

// restore-rollback decides nothing new after it found an interrupted
// operation that another process was completing: whatever that process left,
// a new rollback needs a fresh run of the command.
func TestResumeOrRollbackLeavesABusyRecoveryAlone(t *testing.T) {
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	service := &Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RecoveryBusy: true}
	resumed, err := service.ResumeOrRollback(context.Background())
	if !resumed || !errors.Is(err, errRestoreBusy) {
		t.Fatalf("restore-rollback after a busy recovery: resumed=%v, %v; want resumed with errRestoreBusy", resumed, err)
	}
	service.RecoveryBusy = false
	if resumed, err = service.ResumeOrRollback(context.Background()); resumed || !errors.Is(err, errSuperuserMissing) {
		t.Fatalf("restore-rollback without an interrupted operation: resumed=%v, %v; want a new rollback", resumed, err)
	}
}
