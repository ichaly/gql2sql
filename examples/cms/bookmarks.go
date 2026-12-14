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
	"gitee.com/ichaly/gql2sql/extensions/cms"
	gql "github.com/gql-go/graphql"
)

func registerBookmarks(cfg *engine.Config, d catalog.Dialect) cms.Defaults {
	arg := func(t gql.Input) *gql.ArgumentConfig { return &gql.ArgumentConfig{Type: gql.NewNonNull(t)} }
	text := func() *gql.Field { return &gql.Field{Type: gql.NewNonNull(gql.String)} }
	item := gql.NewObject(gql.ObjectConfig{Name: "Bookmark", Fields: gql.Fields{
		"id": {Type: gql.NewNonNull(gql.ID)}, "name": text(), "settings": text(), "audience": text(), "revision": {Type: gql.NewNonNull(gql.Int)}, "isDefault": {Type: gql.NewNonNull(gql.Boolean)}, "mine": {Type: gql.NewNonNull(gql.Boolean)},
	}})
	page := gql.NewObject(gql.ObjectConfig{Name: "BookmarkPage", Fields: gql.Fields{"canSetSharedDefault": {Type: gql.NewNonNull(gql.Boolean)}, "canShare": {Type: gql.NewNonNull(gql.Boolean)}, "items": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item)))}}})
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
	cfg.Queries = map[string]engine.Action{"bookmarks": {Resource: "AppArticle", Type: gql.NewNonNull(page), Args: gql.FieldConfigArgument{"collection": arg(gql.String)}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		rows, err := r.QueryContext(ctx, "SELECT id,name,settings,audience,owner_id,revision,(default_scope IS NOT NULL) FROM app_bookmarks WHERE tenant_id="+b(1)+" AND collection="+b(2)+" AND (owner_id="+b(3)+" OR audience="+b(4)+" OR audience='team') ORDER BY name,id LIMIT 200", g.Tenant, a["collection"], who.id, who.role)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		result := []map[string]any{}
		for rows.Next() {
			var isDefault bool
			var revision int
			var id, name, settings, audience, owner string
			if err = rows.Scan(&id, &name, &settings, &audience, &owner, &revision, &isDefault); err != nil {
				return nil, err
			}
			result = append(result, map[string]any{"id": id, "name": name, "settings": settings, "audience": audience, "revision": revision, "isDefault": isDefault, "mine": owner == who.id})
		}
		return map[string]any{"items": result, "canSetSharedDefault": who.role == "admin", "canShare": who.edit}, rows.Err()
	}}}
	cfg.Actions["saveBookmark"] = engine.Action{Resource: "AppArticle", Type: gql.ID, Args: gql.FieldConfigArgument{"id": {Type: gql.ID}, "revision": {Type: gql.Int}, "isDefault": {Type: gql.Boolean}, "collection": arg(gql.String), "name": arg(gql.String), "audience": arg(gql.String), "settings": arg(gql.String)}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		audience := a["audience"].(string)
		switch audience {
		case "private":
		case "editor", "reader", "publisher", "team":
			if !who.edit {
				return nil, errors.New("sharing denied")
			}
		default:
			return nil, errors.New("invalid audience")
		}
		name := strings.TrimSpace(a["name"].(string))
		settings := a["settings"].(string)
		collection := a["collection"].(string)
		if name == "" || utf8.RuneCountInString(name) > 100 || len(collection) > 120 || collection == "" || len(settings) > 16384 || !strings.HasPrefix(settings, "{") || !json.Valid([]byte(settings)) {
			return nil, errors.New("invalid bookmark")
		}
		var scope any
		id, _ := a["id"].(string)
		if a["isDefault"] == true {
			if audience == "private" {
				scope = "user:" + who.id
			} else if who.role == "admin" {
				scope = audience
			} else {
				return nil, errors.New("shared default denied")
			}
			if _, err := r.ExecContext(ctx, "UPDATE app_bookmarks SET default_scope=NULL,revision=revision+1 WHERE tenant_id="+b(1)+" AND collection="+b(2)+" AND default_scope="+b(3)+" AND id<>"+b(4), g.Tenant, collection, scope, id); err != nil {
				return nil, err
			}
		}
		if id != "" {
			result, err := r.ExecContext(ctx, "UPDATE app_bookmarks SET default_scope="+b(1)+",name="+b(2)+",audience="+b(3)+",settings="+b(4)+",revision=revision+1 WHERE tenant_id="+b(5)+" AND owner_id="+b(6)+" AND collection="+b(7)+" AND id="+b(8)+" AND revision="+b(9), scope, name, audience, settings, g.Tenant, who.id, collection, id, a["revision"])
			if err != nil {
				return nil, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return nil, errors.New("bookmark unavailable")
			}
			return id, nil
		}
		id = rand.Text()
		_, err := r.ExecContext(ctx, "INSERT INTO app_bookmarks(id,tenant_id,owner_id,collection,name,audience,settings,default_scope) VALUES("+strings.Join([]string{b(1), b(2), b(3), b(4), b(5), b(6), b(7), b(8)}, ",")+")", id, g.Tenant, who.id, collection, name, audience, settings, scope)
		return id, err
	}}
	cfg.Actions["deleteBookmark"] = engine.Action{Resource: "AppArticle", Type: gql.Boolean, Args: gql.FieldConfigArgument{"id": arg(gql.ID)}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		result, err := r.ExecContext(ctx, "DELETE FROM app_bookmarks WHERE tenant_id="+b(1)+" AND owner_id="+b(2)+" AND id="+b(3), g.Tenant, ctx.Value(identity{}).(session).id, a["id"])
		if err != nil {
			return nil, err
		}
		n, err := result.RowsAffected()
		if n != 1 {
			return nil, errors.New("bookmark unavailable")
		}
		return true, err
	}}
	return defaults
}
