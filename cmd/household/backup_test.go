package main

import (
	"path/filepath"
	"strings"
	"testing"

	"household/internal/config"
)

// restore-check refuses a relative work directory before it opens a
// repository or creates a restore target. It does not use the exchange
// folder, so a relative exchange setting does not stop it.
func TestRestoreCheckRejectsARelativeWorkDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	// Past the check, the missing repository fails the command as well, but
	// without naming the directory.
	t.Setenv("RESTIC_REPOSITORY", "")
	for _, tc := range []struct {
		variable string
		rejected bool
	}{{"HOUSEHOLD_BACKUP_WORK", true}, {"HOUSEHOLD_BACKUP_EXCHANGE", false}} {
		t.Run(tc.variable, func(t *testing.T) {
			t.Setenv("HOUSEHOLD_BACKUP_WORK", t.TempDir())
			t.Setenv("HOUSEHOLD_BACKUP_EXCHANGE", t.TempDir())
			t.Setenv(tc.variable, filepath.Join("relative", "backup"))
			if err := runRestoreCheck(t.Context(), nil, config.Config{}, []string{"latest"}); err == nil || strings.Contains(err.Error(), tc.variable) != tc.rejected {
				t.Fatalf("restore-check with a relative %s: %v (want the setting named: %v)", tc.variable, err, tc.rejected)
			}
		})
	}
}
