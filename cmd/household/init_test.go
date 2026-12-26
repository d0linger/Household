package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"household/internal/alerts"
	"household/internal/config"
)

func TestInitCreatesSecretsOnceWithoutPrintingThem(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := runInit([]string{"--files"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range generatedSecrets {
		raw, err := os.ReadFile(filepath.Join(".local", "secrets", name))
		if err != nil || len(raw) != 48 || strings.Contains(out.String(), string(raw)) {
			t.Fatalf("%s missing, malformed or printed", name)
		}
		if runtime.GOOS != "windows" {
			// The test owns the policy: only these three may be container-readable.
			want := os.FileMode(0o600)
			if slices.Contains([]string{"postgres_password", "owner_password", "app_password"}, name) {
				want = 0o644
			}
			if info, _ := os.Stat(filepath.Join(".local", "secrets", name)); info.Mode().Perm() != want {
				t.Fatalf("%s has mode %v, want %v", name, info.Mode().Perm(), want)
			}
		}
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(".local", "secrets")); info.Mode().Perm() != 0o700 {
			t.Fatal("the secrets folder must stay owner-only")
		}
	}
	if _, err := os.Stat(".env"); !os.IsNotExist(err) {
		t.Fatal("--files must not write .env")
	}
	before, _ := os.ReadFile(filepath.Join(".local", "secrets", "csrf_secret"))
	if err := runInit([]string{"--files"}, &out); err == nil {
		t.Fatal("a second run must refuse existing secrets")
	}
	if after, _ := os.ReadFile(filepath.Join(".local", "secrets", "csrf_secret")); !bytes.Equal(before, after) {
		t.Fatal("existing secrets were changed")
	}
}

func TestInitRejectsArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "extra argument", args: []string{"extra"}},
		{name: "extra argument with files", args: []string{"--files", "extra"}},
		// The test secrets have no development variant; the flag only shapes the printed .env.
		{name: "files with development", args: []string{"--files", "--development"}},
		{name: "development with files", args: []string{"--development", "--files"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out bytes.Buffer
			if err := runInit(tt.args, &out); err == nil || !strings.HasPrefix(err.Error(), "usage: ") {
				t.Fatalf("runInit(%q) = %v, want a usage error", tt.args, err)
			}
			if _, err := os.Stat(".local"); !os.IsNotExist(err) {
				t.Fatal("rejected runs must not create files")
			}
		})
	}
}

func TestInitPrintsCompleteEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := runInit(nil, &out); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(out.String(), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			values[name] = value
		}
	}
	for _, name := range []string{"POSTGRES_PASSWORD", "HOUSEHOLD_OWNER_PASSWORD", "HOUSEHOLD_APP_PASSWORD", "HOUSEHOLD_CSRF_SECRET", "HOUSEHOLD_RATE_SECRET", "HOUSEHOLD_ENCRYPTION_KEY", "HOUSEHOLD_ADMIN_PASSWORD", "RESTIC_PASSWORD"} {
		if len(values[name]) != 48 {
			t.Fatalf("%s missing or malformed", name)
		}
	}
	if len(values["HOUSEHOLD_WEB_PUSH_VAPID_PRIVATE_KEY"]) != 43 || values["HOUSEHOLD_ORIGIN"] != "https://household.example.org" {
		t.Fatal("Web Push key or origin placeholder missing")
	}
	if values["POSTGRES_PASSWORD"] == values["HOUSEHOLD_OWNER_PASSWORD"] {
		t.Fatal("secrets must be independent")
	}
	if _, err := os.Stat(".local"); !os.IsNotExist(err) {
		t.Fatal("printing .env must not create files")
	}
	out.Reset()
	if err := runInit([]string{"--development"}, &out); err != nil || !strings.Contains(out.String(), "HOUSEHOLD_ENV=development\nHOUSEHOLD_ORIGIN=http://localhost:8100\n") {
		t.Fatal("development settings missing", err)
	}
}

var settingLine = regexp.MustCompile(`^#? ?([A-Z][A-Z0-9_]*)=`)

// documentedSettings lists the settings a template names on a variable line,
// commented out or not.
func documentedSettings(text string) map[string]bool {
	names := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if match := settingLine.FindStringSubmatch(line); match != nil {
			names[match[1]] = true
		}
	}
	return names
}

// TestInitDocumentsTheBackupServiceSettingsOfThePortainerReference keeps the two
// operator templates in step: the generated .env and .env.production.example
// both name every offsite and alert setting the backup service reads, and both
// say that the native S3 settings and the repository URL exclude each other.
func TestInitDocumentsTheBackupServiceSettingsOfThePortainerReference(t *testing.T) {
	reference, err := os.ReadFile(filepath.Join("..", "..", ".env.production.example"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = runInit(nil, &out); err != nil {
		t.Fatal(err)
	}
	templates := map[string]string{"household init": out.String(), ".env.production.example": string(reference)}
	var shared []string
	for _, name := range slices.Concat(config.BackupServiceVariables, alerts.Variables) {
		if name == "RESTIC_PASSWORD" || strings.HasPrefix(name, "HOUSEHOLD_BACKUP_") || strings.HasPrefix(name, "HOUSEHOLD_S3_") || strings.HasPrefix(name, "HOUSEHOLD_ALERT_") {
			shared = append(shared, name)
		}
	}
	if len(shared) < 25 {
		t.Fatalf("expected the offsite and alert settings, found %v", shared)
	}
	for label, text := range templates {
		documented := documentedSettings(text)
		for _, name := range shared {
			if !documented[name] {
				t.Errorf("%s does not document %s", label, name)
			}
		}
		if !strings.Contains(text, "HOUSEHOLD_BACKUP_OFFSITE_REPOSITORY") || !strings.Contains(text, "HOUSEHOLD_S3_ENDPOINT") {
			t.Errorf("%s must document both offsite styles", label)
		}
	}
	if !strings.Contains(out.String(), "nie beides") || !strings.Contains(string(reference), "never both") {
		t.Error("both templates must say that the two offsite styles exclude each other")
	}
	// Optional settings stay inactive until the operator fills them in.
	for _, line := range strings.Split(out.String(), "\n") {
		if match := settingLine.FindStringSubmatch(line); match != nil && !strings.HasPrefix(line, "#") && slices.Contains(shared, match[1]) && match[1] != "RESTIC_PASSWORD" {
			t.Errorf("household init activates %s", match[1])
		}
	}
}
