package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestKeySet(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		collation := ""
		switch d.(type) {
		case sqlite.Dialect:
			collation = " COLLATE NOCASE"
		case mysql.Dialect:
			collation = " CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci"
		}
		exec(t, db, "CREATE TABLE records(id INTEGER PRIMARY KEY,tenant VARCHAR(4),old_value VARCHAR(25)"+collation+")")
		t.Cleanup(func() { exec(t, db, "DROP TABLE records") })
		exec(t, db, "INSERT INTO records VALUES(1,'A','Old'),(2,'A','second'),(3,'A',NULL),(4,'B','hidden'),(5,'A','fifth')")
		type denied struct{}
		api := setup(t, db, d, &engine.Config{Resources: []engine.Resource{{Table: "records", Tenant: "tenant", Fields: []string{"id", "old_value"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(denied{}) != nil && slices.Contains(a.Filters, "old_value") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const group = `or:[{oldValue:{eq:"old"},id:{eq:1}},{id:{eq:2},oldValue:{eq:"second"}},{id:{eq:3},oldValue:{eq:"third"}},{id:{eq:4},oldValue:{eq:"hidden"}}]`
		const shared = `or:[{oldValue:{eq:"second"},id:{eq:3}},{id:{eq:2},oldValue:{eq:"second"}},{id:{eq:4},oldValue:{eq:"second"}}]`
		const sharedSQL = "(id IN (3,2,4) AND old_value='second')"
		const control = "(id=1 AND old_value='old' OR id=2 AND old_value='second' OR id=3 AND old_value='third' OR id=4 AND old_value='hidden')"
		for _, tc := range []struct {
			input, sql string
			set        bool
		}{
			{group, control, true},
			{shared, sharedSQL, true},
			{"not:{" + shared + "}", "NOT " + sharedSQL, true},
			{"and:[{id:{gt:1}},{" + shared + "},{id:{lt:4}}]", "id>1 AND " + sharedSQL + " AND id<4", true},
			{"not:{" + group + "}", "NOT " + control, true},
			{"and:[{id:{gt:1}},{" + group + "}]", "id>1 AND " + control, true},
			{`or:[{id:{eq:2}},{id:{eq:3}},{id:{eq:2}}]`, "id=2 OR id=3", true},
			{`or:[{id:{eq:2},oldValue:{eq:"second"}},{id:{eq:3},oldValue:{eq:null}}]`, "id=2 AND old_value='second' OR id=3 AND old_value IS NULL", false},
			{`or:[{id:{eq:2},oldValue:{eq:"second"}},{id:{eq:3},oldValue:{isNull:true}}]`, "id=2 AND old_value='second' OR id=3 AND old_value IS NULL", false},
			{`or:[{id:{eq:1}},{id:{gte:3}}]`, "id=1 OR id>=3", false},
			{`or:[{id:{eq:1}},{oldValue:{eq:"fifth"}}]`, "id=1 OR old_value='fifth'", false},
		} {
			expected := orderedKeys(t, db, "SELECT id FROM records WHERE tenant='A' AND ("+tc.sql+") ORDER BY id")
			doc := "{records(where:{" + tc.input + "},orderBy:{id:asc}){id}}"
			trace := &recordQuery{Runner: db}
			data := success(t, api.ExecuteOn(ctx, trace, doc, "", nil))
			got, _ := json.Marshal(data["records"])
			if string(got) != string(expected) || strings.Contains(trace.query, " IN (") != tc.set || strings.Contains(trace.query, "second") {
				t.Fatal(tc.input, string(got), string(expected), trace.query)
			}
			if strings.Contains(tc.input, shared) && (strings.Contains(trace.query, " IN ((") || strings.Count(fmt.Sprint(trace.args), "second") != 1) {
				t.Fatal(trace.query, trace.args)
			}
			if tc.input == group || tc.input == shared {
				trace.query = ""
				if r := api.ExecuteOn(context.WithValue(ctx, denied{}, true), trace, doc, "", nil); len(r.Errors) != 1 || trace.query != "" {
					t.Fatal(r.Errors, trace.query)
				}
			}
		}
	})
}

func orderedKeys(t *testing.T, db *sql.DB, query string) []byte {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	want := []map[string]string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		want = append(want, map[string]string{"id": id})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(want)
	return data
}

func jsonKeyConfig() engine.Config {
	keys := map[string]engine.JSONKey{"weight_grams": {Type: gql.Int}, "active": {Type: gql.Boolean}}
	return engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "records", JSONKeys: map[string]map[string]engine.JSONKey{"attrs": keys}}}}}
}

func TestJSONKeySet(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		kind := "JSON"
		if _, ok := d.(postgres.Dialect); ok {
			kind = "JSONB"
		}
		exec(t, db, "CREATE TABLE records(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),attrs "+kind+", grams INTEGER,enabled INTEGER)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE records") })
		exec(t, db, `INSERT INTO records VALUES(1,'A','{"weight_grams":0,"active":false}',0,0),(2,'A','{"weight_grams":5,"active":true}',5,1),(3,'A','{"weight_grams":null,"active":true}',NULL,1),(4,'A','{"active":false}',NULL,0),(5,'B','{"weight_grams":0,"active":false}',0,0)`)
		type denied struct{}
		cfg := jsonKeyConfig()
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if col, ok := ctx.Value(denied{}).(string); ok && slices.Contains(a.Filters, col) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return policy(ctx, a)
		}
		api := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const group = `or:[{id:{eq:1},attrs:{active:{eq:false},weightGrams:{eq:0}}},{id:{eq:2},attrs:{weightGrams:{eq:6},active:{eq:true}}},{id:{eq:3},attrs:{weightGrams:{eq:3},active:{eq:true}}},{id:{eq:5},attrs:{weightGrams:{eq:0},active:{eq:false}}}]`
		const shared = `or:[{id:{eq:1},attrs:{active:{eq:false},weightGrams:{eq:0}}},{attrs:{weightGrams:{eq:0},active:{eq:false}},id:{eq:3}},{id:{eq:5},attrs:{active:{eq:false},weightGrams:{eq:0}}}]`
		const sharedSQL = "(id IN (1,3,5) AND grams=0 AND enabled=0)"
		const control = "(id=1 AND grams=0 AND enabled=0 OR id=2 AND grams=6 AND enabled=1 OR id=3 AND grams=3 AND enabled=1 OR id=5 AND grams=0 AND enabled=0)"
		for _, tc := range []struct {
			filter, sql string
			set         bool
		}{
			{shared, sharedSQL, false},
			{"not:{" + shared + "}", "NOT " + sharedSQL, false},
			{"and:[{id:{gt:0}},{" + shared + "},{id:{lt:4}}]", "id>0 AND " + sharedSQL + " AND id<4", false},
			{group, control, true},
			{"not:{" + group + "}", "NOT " + control, true},
			{"and:[{id:{gt:0}},{" + group + "}]", "id>0 AND " + control, true},
			{`or:[{id:{eq:1},attrs:{active:{eq:false}}},{id:{eq:2},attrs:{weightGrams:{eq:5}}}]`, "id=1 AND enabled=0 OR id=2 AND grams=5", false},
			{`or:[{id:{eq:1},attrs:{active:{eq:false}}},{id:{eq:3},attrs:{active:{eq:true},weightGrams:{isNull:true}}}]`, "id=1 AND enabled=0 OR id=3 AND enabled=1 AND grams IS NULL", false},
		} {
			doc := "{records(where:{" + tc.filter + "},orderBy:{id:asc}){id}}"
			r := &recordQuery{Runner: db}
			got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, r, doc, "", nil))["records"])
			expected := orderedKeys(t, db, "SELECT id FROM records WHERE tenant_id='A' AND ("+tc.sql+") ORDER BY id")
			if string(got) != string(expected) || strings.Contains(r.query, " IN ((") != tc.set {
				t.Fatal(tc.filter, string(got), string(expected), r.query)
			}
			if tc.filter == shared && (!strings.Contains(r.query, " IN (") || len(r.args) != 7) {
				t.Fatal(r.query, r.args)
			}
			if tc.filter == group || tc.filter == shared {
				if _, mysqlDB := d.(mysql.Dialect); mysqlDB && !strings.Contains(r.query, ".`id` IN (") {
					t.Fatal("missing primary key range", r.query)
				}
				for _, col := range []string{"attrs", "attrs.active", "attrs.weight_grams"} {
					r.query = ""
					if res := api.ExecuteOn(context.WithValue(ctx, denied{}, col), r, doc, "", nil); len(res.Errors) == 0 || r.query != "" {
						t.Fatal(col, res)
					}
				}
			}
		}
		const ranked = `{records(orderBy:[{weightGramsList:[5,0]},{id:desc}]){id}}`
		expected := orderedKeys(t, db, `SELECT id FROM records WHERE tenant_id='A' ORDER BY CASE grams WHEN 5 THEN 1 WHEN 0 THEN 2 ELSE 3 END,id DESC`)
		got, _ := json.Marshal(success(t, api.Execute(ctx, ranked, "", nil))["records"])
		if !slices.Equal(got, expected) {
			t.Fatal(string(got), string(expected))
		}
		if len(api.Execute(context.WithValue(ctx, denied{}, "attrs.weight_grams"), ranked, "", nil).Errors) == 0 {
			t.Fatal("ordered by denied member")
		}
		nested := strings.Repeat("not:{", 23) + group + strings.Repeat("}", 23)
		trace := &recordQuery{Runner: db}
		if res := api.ExecuteOn(ctx, trace, "{records(where:{"+nested+"}){id}}", "", nil); len(res.Errors) == 0 || trace.query != "" {
			t.Fatal("member depth limit bypassed", res)
		}
	})
}

func BenchmarkParentKeySet(b *testing.B) {
	benchmarkKeySet(b, "parentId", map[string]any{"eq": "7"})
}

func BenchmarkJSONKeySet(b *testing.B) {
	benchmarkKeySet(b, "attrs", map[string]any{"weightGrams": map[string]any{"eq": 0}, "active": map[string]any{"eq": false}})
}

func benchmarkKeySet(b *testing.B, field string, condition any) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE records(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),parent_id INTEGER,attrs JSON)")
	exec(b, db, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<10001) INSERT INTO records SELECT i,'A',7,'{"active":false,"weight_grams":0}' FROM n`)
	cfg := jsonKeyConfig()
	api := setup(b, db, sqlite.Dialect{}, &cfg)
	ctx := context.WithValue(b.Context(), identity{}, "A")
	for _, n := range []int{2, 50, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			filters := make([]any, n)
			for i := range n {
				filters[i] = map[string]any{"id": map[string]any{"eq": i + 1}, field: condition}
			}
			vars := map[string]any{"where": map[string]any{"or": filters}}
			const doc = `query($where:RecordsWhere!){records(where:$where,limit:2){id}}`
			r := &recordQuery{Runner: db}
			if len(success(b, api.ExecuteOn(ctx, r, doc, "", vars))["records"].([]any)) != 2 {
				b.Fatal("wrong row count")
			}
			b.ReportAllocs()
			for b.Loop() {
				success(b, api.ExecuteOn(ctx, r, doc, "", vars))
			}
			b.ReportMetric(float64(len(r.query)), "SQL-B/op")
			b.ReportMetric(float64(len(r.args)), "binds/op")
		})
	}
}

func TestListBindings(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE codes(id INTEGER PRIMARY KEY,tenant VARCHAR(4),region VARCHAR(8),code VARCHAR(32))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE codes") })
		exec(t, db, "INSERT INTO codes VALUES(1,'A','west','first'),(2,'A','west','last'),(3,'A','west',NULL),(4,'B','west','last'),(5,'A','east','last'),(6,'A','west','other')")
		api := setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "codes", Tenant: "tenant", Fields: []string{"id", "region", "code"}}}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `query Test($allow:[String!]!,$deny:[String!]!){codes(where:{and:[{region:{eq:"west"}},{code:{in:$allow,notIn:$deny}}]},orderBy:{id:asc}){id}}`
		allow := make([]any, 500)
		for i := range allow {
			allow[i] = fmt.Sprint(i)
		}
		allow[0], allow[499] = "first", "last"
		for _, tc := range []struct {
			include, exclude []any
			predicate        string
		}{
			{allow, []any{"first"}, "code='last'"},
			{allow, []any{}, "code IN ('first','last')"},
			{[]any{}, []any{"last"}, "1=0"},
		} {
			want := orderedKeys(t, db, "SELECT id FROM codes WHERE tenant='A' AND region='west' AND "+tc.predicate+" ORDER BY id")
			counter := &counting{Runner: db}
			trace := &recordQuery{Runner: counter}
			data := success(t, api.ExecuteOn(ctx, trace, doc, "Test", map[string]any{"allow": tc.include, "deny": tc.exclude}))
			got, _ := json.Marshal(data["codes"])
			if counter.queries.Load() != 1 || string(got) != string(want) || strings.Contains(trace.query, "last") {
				t.Fatal(string(got), string(want), trace.query)
			}
		}
	})
}
