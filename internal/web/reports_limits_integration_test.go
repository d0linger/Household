//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"household/internal/store"
	"household/internal/value"
)

func TestFuelReportLimit(t *testing.T) {
	f := newIntegrationFixture(t)
	vehicle, series := value.UUID(), value.UUID()
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO fuel.vehicles(id,household_id,name,fuel_type,created_by) VALUES($1,$2,'Report vehicle','petrol',$3)", vehicle, f.identity.HouseholdID, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO fuel.odometer_series(id,household_id,vehicle_id,started_on,initial_reading,created_by) VALUES($1,$2,$3,'2026-01-01',0,$4)", series, f.identity.HouseholdID, vehicle, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	seed := func(first, last int) {
		t.Helper()
		for start := first; start <= last; start += 500 {
			end := min(start+499, last)
			_, err := f.owner.Exec(f.ctx, `INSERT INTO fuel.fillups(household_id,vehicle_id,odometer_series_id,occurred_on,fuel_type,odometer,quantity,total_minor,created_by)
				SELECT $1,$2,$3,'2026-01-01','petrol',n,1,100,$4 FROM generate_series($5::integer,$6::integer) n`, f.identity.HouseholdID, vehicle, series, f.identity.UserID, start, end)
			if err != nil {
				t.Fatalf("seed fuel rows %d–%d: %v", start, end, err)
			}
		}
	}
	seed(1, store.ReportHistoryLimit)
	assertReportCount(t, f, "fuel", "fillups", store.ReportHistoryLimit)
	seed(store.ReportHistoryLimit+1, store.ReportHistoryLimit+1)
	assertReportOverflow(t, f, "fuel", "10.000 Tankvorgänge", "fillups", "consumption")
}

// The legacy meter summary subtracted consecutive device readings regardless of
// register, measurement kind or device period. It is retired in favour of the
// Energy workspace, so readings must no longer produce summary consumption.
func TestMeterLegacySummaryRetired(t *testing.T) {
	f := newIntegrationFixture(t)
	if err := f.app.Store.SetModule(f.ctx, f.identity, "meters", true, f.app.Store.States()["meters"].Version, value.UUID()); err != nil {
		t.Fatal(err)
	}
	meter, device := value.UUID(), value.UUID()
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO meters.meters(id,household_id,name,unit_code,created_by) VALUES($1,$2,'Report meter','kWh',$3)", meter, f.identity.HouseholdID, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO meters.devices(id,household_id,meter_id,installed_on,initial_reading,created_by) VALUES($1,$2,$3,'2026-01-01',0,$4)", device, f.identity.HouseholdID, meter, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO meters.readings(household_id,device_id,measured_at,value,created_by)
		SELECT $1,$2,timestamptz '2026-01-01 00:00:00+00'+n*interval '1 hour',n*10,$3 FROM generate_series(1,3) n`, f.identity.HouseholdID, device, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	response, body, err := f.request(http.MethodGet, "/api/v1/m/meters/reports/summary", f.token, "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]json.RawMessage
	if err = json.Unmarshal(body, &report); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("meter summary: status=%d body=%.300s error=%v", response.StatusCode, body, err)
	}
	var message string
	if _, present := report["consumption"]; present || json.Unmarshal(report["message"], &message) != nil || message != "Keine aggregierte Auswertung für dieses Modul" {
		t.Fatalf("retired meter summary still derives legacy consumption: %.300s", body)
	}
	// The legacy report page names the retirement and links to the Energy
	// consumption view instead of asking for the summary and showing no data.
	response, page, err := f.request(http.MethodGet, "/m/meters/reports", f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatal("legacy meter report page", response, err)
	}
	if text := string(page); !strings.Contains(text, "Die bisherige Zählerauswertung ist eingestellt.") ||
		!strings.Contains(text, `<a href="/m/meters/workspace/costs">`) || strings.Contains(text, "/api/v1/m/meters/reports/summary") {
		t.Fatalf("legacy meter report page hides the retirement: %.2000s", page)
	}
}

func assertReportCount(t *testing.T, f *integrationFixture, module, field string, count int) {
	t.Helper()
	response, body, err := f.request(http.MethodGet, "/api/v1/m/"+module+"/reports/summary", f.token, "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("at-limit report rejected: %d %.300s", response.StatusCode, body)
	}
	var report map[string][]json.RawMessage
	if err = json.Unmarshal(body, &report); err != nil || len(report[field]) != count {
		t.Fatalf("at-limit report contains %d records, want %d: %v", len(report[field]), count, err)
	}
}

func assertReportOverflow(t *testing.T, f *integrationFixture, module, message string, fields ...string) {
	t.Helper()
	response, body, err := f.request(http.MethodGet, "/api/v1/m/"+module+"/reports/summary", f.token, "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]json.RawMessage
	if err = json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	var errorMessage string
	if err = json.Unmarshal(report["error"], &errorMessage); err != nil || response.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(errorMessage, message) {
		t.Fatalf("overflow was not explained: status=%d message=%q error=%v", response.StatusCode, errorMessage, err)
	}
	for _, field := range fields {
		if _, present := report[field]; present {
			t.Fatalf("overflow returned partial %s results", field)
		}
	}
}
