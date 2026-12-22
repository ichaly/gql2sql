package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"gitee.com/ichaly/gql2sql/catalog"
)

func targetsDeleted(op string) bool { return op == "restore" || op == "purge" }

func changesExistingRow(op string) bool {
	return op == "update" || op == "delete" || targetsDeleted(op)
}

// WritePlugin declares table rules before input types are inferred. Begin
// receives nil on reads to isolate inherited transactions. Only owners finish.
type WritePlugin interface {
	Guards() (map[string]WriteGuard, error)
	Begin(ctx context.Context, tx Runner, owned bool) (context.Context, CommitHooks)
}

// WriteGuard declares trusted columns. Version adds a checked integer input.
// Hidden restricts visibility to rows with a NULL marker. Lock is needed for
// callbacks that inspect the original state before a write.
type WriteGuard struct {
	Managed         []string
	Version, Hidden string
	Lock            bool
	Prepare         func(context.Context, Runner, string, []any, []int) (WriteEffect, error)
}

// WriteEffect applies trusted assignments. After requests the affected keys,
// including generated IDs when the caller discards the result.
type WriteEffect struct {
	Values   map[string]any
	Versions []int
	After    func(context.Context, Runner, []any) error
}

func (my *WriteGuard) manages(name string) bool {
	return my != nil && slices.Contains(my.Managed, name)
}

func (my *model) bindGuard(g WriteGuard) error {
	if !my.hasSingleID() || my.View != nil || my.SortField != "" || g.Prepare == nil {
		return fmt.Errorf("%s: invalid write guard", my.Table)
	}
	if v := my.columns[g.Version]; g.Version != "" && (!g.manages(g.Version) || !v.Required || catalog.KeyType(v.Type) != "int") {
		return fmt.Errorf("%s: expected required integer version", my.Table)
	}
	if g.Hidden != "" && (!g.manages(g.Hidden) || my.columns[g.Hidden].Required) {
		return fmt.Errorf("%s: expected nullable visibility column", my.Table)
	}
	for i, name := range g.Managed {
		c, ok := my.columns[name]
		if !ok || !identifier.MatchString(name) || c.Primary || c.Generated || name == my.Tenant ||
			my.exposed[name].writable || slices.Contains(my.Presets, name) || my.derivedSource(name) != "" || slices.Contains(g.Managed[:i], name) {
			return fmt.Errorf("%s: invalid managed column %s", my.Table, name)
		}
	}
	g.Managed = slices.Clone(g.Managed)
	my.guard = &g
	return nil
}

func (my *WriteGuard) prepare(ctx context.Context, tx Runner, op string, ids []any, expected []int) (WriteEffect, error) {
	if my == nil {
		return WriteEffect{}, nil
	}
	effect, err := my.Prepare(ctx, tx, op, ids, expected)
	if err != nil {
		return WriteEffect{}, err
	}
	if op == "update" && my.Version != "" && len(effect.Versions) != len(ids) {
		return WriteEffect{}, errors.New("missing managed versions")
	}
	if op == "delete" && my.Hidden != "" && effect.Values[my.Hidden] == nil {
		return WriteEffect{}, errors.New("missing deletion marker")
	}
	for name := range effect.Values {
		if !my.manages(name) {
			return WriteEffect{}, errors.New("unregistered write column")
		}
	}
	return effect, nil
}

func (my WriteEffect) apply(ctx context.Context, e *Engine, r Runner, ids []any) error {
	if my.After != nil {
		if err := my.After(ctx, r, ids); err != nil {
			return e.failed(ctx, err)
		}
	}
	return nil
}

// CommitHooks is bound to one transaction, used serially. Savepoint returns
// a function that discards work registered after that savepoint.
type CommitHooks interface {
	AfterCommit(func()) error
	Savepoint() func()
	Finish(committed bool, report func(error))
}

// AfterCommit registers a synchronous notification on the transaction owner.
// Durable work must be persisted in the transaction itself.
func AfterCommit(ctx context.Context, notify func()) error {
	scope := executionFrom(ctx)
	if scope == nil || !scope.mutation || scope.lifecycle == nil || notify == nil {
		return errors.New("after commit requires a managed transaction and callback")
	}
	return scope.lifecycle.AfterCommit(notify)
}

type callbacks []func()

func (my *callbacks) AfterCommit(fn func()) error {
	*my = append(*my, fn)
	return nil
}

func (my *callbacks) Savepoint() func() {
	n := len(*my)
	return func() { *my = slices.Delete(*my, n, len(*my)) }
}

func (my *callbacks) Finish(committed bool, report func(error)) {
	if committed {
		for _, fn := range *my {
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
