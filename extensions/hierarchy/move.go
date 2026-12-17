// Package hierarchy provides transactional reparenting for tenant-scoped trees.
package hierarchy

import (
	"context"
	"errors"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

var unavailable = errors.New("hierarchy change target unavailable")

var item = gql.NewInputObject(gql.InputObjectConfig{Name: "ParentChange", Fields: gql.InputObjectConfigFieldMap{
	"id": {Type: gql.NewNonNull(gql.ID)}, "previous": {Type: gql.ID, Description: "原上级，顶级节点用 null。"},
}})

// Move registers a mutation for a table with id, parent_id and tenant_id.
// The host authorizes this custom action over the entire current tenant.
// Narrower row grants are rejected. Pass a physical table name from configuration.
func Move(d catalog.Dialect, table, resource string) engine.Action {
	table = catalog.TableSQL(d, table)
	lock := ""
	if l, ok := d.(interface{ LockRows() string }); ok {
		lock = l.LockRows()
	}
	return engine.Action{Resource: resource, ByQuery: true, TargetFields: map[string]string{"previous": "parent_id"}, Type: gql.NewNonNull(gql.Boolean), Description: "将显式指定的 1 至 200 个节点或筛选结果移到同一上级，任一原位置变化时取消整批。", Args: gql.FieldConfigArgument{
		"items": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item)))}, "parent": {Type: gql.ID},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		parent := a["parent"]
		items := a["items"].([]any)
		if len(items) == 0 || g.Tenant == "" || (len(g.Match) > 0 && (len(g.Match) != 1 || g.Match["tenant_id"] != g.Tenant)) || g.MatchAny != nil {
			return nil, unavailable
		}
		for batch := range slices.Chunk(items, 200) {
			if err := move(ctx, r, d, table, lock, g.Tenant, parent, batch); err != nil {
				return nil, err
			}
		}
		return true, nil
	}}
}

func move(ctx context.Context, r engine.Runner, d catalog.Dialect, table, lock, tenant string, parent any, items []any) error {
	b := d.Bind
	expected := make(map[string]any, len(items))
	args := make([]any, 0, len(items)+4)
	args = append(args, tenant, parent, tenant)
	for _, v := range items {
		input := v.(map[string]any)
		id := input["id"].(string)
		if _, duplicate := expected[id]; duplicate {
			return unavailable
		}
		expected[id] = input["previous"]
		args = append(args, id)
	}
	// Lock physical rows in key order. Recheck the path using their current
	// parents, since a concurrent move can invalidate the recursive snapshot.
	rows, err := r.QueryContext(ctx, `WITH RECURSIVE ancestors(id,parent_id) AS (
 SELECT id,parent_id FROM `+table+` WHERE tenant_id=`+b(1)+" AND id="+b(2)+`
 UNION SELECT f.id,f.parent_id FROM `+table+` f JOIN ancestors a ON a.parent_id=f.id WHERE f.tenant_id=`+b(3)+`
 ), targets AS (
 SELECT id FROM ancestors UNION SELECT id FROM `+table+` WHERE id IN `+catalog.BindRows(d, 1, len(expected), 3)+
		") SELECT f.id,f.parent_id FROM "+table+" f JOIN targets ON targets.id=f.id WHERE f.tenant_id="+b(len(args)+1)+" ORDER BY f.id"+lock, append(args, tenant)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	parents := map[string]*string{}
	for rows.Next() {
		var id string
		var prev *string
		if err := rows.Scan(&id, &prev); err != nil {
			return err
		}
		parents[id] = prev
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id := parent; id != nil; {
		key := id.(string)
		prev, ok := parents[key]
		if _, moving := expected[key]; !ok || moving {
			return unavailable
		}
		delete(parents, key)
		if prev == nil {
			break
		}
		id = *prev
	}
	args = append(args[:0], parent, tenant)
	for id, previous := range expected {
		prev, ok := parents[id]
		if !ok || (prev == nil) != (previous == nil) || prev != nil && *prev != previous {
			return unavailable
		}
		if previous != parent {
			args = append(args, id)
		}
	}
	if n := len(args) - 2; n > 0 {
		res, err := r.ExecContext(ctx, "UPDATE "+table+" SET parent_id="+b(1)+" WHERE tenant_id="+b(2)+" AND id IN "+catalog.BindRows(d, 1, n, 2), args...)
		if err != nil {
			return err
		}
		if changed, err := res.RowsAffected(); err != nil || changed != int64(n) {
			return unavailable
		}
	}
	return nil
}
