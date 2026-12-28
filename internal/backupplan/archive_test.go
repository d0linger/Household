package backupplan

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveNamesRoundTripAndExchangeNames(t *testing.T) {
	id := ArchiveID(time.Date(2026, 11, 24, 14, 5, 27, 0, time.UTC))
	name := ArchiveName(id)
	if got := ArchiveIDFromName(name); got != id {
		t.Fatalf("ArchiveIDFromName(%q) = %q, want %q", name, got, id)
	}
	for _, bad := range []string{"", ".partial-x", "household-2026-11-24T14-05-27Z-" + strings.Repeat("g", 36) + ".tar.age", strings.TrimSuffix(name, ".age")} {
		if got := ArchiveIDFromName(bad); got != "" {
			t.Fatalf("ArchiveIDFromName(%q) = %q, want empty", bad, got)
		}
	}
	first, second := DownloadName(id, "s3:https://a.example/bucket"), DownloadName(id, "s3:https://b.example/bucket")
	if first == "" || second == "" || first == second || DownloadName(id, "") != "" || DownloadName("x", "label") != "" {
		t.Fatalf("download names are not bound to the repository: %q %q", first, second)
	}
	for _, managed := range []string{first, second, ExchangeName("import", id), ".partial-123"} {
		if !ManagedExchangeName(managed) {
			t.Fatalf("%q is not recognized as a managed exchange file", managed)
		}
	}
	for _, foreign := range []string{"download-" + id, "notes.txt", "import-x", first + "0", strings.ToUpper(first)} {
		if ManagedExchangeName(foreign) {
			t.Fatalf("%q was treated as a managed exchange file", foreign)
		}
	}
}

// The work directory must be an absolute path, or unset for its default. A
// relative exchange setting is reported and ignored: the default folder is
// used, as the web app does.
func TestBackupDirectoriesRequireAbsolutePaths(t *testing.T) {
	absolute := t.TempDir()
	for _, tc := range []struct {
		name, work, exchange, folder string
		rejected, ignored            bool
	}{
		{name: "defaults", folder: "/data/backup-exchange"},
		{name: "absolute", work: absolute, exchange: absolute, folder: absolute},
		{name: "relative work", work: "work", exchange: absolute, folder: absolute, rejected: true},
		{name: "relative exchange", work: absolute, exchange: filepath.Join("data", "exchange"), folder: "/data/backup-exchange", ignored: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOUSEHOLD_BACKUP_WORK", tc.work)
			t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", tc.exchange)
			err := ValidateWorkDirectory()
			if tc.rejected != (err != nil) || err != nil && !strings.Contains(err.Error(), "HOUSEHOLD_BACKUP_WORK") {
				t.Fatalf("ValidateWorkDirectory() = %v, want rejected: %v", err, tc.rejected)
			}
			if got := ExchangeSettingIgnored(); got != tc.ignored {
				t.Fatalf("ExchangeSettingIgnored() = %v, want %v", got, tc.ignored)
			}
			if got := ExchangeDirectory(); got != tc.folder {
				t.Fatalf("ExchangeDirectory() = %q, want %q", got, tc.folder)
			}
		})
	}
}
