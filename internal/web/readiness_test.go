package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// lockedBuffer collects log output that several goroutines write.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// scriptedContracts is a contract inspection that the test answers run by
// run. It counts the runs that started and notes whether two ever overlapped.
type scriptedContracts struct {
	runs       chan chan<- error
	started    atomic.Int32
	active     atomic.Int32
	overlapped atomic.Bool
}

func (c *scriptedContracts) inspect(ctx context.Context) error {
	c.started.Add(1)
	if c.active.Add(1) > 1 {
		c.overlapped.Store(true)
	}
	defer c.active.Add(-1)
	answer := make(chan error, 1)
	select {
	case c.runs <- answer:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-answer:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type readinessFixture struct {
	s         *Server
	contracts *scriptedContracts
	schemas   atomic.Int32
	logs      *lockedBuffer
}

// newReadinessFixture runs inside a synctest bubble: the server's schema
// check always passes and counts its calls, its contract inspection is
// scripted.
func newReadinessFixture() *readinessFixture {
	f := &readinessFixture{contracts: &scriptedContracts{runs: make(chan chan<- error)}, logs: &lockedBuffer{}}
	f.s = &Server{Log: slog.New(slog.NewTextHandler(f.logs, nil))}
	f.s.readiness.inspectContracts = f.contracts.inspect
	f.s.readiness.checkSchemas = func(context.Context) error {
		f.schemas.Add(1)
		return nil
	}
	return f
}

// watch runs WatchReadiness until stop is called or the test ends. stop
// returns only after the watcher returned, so a watcher that does not stop
// deadlocks the bubble and fails the test.
func (f *readinessFixture) watch(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.s.WatchReadiness(ctx)
	}()
	stop = func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return stop
}

// next waits in bubble time for the next inspection and returns how long that
// took together with the channel that answers it.
func (f *readinessFixture) next() (time.Duration, chan<- error) {
	started := time.Now()
	answer := <-f.contracts.runs
	return time.Since(started), answer
}

func (f *readinessFixture) ready(t *testing.T) bool { return f.s.databaseReady(t.Context()) }

// pass answers the next inspection with success and waits until the watcher
// published it.
func (f *readinessFixture) pass(t *testing.T) {
	t.Helper()
	_, answer := f.next()
	answer <- nil
	synctest.Wait()
	if !f.ready(t) {
		t.Fatal("not ready after a passed inspection")
	}
}

func TestContractsPassedNeedsAPassedVerdictForTheCurrentDatabase(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for _, tc := range []struct {
		name       string
		verdict    *contractVerdict
		generation int64
		want       bool
	}{
		{"no completed inspection", nil, 0, false},
		{"failed", &contractVerdict{at: now}, 0, false},
		{"passed", &contractVerdict{passed: true, at: now}, 0, true},
		{"passed in the current pause generation", &contractVerdict{passed: true, pause: 42, at: now}, 42, true},
		{"passed before the latest live restore pause", &contractVerdict{passed: true, at: now}, 42, false},
		{"passed a minute within the maximum age", &contractVerdict{passed: true, at: now.Add(time.Minute - contractMaxAge)}, 0, true},
		{"passed the maximum age ago", &contractVerdict{passed: true, at: now.Add(-contractMaxAge)}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Server{}
			if tc.verdict != nil {
				s.readiness.verdict.Store(tc.verdict)
			}
			s.maintenance.generation.Store(tc.generation)
			if got := s.contractsPassed(); got != tc.want {
				t.Fatalf("contractsPassed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWatchReadinessReportsReadyOnlyAfterTheFirstInspectionPassed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newReadinessFixture()
		f.watch(t)
		waited, answer := f.next()
		if waited != 0 {
			t.Fatal("the first inspection must start at once", waited)
		}
		// While it runs, probes answer at once and leave the database alone.
		probed := time.Now()
		for range 3 {
			if f.ready(t) {
				t.Fatal("ready before the first inspection passed")
			}
		}
		if time.Since(probed) != 0 || f.schemas.Load() != 0 {
			t.Fatal("a probe waited for the inspection or queried the database without a verdict", time.Since(probed), f.schemas.Load())
		}
		answer <- nil
		synctest.Wait()
		if !f.ready(t) || f.schemas.Load() != 1 {
			t.Fatal("not ready after the first inspection passed", f.schemas.Load())
		}
		if !strings.Contains(f.logs.String(), "readiness: contract inspection passed") {
			t.Fatalf("the first passed inspection was not logged: %s", f.logs.String())
		}
	})
}

func TestWatchReadinessNeverLetsAProbeWaitForAnInspection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newReadinessFixture()
		f.watch(t)
		f.pass(t)
		waited, answer := f.next()
		if waited < contractInterval || waited > contractInterval+contractTick {
			t.Fatal("a passed inspection must repeat after the regular interval", waited)
		}
		probed := time.Now()
		for range 3 {
			if !f.ready(t) {
				t.Fatal("a running inspection withdrew readiness")
			}
		}
		if time.Since(probed) != 0 {
			t.Fatal("a probe waited for the running inspection", time.Since(probed))
		}
		answer <- nil
		synctest.Wait()
		if f.contracts.started.Load() != 2 || f.contracts.overlapped.Load() {
			t.Fatal("inspections must run one at a time", f.contracts.started.Load())
		}
		if got := strings.Count(f.logs.String(), "contract inspection passed"); got != 1 {
			t.Fatalf("a repeated pass must not be logged again, got %d", got)
		}
	})
}

func TestWatchReadinessFailedInspectionWithdrawsReadinessUntilAPass(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		failure error
	}{
		{"inspector answered false", errors.New("incomplete stock batch contract")},
		{"missing inspector", fmt.Errorf("inspect audit contract: %w", &pgconn.PgError{Code: "42883", Message: "function core.audit_ready() does not exist"})},
		{"permission denied", fmt.Errorf("inspect audit contract: %w", &pgconn.PgError{Code: "42501", Message: "permission denied for function audit_ready"})},
	} {
		failure := tc.failure
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newReadinessFixture()
				f.watch(t)
				f.pass(t)
				_, answer := f.next()
				answer <- failure
				synctest.Wait()
				if f.ready(t) {
					t.Fatal("ready after a failed inspection")
				}
				logs := f.logs.String()
				if !strings.Contains(logs, "readiness: contract inspection failed") || !strings.Contains(logs, failure.Error()) {
					t.Fatalf("the failure was not logged with its reason: %s", logs)
				}
				waited, answer := f.next()
				if waited < contractRetry || waited > contractRetry+contractTick {
					t.Fatal("a failed inspection must be retried soon", waited)
				}
				answer <- nil
				synctest.Wait()
				if !f.ready(t) || strings.Count(f.logs.String(), "contract inspection passed") != 2 {
					t.Fatalf("a later pass must restore readiness and be logged: %s", f.logs.String())
				}
			})
		})
	}
}

func TestWatchReadinessInterruptedInspectionKeepsThePreviousVerdict(t *testing.T) {
	t.Parallel()
	statementTimeout := fmt.Errorf("inspect vehicle module contract: %w", &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"})
	for _, tc := range []struct {
		name   string
		answer error // nil lets the inspection run into its own timeout
	}{{"inspection timeout", nil}, {"statement timeout", statementTimeout}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			finish := func(t *testing.T, answer chan<- error) {
				t.Helper()
				if tc.answer != nil {
					answer <- tc.answer
					synctest.Wait()
					return
				}
				synctest.Sleep(contractTimeout)
			}
			t.Run("after a pass", func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					f := newReadinessFixture()
					f.watch(t)
					f.pass(t)
					_, answer := f.next()
					finish(t, answer)
					if !f.ready(t) {
						t.Fatal("an interrupted inspection withdrew readiness")
					}
					if !strings.Contains(f.logs.String(), "readiness: contract inspection did not finish; keeping the previous result") {
						t.Fatalf("the interruption was not logged: %s", f.logs.String())
					}
					waited, answer := f.next()
					if waited < contractRetry || waited > contractRetry+contractTick {
						t.Fatal("an interrupted inspection must be retried sooner than the regular interval", waited)
					}
					answer <- nil
				})
			})
			t.Run("first inspection", func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					f := newReadinessFixture()
					f.watch(t)
					_, answer := f.next()
					finish(t, answer)
					if f.ready(t) {
						t.Fatal("an interrupted first inspection reported ready")
					}
					waited, answer := f.next()
					if waited < contractRetry || waited > contractRetry+contractTick {
						t.Fatal("an interrupted first inspection must be retried soon", waited)
					}
					answer <- nil
					synctest.Wait()
					if !f.ready(t) {
						t.Fatal("not ready after the retried first inspection passed")
					}
				})
			})
		})
	}
}

// TestWatchReadinessInterruptedInspectionsKeepAPassOnlyUntilItIsTooOld lets
// every inspection after a pass run into a statement timeout. The pass holds
// while it is younger than contractMaxAge; after that readiness fails until an
// inspection passes again, and the expiry is logged once.
func TestWatchReadinessInterruptedInspectionsKeepAPassOnlyUntilItIsTooOld(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newReadinessFixture()
		f.watch(t)
		f.pass(t)
		passed := time.Now()
		interrupted := fmt.Errorf("inspect vehicle module contract: %w", &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"})
		for kept := 0; ; kept++ {
			_, answer := f.next()
			old := time.Since(passed) >= contractMaxAge
			answer <- interrupted
			synctest.Wait()
			if ready := f.ready(t); ready == old {
				t.Fatalf("ready = %v after an interrupted inspection %v after the pass", ready, time.Since(passed))
			}
			if old {
				if kept == 0 {
					t.Fatal("no interrupted inspection kept the young pass")
				}
				break
			}
		}
		const expired = "readiness: the last passed contract inspection is too old; reporting unavailable until one passes"
		_, answer := f.next()
		answer <- interrupted
		synctest.Wait()
		if f.ready(t) || strings.Count(f.logs.String(), expired) != 1 {
			t.Fatalf("an expired pass must stay withdrawn and be logged once: %s", f.logs.String())
		}
		_, answer = f.next()
		answer <- nil
		synctest.Wait()
		if !f.ready(t) || strings.Count(f.logs.String(), "readiness: contract inspection passed") != 2 {
			t.Fatalf("a new pass must restore readiness and be logged: %s", f.logs.String())
		}
	})
}

func TestWatchReadinessBacksOffAndResetsAfterAPass(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newReadinessFixture()
		f.watch(t)
		_, answer := f.next()
		failure := errors.New("incomplete audit trigger contract")
		answer <- failure
		for _, want := range []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, contractRetryMax, contractRetryMax} {
			waited, answer := f.next()
			if waited < want || waited > want+contractTick {
				t.Fatalf("retry after %v, want about %v", waited, want)
			}
			answer <- failure
		}
		waited, answer := f.next()
		if waited < contractRetryMax || waited > contractRetryMax+contractTick {
			t.Fatal("the retry delay must stay capped", waited)
		}
		answer <- nil
		synctest.Wait()
		if !f.ready(t) {
			t.Fatal("not ready after a pass")
		}
		if waited, answer = f.next(); waited < contractInterval || waited > contractInterval+contractTick {
			t.Fatal("a pass must return to the regular interval", waited)
		}
		answer <- failure
		if waited, answer = f.next(); waited < contractRetry || waited > contractRetry+contractTick {
			t.Fatal("a pass must reset the retry delay", waited)
		}
		answer <- nil
	})
}

func TestWatchReadinessIsASingleFlightUnderConcurrentProbes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newReadinessFixture()
		f.watch(t)
		_, answer := f.next()
		// A second watcher returns at once instead of inspecting as well.
		second := make(chan struct{})
		go func() {
			defer close(second)
			f.s.WatchReadiness(t.Context())
		}()
		select {
		case <-second:
		case <-time.After(contractTimeout):
			t.Fatal("a second watcher must return at once")
		}
		probe := func(want bool) {
			results := make(chan bool, 32)
			for range cap(results) {
				go func() { results <- f.s.databaseReady(t.Context()) }()
			}
			for range cap(results) {
				if got := <-results; got != want {
					t.Fatalf("concurrent probe = %v, want %v", got, want)
				}
			}
		}
		probe(false)
		if f.contracts.started.Load() != 1 || f.schemas.Load() != 0 {
			t.Fatal("probes started an inspection or queried the database without a verdict", f.contracts.started.Load(), f.schemas.Load())
		}
		answer <- nil
		synctest.Wait()
		probe(true)
		if f.schemas.Load() != 1 {
			t.Fatal("concurrent probes must share one schema check", f.schemas.Load())
		}
		synctest.Sleep(contractInterval - contractTick)
		if f.contracts.started.Load() != 1 || f.contracts.overlapped.Load() {
			t.Fatal("probes must never start an inspection", f.contracts.started.Load())
		}
	})
}

func TestWatchReadinessStopsCleanly(t *testing.T) {
	t.Parallel()
	t.Run("during an inspection", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newReadinessFixture()
			stop := f.watch(t)
			f.next()
			stopped := time.Now()
			stop()
			if time.Since(stopped) != 0 {
				t.Fatal("stopping must end the running inspection at once", time.Since(stopped))
			}
			if f.contracts.active.Load() != 0 {
				t.Fatal("the running inspection did not end with the watcher")
			}
			if logs := f.logs.String(); strings.Contains(logs, "contract inspection") {
				t.Fatalf("stopping must not be logged as an inspection result: %s", logs)
			}
			if f.ready(t) {
				t.Fatal("an inspection ended by stopping must not count as passed")
			}
		})
	})
	t.Run("between inspections", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newReadinessFixture()
			stop := f.watch(t)
			f.pass(t)
			stopped := time.Now()
			stop()
			if time.Since(stopped) != 0 {
				t.Fatal("an idle watcher must stop at once", time.Since(stopped))
			}
			// A stopped watcher can be started again and inspects at once.
			f.watch(t)
			waited, answer := f.next()
			if waited != 0 {
				t.Fatal("a restarted watcher must inspect at once", waited)
			}
			answer <- nil
		})
	})
}

func TestWatchReadinessReinspectsAfterALiveRestore(t *testing.T) {
	t.Parallel()
	t.Run("paused between inspections", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newReadinessFixture()
			f.watch(t)
			f.pass(t)
			f.s.startPause("restore")
			if f.ready(t) {
				t.Fatal("a verdict from before the restore pause must not count")
			}
			// The pause ends long before the regular repeat would be due.
			synctest.Sleep(contractInterval / 2)
			if f.contracts.started.Load() != 1 {
				t.Fatal("the watcher inspected during the pause", f.contracts.started.Load())
			}
			f.s.endPause()
			waited, answer := f.next()
			if waited > contractTick {
				t.Fatal("the restored database must be inspected as soon as the pause ends", waited)
			}
			if f.ready(t) {
				t.Fatal("ready on the restored database before its inspection passed")
			}
			answer <- nil
			synctest.Wait()
			if !f.ready(t) {
				t.Fatal("not ready after the restored database passed")
			}
		})
	})
	t.Run("paused during an inspection", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newReadinessFixture()
			f.watch(t)
			f.pass(t)
			_, answer := f.next()
			f.s.startPause("restore")
			// The swap ends the inspection's sessions.
			answer <- errors.New("inspect audit contract: FATAL: terminating connection due to administrator command (SQLSTATE 57P01)")
			synctest.Wait()
			if strings.Contains(f.logs.String(), "contract inspection failed") {
				t.Fatalf("an inspection the restore interrupted must be discarded: %s", f.logs.String())
			}
			f.s.endPause()
			waited, answer := f.next()
			if waited > contractTick {
				t.Fatal("the restored database must be inspected as soon as the pause ends", waited)
			}
			answer <- nil
			synctest.Wait()
			if !f.ready(t) {
				t.Fatal("not ready after the restored database passed")
			}
		})
	})
}

// A pause start changes the generation before the pause becomes visible. An
// inspection that starts in between still reads the database the restore is
// about to replace, so its verdict must not count after the pause ended, even
// when it is published only after the restore finished.
func TestWatchReadinessDiscardsAnInspectionOfTheReplacedDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newReadinessFixture()
		f.watch(t)
		f.pass(t)
		// Inside startPause: the generation changed, the pause is not visible
		// yet, so the watcher inspects at once.
		f.s.maintenance.generation.Add(1)
		_, answer := f.next()
		f.s.maintenance.active.Store(true)
		synctest.Sleep(contractTimeout / 2)
		f.s.endPause()
		// The inspection of the replaced database passes only now.
		answer <- nil
		synctest.Wait()
		if f.ready(t) {
			t.Fatal("a verdict about the replaced database counted after the restore")
		}
		waited, answer := f.next()
		if waited > contractTick {
			t.Fatal("the restored database must be inspected as soon as the pause ends", waited)
		}
		answer <- nil
		synctest.Wait()
		if !f.ready(t) {
			t.Fatal("not ready after the restored database passed")
		}
	})
}
