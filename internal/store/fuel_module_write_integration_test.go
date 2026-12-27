//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/modules"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fuelTraceSQL struct{}

// fuelStatementTracer records the statements that fail on a traced pool. With
// a hold fragment it also keeps the transaction of the first matching statement
// open after that statement completed, as a slow background step would, until
// the test releases it.
type fuelStatementTracer struct {
	hold    string
	reached chan struct{}
	release chan struct{}
	held    sync.Once
	freed   sync.Once
	mu      sync.Mutex
	failed  []string
}

func newFuelStatementTracer(hold string) *fuelStatementTracer {
	return &fuelStatementTracer{hold: hold, reached: make(chan struct{}), release: make(chan struct{})}
}

func (tr *fuelStatementTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, fuelTraceSQL{}, data.SQL)
}

func (tr *fuelStatementTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	sql, _ := ctx.Value(fuelTraceSQL{}).(string)
	if data.Err != nil {
		code := "error"
		if problem, ok := errors.AsType[*pgconn.PgError](data.Err); ok {
			code = problem.Code
		}
		tr.mu.Lock()
		tr.failed = append(tr.failed, code+": "+strings.Join(strings.Fields(sql), " "))
		tr.mu.Unlock()
		return
	}
	if tr.hold != "" && strings.Contains(sql, tr.hold) {
		tr.held.Do(func() {
			close(tr.reached)
			select {
			case <-tr.release:
			case <-ctx.Done():
			}
		})
	}
}

// unblock lets the held transaction continue; calling it again is harmless.
func (tr *fuelStatementTracer) unblock() { tr.freed.Do(func() { close(tr.release) }) }

func (tr *fuelStatementTracer) failures() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.failed)
}

// fuelTracedStore opens a second store on the fixture database whose pool
// reports to tracer. A held statement is released before the pool closes.
func fuelTracedStore(t *testing.T, f *recipeExpansionFixture, tracer *fuelStatementTracer) *Store {
	t.Helper()
	config := f.app.Config()
	config.ConnConfig.Tracer = tracer
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(f.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	t.Cleanup(tracer.unblock)
	s := New(pool, modules.Registry())
	if err = s.LoadStates(f.ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

// fuelReviewedCommand reviews a Fuel operation the way the editor does: it
// previews until every current warning is acknowledged and returns the command
// that the review token carries to the save.
func fuelReviewedCommand(t *testing.T, f *recipeExpansionFixture, s *Store, action, vehicle, rid string, version int64, data Record) FuelModuleCommand {
	t.Helper()
	view, err := s.FuelModuleWorkspace(f.ctx, f.identity, FuelModuleQuery{Pane: "overview", Limit: 1})
	if err != nil {
		t.Fatal("current Fuel command authority", err)
	}
	raw := make(map[string]json.RawMessage, len(data))
	for key, val := range data {
		encoded, encodeErr := json.Marshal(val)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		raw[key] = encoded
	}
	command := FuelModuleCommand{Action: action, Generation: view.Context.Generation, VehicleID: vehicle, RecordID: rid,
		Version: version, SourceStamp: view.Context.Stamp, Data: raw}
	for range 4 {
		preview, previewErr := s.FuelModulePreview(f.ctx, f.identity, command)
		if previewErr != nil {
			t.Fatal("review Fuel operation", action, previewErr)
		}
		var acknowledged []string
		if list := preview.Command.Data["acknowledged_warnings"]; len(list) > 0 {
			if err = json.Unmarshal(list, &acknowledged); err != nil {
				t.Fatal(err)
			}
		}
		missing := false
		for _, warning := range preview.Warnings {
			if warning.Code != "" && !slices.Contains(acknowledged, warning.Code) {
				acknowledged = append(acknowledged, warning.Code)
				missing = true
			}
		}
		command = preview.Command
		if !missing {
			return command
		}
		slices.Sort(acknowledged)
		if command.Data["acknowledged_warnings"], err = json.Marshal(slices.Compact(acknowledged)); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("Fuel warning review failed to stabilize")
	return FuelModuleCommand{}
}

// fuelUntilBlocked waits until the call returns or a session of the runtime
// role waits for a lock. Every store session uses that role, whose own sessions
// pg_stat_activity shows in full.
func fuelUntilBlocked(t *testing.T, f *recipeExpansionFixture, called <-chan error) (err error, returned bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); {
		select {
		case err = <-called:
			return err, true
		case <-time.After(10 * time.Millisecond):
		}
		var waiting int
		if err = f.app.QueryRow(f.ctx, `SELECT count(*) FROM pg_stat_activity
 WHERE datname=current_database() AND usename=current_user AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return nil, false
		}
	}
	t.Fatal("the call neither returned nor waited for a lock")
	return nil, false
}

// fuelWhilePaused starts work, waits until the tracer holds it right after its
// held statement with that transaction and its locks still open, and runs
// call. The work continues once call returned or waits for one of its locks.
func fuelWhilePaused(t *testing.T, f *recipeExpansionFixture, pause *fuelStatementTracer, work, call func() error) (callErr, workErr error) {
	t.Helper()
	worked := make(chan error, 1)
	go func() { worked <- work() }()
	select {
	case <-pause.reached:
	case err := <-worked:
		t.Fatal("the background work finished before its held statement", err)
	case <-time.After(time.Minute):
		t.Fatal("the background work did not reach its held statement")
	}
	called := make(chan error, 1)
	go func() { called <- call() }()
	callErr, done := fuelUntilBlocked(t, f, called)
	pause.unblock()
	select {
	case workErr = <-worked:
	case <-time.After(time.Minute):
		t.Fatal("the background work did not finish after its release")
	}
	if !done {
		select {
		case callErr = <-called:
		case <-time.After(time.Minute):
			t.Fatal("the call did not finish after the background work")
		}
	}
	return callErr, workErr
}

// fuelVehicleEdit reviews a change of the vehicle row itself.
func fuelVehicleEdit(t *testing.T, f *recipeExpansionFixture, s *Store, vehicle string, changes Record) FuelModuleCommand {
	t.Helper()
	detail, err := s.FuelModuleRecord(f.ctx, f.identity, "vehicles", vehicle)
	if err != nil {
		t.Fatal(err)
	}
	data := Record{}
	for _, field := range []string{"name", "fuel_type", "registration", "notes", "responsible_member_id", "next_service_on", "next_inspection_on", "insurance_renewal_on", "tank_capacity", "battery_capacity"} {
		if val, ok := detail.Record[field]; ok {
			data[field] = val
		}
	}
	for key, val := range changes {
		data[key] = val
	}
	return fuelReviewedCommand(t, f, s, "vehicle.save", vehicle, vehicle, Int(detail.Record["version"]), data)
}

func fuelFillData(series, day, odometer, quantity string, full, missing bool) Record {
	return Record{"odometer_series_id": series, "occurred_on": day, "odometer": odometer, "quantity": quantity, "quantity_unit": "l",
		"total_minor": "5000", "currency_code": "EUR", "fuel_type": "diesel", "full_tank": full, "previous_fill_missing": missing}
}

// TestFuelModuleSavesIgnoreBackgroundLocks holds the background steps that lock
// Fuel facts in the window in which a reviewed save used to fail with a
// spurious conflict: the consumption projection and the maintenance
// notification scan hold foreign key locks right after inserting segments
// (referencing the odometer series) or observations (referencing the plan),
// and receipt capture shares the vehicle row. Changes by users and rows that
// another transaction is changing must still fail at once.
func TestFuelModuleSavesIgnoreBackgroundLocks(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	notificationChoreConsent(t, f, f.identity, "fuel", false)
	saves := newFuelStatementTracer("")
	saver := fuelTracedStore(t, f, saves)
	t.Run("fill-up while the consumption projection builds", func(t *testing.T) {
		vehicle := notificationFuelVehicle(t, f, "", nil).RecordID
		series := notificationFuelSeries(t, f, vehicle, "2026-01-01", "0")
		notificationFuelApply(t, f, "fillup.save", vehicle, "", 0, fuelFillData(series, "2026-01-01", "1000", "30", true, true))
		notificationFuelApply(t, f, "fillup.save", vehicle, "", 0, fuelFillData(series, "2026-01-02", "1500", "25", true, false))
		// As in the browser fixture, the third fill is reviewed before the
		// projection of the second one starts, and saved while it runs.
		command := fuelReviewedCommand(t, f, saver, "fillup.save", vehicle, "", 0, fuelFillData(series, "2026-01-03", "1600", "10", false, false))
		build := func() (*fuelStatementTracer, func() error) {
			projection := newFuelStatementTracer("INSERT INTO fuel.consumption_segments")
			worker := fuelTracedStore(t, f, projection)
			return projection, func() error { return worker.FuelModuleHousekeeping(f.ctx, 1) }
		}
		projection, work := build()
		saveErr, workErr := fuelWhilePaused(t, f, projection, work, func() error {
			_, err := saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), command)
			return err
		})
		if saveErr != nil {
			t.Fatalf("reviewed fill-up save during a projection build: %v; failed statements: %q", saveErr, saves.failures())
		}
		if workErr != nil {
			t.Fatal("projection build next to the save", workErr)
		}
		// A review while the next build holds its segments must not fail
		// either; the save after it waits for the build and succeeds.
		command = fuelReviewedCommand(t, f, saver, "fillup.save", vehicle, "", 0, fuelFillData(series, "2026-01-04", "2000", "20", true, false))
		projection, work = build()
		saveErr, workErr = fuelWhilePaused(t, f, projection, work, func() error {
			preview, err := saver.FuelModulePreview(f.ctx, f.identity, command)
			if err != nil {
				return fmt.Errorf("review: %w", err)
			}
			_, err = saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), preview.Command)
			return err
		})
		if saveErr != nil {
			t.Fatalf("review and save during a projection build: %v; failed statements: %q", saveErr, saves.failures())
		}
		if workErr != nil {
			t.Fatal("second projection build next to the save", workErr)
		}
		var fills int
		if err := f.app.QueryRow(f.ctx, `SELECT count(*) FROM fuel.fillups WHERE household_id=$1 AND vehicle_id=$2`, f.identity.HouseholdID, vehicle).Scan(&fills); err != nil || fills != 4 {
			t.Fatal("saved fill-ups", fills, err)
		}
		// The saves queued a new build; the projection catches up with them.
		ready := false
		for range 6 {
			if err := f.store.FuelModuleHousekeeping(f.ctx, 1); err != nil {
				t.Fatal("projection catch-up", err)
			}
			if err := f.app.QueryRow(f.ctx, `SELECT status='ready' AND built_version=source_version FROM fuel.segment_state WHERE household_id=$1 AND vehicle_id=$2`,
				f.identity.HouseholdID, vehicle).Scan(&ready); err != nil {
				t.Fatal(err)
			}
			if ready {
				break
			}
		}
		if !ready {
			t.Error("the projection did not catch up with the saved fill-ups")
		}
	})
	t.Run("fill-up and vehicle edit while receipt capture shares the vehicle", func(t *testing.T) {
		vehicle := notificationFuelVehicle(t, f, "", nil).RecordID
		series := notificationFuelSeries(t, f, vehicle, "2026-01-01", "0")
		fill := fuelReviewedCommand(t, f, saver, "fillup.save", vehicle, "", 0, fuelFillData(series, "2026-01-02", "1000", "30", true, true))
		holder, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer rollback(holder)
		// fuel.capture_transition takes this lock (FOR SHARE ... NOWAIT) while
		// it claims, publishes or expires a receipt capture of the vehicle. A
		// real claim needs the OCR extractor, so the owner takes the same lock.
		if _, err = holder.Exec(f.ctx, `SELECT 1 FROM fuel.vehicles WHERE household_id=$1 AND id=$2 FOR SHARE`, f.identity.HouseholdID, vehicle); err != nil {
			t.Fatal(err)
		}
		if _, err = saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), fill); err != nil {
			t.Fatalf("reviewed fill-up save while capture shares the vehicle: %v; failed statements: %q", err, saves.failures())
		}
		// Changing the vehicle row itself waits for the capture transaction.
		edit := fuelVehicleEdit(t, f, saver, vehicle, Record{"notes": "SYNTHETIC edited during capture"})
		called := make(chan error, 1)
		go func() {
			_, err := saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), edit)
			called <- err
		}()
		editErr, done := fuelUntilBlocked(t, f, called)
		if err = holder.Commit(f.ctx); err != nil {
			t.Fatal(err)
		}
		if !done {
			select {
			case editErr = <-called:
			case <-time.After(time.Minute):
				t.Fatal("the vehicle edit did not finish after the capture transaction")
			}
		}
		if editErr != nil {
			t.Fatalf("reviewed vehicle edit after a capture transaction: %v; failed statements: %q", editErr, saves.failures())
		}
		var notes string
		if err = f.app.QueryRow(f.ctx, `SELECT notes FROM fuel.vehicles WHERE household_id=$1 AND id=$2`, f.identity.HouseholdID, vehicle).Scan(&notes); err != nil || notes != "SYNTHETIC edited during capture" {
			t.Fatal("saved vehicle edit", notes, err)
		}
	})
	t.Run("maintenance completion while the notification scan observes the plan", func(t *testing.T) {
		var today string
		if err := f.app.QueryRow(f.ctx, "SELECT (clock_timestamp() AT TIME ZONE timezone)::date::text FROM core.households WHERE id=$1", f.identity.HouseholdID).Scan(&today); err != nil {
			t.Fatal(err)
		}
		vehicle := notificationFuelVehicle(t, f, f.identity.MembershipID, nil).RecordID
		series := notificationFuelSeries(t, f, vehicle, today, "100")
		plan := notificationFuelPlan(t, f, vehicle, series, f.identity.MembershipID, "100")
		var cycle int64
		if err := f.app.QueryRow(f.ctx, `SELECT cycle FROM fuel.maintenance_plans WHERE household_id=$1 AND id=$2`, f.identity.HouseholdID, plan.RecordID).Scan(&cycle); err != nil {
			t.Fatal(err)
		}
		command := fuelReviewedCommand(t, f, saver, "maintenance.complete", vehicle, plan.RecordID, plan.Version,
			Record{"completed_on": today, "odometer": "100", "odometer_series_id": series, "next_due_odometer": "200"})
		// The first scan of a plan inserts its observation, whose foreign key
		// check holds a key share lock on the plan until the scan commits.
		scan := newFuelStatementTracer("INSERT INTO fuel.notification_maintenance_observations")
		scanner := fuelTracedStore(t, f, scan)
		saveErr, scanErr := fuelWhilePaused(t, f, scan, func() error {
			for range 8 {
				if _, err := scanner.StageFuelNotifications(f.ctx, 50); err != nil {
					return err
				}
			}
			return nil
		}, func() error {
			_, err := saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), command)
			return err
		})
		if saveErr != nil {
			t.Fatalf("reviewed maintenance completion during a notification scan: %v; failed statements: %q", saveErr, saves.failures())
		}
		if scanErr != nil {
			t.Fatal("notification scan next to the completion", scanErr)
		}
		var completed int64
		if err := f.app.QueryRow(f.ctx, `SELECT cycle FROM fuel.maintenance_plans WHERE household_id=$1 AND id=$2`, f.identity.HouseholdID, plan.RecordID).Scan(&completed); err != nil || completed != cycle+1 {
			t.Fatal("completed maintenance cycle", cycle, completed, err)
		}
	})
	t.Run("user changes and rows being changed still conflict at once", func(t *testing.T) {
		vehicle := notificationFuelVehicle(t, f, "", nil).RecordID
		series := notificationFuelSeries(t, f, vehicle, "2026-01-01", "0")
		data := fuelFillData(series, "2026-01-02", "1000", "30", true, true)
		stale := fuelReviewedCommand(t, f, saver, "fillup.save", vehicle, "", 0, data)
		notificationFuelReading(t, f, vehicle, series, "2026-01-01", "900")
		if _, err := saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), stale); !errors.Is(err, ErrConflict) {
			t.Error("a save reviewed before another user change was accepted", err)
		}
		command := fuelReviewedCommand(t, f, saver, "fillup.save", vehicle, "", 0, data)
		for table, rid := range map[string]string{"vehicles": vehicle, "odometer_series": series} {
			holder, err := f.owner.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			// The lock that an UPDATE of the row in another transaction holds.
			if _, err = holder.Exec(f.ctx, "SELECT 1 FROM "+pgx.Identifier{"fuel", table}.Sanitize()+" WHERE household_id=$1 AND id=$2 FOR NO KEY UPDATE", f.identity.HouseholdID, rid); err != nil {
				rollback(holder)
				t.Fatal(err)
			}
			started := time.Now()
			_, err = saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), command)
			if elapsed := time.Since(started); !errors.Is(err, ErrConflict) || elapsed > 10*time.Second {
				t.Error("a save while another transaction changes a row it reads did not fail at once", table, err, elapsed)
			}
			rollback(holder)
		}
		if _, err := saver.FuelModuleExecute(f.ctx, f.identity, value.UUID(), value.UUID(), command); err != nil {
			t.Error("the reviewed save failed after the other transactions ended", err)
		}
	})
}
