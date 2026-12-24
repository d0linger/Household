//go:build integration

package store

import (
	"encoding/json"
	"testing"
	"time"

	"household/internal/value"
)

// fuelFastest returns the fastest of three runs, which filters out scheduling
// noise on a shared host better than an average.
func fuelFastest(t *testing.T, run func() error) time.Duration {
	t.Helper()
	fastest := time.Duration(1<<63 - 1)
	for range 3 {
		started := time.Now()
		if err := run(); err != nil {
			t.Fatal(err)
		}
		fastest = min(fastest, time.Since(started))
	}
	return fastest
}

// TestFuelModuleRequestsDoNotReevaluateReadiness compares each request with one
// evaluation of the Fuel readiness contract on the same instance, so the check
// does not depend on how fast the host is. Readiness is enforced when the
// process starts and by the readiness probe, as for every other module.
func TestFuelModuleRequestsDoNotReevaluateReadiness(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	vehicle := notificationFuelVehicle(t, f, "", nil).RecordID
	series := notificationFuelSeries(t, f, vehicle, "2026-10-01", "1000")
	notificationFuelReading(t, f, vehicle, series, "2026-10-20", "1500")
	readiness := fuelFastest(t, func() error {
		var ready bool
		if err := f.app.QueryRow(f.ctx, `SELECT fuel.module_ready()`).Scan(&ready); err != nil || !ready {
			t.Fatal("fuel readiness contract", ready, err)
		}
		return nil
	})
	for _, pane := range []string{"overview", "capture", "history", "reports", "costs", "maintenance", "charging", "trips", "imports", "documents", "odometer", "settings"} {
		read := fuelFastest(t, func() error {
			_, err := f.store.FuelModuleWorkspace(f.ctx, f.identity, FuelModuleQuery{Pane: pane})
			return err
		})
		t.Logf("%s pane: fastest read %s; one readiness evaluation %s", pane, read, readiness)
		if read*2 >= readiness {
			t.Errorf("%s pane read takes %s, at least half of one readiness evaluation (%s)", pane, read, readiness)
		}
	}
	view, err := f.store.FuelModuleWorkspace(f.ctx, f.identity, FuelModuleQuery{Pane: "overview", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	name, err := json.Marshal("SYNTHETIC timing " + value.UUID())
	if err != nil {
		t.Fatal(err)
	}
	fuelType, err := json.Marshal("diesel")
	if err != nil {
		t.Fatal(err)
	}
	command := FuelModuleCommand{Action: "vehicle.save", Generation: view.Context.Generation, SourceStamp: view.Context.Stamp,
		Data: map[string]json.RawMessage{"name": name, "fuel_type": fuelType}}
	preview := fuelFastest(t, func() error {
		_, err := f.store.FuelModulePreview(f.ctx, f.identity, command)
		return err
	})
	t.Logf("vehicle preview: fastest %s; one readiness evaluation %s", preview, readiness)
	if preview*2 >= readiness {
		t.Errorf("vehicle preview takes %s, at least half of one readiness evaluation (%s)", preview, readiness)
	}
}
