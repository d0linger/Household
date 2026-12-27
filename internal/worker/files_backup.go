package worker

import (
	"context"

	"household/internal/backupplan"

	"github.com/jackc/pgx/v5"
)

// outsideBackupWork takes the repository lock shared for tx and reports
// whether it was free. A backup copies the upload files its database
// snapshot lists after the snapshot's household barrier has ended, and holds
// the lock exclusively from before its snapshot until it is published.
// Removing a retired file or an orphan meanwhile could take a file the
// snapshot still lists, so the transaction that decides on and removes files
// holds the lock itself: the lock ends with that transaction, also when its
// connection drops, so no deletion can outlive it. While backup work runs
// the files simply wait for a later tick.
func outsideBackupWork(ctx context.Context, tx pgx.Tx) (bool, error) {
	var free bool
	err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock_shared($1)", backupplan.RepositoryLock).Scan(&free)
	return free, err
}
