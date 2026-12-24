package main

import (
	"path/filepath"
	"strings"
	"testing"

	"household/internal/config"
)

// restore-check refuses relative backup directories before it opens a
// repository or creates a restore target.
func TestRestoreCheckRejectsRelativeBackupDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	// Past the check, the missing repository fails the command as well, but
	// without naming the directory.
	t.Setenv("RESTIC_REPOSITORY", "")
	for _, variable := range []string{"HOUSEHOLD_BACKUP_WORK", "HOUSEHOLD_BACKUP_EXCHANGE"} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
			t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", t.TempDir())
			t.Setenv(variable, filepath.Join("relative", "backup"))
			if err := runRestoreCheck(t.Context(), nil, config.Config{}, []string{"latest"}); err == nil || !strings.Contains(err.Error(), variable) {
				t.Fatalf("restore-check with a relative %s: %v", variable, err)
			}
		})
	}
}
