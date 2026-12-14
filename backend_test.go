package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func testDatabases(t *testing.T, run func(*testing.T, *sql.DB, catalog.Dialect)) {
	for _, tc := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{
		{"sqlite3", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("requires disposable database")
			}
			if tc.env == "" {
				dsn = ":memory:"
			}
			db := database(t, tc.driver, dsn)
			if tc.env == "" {
				db.SetMaxOpenConns(1)
			}
			run(t, db, tc.dialect)
		})
	}
}

func TestAdminOperations(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols string }{
			{"items", "id INTEGER PRIMARY KEY, tenant_id varchar(16) NOT NULL, title varchar(80), price SMALLINT"},
			{"labels", "id INTEGER PRIMARY KEY, tenant_id varchar(16) NOT NULL"},
			{"item_labels", "item INTEGER NOT NULL, label INTEGER NOT NULL, tenant_id varchar(16) NOT NULL, PRIMARY KEY(item,label,tenant_id)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"("+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
		}
		exec(t, db, "INSERT INTO items VALUES (1,'A','x%_!',3),(2,'A','xyz',8),(3,'B','x%_!',4),(4,'A','xt',8)")
		exec(t, db, "INSERT INTO labels VALUES (1,'A'),(2,'A'),(3,'B')")
		exec(t, db, "INSERT INTO item_labels VALUES (1,1,'A')")
		var denyFilter, denyDelete bool
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if denyFilter && slices.Contains(a.Filters, "price") || denyDelete && a.Action == "delete" {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		}, Many: []engine.Many{{Table: "item_labels", From: engine.End{Table: "items", Column: "item"}, To: engine.End{Table: "labels", Column: "label"}, Set: "setItemLabels"}}}
		e := setup(t, db, d, &cfg)
		ctx := t.Context()
		query := func(doc string) map[string]any { return success(t, e.Execute(ctx, doc, "", nil)) }
		denied := func(doc string) {
			t.Helper()
			if r := e.Execute(ctx, doc, "", nil); len(r.Errors) == 0 {
				t.Fatalf("expected rejection: %+v", r)
			}
		}
		data := query(`{ totals:items(where:{title:{contains:"%_!"},price:{gte:3,lte:4}}){countRows} items(orderBy:{price:desc},offset:1,limit:1){id} summary:items(where:{price:{gte:8}}){count:countRows} }`)
		if data["totals"].([]any)[0].(map[string]any)["countRows"] != "1" || data["items"].([]any)[0].(map[string]any)["id"] != "4" || data["summary"].([]any)[0].(map[string]any)["count"] != "2" {
			t.Fatal(data)
		}
		denied(`{items(after:"1",orderBy:{price:desc}){id}}`)
		denyFilter = true
		denied(`{items(orderBy:{price:desc}){id}}`)
		denied(`{items(where:{price:{gte:1}}){countRows}}`)
		denyFilter = false
		set := `mutation {setItemLabels(id:"1",ids:["2","2"])}`
		if r := query(set); r["setItemLabels"] != 1 {
			t.Fatal(r)
		}
		query(set)
		denied(`mutation {setItemLabels(id:"1",ids:["3"])}`)
		denied(`mutation {setItemLabels(id:"3",ids:[])}`)
		denied(`mutation {clear:setItemLabels(id:"1",ids:[]) fail:setItemLabels(id:"1",ids:["3"])}`)
		denyDelete = true
		denied(`mutation {setItemLabels(id:"1",ids:[])}`)
		denyDelete = false
		get := func() []any {
			return query(`{items(id:"1"){labels{id}}}`)["items"].([]any)[0].(map[string]any)["labels"].([]any)
		}
		if r := get(); len(r) != 1 || r[0].(map[string]any)["id"] != "2" {
			t.Fatal(r)
		}
		query(`mutation {setItemLabels(id:"1",ids:[])}`)
		if r := get(); len(r) != 0 {
			t.Fatal(r)
		}
		// Concurrent full replacements of the same source must never produce a union.
		start := make(chan struct{})
		results := make(chan bool, 2)
		for _, doc := range []string{set, `mutation {setItemLabels(id:"1",ids:["1"])}`} {
			go func() { <-start; results <- len(e.Execute(ctx, doc, "", nil).Errors) == 0 }()
		}
		close(start)
		first, second := <-results, <-results
		if !first && !second {
			t.Fatal("neither replacement committed")
		}
		if r := get(); len(r) != 1 {
			t.Fatalf("interleaved replacements: %v", r)
		}

	})
}
