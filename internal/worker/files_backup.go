package worker

import (
	"context"
	"time"

	"household/internal/backupplan"
)

// filesOutsideBackups runs the file step only while no backup work holds the
// repository lock. A backup copies the upload files its database snapshot
// lists after the snapshot's household barrier has ended; removing a retired
// file or an orphan meanwhile could take a file the snapshot still lists.
// The shared lock covers the whole step, including the orphan scan, and a
// backup waits for it before it starts its snapshot. While backup work runs
// the files simply wait for a later tick.
func (w *Worker) filesOutsideBackups(ctx context.Context) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(end)
	}()
	// The step's own transactions use other connections, so this one idles
	// while it holds the lock; ending the transaction releases the lock.
	if _, err = tx.Exec(ctx, "SET LOCAL idle_in_transaction_session_timeout = 0"); err != nil {
		return err
	}
	var free bool
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock_shared($1)", backupplan.RepositoryLock).Scan(&free); err != nil {
		return err
	}
	if !free {
		return nil
	}
	return w.files(ctx)
}
