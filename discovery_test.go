package gql2sql_test

import (
	"context"
	"encoding/json"
	"os"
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
		{"sqlite3", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}},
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
			key := map[string]string{"pgx": "serial primary key", "mysql": "integer primary key auto_increment", "sqlite3": "integer primary key"}[d.driver]
			table("tickets", "id "+key)
			table("ledger", "part INTEGER,seq INTEGER, PRIMARY KEY(part,seq)")
			exec(t, db, "INSERT INTO categories VALUES(1,'visible')")
			exec(t, db, "INSERT INTO products VALUES(1,'A',1,1,3,'secret'),(2,'B',1,1,9,'hidden')")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			cfg := engine.Config{Policy: policy}
			first := setup(t, db, d.dialect, &cfg)
			success(t, first.Execute(ctx, "mutation{createTicket}", "", nil))
			data := success(t, first.Execute(ctx, "{listProduct{category{label} price} countPrivateNote statsProduct{sum_price}}", "", nil))
			if len(data["listProduct"].([]any)) != 1 || data["statsProduct"].([]any)[0].(map[string]any)["sum_price"] != "3" {
				t.Fatal(data)
			}
			cfg.Discovery = &engine.Discovery{Exclude: []string{"private_notes", "products.secret"}, Overrides: []engine.Resource{{Table: "products", Joins: map[string]engine.Join{"reviewer": {Column: "reviewer_id", Table: "categories"}}}}}
			e := setup(t, db, d.dialect, &cfg)
			data = success(t, e.Execute(ctx, "{getProduct(id:1){reviewer{label} category{label}}}", "", nil))
			if data["getProduct"].(map[string]any)["reviewer"].(map[string]any)["label"] != "visible" {
				t.Fatal(data)
			}
			for _, q := range []string{"{countPrivateNote}", "{countLedger}", "{listProduct{secret}}", "{listProduct{tenant_id}}", "{countProduct(where:{secret:\"x\"})}", "{statsProduct(group:BY_secret){count}}", "mutation{updateProduct(id:1,input:{secret:\"x\"})}"} {
				if len(e.Execute(ctx, q, "", nil).Errors) == 0 {
					t.Fatal("unexpected schema capability", q)
				}
			}
			ins := `mutation{createProduct(input:{id:"3",price:2})}`
			// SQLite INTEGER PRIMARY KEY is generated; omit id and use the next rowid.
			if d.env == "" {
				ins = `mutation{createProduct(input:{price:2})}`
			}
			success(t, e.Execute(ctx, ins, "", nil))
			success(t, e.Execute(ctx, "mutation{updateProduct(id:3,input:{price:4})}", "", nil))
			if got := success(t, e.Execute(ctx, "{getProduct(id:3){price}}", "", nil))["getProduct"]; got == nil {
				t.Fatal("created row outside tenant")
			}
			success(t, e.Execute(ctx, "mutation{deleteProduct(id:3)}", "", nil))
			table("purchase_orders", "id INTEGER PRIMARY KEY,title VARCHAR(20)")
			rebuilt := setup(t, db, d.dialect, &cfg)
			success(t, rebuilt.Execute(ctx, "{countPurchaseOrder}", "", nil))
			intro := success(t, rebuilt.Execute(ctx, `{__type(name:"Product"){fields{name}}}`, "", nil))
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
	success(t, e.Execute(ctx, "{listNote{body derived} countUser}", "", nil))
	success(t, e.Execute(ctx, `mutation{updateNote(id:1,input:{body:"ok"})}`, "", nil))
	for _, doc := range []string{"{listNote{user{id}}}", "{listNoteView{secret}}", `mutation{createNote(input:{body:"x"})}`, `mutation{updateNote(id:1,input:{derived:"x"})}`} {
		if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal(doc)
		}
	}
	cfg.Discovery.Exclude = []string{"notes.typo"}
	if _, err := engine.New(ctx, db, sqlite.Dialect{}, cfg); err == nil {
		t.Fatal("accepted misspelled exclusion")
	}
}
