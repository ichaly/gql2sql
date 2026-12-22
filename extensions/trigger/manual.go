package trigger

import (
	"context"
	"database/sql"
	"fmt"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// Clock uses one global revision per physical table. All writers must call
// Advance in their transaction. Applications with other writers need triggers.
type Clock struct {
	db   *sql.DB
	plan *plan
}

// Manual prepares a clock without installing triggers or changing the database.
func Manual(ctx context.Context, db *sql.DB, d catalog.Dialect, resources ...engine.Resource) (*Clock, error) {
	p, err := prepare(ctx, db, d, resources)
	if err != nil {
		return nil, err
	}
	// Isolate application-owned counters from existing trigger installations.
	for _, s := range p.order {
		s.key = "hook:" + s.key
	}
	p.objects = func(*source) []object { return nil }
	return &Clock{db, p}, nil
}

// Migrate initializes missing counters during deployment. It is idempotent.
func (my *Clock) Migrate(ctx context.Context) error { return my.plan.migrate(ctx, my.db) }

// Advance must succeed before committing the corresponding business write.
func (my *Clock) Advance(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, table string) error {
	p := my.plan
	src := p.sources[table]
	if src == nil {
		return fmt.Errorf("untracked table %q", table)
	}
	result, err := tx.ExecContext(ctx, "UPDATE "+p.clock+" SET version=version+1 WHERE resource="+p.Bind(1)+" AND scope='' AND epoch<>''", src.key)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("missing revision for %s", table)
	}
	return nil
}

func (my *Clock) Revision(ctx context.Context, db engine.Runner, deps ...engine.Dependency) (string, error) {
	return my.plan.read(ctx, db, deps...)
}
