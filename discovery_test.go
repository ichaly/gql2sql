package gql2sql_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestDiscovery(t *testing.T) {
	for _, d := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{
		{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}},
	} {
		t.Run(d.driver, func(t *testing.T) {
			dsn := os.Getenv(d.env)
			if d.env != "" && dsn == "" {
				t.Skip(d.env)
			}
			if d.env == "" {
				dsn = ":memory:"
			}
			db := database(t, d.driver, dsn)
			db.SetMaxOpenConns(1)
			table := func(name, cols string) {
				exec(t, db, "CREATE TABLE "+name+"("+cols+")")
				t.Cleanup(func() { exec(t, db, "DROP TABLE "+name) })
			}
			table("categories", "id INTEGER PRIMARY KEY,label VARCHAR(20)")
			table("products", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,category_id INTEGER,reviewer_id INTEGER,price SMALLINT,secret VARCHAR(40), FOREIGN KEY(category_id) REFERENCES categories(id)")
			table("private_notes", "id INTEGER PRIMARY KEY, note VARCHAR(50)")
			table("gql_clock_events", "id INTEGER PRIMARY KEY")
			table("__gql2sql_private", "id INTEGER PRIMARY KEY")
			exec(t, db, "INSERT INTO gql_clock_events VALUES(7)")
			key := map[string]string{"pgx": "serial primary key", "mysql": "integer primary key auto_increment", "sqlite": "integer primary key"}[d.driver]
			table("tickets", "id "+key)
			table("ledger", "part INTEGER,seq INTEGER, PRIMARY KEY(part,seq)")
			exec(t, db, "INSERT INTO categories VALUES(1,'visible')")
			exec(t, db, "INSERT INTO products VALUES(1,'A',1,1,3,'secret'),(2,'B',1,1,9,'hidden')")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			cfg := engine.Config{Policy: policy}
			names, err := cfg.CatalogTables(ctx, db, d.dialect)
			if err != nil || slices.Contains(names, "__gql2sql_private") || !slices.Contains(names, "gql_clock_events") {
				t.Fatal(names, err)
			}
			first := setup(t, db, d.dialect, &cfg)
			events := success(t, first.Execute(ctx, "{gqlClockEvents(id:7){id}}", "", nil))
			if got, _ := json.Marshal(events); string(got) != `{"gqlClockEvents":[{"id":"7"}]}` {
				t.Fatal(events)
			}
			success(t, first.Execute(ctx, "mutation{tickets(insert:{}){id}}", "", nil))
			data := success(t, first.Execute(ctx, "{products{category{label} price} totals:privateNotes{countRows} summary:products{sumPrice}}", "", nil))
			if len(data["products"].([]any)) != 1 || data["summary"].([]any)[0].(map[string]any)["sumPrice"] != "3" {
				t.Fatal(data)
			}
			cfg.Discovery = &engine.Discovery{Exclude: []string{"private_notes", "*.secret"}, Overrides: []engine.Resource{{Table: "products", Joins: map[string]engine.Join{"reviewer": {Column: "reviewer_id", Table: "categories"}}}}}
			e := setup(t, db, d.dialect, &cfg)
			data = success(t, e.Execute(ctx, "{products(id:1){reviewer{label} category{label}}}", "", nil))
			if data["products"].([]any)[0].(map[string]any)["reviewer"].(map[string]any)["label"] != "visible" {
				t.Fatal(data)
			}
			for _, q := range []string{"{totals:privateNotes{countRows}}", "{totals:ledger{countRows}}", "{products{secret}}", "{products{tenant_id}}", "{products(where:{secret:{eq:\"x\"}}){countRows}}", "{products(distinct:[secret]){countRows}}", "mutation{products(update:{secret:\"x\"},where:{id:{eq:1}}){__typename}}"} {
				if len(e.Execute(ctx, q, "", nil).Errors) == 0 {
					t.Fatal("unexpected schema capability", q)
				}
			}
			ins := `mutation{products(insert:{id:"3",price:2}){__typename}}`
			// SQLite INTEGER PRIMARY KEY is generated; omit id and use the next rowid.
			if d.env == "" {
				ins = `mutation{products(insert:{price:2}){__typename}}`
			}
			success(t, e.Execute(ctx, ins, "", nil))
			success(t, e.Execute(ctx, "mutation{products(update:{price:4},where:{id:{eq:3}}){__typename}}", "", nil))
			if got := success(t, e.Execute(ctx, "{products(id:3){price}}", "", nil))["products"]; len(got.([]any)) != 1 {
				t.Fatal("created row outside tenant")
			}
			success(t, e.Execute(ctx, "mutation{products(delete:true,where:{id:{eq:3}}){__typename}}", "", nil))
			table("purchase_orders", "id INTEGER PRIMARY KEY,title VARCHAR(20),secret VARCHAR(40)")
			rebuilt := setup(t, db, d.dialect, &cfg)
			success(t, rebuilt.Execute(ctx, "{totals:purchaseOrders{countRows}}", "", nil))
			counter := &counting{Runner: db}
			for _, q := range []string{`{purchaseOrders{alias:secret}}`, `{purchaseOrders(orderBy:{secret:asc}){id}}`, `mutation{purchaseOrders(id:1,update:{secret:"x"}){id}}`} {
				if r := rebuilt.ExecuteOn(ctx, counter, q, "", nil); len(r.Errors) == 0 || counter.queries.Load() != 0 {
					t.Fatal(q, r.Errors)
				}
			}
			intro := success(t, rebuilt.Execute(ctx, `{__type(name:"Products"){fields{name}}}`, "", nil))
			b, _ := json.Marshal(intro)
			if strings.Contains(string(b), "secret") || !strings.Contains(string(b), "reviewer") {
				t.Fatal(string(b))
			}
		})
	}
}

func TestDiscoveryExclusions(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT)")
	exec(t, db, "CREATE TABLE notes(id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), body TEXT, secret TEXT NOT NULL, derived TEXT GENERATED ALWAYS AS (upper(body)) STORED)")
	exec(t, db, "CREATE VIEW note_view AS SELECT id, secret FROM notes")
	cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Exclude: []string{"notes.user_id", "notes.secret"}}}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	success(t, e.Execute(ctx, "{notes{body derived} totals:users{countRows}}", "", nil))
	success(t, e.Execute(ctx, `mutation{notes(update:{body:"ok"},where:{id:{eq:1}}){__typename}}`, "", nil))
	for _, doc := range []string{"{notes{user{id}}}", "{note_view{secret}}", `mutation{notes(insert:{body:"x"}){__typename}}`, `mutation{notes(update:{derived:"x"},where:{id:{eq:1}}){__typename}}`} {
		if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal(doc)
		}
	}
	for _, path := range []string{"*", "*.", "*.*", "*.a.b", "notes.typo"} {
		cfg.Discovery.Exclude = []string{path}
		if _, err := engine.New(ctx, db, sqlite.Dialect{}, cfg); err == nil {
			t.Fatal("accepted misspelled exclusion", path)
		}
	}
}
