// Package tree demonstrates a tenant-scoped move with an expected old parent.
package tree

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

// Move registers an action for a tenant-scoped self-reference.
// The host authorizes this custom action over the entire current tenant.
// Narrower row grants are rejected. Pass a physical table name from configuration.
func Move(d catalog.Dialect, resource string, t engine.Tree) engine.Action {
	return engine.Action{Resource: resource, ByQuery: true, TargetFields: map[string]string{"previous": t.Parent}, Type: gql.NewNonNull(gql.Boolean), Description: "将显式指定的 1 至 200 个节点或筛选结果移到同一上级，任一原位置变化时取消整批。", Args: gql.FieldConfigArgument{
		"items": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item)))}, "parent": {Type: gql.ID},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		parent := a["parent"]
		items := a["items"].([]any)
		if len(items) == 0 || t.Tenant == "" || g.Tenant == "" || (len(g.Match) > 0 && (len(g.Match) != 1 || g.Match[t.Tenant] != g.Tenant)) || g.MatchAny != nil {
			return nil, unavailable
		}
		for batch := range slices.Chunk(items, 200) {
			if err := move(ctx, r, d, t, g.Tenant, parent, batch); err != nil {
				return nil, err
			}
		}
		return true, nil
	}}
}

func move(ctx context.Context, r engine.Runner, d catalog.Dialect, t engine.Tree, tenant string, parent any, items []any) error {
	b, q := d.Bind, d.Quote
	expected := make(map[string]any, len(items))
	args := make([]any, 0, len(items)+2)
	for _, v := range items {
		input := v.(map[string]any)
		id := input["id"].(string)
		if _, duplicate := expected[id]; duplicate {
			return unavailable
		}
		expected[id] = input["previous"]
		args = append(args, id)
	}
	parents, err := t.LockAncestors(ctx, r, d, tenant, []any{parent}, args...)
	if err != nil {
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
		res, err := r.ExecContext(ctx, "UPDATE "+catalog.TableSQL(d, t.Table)+" SET "+q(t.Parent)+"="+b(1)+" WHERE "+q(t.Tenant)+"="+b(2)+" AND "+q(t.Key)+" IN "+catalog.BindRows(d, 1, n, 2), args...)
		if err != nil {
			return err
		}
		if changed, err := res.RowsAffected(); err != nil || changed != int64(n) {
			return unavailable
		}
	}
	return nil
}
