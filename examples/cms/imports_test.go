package main

import (
	"context"
	"database/sql"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestImportOrigins(t *testing.T) {
	d := sqlite.Dialect{}
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err = seed(db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	cfg := config(db, d, security{}, nil)
	for _, value := range []string{"https://cdn.example.org/path", "http://cdn.example.org", "https://u@cdn.example.org", "https://cdn.example.org?x=1", "https://cdn.example.org,", "https://cdn.example.org#x", "https://*.example.org"} {
		if registerImports(&cfg, d, value) == nil {
			t.Errorf("accepted invalid origin %q", value)
		}
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor"})
	for _, setting := range []string{"", "https://cdn.example.org, https://files.example.org:8443"} {
		if err = registerImports(&cfg, d, setting); err != nil {
			t.Fatal(err)
		}
		e, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		result := e.Execute(ctx, "{__schema{mutationType{fields{name}}}}", "", nil)
		if len(result.Errors) != 0 {
			t.Fatal(result.Errors)
		}
		found := false
		for _, field := range result.Data.(map[string]any)["__schema"].(map[string]any)["mutationType"].(map[string]any)["fields"].([]any) {
			if field.(map[string]any)["name"] == "importFile" {
				found = true
			}
		}
		if found != (setting != "") {
			t.Fatalf("wrong import visibility for %q", setting)
		}
	}
}
