package watch

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Worker runs on a trusted host. Wake is an optional post-commit hint.
// Handle must authorize the owner and call Delivery.Complete on a terminal
// outcome. On transient failure return an error without completing the lease.
// Report receives errors synchronously and must not block.
type Worker struct {
	Sweep, Lease time.Duration
	Wake         <-chan struct{}
	Resolve      ResolveAction
	Handle       func(context.Context, Delivery) error
	Report       func(error)
}

// Run resumes pending work immediately. A missed signal, even from another
// process, is recovered at the next sweep. Cancel ctx to stop the worker.
func (my *Inbox) Run(ctx context.Context, w Worker) error {
	if w.Sweep <= 0 || w.Lease < time.Second || w.Handle == nil || w.Report == nil {
		return errors.New("invalid watch worker")
	}
	const batch = 32
	var sweep time.Time
	for ctx.Err() == nil {
		if !time.Now().Before(sweep) {
			sweep = time.Now().Add(w.Sweep)
			// Alternate bounded digest batches with deliveries under continuous load.
			for i := range batch {
				_, err := my.FlushDigest(ctx)
				if err != nil {
					if err != sql.ErrNoRows && err != ErrStale && ctx.Err() == nil {
						w.Report(err)
					}
					break
				}
				if i+1 == batch {
					sweep = time.Time{}
				}
			}
		}
		var retry int64
		for i := range batch {
			item, due, err := my.Take(ctx, w.Lease, w.Resolve)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if due != 0 || err == sql.ErrNoRows {
				retry = due
				break
			}
			if err == nil {
				call, cancel := context.WithDeadline(ctx, item.Deadline())
				err = w.Handle(call, item)
				cancel()
			} else if _, leased := err.(resolveError); !leased && err != ErrApproval && err != ErrStale {
				w.Report(err)
				break
			}
			if err != nil && ctx.Err() == nil {
				w.Report(err)
			}
			if i+1 == batch {
				sweep = time.Time{}
			}
		}
		wait := time.Until(sweep)
		if retry != 0 {
			wait = min(wait, time.Until(time.Unix(retry, 0)))
		}
		if wait <= 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case _, ok := <-w.Wake:
			if !ok {
				w.Wake = nil
			}
		case <-time.After(wait):
		}
	}
	return ctx.Err()
}
