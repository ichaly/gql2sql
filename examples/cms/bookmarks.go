package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
)

func registerBookmarks(cfg *engine.Config, d catalog.Dialect) cmsmeta.Defaults {
	arg := func(t gql.Input) *gql.ArgumentConfig { return &gql.ArgumentConfig{Type: gql.NewNonNull(t)} }
	text := func() *gql.Field { return &gql.Field{Type: gql.NewNonNull(gql.String)} }
	item := gql.NewObject(gql.ObjectConfig{Name: "Bookmark", Fields: gql.Fields{
		"id": {Type: gql.NewNonNull(gql.ID)}, "name": text(), "settings": text(), "audience": text(), "revision": {Type: gql.NewNonNull(gql.Int)}, "isDefault": {Type: gql.NewNonNull(gql.Boolean)}, "mine": {Type: gql.NewNonNull(gql.Boolean)},
	}})
	page := gql.NewObject(gql.ObjectConfig{Name: "BookmarkPage", Fields: gql.Fields{"hasMore": {Type: gql.NewNonNull(gql.Boolean)}, "canSetSharedDefault": {Type: gql.NewNonNull(gql.Boolean)}, "canShare": {Type: gql.NewNonNull(gql.Boolean)}, "items": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item)))}}})
	b := d.Bind
	defaults := func(ctx context.Context, r engine.Runner, names []string) (map[string]string, error) {
		who := ctx.Value(identity{}).(session)
		if who.id == "" {
			return nil, nil
		}
		args := []any{who.tenant, "user:" + who.id, who.role}
		binds := make([]string, len(names))
		for i, name := range names {
			args = append(args, name)
			binds[i] = b(len(args))
		}
		rows, err := r.QueryContext(ctx, "SELECT collection,settings FROM app_bookmarks WHERE tenant_id="+b(1)+" AND default_scope IN ("+b(2)+","+b(3)+",'team') AND collection IN ("+strings.Join(binds, ",")+") ORDER BY CASE WHEN audience='private' THEN 0 WHEN audience='team' THEN 2 ELSE 1 END", args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		views := map[string]string{}
		for rows.Next() {
			var name, settings string
			if err := rows.Scan(&name, &settings); err != nil {
				return nil, err
			}
			if _, ok := views[name]; !ok {
				views[name] = settings
			}
		}
		return views, rows.Err()
	}
	// Account names and roles are resolved from the authenticated context, never from saved filters.
	cfg.Queries = map[string]engine.Action{"bookmarks": {Resource: "AppArticles", Type: gql.NewNonNull(page), Args: gql.FieldConfigArgument{
		"id":         {Type: gql.ID, Description: "按编号筛选当前集合中的可见视图。"},
		"collection": arg(gql.String),
		"limit":      {Type: gql.Int, DefaultValue: 200, Description: "每页 1 至 200 条。"},
		"offset":     {Type: gql.Int, DefaultValue: 0, Description: "跳过的可见记录数。"},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		limit, _ := a["limit"].(int)
		offset, _ := a["offset"].(int)
		if limit < 1 || limit > 200 || offset < 0 {
			return nil, errors.New("invalid bookmark page")
		}
		q := "SELECT id,name,settings,audience,owner_id,revision,(default_scope IS NOT NULL) FROM app_bookmarks WHERE tenant_id=" + b(1) + " AND collection=" + b(2) + " AND (owner_id=" + b(3) + " OR audience=" + b(4) + " OR audience='team')"
		args := []any{g.Tenant, a["collection"], who.id, who.role}
		if a["id"] != nil {
			args = append(args, a["id"])
			q += " AND id=" + b(len(args))
		}
		q += " ORDER BY name,id LIMIT " + b(len(args)+1) + " OFFSET " + b(len(args)+2)
		rows, err := r.QueryContext(ctx, q, append(args, limit+1, offset)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		result := []map[string]any{}
		more := false
		for rows.Next() {
			if len(result) == limit {
				more = true
				break
			}
			var isDefault bool
			var revision int
			var id, name, settings, audience, owner string
			if err = rows.Scan(&id, &name, &settings, &audience, &owner, &revision, &isDefault); err != nil {
				return nil, err
			}
			result = append(result, map[string]any{"id": id, "name": name, "settings": settings, "audience": audience, "revision": revision, "isDefault": isDefault, "mine": owner == who.id})
		}
		return map[string]any{"items": result, "hasMore": more, "canSetSharedDefault": who.role == "admin", "canShare": who.edit}, rows.Err()
	}}}
	key := gql.NewInputObject(gql.InputObjectConfig{Name: "BookmarkKey", Fields: gql.InputObjectConfigFieldMap{
		"id": {Type: gql.NewNonNull(gql.ID)}, "revision": {Type: gql.NewNonNull(gql.Int)},
	}})
	input := gql.NewInputObject(gql.InputObjectConfig{Name: "BookmarkInput", Fields: gql.InputObjectConfigFieldMap{
		"id": {Type: gql.ID}, "revision": {Type: gql.Int}, "isDefault": {Type: gql.Boolean},
		"name": {Type: gql.NewNonNull(gql.String)}, "audience": {Type: gql.NewNonNull(gql.String)}, "settings": {Type: gql.NewNonNull(gql.String)},
	}})
	for action, typ := range map[string]*gql.InputObject{"saveBookmarks": input, "deleteBookmarks": key} {
		cfg.Actions[action] = engine.Action{Resource: "AppArticles", Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(gql.ID))),
			Description: "一次提交同一集合的 1 至 200 个视图，按输入顺序返回编号。修改和删除须提供当前版本，任一失败整批回滚。",
			Args:        gql.FieldConfigArgument{"collection": arg(gql.String), "items": arg(gql.NewList(gql.NewNonNull(typ)))},
			Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
				return writeBookmarks(ctx, r, d, g.Tenant, a["collection"].(string), a["items"].([]any), typ == key)
			},
		}
	}
	return defaults
}

func writeBookmarks(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant, collection string, items []any, remove bool) ([]string, error) {
	if collection == "" || len(collection) > 120 || len(items) == 0 || len(items) > 200 {
		return nil, unavailable
	}
	who := ctx.Value(identity{}).(session)
	ids := make([]string, len(items))
	var inserts, keys, scopes []any
	var changes [][4]any
	for i, raw := range items {
		item := raw.(map[string]any)
		id, _ := item["id"].(string)
		revision, _ := item["revision"].(int)
		if id != "" {
			if revision < 1 {
				return nil, unavailable
			}
			keys = append(keys, id, revision)
			ids[i] = id
		} else if remove || item["id"] != nil || item["revision"] != nil {
			return nil, unavailable
		}
		if remove {
			continue
		}
		name := strings.TrimSpace(item["name"].(string))
		settings := item["settings"].(string)
		audience := item["audience"].(string)
		if audience != "private" && !who.edit {
			return nil, errors.New("sharing denied")
		}
		if name == "" || utf8.RuneCountInString(name) > 100 || len(settings) > 16384 || !strings.HasPrefix(settings, "{") || !json.Valid([]byte(settings)) {
			return nil, errors.New("invalid bookmark")
		}
		var scope any
		if item["isDefault"] == true {
			switch {
			case audience == "private":
				scope = "user:" + who.id
			case who.role == "admin":
				scope = audience
			default:
				return nil, errors.New("shared default denied")
			}
			scopes = append(scopes, scope)
		}
		if id == "" {
			ids[i] = rand.Text()
			inserts = append(inserts, ids[i], tenant, who.id, collection, name, audience, settings, scope)
		} else {
			changes = append(changes, [4]any{name, audience, settings, scope})
		}
	}
	b := d.Bind
	if len(scopes) > 0 {
		q := "UPDATE app_bookmarks SET default_scope=NULL,revision=revision+1 WHERE tenant_id=" + b(1) + " AND collection=" + b(2) + " AND default_scope IN " + catalog.BindRows(d, 1, len(scopes), 2)
		args := append([]any{tenant, collection}, scopes...)
		// Rows replaced below must retain their original revision until matched.
		if len(keys) > 0 {
			q += " AND id NOT IN " + catalog.BindRows(d, 1, len(keys)/2, len(args))
			for i := 0; i < len(keys); i += 2 {
				args = append(args, keys[i])
			}
		}
		if _, err := r.ExecContext(ctx, q, args...); err != nil {
			return nil, err
		}
	}
	if len(keys) > 0 {
		var args []any
		q := "DELETE FROM app_bookmarks"
		if !remove {
			q = "UPDATE app_bookmarks SET revision=revision+1"
			for j, column := range []string{"name", "audience", "settings", "default_scope"} {
				q += "," + catalog.BindAssignment(d, "id", column, len(changes), &args, func(i int) (any, any) { return keys[2*i], changes[i][j] })
			}
		}
		n := len(args)
		args = append(args, tenant, who.id, collection)
		q += " WHERE tenant_id=" + b(n+1) + " AND owner_id=" + b(n+2) + " AND collection=" + b(n+3) + " AND (id,revision) IN (" + catalog.BindRows(d, len(keys)/2, 2, len(args)) + ")"
		result, err := r.ExecContext(ctx, q, append(args, keys...)...)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != int64(len(keys)/2) {
			return nil, errors.New("bookmark unavailable")
		}
	}
	if len(inserts) > 0 {
		_, err := r.ExecContext(ctx, "INSERT INTO app_bookmarks(id,tenant_id,owner_id,collection,name,audience,settings,default_scope) VALUES "+catalog.BindRows(d, len(inserts)/8, 8, 0), inserts...)
		if err != nil {
			return nil, err
		}
	}
	return ids, nil
}
