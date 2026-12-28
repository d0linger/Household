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

// The backup service refuses a relative work directory before it reads its
// restore journal or opens the database: every process resolves it against
// its own working directory, so the service and the operator commands would
// not share the restore lock and journal.
func TestNewServiceRejectsOnlyARelativeWorkDirectory(t *testing.T) {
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
	// The start checks only the work directory, which holds the restore lock
	// and journal: restore recovery must not depend on the exchange folder,
	// which the work using it checks instead.
	for _, tc := range []struct {
		variable string
		rejected bool
	}{{"HOUSEHOLD_BACKUP_WORK", true}, {"HOUSEHOLD_BACKUP_EXCHANGE", false}} {
		t.Run(tc.variable, func(t *testing.T) {
			t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
			t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", t.TempDir())
			t.Setenv(tc.variable, filepath.Join("relative", "backup"))
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			service, err := NewService(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
			if err == nil {
				service.Close()
			}
			if err == nil || strings.Contains(err.Error(), tc.variable) != tc.rejected {
				t.Fatalf("backup service with a relative %s: %v (want the setting named: %v)", tc.variable, err, tc.rejected)
			}
		})
	}
}

// A relative exchange setting does not stop the backup service, so restore
// recovery never depends on it; the service names it in a warning and uses
// the default folder, as the web app does.
func TestNewServiceWarnsAboutAnIgnoredExchangeSetting(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(config.SecretsDirVariable, "")
	for _, name := range []string{"HOUSEHOLD_ALERT_NTFY_URL", "HOUSEHOLD_ALERT_NTFY_TOKEN", "HOUSEHOLD_ALERT_WEBHOOK_URL", "HOUSEHOLD_ALERT_SMTP_PASSWORD"} {
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", "")
	}
	for _, name := range []string{"HOUSEHOLD_ALERT_SMTP_ADDRESS", "HOUSEHOLD_ALERT_SMTP_USER", "HOUSEHOLD_ALERT_SMTP_FROM", "HOUSEHOLD_ALERT_SMTP_TO", "HOUSEHOLD_ALERT_NAME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
	t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", filepath.Join("relative", "exchange"))
	var logged strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Nothing listens on port 1, so the start fails after the warning.
	cfg := config.Config{DatabaseURL: "postgres://household_owner:synthetic@127.0.0.1:1/household?sslmode=disable"}
	service, err := NewService(ctx, cfg, slog.New(slog.NewTextHandler(&logged, nil)), "")
	if err == nil {
		service.Close()
	}
	if !strings.Contains(logged.String(), "HOUSEHOLD_BACKUP_EXCHANGE is not an absolute path") || !strings.Contains(logged.String(), "/data/backup-exchange") {
		t.Fatalf("start with a relative exchange setting logged %q, want a warning naming it and the default folder", logged.String())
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

// An operator restore whose switch committed gets the same pending alert as
// the service's own restores; other failures the command reports itself.
func TestOperatorRestoreAlertsAPendingCompletion(t *testing.T) {
	received := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			t.Error(err)
		}
		received <- d.Title
	}))
	defer server.Close()
	service := &Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Alerts: &alerts.Sender{Config: alerts.Config{WebhookURL: server.URL, Installation: "Test"}, Client: server.Client()}}
	job := Job{ID: "job", Kind: "restore", Target: "local"}
	service.finishOperatorRestore(context.Background(), job, errors.New("synthetic failure"))
	service.finishOperatorRestore(context.Background(), job, errors.Join(errResultDeferred, errors.New("synthetic failure")))
	close(received)
	var titles []string
	for title := range received {
		titles = append(titles, title)
	}
	if len(titles) != 1 || titles[0] != "Test: Wiederherstellung noch nicht abgeschlossen" {
		t.Fatalf("operator restore alerts %q, want only the pending one", titles)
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
