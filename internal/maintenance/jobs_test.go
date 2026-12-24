package maintenance

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
