package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func BenchmarkResultColumns(b *testing.B) {
	benchmarkProducts(b, configured(), "query @columns{products(limit:50){id name}}")
}

func TestResultColumns(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE col_plans(id INTEGER PRIMARY KEY,name VARCHAR(64))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE col_plans") })
		exec(t, db, "CREATE TABLE col_accounts(id INTEGER PRIMARY KEY, plan_id INTEGER, amount INTEGER, renews_at TIMESTAMP NULL, FOREIGN KEY(plan_id) REFERENCES col_plans(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE col_accounts") })
		exec(t, db, "INSERT INTO col_plans VALUES(2,'growth')")
		exec(t, db, "INSERT INTO col_accounts VALUES(1,2,20,NULL)")
		type restricted struct{}
		api := setup(t, db, d, &engine.Config{Discovery: &engine.Discovery{}, StripTablePrefixes: []string{"col_"}, NumericScalars: true, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(restricted{}) != nil && slices.Contains(a.Fields(), "amount") {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		}})
		c := &counting{Runner: db}
		ctx := t.Context()
		const doc = `query Report($show:Boolean!) @columns{
   a:accounts{id id ref:planId hidden:amount @include(if:$show) next:renewsAt link:plan{...Label}}
   b:accounts(id:99){id}
   z:accounts{n:countRows total:sumAmount}
  } fragment Label on Plans{label:name}`
		vars := map[string]any{"show": false}
		limited := context.WithValue(ctx, restricted{}, true)
		r := api.ExecuteOn(ctx, c, doc, "", vars)
		data := success(t, r)
		want := []string{"a.id/key/", "a.link.label/text/", "a.next/time/", "a.ref/reference/", "b.id/key/", "z.n/measure/count", "z.total/measure/sum"}
		var got []string
		for _, col := range r.Extensions["columns"].([]engine.ResultColumn) {
			got = append(got, col.Path+"/"+col.Role+"/"+col.Aggregate)
			if col.Root != col.Path[:1] || col.Name == "" || (col.Path != "z.n" && col.Type == "") {
				t.Fatal(col)
			}
		}
		if !slices.Equal(got, want) || c.queries.Load() != 1 || len(data["b"].([]any)) != 0 {
			t.Fatal(got, c.queries.Load(), data)
		}
		plain := api.ExecuteOn(ctx, c, "{accounts{id}}", "", nil)
		success(t, plain)
		if len(plain.Extensions) != 0 {
			t.Fatal(plain)
		}
		visible := api.ExecuteOn(limited, c, `query @columns{accounts{id amount @skip(if:true)}}`, "", nil)
		success(t, visible)
		if cols := visible.Extensions["columns"].([]engine.ResultColumn); len(cols) != 1 || cols[0].Path != "accounts.id" {
			t.Fatal(cols)
		}
		for _, bad := range []string{`query @columns{accounts{amount}}`, `query{accounts @columns{id}}`, `mutation @columns{plans(id:2,delete:true){id}}`} {
			before := c.queries.Load()
			failed := api.ExecuteOn(limited, c, bad, "", nil)
			if len(failed.Errors) == 0 || len(failed.Extensions) > 0 || failed.Data != nil || c.queries.Load() != before {
				t.Fatal(bad, failed, c.queries.Load())
			}
		}
		vars["show"] = true
		more := api.ExecuteOn(ctx, c, doc, "", vars)
		success(t, more)
		if cols := more.Extensions["columns"].([]engine.ResultColumn); len(cols) != 8 || cols[0].Path != "a.hidden" || cols[0].Role != "measure" {
			t.Fatal(cols)
		}
		if !reflect.DeepEqual(data["z"], more.Data.(map[string]any)["z"]) {
			t.Fatal(more)
		}
	})
}
