package graphjintest

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestCompilerScopes(t *testing.T) {
	inv := checkedInventory(t)
	// Both malformed fragments occur on line 11. Keep both instead of indexing by line.
	var complete []string
	for _, op := range inv.samples {
		if op.path == "core/internal/psql/role_filter_complete_dialects_test.go" {
			complete = append(complete, op.query)
		}
	}
	if len(complete) != 4 || complete[0] == complete[1] || complete[2] != "{ id: { eq: 1 } }" {
		t.Fatal(complete)
	}
	compilerDatabases(t, inv, "core/internal/qcode/role_filter_test.go", 14, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		checkScopes(t, db, d, docs, complete)
	})
}

func checkScopes(t *testing.T, db *sql.DB, d database, docs map[int]string, complete []string) {
	ctx := t.Context()
	type row = map[string]any
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE scope_products(id INTEGER PRIMARY KEY,name VARCHAR(20),price INTEGER)")
	defer exec("DROP TABLE scope_products")
	exec("INSERT INTO scope_products VALUES(1,'x',10),(2,'y',10),(3,'z',11)")
	var scope engine.Grant
	api, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "scope_products", PublicName: "products", Fields: []string{"id", "name", "price"}, Writable: []string{"name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return scope, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		line  int
		token string
		grant engine.Grant
	}{
		{16, "no_such_column", engine.Grant{Match: row{"no_such_column": 1}}},
		{17, "no_such_table", engine.Grant{Match: row{"no_such_table": row{"id": 1}}}},
		{18, "no_such_op", engine.Grant{Match: row{"id": row{"no_such_op": 1}}}},
		{20, "and", engine.Grant{Match: row{"and": []any{}}}},
		{22, "id", engine.Grant{Match: row{"id": row{}}}},
		{23, "or", engine.Grant{MatchAny: []row{{}, {}}}},
		{24, "and", engine.Grant{Match: row{"id": 1}, MatchAny: []row{{}}}},
		{25, "or", engine.Grant{MatchAny: []row{{"id": 1}, {}}}},
		{46, "no_such_column", engine.Grant{Match: row{"no_such_column": 1}}},
	} {
		if !strings.Contains(docs[tc.line], tc.token) {
			t.Fatal(tc.line, docs[tc.line])
		}
		scope = tc.grant
		queries := []string{docs[82]}
		if tc.line == 46 {
			queries = []string{`mutation{products(id:1,update:{name:"new"}){id}}`, `mutation{products(upsert:{id:1,name:"new"}){id}}`, `mutation{products(id:1,delete:true){id}}`}
		}
		for _, doc := range queries {
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, c, doc, "", nil)
			want := "invalid access scope"
			if tc.grant.MatchAny != nil {
				want = "empty scope alternative"
			}
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != want || c.statements != 0 {
				t.Fatal(tc.line, doc, r.Data, r.Errors, c.statements)
			}
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM scope_products WHERE (id=1 AND name='x') OR (id=2 AND name='y') OR (id=3 AND name='z')").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	control := compilerRows(t, db)
	// Policies take typed grants. Parse the original filter fragments only in
	// the public where input, and compare the valid one with the trusted grant.
	scope = engine.Grant{}
	filtered := func(filter string) string {
		return strings.Replace(complete[3], "products", "products(where:"+filter+")", 1)
	}
	for _, invalid := range complete[:2] {
		if msg := rejectDocument(t, db, api, filtered(invalid)); !strings.Contains(msg, "Syntax Error") {
			t.Fatal(invalid, msg)
		}
	}
	want := row{"products": control("SELECT id FROM scope_products WHERE id=1", 1, "id")}
	checkListResult(t, db, api, complete[2], filtered(complete[2]), nil, want)
	scope = engine.Grant{Match: row{"id": 1}}
	checkListResult(t, db, api, complete[2], complete[3], nil, want)

	for _, tc := range []struct {
		line      int
		token     string
		grant     engine.Grant
		condition string
		count     int
	}{
		{21, "or", engine.Grant{MatchAny: []row{}}, "1=0", 0},
		{26, "in", engine.Grant{Match: row{"id": engine.IDSet{}}}, "1=0", 0},
		{68, "$user_id", engine.Grant{Match: row{"id": 2}}, "id=2", 1},
		{69, "price", engine.Grant{MatchAny: []row{{"price": engine.ReadRanges{{Min: 11, Max: math.MaxInt64}}}, {"name": "x"}}}, "price>10 OR name='x'", 2},
	} {
		if !strings.Contains(docs[tc.line], tc.token) {
			t.Fatal(tc.line, docs[tc.line])
		}
		scope = tc.grant
		ids := control("SELECT id FROM scope_products WHERE "+tc.condition+" ORDER BY id", tc.count, "id")
		checkListResult(t, db, api, docs[tc.line], docs[82], nil, row{"products": ids})
	}
}
