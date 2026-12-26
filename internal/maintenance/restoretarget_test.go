package maintenance

import (
	"strings"
	"testing"

	"household/internal/config"
)

// Maintenance accepts only transport options in database URLs. A source that
// selects its server with a query option is refused before a restore target
// is prepared or verified, so the check never runs on a server other than the
// one the URL names.
func TestCheckRestoreRefusesServerOptionsBeforeConnecting(t *testing.T) {
	t.Setenv(config.SecretsDirVariable, t.TempDir())
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_URL", "")
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_URL_FILE", "")
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_HOST", "")
	for _, option := range []string{"host=elsewhere", "hostaddr=192.0.2.9", "port=6543", "service=production"} {
		t.Run(option, func(t *testing.T) {
			// Nothing listens on port 1, so a connection attempt would end with
			// a different error.
			source := "postgres://household_app:app@127.0.0.1:1/household?sslmode=disable&" + option
			err := CheckRestore(t.Context(), source, "superuser-secret", func(string) error {
				t.Error("verify ran for a refused source")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), "unsupported or repeated maintenance database parameter") {
				t.Fatalf("CheckRestore = %v, want the refused parameter", err)
			}
		})
	}
}
