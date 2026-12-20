package main

import (
	"context"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/tree"
	gql "github.com/gql-go/graphql"
)

func registerFolders(cfg *engine.Config, d catalog.Dialect) {
	move := tree.Move(d, "AppFolders", engine.Tree{Table: "app_folders", Key: "id", Parent: "parent_id", Tenant: "tenant_id"})
	move.UpdateTargets = true
	cfg.Actions["moveFolders"] = move
	cfg.Actions["removeFolders"] = removeFolders(d)
}

func folderTree(d catalog.Dialect, n int) string {
	b := d.Bind
	return `WITH RECURSIVE tree(id,parent_id,name) AS (
 SELECT id,parent_id,name FROM app_folders WHERE tenant_id=` + b(1) + " AND id IN " + catalog.BindRows(d, 1, n, 1) + `
 UNION SELECT f.id,f.parent_id,f.name FROM app_folders f JOIN tree t ON f.parent_id=t.id WHERE f.tenant_id=` + b(n+2) + `
 )`
}

func folderItems(a map[string]any) (map[string]map[string]any, []any, error) {
	items := a["items"].([]any)
	if len(items) == 0 {
		return nil, nil, unavailable
	}
	expected := make(map[string]map[string]any, len(items))
	args := make([]any, 0, len(items))
	for _, v := range items {
		input := v.(map[string]any)
		id := input["id"].(string)
		if expected[id] != nil {
			return nil, nil, unavailable
		}
		expected[id] = input
		args = append(args, id)
	}
	return expected, args, nil
}

func sameParent(parent *string, previous any) bool {
	return parent == nil && previous == nil || parent != nil && *parent == previous
}

func removeFolders(d catalog.Dialect) engine.Action {
	item := gql.NewInputObject(gql.InputObjectConfig{Name: "FolderRemovalInput", Fields: gql.InputObjectConfigFieldMap{
		"id": {Type: gql.NewNonNull(gql.ID)}, "name": {Type: gql.NewNonNull(gql.String)}, "previous": {Type: gql.ID, Description: "原上级，根目录用 null。"},
	}})
	return engine.Action{Resource: "AppFolders", ByQuery: true, TargetFields: map[string]string{"name": "name", "previous": "parent_id"}, Type: gql.NewNonNull(gql.Boolean), Description: "删除显式指定的 1 至 200 个文件夹或筛选结果。默认将内容移到最近保留的上级，recursive 为真时删除全部子树。", Args: gql.FieldConfigArgument{
		"items": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item)))}, "recursive": {Type: gql.Boolean},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		expected, args, err := folderItems(a)
		if err != nil {
			return nil, err
		}
		recursive := a["recursive"] == true
		parents := make(map[string]*string, len(expected))
		for batch := range slices.Chunk(args, 200) {
			if err := lockFolders(ctx, r, d, g.Tenant, batch, recursive, parents, expected); err != nil {
				return nil, err
			}
		}
		for id := range expected {
			if _, ok := parents[id]; !ok {
				return nil, unavailable
			}
		}
		err = deleteFolders(ctx, r, d, g.Tenant, parents, expected, recursive)
		return err == nil, err
	}}
}

func lockFolders(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant string, ids []any, recursive bool, parents map[string]*string, expected map[string]map[string]any) error {
	n := len(ids)
	args := make([]any, 1, n+2)
	args[0] = tenant
	args = append(args, ids...)
	b := d.Bind
	query := "SELECT id,parent_id,name FROM app_folders WHERE tenant_id=" + b(1) + " AND id IN " + catalog.BindRows(d, 1, n, 1)
	if recursive {
		query = folderTree(d, n) + " SELECT f.id,f.parent_id,f.name FROM app_folders f JOIN tree t ON t.id=f.id WHERE f.tenant_id=" + b(n+3)
		args = append(args, tenant, tenant)
	}
	rows, err := r.QueryContext(ctx, query+" ORDER BY 1"+rowLock(d), args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var id, name string
		var parent *string
		if err := rows.Scan(&id, &parent, &name); err != nil {
			return err
		}
		if input := expected[id]; input != nil && (name != input["name"] || !sameParent(parent, input["previous"])) {
			return unavailable
		}
		parents[id] = parent
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

// Build disjoint levels from locked rows. A subtree detached since the
// recursive snapshot must not be deleted on behalf of its former parent.
func deleteFolders(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant string, parents map[string]*string, expected map[string]map[string]any, recursive bool) error {
	children := map[string][]string{}
	ids := make([]string, 0, len(parents))
	for id, parent := range parents {
		if parent != nil {
			if _, ok := parents[*parent]; ok {
				children[*parent] = append(children[*parent], id)
				continue
			}
		}
		if expected[id] == nil {
			return unavailable
		}
		ids = append(ids, id)
	}
	levels := []int{0}
	for start := 0; start < len(ids); {
		end := len(ids)
		levels = append(levels, end)
		for _, id := range ids[start:end] {
			for _, child := range children[id] {
				parents[child] = parents[id]
				ids = append(ids, child)
			}
		}
		start = end
	}
	if len(ids) != len(parents) {
		return unavailable
	}
	remove := func(from string, keys []string) error {
		for batch := range slices.Chunk(keys, 200) {
			args := make([]any, 1, len(batch)+1)
			args[0] = tenant
			for _, id := range batch {
				args = append(args, id)
			}
			if _, err := r.ExecContext(ctx, "DELETE FROM "+from+" IN "+catalog.BindRows(d, 1, len(batch), 1), args...); err != nil {
				return err
			}
		}
		return nil
	}
	where := " WHERE tenant_id=" + d.Bind(1) + " AND "
	reparent := func(table, key string, keys []string) error {
		for batch := range slices.Chunk(keys, 200) {
			args := make([]any, 0, 3*len(batch)+1)
			bind := func(v any) string { args = append(args, v); return d.Bind(len(args)) }
			var q strings.Builder
			q.WriteString("UPDATE " + table + " SET " + key + "=CASE " + key)
			for _, id := range batch {
				q.WriteString(" WHEN " + bind(id) + " THEN " + bind(parents[id]))
			}
			q.WriteString(" ELSE " + key + " END WHERE tenant_id=" + bind(tenant) + " AND " + key + " IN ")
			q.WriteString(catalog.BindRows(d, 1, len(batch), len(args)))
			for _, id := range batch {
				args = append(args, id)
			}
			if _, err := r.ExecContext(ctx, q.String(), args...); err != nil {
				return err
			}
		}
		return nil
	}
	if recursive {
		if err := remove("app_assets"+where+"folder_id", ids); err != nil {
			return err
		}
	} else if err := reparent("app_assets", "folder_id", ids); err != nil {
		return err
	}
	// Selected children must already be gone so they don't acquire spurious move events.
	for i := len(levels) - 1; i > 0; i-- {
		keys := ids[levels[i-1]:levels[i]]
		if !recursive {
			if err := reparent("app_folders", "parent_id", keys); err != nil {
				return err
			}
		}
		if err := remove("app_folders"+where+"id", keys); err != nil {
			return err
		}
	}
	return nil
}
