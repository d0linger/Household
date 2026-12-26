package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var documentedSetting = regexp.MustCompile(`^# ([A-Z][A-Z0-9_]*)=(.*)$`)

// productionTemplateDefaults returns the commented settings of the block that
// documents defaults in the Portainer variable reference: from its heading to
// the next blank line.
func productionTemplateDefaults(template string) map[string]string {
	defaults := map[string]string{}
	inBlock := false
	for _, line := range strings.Split(template, "\n") {
		switch {
		case !inBlock && strings.HasPrefix(line, "# ") && strings.Contains(strings.ToLower(line), "default"):
			inBlock = true
		case inBlock && strings.TrimSpace(line) == "":
			return defaults
		case inBlock:
			if match := documentedSetting.FindStringSubmatch(line); match != nil {
				defaults[match[1]] = match[2]
			}
		}
	}
	return defaults
}

// TestProductionTemplateDefaultsMatchLoad keeps the commented defaults of
// .env.production.example honest: uncommenting one must not change what Load
// does in the published image, which includes Tesseract and gets a VAPID key
// from household init. Otherwise an operator who "restores a default" can turn
// on outbound lookups or turn off OCR and Web Push by accident.
func TestProductionTemplateDefaultsMatchLoad(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".env.production.example"))
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]func(Config) any{
		"HOUSEHOLD_NAME":                  func(c Config) any { return c.HouseholdName },
		"HOUSEHOLD_ADMIN_USERNAME":        func(c Config) any { return c.AdminUsername },
		"HOUSEHOLD_DB_MAX_CONNECTIONS":    func(c Config) any { return c.MaxConnections },
		"HOUSEHOLD_WEB_PUSH_ENABLED":      func(c Config) any { return c.WebPushEnabled },
		"HOUSEHOLD_OCR_ENABLED":           func(c Config) any { return c.OCREnabled },
		"HOUSEHOLD_OFF_ENABLED":           func(c Config) any { return c.FoodFactsEnabled },
		"HOUSEHOLD_UPDATE_CHECK":          func(c Config) any { return c.UpdateCheck },
		"HOUSEHOLD_PASSWORD_BREACH_CHECK": func(c Config) any { return c.PasswordBreachCheck },
	}
	// The image reference is read by Compose, not by Household.
	composeOnly := map[string]bool{"HOUSEHOLD_IMAGE": true}
	defaults := productionTemplateDefaults(string(raw))
	if len(defaults) < len(fields) {
		t.Fatalf("the defaults block lists %d settings, want at least %d", len(defaults), len(fields))
	}
	scalar := make([]byte, 32)
	scalar[31] = 1
	for name, value := range defaults {
		field, checked := fields[name]
		if !checked {
			if !composeOnly[name] {
				t.Errorf("%s is documented as a default but has no check here", name)
			}
			continue
		}
		t.Run(name, func(t *testing.T) {
			setValidEnvironment(t)
			installed := ocrInstalled
			ocrInstalled = func() bool { return true }
			t.Cleanup(func() { ocrInstalled = installed })
			t.Setenv("HOUSEHOLD_WEB_PUSH_VAPID_PRIVATE_KEY", base64.RawURLEncoding.EncodeToString(scalar))
			want, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(name, value)
			got, err := Load()
			if err != nil {
				t.Fatalf("%s=%s: %v", name, value, err)
			}
			if field(got) != field(want) {
				t.Errorf("%s=%s gives %v, but the default is %v", name, value, field(got), field(want))
			}
		})
	}
}
