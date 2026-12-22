// Package dbhooks coordinates database writes and notifications using only
// database/sql and the standard library. A transaction has one serial owner.
package dbhooks

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// Clock advances a shared revision once per touched table and transaction.
// The anonymous executor keeps implementations independent of this package.
type Clock interface {
	Advance(context.Context, interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	}, string) error
}

// Runner is the common subset of database/sql and GORM connections.
type Runner interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type transactionKey struct{}

// Transaction collects synchronous callbacks until the owner reports the
// outcome. Do not share its context across concurrent operations.
type Transaction struct {
	runner    Runner
	callbacks []func()
	dirty     []*Table
}

// Bind starts a fresh lifecycle for the outermost transaction.
func (my *Transaction) Bind(ctx context.Context, tx Runner) context.Context {
	*my = Transaction{runner: tx}
	return context.WithValue(ctx, transactionKey{}, my)
}

// Current returns the transaction owner bound to this context, if any.
func Current(ctx context.Context) *Transaction {
	tx, _ := ctx.Value(transactionKey{}).(*Transaction)
	return tx
}

// For keeps notifications local to the exact transaction, including ExecuteOn.
// A nested query or an unrelated transaction cannot notify its caller.
func For(ctx context.Context, tx Runner) context.Context {
	if owner := Current(ctx); owner != nil && (tx == nil || owner.runner != tx) {
		return context.WithValue(ctx, transactionKey{}, (*Transaction)(nil))
	}
	return ctx
}

// AfterCommit queues a non-durable notification. Persist durable work in SQL.
func AfterCommit(ctx context.Context, fn func()) error {
	return Current(ctx).AfterCommit(fn)
}

func (my *Transaction) AfterCommit(fn func()) error {
	if my == nil || my.runner == nil || fn == nil {
		return errors.New("after commit requires a managed transaction and callback")
	}
	my.callbacks = append(my.callbacks, fn)
	return nil
}

// Savepoint returns a function to discard callbacks if the SQL savepoint rolls back.
func (my *Transaction) Savepoint() func() {
	n, m := len(my.callbacks), len(my.dirty)
	return func() {
		my.callbacks = slices.Delete(my.callbacks, n, len(my.callbacks))
		my.dirty = slices.Delete(my.dirty, m, len(my.dirty))
	}
}

// Finish closes registration before calling observers. A panic cannot undo a
// committed write or prevent subsequent observers from running.
func (my *Transaction) Finish(committed bool, report func(error)) {
	callbacks, dirty := my.callbacks, my.dirty
	*my = Transaction{}
	if committed {
		for _, t := range dirty {
			if t.clock == nil {
				t.revision.Add(1)
			}
		}
		for _, fn := range callbacks {
			func() {
				defer func() {
					if recover() != nil && report != nil {
						report(errors.New("after commit callback panicked"))
					}
				}()
				fn()
			}()
		}
	}
}

// Managed reports whether this exact connection has an active owner.
func Managed(ctx context.Context, r Runner) bool {
	tx := Current(ctx)
	return tx != nil && tx.runner != nil && tx.runner == r
}
