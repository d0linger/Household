//go:build integration

package web

import (
	"html"
	"regexp"
	"strings"
	"testing"
	"time"

	"household/internal/store"
	"household/internal/value"
)

// A datetime-local control drops any value that carries an offset, so the page must
// hand the browser the instant and the household zone instead of a raw value.
func TestGenericTimeFieldsCarryInstantAndHouseholdZone(t *testing.T) {
	f := newIntegrationFixture(t)
	state := f.app.Store.States()["meters"]
	if err := f.app.Store.SetModule(f.ctx, f.identity, "meters", true, state.Version, value.UUID()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "UPDATE core.households SET timezone='America/New_York' WHERE id=$1", f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	meter, _ := auditCreate(t, f, "meters", "meters", store.Record{"name": "Zone meter", "unit_code": "kWh"})
	device, _ := auditCreate(t, f, "meters", "devices", store.Record{"meter_id": meter["id"], "serial_number": "ZONE-1", "installed_on": "2026-01-01", "initial_reading": "0"})
	reading, _ := auditCreate(t, f, "meters", "readings", store.Record{"device_id": device["id"], "measured_at": "2026-01-15T07:08:09Z", "value": "455", "kind": "actual"})
	field := regexp.MustCompile(`<input name="measured_at" ([^>]*)>`)
	instant := regexp.MustCompile(`data-time="([^"]*)"`)
	for _, tc := range []struct {
		name, path string
		want       time.Time
	}{
		{"detail edit form", "/m/meters/readings/" + store.String(reading["id"]), time.Date(2026, 1, 15, 7, 8, 9, 0, time.UTC)},
		{"create dialog", "/m/meters/readings", time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, body, err := f.request("GET", tc.path, f.token, "", "", nil, map[string]string{"Accept": "text/html"})
			if err != nil || response.StatusCode != 200 {
				t.Fatalf("status=%v error=%v", response, err)
			}
			match := field.FindStringSubmatch(string(body))
			if match == nil {
				t.Fatal("measured_at control not rendered")
			}
			attributes := match[1]
			if !strings.Contains(attributes, `type="datetime-local"`) || !strings.Contains(attributes, `data-timezone="America/New_York"`) {
				t.Fatalf("control lacks the household zone: %s", attributes)
			}
			if strings.Contains(attributes, "value=") {
				t.Fatalf("raw instant would be dropped by the browser: %s", attributes)
			}
			raw := instant.FindStringSubmatch(attributes)
			if raw == nil {
				t.Fatalf("control lacks the server instant: %s", attributes)
			}
			if tc.want.IsZero() {
				if raw[1] != "" {
					t.Fatalf("create dialog instant = %q, want empty", raw[1])
				}
				return
			}
			got, err := time.Parse(time.RFC3339, html.UnescapeString(raw[1]))
			if err != nil || !got.Equal(tc.want) {
				t.Fatalf("rendered instant %q (%v), want %s", raw[1], err, tc.want.Format(time.RFC3339))
			}
		})
	}
	t.Run("unresolvable zone fails closed", func(t *testing.T) {
		t.Cleanup(func() {
			if _, err := f.owner.Exec(f.ctx, "UPDATE core.households SET timezone='Europe/Vienna' WHERE id=$1", f.identity.HouseholdID); err != nil {
				t.Error(err)
			}
		})
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.households SET timezone='Local' WHERE id=$1", f.identity.HouseholdID); err != nil {
			t.Fatal(err)
		}
		response, _, err := f.request("GET", "/m/meters/readings/"+store.String(reading["id"]), f.token, "", "", nil, map[string]string{"Accept": "text/html"})
		if err != nil || response.StatusCode != 500 {
			t.Fatalf("status=%v error=%v, want 500 instead of a device-zone fallback", response, err)
		}
	})
}
