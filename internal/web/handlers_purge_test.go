package web

import (
	"bytes"
	"strings"
	"testing"

	"household/internal/auth"
	"household/internal/modules"
)

func TestPurgeBackupReference(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		reference string
		want      bool
	}{
		{"run id", "8f14e45f-ceea-467f-a0e1-2b9c3d4e5f60", true},
		{"snapshot id", strings.Repeat("0a", 32), true},
		{"empty", "", false},
		{"free text", "letzte Sicherung", false},
		{"short snapshot id", "0123abcd", false},
		{"snapshot id with a suffix", strings.Repeat("0a", 32) + "0", false},
		{"oversized", strings.Repeat("a", 4096), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := purgeBackupReference(tc.reference); got != tc.want {
				t.Fatalf("purgeBackupReference(%q) = %v, want %v", tc.reference, got, tc.want)
			}
		})
	}
}

// A stale sign-in must lead into the confirmation dialog before the purge
// form is submitted, as on the other sensitive settings pages.
func TestModulePurgeFormUsesTheConfirmationFlow(t *testing.T) {
	s := serviceWorkerTestServer(t)
	var output bytes.Buffer
	page := Page{Locale: "de", Asset: s.assets, User: auth.Identity{Role: "admin"}, Modules: modules.Registry()}
	if err := s.templates.ExecuteTemplate(&output, "modules-settings", page); err != nil {
		t.Fatal(err)
	}
	html := output.String()
	for _, want := range []string{`class="purge-form"`, `data-security-form data-security-document`, `id="security-reauth"`, s.assets["security.js"]} {
		if !strings.Contains(html, want) {
			t.Fatalf("modules settings lack %q", want)
		}
	}
	output.Reset()
	page.User.Role = "editor"
	if err := s.templates.ExecuteTemplate(&output, "modules-settings", page); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), `id="security-reauth"`) || strings.Contains(output.String(), "purge-form") {
		t.Fatal("non-admins must not get the purge form or its confirmation dialog")
	}
}
