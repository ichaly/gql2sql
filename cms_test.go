package gql2sql_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestCMSAccess(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT NOT NULL,private_note TEXT NOT NULL,tenant_id TEXT);CREATE TABLE hidden(id INTEGER PRIMARY KEY)")
	type editor struct{}
	e := setup(t, db, sqlite.Dialect{}, &engine.Config{
		CMS: map[string]engine.CMSCollection{"posts": {Display: "title"}},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(editor{}) == nil && (a.Action != "list" && a.Action != "get" || slices.Contains(a.Fields, "private_note")) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		},
	})
	counter := &counting{Runner: db}
	for _, edit := range []bool{false, true, false} {
		ctx := t.Context()
		if edit {
			ctx = context.WithValue(ctx, editor{}, true)
		}
		data := success(t, e.ExecuteOn(ctx, counter, "{cms{name fields{name writable} canCreate canDelete} __schema{queryType{name}}}", "", nil))
		items := data["cms"].([]any)
		if len(items) != 1 {
			t.Fatal(items)
		}
		item := items[0].(map[string]any)
		if item["name"] != "posts" || item["canCreate"] != edit || item["canDelete"] != edit {
			t.Fatal(item)
		}
		found := map[string]any{}
		for _, raw := range item["fields"].([]any) {
			f := raw.(map[string]any)
			found[f["name"].(string)] = f["writable"]
		}
		if found["title"] != edit || found["tenantId"] != nil || (found["privateNote"] != nil) != edit {
			t.Fatal(found)
		}
	}
	if counter.queries.Load()+counter.execs.Load() != 0 {
		t.Fatal("CMS metadata queried business tables")
	}
	success(t, e.ExecuteOn(t.Context(), counter, "{posts(limit:10){id title}}", "", nil))
	if counter.queries.Load() != 1 {
		t.Fatal("list SQL budget")
	}
}
