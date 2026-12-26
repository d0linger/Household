//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"household/internal/backupplan"
)

// A backup file holds the whole household. Downloading it needs a recent
// sign-in like the household export, so a stolen or forgotten session
// cannot carry it off.
func TestBackupArchiveDownloadNeedsRecentSignIn(t *testing.T) {
	f := newIntegrationFixture(t)
	repository := t.TempDir()
	t.Setenv("RESTIC_REPOSITORY", repository)
	snapshot := backupplan.ArchiveID(time.Now().Add(-time.Hour))
	content := []byte("age-encrypted backup test bytes")
	directory := backupplan.ArchiveDirectory(repository)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, backupplan.ArchiveName(snapshot)), content, 0o600); err != nil {
		t.Fatal(err)
	}
	tag, err := f.owner.Exec(f.ctx, "UPDATE core.backup_settings SET local_label='/data/backups'")
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() == 0 {
		if _, err = f.owner.Exec(f.ctx, "INSERT INTO core.backup_settings(household_id,local_label) VALUES($1,'/data/backups')", f.identity.HouseholdID); err != nil {
			t.Fatal(err)
		}
	}
	seedBackupRun(t, f, snapshot, true)
	if !archiveDownloadReady("local", snapshot, "/data/backups") {
		t.Fatal("the seeded backup file is not downloadable")
	}
	path := "/settings/backup/files/local/" + snapshot
	setFreshness := func(age string) {
		t.Helper()
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.sessions SET reauthenticated_at=now()-$2::interval WHERE id=$1", f.identity.SessionID, age); err != nil {
			t.Fatal(err)
		}
	}

	// The page offers the file through the confirmation flow of security.js.
	response, body, err := f.request(http.MethodGet, "/settings/backup", f.token, "", "", nil, map[string]string{"Accept": "text/html"})
	form := `<form method="get" action="` + path + `" data-security-form data-security-document>`
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), form) {
		t.Errorf("backup page: %v %v, want the download as a confirmation form", response, err)
	}
	// A purge request names the verified backup by its full ID, so the page
	// offers that ID for a backup file too, not only for restic snapshots.
	if copyID := `<button type="button" data-copy="` + snapshot + `">`; !strings.Contains(string(body), copyID) {
		t.Errorf("backup page: no Copy ID button with the full ID of the backup file")
	}

	setFreshness("1 hour")
	response, body, err = f.request(http.MethodGet, path, f.token, "", "", nil, nil)
	var answer struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &answer)
	if err != nil || response.StatusCode != http.StatusUnprocessableEntity || answer.Code != "reauth_required" {
		t.Fatalf("download with a stale sign-in: %v %q %v, want 422 reauth_required", response, body, err)
	}

	setFreshness("0 seconds")
	response, body, err = f.request(http.MethodGet, path, f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != string(content) {
		t.Fatalf("download after confirming the sign-in: %v %q %v", response, body, err)
	}
	if disposition := response.Header.Get("Content-Disposition"); disposition != `attachment; filename="`+backupplan.ArchiveName(snapshot)+`"` {
		t.Errorf("Content-Disposition %q", disposition)
	}
}
