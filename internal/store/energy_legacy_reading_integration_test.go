//go:build integration

package store

import (
	"errors"
	"testing"

	"household/internal/value"
)

// TestEnergyLegacyReadingFollowsTheRegisterLocalDevicePeriod saves legacy
// readings at the edges of a device period. The register keeps the
// household's zone, Europe/Vienna, so the period starts and ends at Vienna
// midnight, as the reading trigger enforces, not at UTC midnight.
func TestEnergyLegacyReadingFollowsTheRegisterLocalDevicePeriod(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	m, ok := f.store.Module("meters")
	if !ok {
		t.Fatal("meters module is not registered")
	}
	write := func(entity string, data Record) (Record, error) {
		e, ok := m.Entity(entity)
		if !ok {
			t.Fatalf("meters entity %s is not registered", entity)
		}
		return f.store.Write(f.ctx, f.identity, m, e, "", value.UUID(), value.UUID(), Mutation{Data: energyRaw(data), Generation: f.store.States()["meters"].Generation})
	}
	meter, err := write("meters", Record{"name": "SYNTHETIC legacy electricity"})
	if err != nil {
		t.Fatal(err)
	}
	var timezone string
	if err = f.owner.QueryRow(f.ctx, `SELECT timezone FROM meters.registers WHERE household_id=$1 AND meter_id=$2 AND is_default`, f.identity.HouseholdID, meter["id"]).Scan(&timezone); err != nil || timezone != "Europe/Vienna" {
		t.Fatalf("default register zone %q: %v", timezone, err)
	}
	device, err := write("devices", Record{"meter_id": meter["id"], "serial_number": "SYNTHETIC legacy device", "installed_on": "2026-03-01", "removed_on": "2026-03-10", "initial_reading": "100"})
	if err != nil {
		t.Fatal(err)
	}
	reading := func(at, quantity string) error {
		_, err := write("readings", Record{"device_id": device["id"], "measured_at": at, "value": quantity})
		return err
	}
	// 00:30 on the installation day in Vienna is 23:30 UTC the day before.
	if err = reading("2026-03-01T00:30:00+01:00", "110"); err != nil {
		t.Fatalf("reading early on the local installation day: %v", err)
	}
	// 00:30 on the day after the removal day in Vienna is still the removal
	// day in UTC; the trigger refuses it, so the rule refuses it first.
	var invalid Invalid
	if err = reading("2026-03-11T00:30:00+01:00", "130"); !errors.As(err, &invalid) || invalid.Message != "Ablesung liegt außerhalb der Gerätelaufzeit" {
		t.Fatalf("reading after the local removal day: %v", err)
	}
	if err = reading("2026-03-10T23:59:00+01:00", "120"); err != nil {
		t.Fatalf("reading late on the local removal day: %v", err)
	}
	var count int
	if err = f.owner.QueryRow(f.ctx, `SELECT count(*) FROM meters.readings WHERE household_id=$1 AND device_id=$2`, f.identity.HouseholdID, device["id"]).Scan(&count); err != nil || count != 2 {
		t.Fatalf("stored readings %d: %v", count, err)
	}
	// The period ends inclusively at local midnight after the removal day. A
	// reading at that instant has the next local date, and the device edit
	// check compared local dates, so it refused every later edit of the
	// device, even a new serial number.
	if err = reading("2026-03-11T00:00:00+01:00", "125"); err != nil {
		t.Fatalf("reading at the end of the local device period: %v", err)
	}
	devices, _ := m.Entity("devices")
	if _, err = f.store.Write(f.ctx, f.identity, m, devices, String(device["id"]), value.UUID(), value.UUID(), Mutation{
		Data:    energyRaw(Record{"meter_id": meter["id"], "serial_number": "SYNTHETIC legacy device renamed", "installed_on": "2026-03-01", "removed_on": "2026-03-10", "initial_reading": "100"}),
		Version: Int(device["version"]), Generation: f.store.States()["meters"].Generation,
	}); err != nil {
		t.Fatalf("renaming a device with a reading at the end of its period: %v", err)
	}
}
