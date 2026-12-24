package web

import (
	"context"
	"time"

	"household/internal/database"
)

// The background contract inspection repeats a passed inspection after
// contractInterval and retries a failed or interrupted one after contractRetry,
// doubling up to contractRetryMax; one inspection may take contractTimeout.
// The watcher looks at its schedule and at the live restore pause every
// contractTick, reading only memory.
const (
	contractInterval = 10 * time.Minute
	contractTimeout  = time.Minute
	contractRetry    = 10 * time.Second
	contractRetryMax = time.Minute
	contractTick     = 3 * time.Second
)

// contractVerdict is the outcome of a completed contract inspection. pause is
// the live restore pause generation (maintenance.since) when it started: a
// restore replaces the database, so a verdict from before the latest pause
// describes another database and counts as none.
type contractVerdict struct {
	passed bool
	pause  int64
}

// contractsPassed reports whether the latest completed contract inspection
// passed on the current database.
func (s *Server) contractsPassed() bool {
	verdict := s.readiness.verdict.Load()
	return verdict != nil && verdict.passed && verdict.pause == s.maintenance.since.Load()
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
	pause := s.maintenance.since.Load()
	for {
		if since := s.maintenance.since.Load(); since != pause {
			// A live restore may have replaced the database: inspect it as
			// soon as the pause ends.
			pause, due = since, time.Time{}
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
// verdict. It returns when the next inspection is due and the retry delay
// that applies after it.
func (s *Server) inspectContractsOnce(ctx context.Context, retry time.Duration) (time.Time, time.Duration) {
	pause := s.maintenance.since.Load()
	started := time.Now()
	inspection, cancel := context.WithTimeout(ctx, contractTimeout)
	err := s.inspectContracts(inspection)
	cancel()
	took := time.Since(started).Milliseconds()
	switch {
	case ctx.Err() != nil:
		// Stopping: the result says nothing about the database.
		return time.Time{}, retry
	case s.maintenance.active.Load() || s.maintenance.since.Load() != pause:
		// A live restore paused the app meanwhile and may have replaced the
		// database and ended this inspection's sessions: discard the result.
		return time.Time{}, retry
	case err == nil:
		previous := s.readiness.verdict.Swap(&contractVerdict{passed: true, pause: pause})
		if previous == nil || !previous.passed || previous.pause != pause {
			s.Log.Info("readiness: contract inspection passed", "duration_ms", took)
		}
		return time.Now().Add(contractInterval), contractRetry
	case database.Interrupted(err):
		// A slow database is not a broken contract: keep the previous verdict.
		s.Log.Warn("readiness: contract inspection did not finish; keeping the previous result", "error", err, "duration_ms", took, "retry_seconds", int64(retry/time.Second))
	default:
		s.readiness.verdict.Store(&contractVerdict{pause: pause})
		s.Log.Warn("readiness: contract inspection failed", "error", err, "duration_ms", took, "retry_seconds", int64(retry/time.Second))
	}
	return time.Now().Add(retry), min(2*retry, contractRetryMax)
}
