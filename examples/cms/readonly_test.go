package main

import (
	"context"
	"database/sql"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestReadOnlyWorkspace(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err = seed(db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	d := sqlite.Dialect{}
	cfg := config(db, d, security{}, nil)
	cfg.ReadOnly = true
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	e, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	res := e.Execute(ctx, `{__schema{mutationType{name}} articles(limit:1){id} cms{name canCreate canDelete transitions{name} fields{writable creatable}}}`, "", nil)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	data := res.Data.(map[string]any)
	items := data["cms"].([]any)
	if data["__schema"].(map[string]any)["mutationType"] != nil || len(data["articles"].([]any)) != 1 || len(items) == 0 {
		t.Fatal("expected read-only schema with visible articles and collections")
	}
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["canCreate"] != false || item["canDelete"] != false || len(item["transitions"].([]any)) != 0 {
			t.Errorf("writable collection %v", item["name"])
		}
		for _, raw := range item["fields"].([]any) {
			field := raw.(map[string]any)
			if field["writable"] != false || field["creatable"] != false {
				t.Errorf("writable field in %v", item["name"])
			}
		}
	}
}
