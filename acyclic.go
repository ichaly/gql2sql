package gql2sql

import (
	"context"
	"errors"
	"slices"

	"gitee.com/ichaly/gql2sql/catalog"
)

func (my *model) checksPatch(patch map[string]any) bool {
	return my.validateRows != nil || slices.ContainsFunc(my.Acyclic, func(col string) bool {
		_, ok := patch[col]
		return ok
	})
}

// A nil patch means insert, including database defaults. A batch supplies
// the columns of its CASE assignments instead of individual row patches.
func trackWrites[V any](ctx context.Context, m *model, ids []any, patch map[string]V) {
	for _, col := range m.Acyclic {
		if _, ok := patch[col]; ok || patch == nil {
			m.trackRows(ctx, col, ids)
		}
	}
	if m.validateRows != nil {
		m.trackRows(ctx, "", ids)
	}
}

func (my rowCheck) validate(ctx context.Context, e *Engine, r Runner) error {
	m := my.model
	if my.column == "" {
		return m.validateRows(ctx, r, my.ids)
	}
	tree := Tree{Table: m.Table, Key: m.key, Parent: my.column, Tenant: m.Tenant}
	for batch := range slices.Chunk(my.ids, actionBatch) {
		parents, err := tree.LockAncestors(ctx, r, e.dialect, "", batch)
		if err != nil {
			return e.failed(ctx, err)
		}
		if !acyclic(parents) {
			return errors.New("invalid ancestor path")
		}
	}
	return nil
}

func acyclic(parents map[string]*string) bool {
	// Roots and proven paths are terminal. A missing link is either a
	// concurrent change, a broken reference or a node on the current path.
	path := []string{}
	for start := range parents {
		path = path[:0]
		for id := start; ; {
			parent, ok := parents[id]
			if !ok {
				return false
			}
			if parent == nil {
				break
			}
			path = append(path, id)
			delete(parents, id)
			id = *parent
		}
		for _, id := range path {
			parents[id] = nil
		}
	}
	return true
}

// Tree describes the physical columns of a self-reference for trusted actions.
type Tree struct{ Table, Key, Parent, Tenant string }

// LockAncestors reads the paths from roots and locks extra rows without
// following their old paths. Trusted actions authorize keys and supply the
// tenant. Standard writes already hold locks on their authorized roots.
func (my Tree) LockAncestors(ctx context.Context, r Runner, d catalog.Dialect, tenant string, roots []any, extra ...any) (map[string]*string, error) {
	table, key, col := catalog.TableSQL(d, my.Table), d.Quote(my.Key), d.Quote(my.Parent)
	c := tableCompiler{statement: statement{dialect: d}}
	next := col
	n := len(roots) + len(extra)
	if n == 0 {
		return nil, nil
	}
	c.args = slices.Clip(roots)
	if len(extra) > 0 {
		c.args = make([]any, 0, len(roots)+n+1)
		next = "CASE WHEN " + inList(&c.statement, key, roots) + " THEN " + col + " END AS " + col
		c.args = append(append(c.args, roots...), extra...)
	}
	seed := key + " IN " + catalog.BindRows(d, 1, n, len(c.args)-n)
	scope, join := "", ""
	if my.Tenant != "" {
		column := d.Quote(my.Tenant)
		next += "," + column
		scope = ",f." + column
		join = " AND f." + column + "=a." + column
		if tenant != "" {
			seed += " AND " + column + "=" + c.bind(tenant)
		}
	}
	// UNION bounds malformed cycles. Lock and re-read the physical rows, as
	// another writer may have changed a link since the recursive snapshot.
	rows, err := r.QueryContext(ctx, "WITH RECURSIVE __paths AS (SELECT "+key+","+next+" FROM "+table+" WHERE "+seed+
		" UNION SELECT f."+key+",f."+col+scope+" FROM "+table+" f JOIN __paths a ON f."+key+"=a."+col+join+
		") SELECT f."+key+",f."+col+" FROM "+table+" f JOIN __paths a ON f."+key+"=a."+key+join+" ORDER BY f."+key+c.targetLock("f"), c.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parents := make(map[string]*string, n)
	for rows.Next() {
		var id string
		var parent *string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		parents[id] = parent
	}
	return parents, rows.Err()
}
