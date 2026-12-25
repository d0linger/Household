package database

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type readinessCheck struct {
	query      string
	inspect    string
	incomplete string
	columns    int
}

// rowQuery runs a query that returns one row and scans it into dest.
type rowQuery func(ctx context.Context, sql string, dest ...any) error

func poolRows(pool *pgxpool.Pool) rowQuery {
	return func(ctx context.Context, sql string, dest ...any) error {
		return pool.QueryRow(ctx, sql).Scan(dest...)
	}
}

// InspectContracts runs the module contract inspectors of Ready one at a time,
// so a background inspection holds a single pool connection and leaves the
// rest of a small pool to requests and probes.
func InspectContracts(ctx context.Context, pool *pgxpool.Pool) error {
	return inspectReadiness(ctx, poolRows(pool), readinessChecks(), 1)
}

// Interrupted reports whether a readiness error only means that a check did
// not finish: the context ended, a network operation timed out, or the server
// canceled a statement (statement_timeout or a cancel request). Any other
// error, including an inspector that answered false, is a failed check.
func Interrupted(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || pgconn.Timeout(err) || canceledStatement(err)
}

// canceledStatement matches SQLSTATE 57014 (query_canceled).
func canceledStatement(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57014"
}

var errInspectionIncomplete = errors.New("contract inspection ended before every inspector ran")

// Contract inspectors are independent, read-only queries. Keep every check
// current while bounding their concurrency to lanes and honoring the caller's
// deadline. A definite failure (an inspector answering false or failing with a
// database error) ends the inspection and wins. A statement the server
// canceled, typically at the pool's statement_timeout, only marks the
// inspection interrupted: the other inspectors still run while the caller's
// context lasts, so one slow inspector cannot hide a broken contract.
func inspectReadiness(ctx context.Context, query rowQuery, checks []readinessCheck, lanes int) error {
	work := make(chan readinessCheck, len(checks))
	for _, check := range checks {
		work <- check
	}
	close(work)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	failures := make(chan error, 1)
	interruptions := make(chan error, 1)
	var completed atomic.Int64
	var workers sync.WaitGroup
	for range max(lanes, 1) {
		workers.Go(func() {
			for check := range work {
				if run.Err() != nil {
					return
				}
				values := make([]bool, check.columns)
				targets := make([]any, len(values))
				for i := range values {
					targets[i] = &values[i]
				}
				err := query(run, check.query, targets...)
				if err != nil {
					err = fmt.Errorf(check.inspect, err)
					if canceledStatement(err) && run.Err() == nil {
						select {
						case interruptions <- err:
						default:
						}
						completed.Add(1)
						continue
					}
				} else {
					for _, ready := range values {
						if !ready {
							err = errors.New(check.incomplete)
							break
						}
					}
				}
				if err != nil {
					select {
					case failures <- err:
						cancel()
					default:
					}
					return
				}
				completed.Add(1)
			}
		})
	}
	workers.Wait()
	select {
	case err := <-failures:
		return err
	default:
	}
	if completed.Load() < int64(len(checks)) {
		// Without a failure, only the caller's context stops the lanes early.
		if err := ctx.Err(); err != nil {
			return err
		}
		return errInspectionIncomplete
	}
	select {
	case err := <-interruptions:
		return err
	default:
		return nil
	}
}
