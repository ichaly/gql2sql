package main

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Draft copies are separate from the immutable activity log. Promotion checks
// both snapshots so a stale browser cannot replace a newer edit.
func registerVersions(cfg *engine.Config, d catalog.Dialect) {
	b := d.Bind
	id := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.ID)}
	text := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.String)}
	cfg.Actions["forkVersion"] = engine.Action{Resource: "AppArticles", Type: gql.Boolean, Args: gql.FieldConfigArgument{"id": id, "name": text}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
		name := strings.TrimSpace(args["name"].(string))
		if name == "" || utf8.RuneCountInString(name) > 80 {
			return nil, errors.New("invalid name")
		}
		res, err := r.ExecContext(ctx, "INSERT INTO app_versions(tenant_id,article_id,name,title,body,base_title,base_body) SELECT tenant_id,id,"+b(1)+",title,body,title,body FROM app_articles WHERE id="+b(2)+" AND tenant_id="+b(3), name, args["id"], g.Tenant)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if n != 1 {
			return nil, errors.New("article unavailable")
		}
		return true, err
	}}
	cfg.Actions["promoteVersion"] = engine.Action{Resource: "AppArticles", Type: gql.Boolean, Args: gql.FieldConfigArgument{"id": id, "title": text, "body": {Type: gql.String}}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
		query := "SELECT v.title,v.body,v.base_title,v.base_body,a.title,a.body,a.id FROM app_versions v JOIN app_articles a ON a.id=v.article_id AND a.tenant_id=v.tenant_id WHERE v.id=" + b(1) + " AND v.tenant_id=" + b(2) + " AND a.status='draft'"
		query += rowLock(d)
		rows, err := r.QueryContext(ctx, query, args["id"], g.Tenant)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var title, base, current string
		var body, baseBody, currentBody *string
		var article int64
		if !rows.Next() {
			return nil, errors.New("version unavailable")
		}
		if err = rows.Scan(&title, &body, &base, &baseBody, &current, &currentBody, &article); err != nil {
			return nil, err
		}
		if err = rows.Close(); err != nil {
			return nil, err
		}
		same := func(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }
		if title != args["title"] || (body == nil) != (args["body"] == nil) || body != nil && *body != args["body"] || base != current || !same(baseBody, currentBody) {
			return nil, errors.New("version conflict")
		}
		if _, err = r.ExecContext(ctx, "UPDATE app_articles SET title="+b(1)+",body="+b(2)+" WHERE id="+b(3)+" AND tenant_id="+b(4)+" AND status='draft'", title, body, article, g.Tenant); err != nil {
			return nil, err
		}
		_, err = r.ExecContext(ctx, "DELETE FROM app_versions WHERE id="+b(1)+" AND tenant_id="+b(2), args["id"], g.Tenant)
		return true, err
	}}
}
