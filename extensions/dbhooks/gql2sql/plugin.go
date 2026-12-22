// Package gqlhooks binds shared table rules to gql2sql's public write API.
package gqlhooks

import (
	"context"
	"fmt"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/dbhooks"
)

type Plugin struct{ tables map[string]*dbhooks.Table }

func New(tables ...*dbhooks.Table) Plugin { return Plugin{dbhooks.Index(tables...)} }

func (my Plugin) Guards() (map[string]engine.WriteGuard, error) {
	guards := make(map[string]engine.WriteGuard, len(my.tables))
	for name, t := range my.tables {
		if t == nil {
			return nil, fmt.Errorf("invalid or duplicate hooks for %q", name)
		}
		guards[name] = engine.WriteGuard{
			Managed: t.Columns(), Version: t.VersionColumn(), Hidden: t.DeletedColumn(), Lock: t.NeedsLock(),
			Prepare: func(ctx context.Context, r engine.Runner, op string, keys []any, expected []int) (engine.WriteEffect, error) {
				w, err := t.Prepare(ctx, r, op, keys, expected)
				if err != nil {
					return engine.WriteEffect{}, err
				}
				effect := engine.WriteEffect{Values: w.Values, Versions: w.Versions}
				if w.NeedsAfter() {
					effect.After = func(ctx context.Context, r engine.Runner, keys []any) error {
						return w.Apply(ctx, r, keys)
					}
				}
				return effect, nil
			},
		}
	}
	return guards, nil
}

func (my Plugin) Begin(ctx context.Context, r engine.Runner, owned bool) (context.Context, engine.CommitHooks) {
	if owned {
		tx := new(dbhooks.Transaction)
		return tx.Bind(ctx, r), tx
	}
	ctx = dbhooks.For(ctx, r)
	if tx := dbhooks.Current(ctx); tx != nil {
		return ctx, tx
	}
	return ctx, nil
}

// Revision is optional. Use only when every writer shares the same table
// instances. A missing dependency disables caching for the entire query.
func (my Plugin) Revision(_ context.Context, _ engine.Runner, deps ...engine.Dependency) (string, error) {
	var b strings.Builder
	for _, dep := range deps {
		t := my.tables[dep.Table]
		if t == nil {
			return "", nil
		}
		v := t.Revision()
		if v == "" {
			return "", nil
		}
		b.WriteString(v)
		b.WriteByte('/')
	}
	return b.String(), nil
}
