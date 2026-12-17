package migrate_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/migrate"
)

// Same table name on independent sources. The two SQLite catalogs deliberately
// have byte-identical snapshots so only the registered source distinguishes them.
func TestMigrateSources(t *testing.T) {
	ctx := t.Context()
	sources := migrate.Sources{}
	add := func(name, driver, dsn, dialect, namespace, column string) {
		t.Helper()
		db, err := sql.Open(driver, dsn)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		if _, err = db.Exec("CREATE TABLE reports(id INTEGER PRIMARY KEY, " + column + " TEXT NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS reports") })
		sources[name] = migrate.Config{DB: db, Dialect: dialect, Schema: namespace, Tables: []string{"reports"}, Versions: map[string]migrate.Version{}, Authorize: func(context.Context, string, string) error { return nil }, Report: func(_ context.Context, err error) { t.Log(err) }}
	}
	add("local", "sqlite3", ":memory:", "sqlite", "main", "label")
	add("other", "sqlite3", ":memory:", "sqlite", "main", "label")
	if pg := os.Getenv("GQL2SQL_TEST_POSTGRES"); pg != "" {
		add("warehouse", "pgx", pg, "postgres", "public", "title")
	}
	build := func() *engine.Engine {
		t.Helper()
		m, err := sources.Management()
		if err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(ctx, sources["local"].DB, sqlite.Dialect{}, engine.Config{Management: m, Resources: []engine.Resource{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	api := build()
	type row = map[string]any
	query := func(doc string, vars row) map[string]row {
		t.Helper()
		r := api.Execute(ctx, doc, "", vars)
		if len(r.Errors) > 0 {
			t.Fatal(doc, r.Errors)
		}
		data, _ := json.Marshal(r.Data)
		var out map[string]row
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	values := query(`{__type(name:"SchemaSource"){enumValues{name}}}`, nil)["__type"]["enumValues"].([]any)
	seen := map[string]bool{}
	for _, v := range values {
		name := v.(row)["name"].(string)
		if _, ok := sources[name]; !ok || seen[name] {
			t.Fatal("unexpected schema source", values)
		}
		seen[name] = true
	}
	if len(seen) != len(sources) {
		t.Fatal("incomplete schema sources", values)
	}
	if r := api.Execute(ctx, `{schemaSnapshot(source:mongodb){vendor}}`, "", nil); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "mongodb") || r.Data != nil {
		t.Fatal("unregistered source", r)
	}
	var snapshots, diffs strings.Builder
	for name := range sources {
		fmt.Fprintf(&snapshots, "%s:schemaSnapshot(source:%s){document vendor} ", name, name)
		fmt.Fprintf(&diffs, "%s:schemaDiff(source:%s,version:\"v1\"){hash statements} ", name, name)
	}
	targets := query("{"+snapshots.String()+"}", nil)
	for name, cfg := range sources {
		if targets[name]["vendor"] != cfg.Dialect {
			t.Fatal(targets)
		}
		cfg.Versions["v1"] = migrate.Version{Document: targets[name]["document"].(string), AllowDrop: true}
		if _, err := cfg.DB.Exec("DROP TABLE reports"); err != nil {
			t.Fatal(err)
		}
	}
	api = build()
	preview := func() map[string]row { return query("{"+diffs.String()+"}", nil) }
	plans := preview()
	const apply = `mutation($db:SchemaSource!,$hash:String!){commit:schemaApply(source:$db,version:"v1",hash:$hash){hash}}`
	if r := api.Execute(ctx, apply, "", row{"db": "other", "hash": plans["local"]["hash"]}); len(r.Errors) != 1 || r.Errors[0].Message != "schema preview changed" {
		t.Fatal(r.Errors)
	}
	for name, cfg := range sources {
		plan := plans[name]
		if len(plan["statements"].([]any)) != 1 {
			t.Fatal(plan)
		}
		got := query(apply, row{"db": name, "hash": plan["hash"]})
		if got["commit"]["hash"] != plan["hash"] {
			t.Fatal(got)
		}
		column := "label"
		if name == "warehouse" {
			column = "title"
		}
		if _, err := cfg.DB.Exec("INSERT INTO reports(id," + column + ") VALUES(1,'OK')"); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.DB.Exec("INSERT INTO reports(id) VALUES(2)"); err == nil {
			t.Fatal("missing NOT NULL constraint")
		}
	}
	for _, v := range preview() {
		if len(v["statements"].([]any)) != 0 {
			t.Fatal(v)
		}
	}
	if _, err := sources["local"].DB.Exec("ALTER TABLE reports ADD COLUMN extra TEXT"); err != nil {
		t.Fatal(err)
	}
	for name, plan := range preview() {
		if (len(plan["statements"].([]any)) != 0) != (name == "local") {
			t.Fatal(name, plan)
		}
	}
}

func TestSourceNames(t *testing.T) {
	cfg := migrate.Config{DB: new(sql.DB), Dialect: "sqlite", Schema: "main", Tables: []string{"items"}, Authorize: func(context.Context, string, string) error { return nil }}
	for _, name := range []string{"true", "false", "null", "__store", "store-name", "_store", "Store"} {
		_, err := (migrate.Sources{name: cfg}).Management()
		if (err == nil) != (name == "_store" || name == "Store") {
			t.Errorf("source %q: %v", name, err)
		}
	}
}
