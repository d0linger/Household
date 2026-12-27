//go:build integration && unix

package maintenance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"sync"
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
	t.Setenv(config.SecretsDirVariable, "")
	for _, name := range []string{"HOUSEHOLD_ALERT_NTFY_URL", "HOUSEHOLD_ALERT_NTFY_TOKEN", "HOUSEHOLD_ALERT_WEBHOOK_URL", "HOUSEHOLD_ALERT_SMTP_PASSWORD"} {
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", "")
	}
	for _, name := range []string{"HOUSEHOLD_ALERT_SMTP_ADDRESS", "HOUSEHOLD_ALERT_SMTP_USER", "HOUSEHOLD_ALERT_SMTP_FROM", "HOUSEHOLD_ALERT_SMTP_TO", "HOUSEHOLD_ALERT_NAME"} {
		t.Setenv(name, "")
	}
	target, err := url.Parse(ownerURL)
	if err != nil {
		t.Fatal(err)
	}
	// A proxy that drops the first connection: the service's first open
	// fails, and its reopen after the busy recovery reaches the database.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var proxies sync.WaitGroup
	t.Cleanup(func() { _ = listener.Close(); proxies.Wait() })
	proxies.Go(func() {
		for first := true; ; first = false {
			client, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			if first {
				_ = client.Close()
				continue
			}
			proxies.Go(func() {
				defer func() { _ = client.Close() }()
				server, dialErr := net.Dial("tcp", target.Host)
				if dialErr != nil {
					return
				}
				defer func() { _ = server.Close() }()
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(server, client); done <- struct{}{} }()
				go func() { _, _ = io.Copy(client, server); done <- struct{}{} }()
				<-done
			})
		}
	})
	proxied := *target
	proxied.Host = listener.Addr().String()
	if err = writeJournal(restoreJournal{Job: value.UUID(), Phase: "rollback", Live: "household", Stage: "household_restore_job_0123456789ab", Started: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireRestoreLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	service, err := NewService(ctx, config.Config{DatabaseURL: proxied.String()}, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
	if err != nil {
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
