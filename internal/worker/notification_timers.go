package worker

import (
	"context"
	"errors"
	"time"

	"household/internal/audit"
	"household/internal/value"
)

// Timer work has its own bounded cadence so document processing or a slow
// ordinary notification cannot hold the deadline scheduler for a full Tick.
// Two senders still share the service's transport slots and persistent budgets.
func (w *Worker) timerNotificationLoop(ctx context.Context, schedule bool) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastFailure time.Time
	for ctx.Err() == nil {
		// Each scheduling pass and each send is one admitted unit of the drain,
		// so a round of up to eight sends cannot outlast it.
		err := guarded(ctx, func(ctx context.Context) error {
			ctx = audit.WithRequest(audit.WithSystem(ctx, "worker"), value.UUID())
			if schedule {
				return w.admitted(func() error { return w.Push.ScheduleCookingTimers(ctx) })
			}
			for range 8 {
				var worked bool
				err := w.admitted(func() (err error) {
					worked, err = w.notificationJobScoped(ctx, true, true)
					return err
				})
				if err != nil || !worked {
					return err
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, errPaused) && time.Since(lastFailure) >= 30*time.Second {
			lastFailure = time.Now()
			if w.Log != nil {
				w.Log.Error("timer notification work failed", "scheduler", schedule, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
