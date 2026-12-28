//go:build integration

package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"household/internal/energy"
)

const (
	energyImportStoredMessage   = "Messzeitpunkt liegt außerhalb des Geräts oder widerspricht einem vorhandenen Messwert/Intervall."
	energyImportConflictMessage = "Zeile widerspricht einer anderen Zeile dieser Datei: Zählerstände dürfen nicht sinken, Intervalle dürfen sich nicht überschneiden."
)

// energyImportMeter adds a manual meter whose default register and device
// start with the fixture; an interval register is converted before mapping.
func energyImportMeter(t *testing.T, f *energyNative, name, kind, rollover string) (string, string) {
	t.Helper()
	meter := String(energyNativeWrite(t, f.f, "meter.save", "", 0, Record{"name": name, "unit_code": "kWh"})["id"])
	var register string
	if err := f.f.owner.QueryRow(f.f.ctx, `SELECT id::text FROM meters.registers WHERE household_id=$1 AND meter_id=$2 AND is_default`, f.f.identity.HouseholdID, meter).Scan(&register); err != nil {
		t.Fatal(err)
	}
	version := int64(1)
	if kind == "interval" {
		energyNativeWrite(t, f.f, "register.save", register, 1, Record{"meter_id": meter, "name": name, "measurement_kind": "interval", "unit_code": "kWh", "direction": "import",
			"timezone": "Europe/Vienna", "input_mode": "manual", "max_gap_seconds": "86400", "min_history": "7"})
		version = 2
	}
	data := Record{"meter_id": meter, "register_id": register, "register_version": fmt.Sprint(version), "serial_number": name + " device",
		"installed_at": f.start.Format(time.RFC3339Nano), "initial_value": "0"}
	if rollover != "" {
		data["rollover_value"] = rollover
	}
	device := String(energyNativeWrite(t, f.f, "device.save", "", 0, data)["id"])
	return register, device
}

// energyImportPreview previews a CSV for register and device and returns the
// state with the problems by row.
func energyImportPreview(t *testing.T, f *energyNative, register, device, version, csv string) (Record, map[int]string) {
	t.Helper()
	preview := energyNativeWrite(t, f.f, "import.preview", "", 0, Record{"register_id": register, "register_version": version, "device_id": device,
		"timezone": "Europe/Vienna", "unit_code": "kWh", "delimiter": ";", "csv": csv})
	problems := map[int]string{}
	if list, ok := preview["errors"].([]energy.CSVProblem); ok {
		for _, problem := range list {
			problems[problem.Row] = problem.Message
		}
	}
	return preview, problems
}

func energyImportCSV(header string, rows ...string) string {
	return header + "\n" + strings.Join(rows, "\n")
}

// The preview must refuse every file that the apply step would refuse, so a
// reviewed preview is never followed by an atomic failure.
func TestEnergyImportPreviewChecksOrderAndOverlapsLikeApply(t *testing.T) {
	f := newEnergyNative(t, "manual")
	const counter = "measured_at;value;kind;unit_code"
	at := func(offset time.Duration) string { return f.start.Add(offset).Format(time.RFC3339) }
	t.Run("decreasing counter inside the file", func(t *testing.T) {
		preview, problems := energyImportPreview(t, f, f.register, f.device, "1", energyImportCSV(counter, at(2*time.Hour)+";100;actual;kWh", at(3*time.Hour)+";90;actual;kWh"))
		if preview["state"] != "invalid" || fmt.Sprint(problems) != fmt.Sprint(map[int]string{2: energyImportConflictMessage, 3: energyImportConflictMessage}) {
			t.Fatal("decreasing rows previewed", preview["state"], problems)
		}
	})
	t.Run("counter above its stored follower", func(t *testing.T) {
		energyNativeWrite(t, f.f, "reading.save", "", 0, f.readingData(t, f.start.Add(5*time.Hour), "10", "actual"))
		preview, problems := energyImportPreview(t, f, f.register, f.device, "1", energyImportCSV(counter, at(4*time.Hour)+";20;actual;kWh"))
		if preview["state"] != "invalid" || fmt.Sprint(problems) != fmt.Sprint(map[int]string{2: energyImportStoredMessage}) {
			t.Fatal("row above the stored following reading previewed", preview["state"], problems)
		}
	})
	t.Run("rollover counter stays below its rollover value", func(t *testing.T) {
		register, device := energyImportMeter(t, f, "Rollover meter", "cumulative", "1000")
		preview, problems := energyImportPreview(t, f, register, device, "1", energyImportCSV(counter, at(time.Hour)+";999;actual;kWh", at(2*time.Hour)+";1000;actual;kWh"))
		if preview["state"] != "invalid" || fmt.Sprint(problems) != fmt.Sprint(map[int]string{3: energyImportStoredMessage}) {
			t.Fatal("value at the rollover value previewed", preview["state"], problems)
		}
	})
	interval, intervalDevice := energyImportMeter(t, f, "Interval meter", "interval", "")
	const quantities = "measured_at;value;kind;unit_code;interval_started_at"
	t.Run("overlapping intervals inside the file", func(t *testing.T) {
		preview, problems := energyImportPreview(t, f, interval, intervalDevice, "2", energyImportCSV(quantities,
			at(11*time.Hour)+";1;actual;kWh;"+at(10*time.Hour), at(11*time.Hour+30*time.Minute)+";1;actual;kWh;"+at(10*time.Hour+30*time.Minute)))
		if preview["state"] != "invalid" || fmt.Sprint(problems) != fmt.Sprint(map[int]string{2: energyImportConflictMessage, 3: energyImportConflictMessage}) {
			t.Fatal("overlapping intervals previewed", preview["state"], problems)
		}
	})
	t.Run("valid files still preview and apply", func(t *testing.T) {
		for _, file := range []struct{ register, device, version, csv string }{
			{f.register, f.device, "1", energyImportCSV(counter, at(6*time.Hour)+";10;actual;kWh", at(7*time.Hour)+";15;actual;kWh")},
			{interval, intervalDevice, "2", energyImportCSV(quantities, at(11*time.Hour)+";1;actual;kWh;"+at(10*time.Hour), at(12*time.Hour)+";2;actual;kWh;"+at(11*time.Hour))},
		} {
			preview, problems := energyImportPreview(t, f, file.register, file.device, file.version, file.csv)
			if preview["state"] != "preview" || len(problems) != 0 {
				t.Fatal("valid file refused", preview["state"], problems)
			}
			apply := energyNativeWrite(t, f.f, "import.apply", String(preview["id"]), 1, Record{"confirmed": true})
			if Int(apply["inserted"]) != 2 || Int(apply["duplicates"]) != 0 {
				t.Fatal("valid file did not apply", apply)
			}
		}
		var stored []string
		rows, err := f.f.owner.Query(f.f.ctx, `SELECT value::text FROM meters.readings WHERE register_id=$1 ORDER BY measured_at`, f.register)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var value string
			if err = rows.Scan(&value); err != nil {
				t.Fatal(err)
			}
			stored = append(stored, strings.TrimRight(strings.TrimRight(value, "0"), "."))
		}
		if err = rows.Err(); err != nil || !slices.Equal(stored, []string{"10", "10", "15"}) {
			t.Fatal("stored counter readings", stored, err)
		}
	})
}
