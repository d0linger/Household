//go:build integration && unix

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"household/internal/backupplan"
)

// A scrape never opens backup files: the archive directory can be a network
// mount, and only the backup page offers downloads. A FIFO in place of a
// portable archive blocks every open until a writer appears, so a scrape that
// opened it would hang.
func TestMetricsDoNotOpenBackupArchives(t *testing.T) {
	f := newIntegrationFixture(t)
	repository := t.TempDir()
	t.Setenv("RESTIC_REPOSITORY", repository)
	directory := backupplan.ArchiveDirectory(repository)
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	snapshot := backupplan.ArchiveID(time.Now().Add(-time.Hour))
	archive := filepath.Join(directory, backupplan.ArchiveName(snapshot))
	if err := syscall.Mkfifo(archive, 0o600); err != nil {
		t.Fatal(err)
	}
	// Release an open that a failing scrape left waiting for a writer.
	t.Cleanup(func() {
		if writer, err := os.OpenFile(archive, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { // #nosec G304 -- test FIFO in t.TempDir
			_ = writer.Close()
		}
	})
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_settings(household_id,local_label) VALUES($1,$2)
 ON CONFLICT(household_id) DO UPDATE SET local_label=excluded.local_label`, f.identity.HouseholdID, repository); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.backup_runs(state,application_version,repository_reference,repository_kind,snapshot_reference,schema_manifest,finished_at,total_bytes)
 VALUES('complete','0.1.0',$1,'local',$2,'{}',now(),12345)`, repository, snapshot); err != nil {
		t.Fatal(err)
	}
	f.app.Cfg.MetricsToken = "integration-metrics-token-0123456789"
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "GET", f.server.URL+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Metrics-Token", f.app.Cfg.MetricsToken)
	response, err := f.client.Do(request)
	if err != nil {
		t.Fatalf("a metrics scrape waited on a backup archive: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("metrics: %d", response.StatusCode)
	}
	// The backup page still offers the archive once it is a regular file, so
	// the scrape above had the path the page opens.
	if err = os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(archive, []byte("synthetic encrypted archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	page, body, err := f.request("GET", "/api/v1/core/backup", f.token, "", "", nil, nil)
	if err != nil || page.StatusCode != 200 {
		t.Fatalf("overview: %v %v", page, err)
	}
	var overview struct {
		Local []struct {
			Snapshot      string `json:"snapshot"`
			DownloadReady bool   `json:"download_ready"`
		} `json:"local_snapshots"`
	}
	if err = json.Unmarshal(body, &overview); err != nil {
		t.Fatal(err)
	}
	for _, item := range overview.Local {
		if item.Snapshot == snapshot && item.DownloadReady {
			return
		}
	}
	t.Fatalf("the backup page does not offer the archive: %+v", overview.Local)
}
