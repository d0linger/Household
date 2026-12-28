package web

import (
	"context"
	"time"

	"household/internal/database"
)

// The background contract inspection repeats a passed inspection after
// contractInterval and retries a failed or interrupted one after contractRetry,
// doubling up to contractRetryMax; one inspection may take contractTimeout.
// A pass counts for contractMaxAge after its inspection finished: interrupted
// inspections keep it only that long. The watcher looks at its schedule and
// at the live restore pause every contractTick, reading only memory.
const (
	contractInterval = 10 * time.Minute
	contractTimeout  = time.Minute
	contractRetry    = 10 * time.Second
	contractRetryMax = time.Minute
	contractMaxAge   = 30 * time.Minute
	contractTick     = 3 * time.Second
)

// contractVerdict is the outcome of a completed contract inspection. pause is
// the live restore pause generation (maintenance.generation) when it started:
// a restore replaces the database, so a verdict from another generation
// describes another database and counts as none. at is when it finished.
type contractVerdict struct {
	passed bool
	pause  int64
	at     time.Time
}

// current reports whether v is a pass on the database of pause generation
// pause that is younger than contractMaxAge. An older pass no longer
// certifies the contracts, even while no inspection finishes to replace it.
func (v *contractVerdict) current(pause int64) bool {
	return v != nil && v.passed && v.pause == pause && time.Since(v.at) < contractMaxAge
}

// contractsPassed reports whether the latest completed contract inspection
// passed on the current database within contractMaxAge.
func (s *Server) contractsPassed() bool {
	return s.readiness.verdict.Load().current(s.maintenance.generation.Load())
}

func (s *Server) inspectContracts(ctx context.Context) error {
	if s.readiness.inspectContracts != nil {
		return s.readiness.inspectContracts(ctx)
	}
	return database.InspectContracts(ctx, s.Pool)
}

// WatchReadiness runs the database contract inspection at once and then on
// its schedule until ctx ends, publishing the verdict that readiness probes
// combine with their own schema check. It is the only caller of the
// inspection, so runs never overlap and no probe waits for one; a second
// concurrent call returns at once. While a live restore pauses the app it
// inspects nothing, and after a pause it inspects the database again. It
// returns after a running inspection stopped.
func (s *Server) WatchReadiness(ctx context.Context) {
	if !s.readiness.watching.CompareAndSwap(false, true) {
		return
	}
	defer s.readiness.watching.Store(false)
	ticker := time.NewTicker(contractTick)
	defer ticker.Stop()
	var due time.Time // the zero time inspects at once
	retry := contractRetry
	pause := s.maintenance.generation.Load()
	for {
		if generation := s.maintenance.generation.Load(); generation != pause {
			// A live restore may have replaced the database: inspect it as
			// soon as the pause ends.
			pause, due = generation, time.Time{}
		}
		if !s.maintenance.active.Load() && !time.Now().Before(due) {
			due, retry = s.inspectContractsOnce(ctx, retry)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// inspectContractsOnce runs one contract inspection and publishes its
// verdict, unless a pause started or ended meanwhile. It logs the verdict
// before publishing it, so the log never trails what probes report. It
// returns when the next inspection is due and the retry delay that applies
// after it.
func (s *Server) inspectContractsOnce(ctx context.Context, retry time.Duration) (time.Time, time.Duration) {
	pause := s.maintenance.generation.Load()
	started := time.Now()
	inspection, cancel := context.WithTimeout(ctx, contractTimeout)
	err := s.inspectContracts(inspection)
	cancel()
	took := time.Since(started).Milliseconds()
	switch {
	case ctx.Err() != nil:
		// Stopping: the result says nothing about the database.
		return time.Time{}, retry
	case s.maintenance.active.Load() || s.maintenance.generation.Load() != pause:
		// A live restore paused the app meanwhile and may have replaced the
		// database and ended this inspection's sessions: discard the result.
		return time.Time{}, retry
	case err == nil:
		// The watcher is the only writer, so reading before storing is safe.
		if !s.readiness.verdict.Load().current(pause) {
			s.Log.Info("readiness: contract inspection passed", "duration_ms", took)
		}
		s.readiness.verdict.Store(&contractVerdict{passed: true, pause: pause, at: time.Now()})
		return time.Now().Add(contractInterval), contractRetry
	case database.Interrupted(err):
		// A slow database is not a broken contract: keep the previous verdict
		// while it is a current pass. A pass older than contractMaxAge
		// certifies nothing any more; readiness waits for a completed
		// inspection, and the warning says so once.
		if previous := s.readiness.verdict.Load(); previous != nil && previous.passed && previous.pause == pause && !previous.current(pause) {
			s.Log.Warn("readiness: the last passed contract inspection is too old; reporting unavailable until one passes", "error", err, "duration_ms", took, "max_age_minutes", int64(contractMaxAge/time.Minute), "retry_seconds", int64(retry/time.Second))
			s.readiness.verdict.Store(&contractVerdict{pause: pause, at: time.Now()})
			break
		}
		s.Log.Warn("readiness: contract inspection did not finish; keeping the previous result", "error", err, "duration_ms", took, "retry_seconds", int64(retry/time.Second))
	default:
		s.Log.Warn("readiness: contract inspection failed", "error", err, "duration_ms", took, "retry_seconds", int64(retry/time.Second))
		s.readiness.verdict.Store(&contractVerdict{pause: pause, at: time.Now()})
	}
	return time.Now().Add(retry), min(2*retry, contractRetryMax)
}
