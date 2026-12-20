package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestCompilerExpressions(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/qcode/expr_test.go", 16, checkExpressions)
}

func checkExpressions(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	ctx := t.Context()
	type row = map[string]any
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE expr_products(id INTEGER PRIMARY KEY,user_id INTEGER,price INTEGER,description VARCHAR(30))")
	t.Cleanup(func() { exec("DROP TABLE expr_products") })
	exec("INSERT INTO expr_products VALUES(1,2,11,'a'),(2,1,5,'b'),(3,2,19,'c')")
	cfg := engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "expr_products", PublicName: "products", Fields: []string{"id", "price", "user_id", "description"}, Groups: []string{"id", "user_id"}, Sums: []string{"price"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	api, err := engine.New(ctx, db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	translate := func(doc string) string {
		t.Helper()
		q, err := schema.explicit(doc, nil)
		if err != nil {
			t.Fatal(doc, err)
		}
		return q
	}
	control := compilerRows(t, db)
	check := func(line int, want []row) {
		t.Helper()
		checkListResult(t, db, api, docs[line], translate(docs[line]), nil, row{"products": want})
	}
	doubled := control("SELECT id,SUM(price*2) FROM expr_products GROUP BY id ORDER BY id", 3, "id", "doubled")
	for _, line := range []int{20, 63, 90} {
		check(line, doubled)
	}
	check(173, control("SELECT id,SUM(price) FROM expr_products GROUP BY id ORDER BY id", 3, "id", "sum_price"))
	check(416, control("SELECT id,SUM(price*2) FROM expr_products GROUP BY id ORDER BY SUM(price*2) DESC", 3, "id", "doubled"))
	check(621, control("SELECT user_id,SUM(price) FROM expr_products GROUP BY user_id ORDER BY user_id", 2, "user_id", "sum_price"))
	totals := func() []row {
		return control("SELECT COUNT(id),SUM(price) FROM expr_products", 1, "count_id", "sum_price")
	}
	check(549, totals())
	for line, field := range map[int]string{235: "description", 448: "nonexistent"} {
		if msg := rejectDocument(t, db, api, translate(docs[line])); !strings.Contains(msg, field) {
			t.Fatal(line, msg)
		}
	}
	// The original numeric-only allowlist above stays unchanged. Publish the
	// text group explicitly to verify the cast and string-literal translation.
	attr := cfg
	attr.Resources = append([]engine.Resource(nil), cfg.Resources...)
	attr.Resources[0].Groups = []string{"id", "user_id", "description"}
	textAPI, err := engine.New(ctx, db, d.dialect, attr)
	if err != nil {
		t.Fatal(err)
	}
	textSchema, err := discover(ctx, textAPI)
	if err != nil {
		t.Fatal(err)
	}
	const sample = `{products{n:count(expr:{nullif:[{cast:{as:"text",expr:{col:"description"}}},{str:"b"}]})}}`
	translated, err := textSchema.explicit(sample, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkListResult(t, db, textAPI, sample, translated, nil, row{"products": control("SELECT COUNT(NULLIF(description,'b')) FROM expr_products", 1, "n")})
	const variables = `query Scalars($scale:Float!,$skip:String!,$flag:Boolean!){products{
		total:sum(expr:{mul:[price,$scale]})
		present:count(expr:{nullif:[description,{var:"skip"}]})
		selected:count(expr:{case:{arms:[{when:{price:{gt:10}},then:{nullif:[{var:$flag},false]}}]}})
		adjusted:formula(expr:{add:[{sum:price},{var:scale}]})
	}}`
	args := row{"scale": 2.0, "skip": "b", "flag": true}
	q, err := textSchema.explicit(variables, args)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []bool{true, false} {
		args["flag"] = flag
		selected := "NULL"
		if flag {
			selected = "CASE WHEN price>10 THEN 1 END"
		}
		checkListResult(t, db, textAPI, variables, q, args, row{"products": control("SELECT SUM(price*2),COUNT(NULLIF(description,'b')),COUNT("+selected+"),SUM(price)+2 FROM expr_products", 1, "total", "present", "selected", "adjusted")})
	}
	// The upstream loop starts with the column leaf captured by the inventory.
	value := docs[521]
	for depth := 1; depth <= 30; depth++ {
		value = "{ mul: [" + value + ", { num: 1 }] }"
		if depth != 13 && depth != 30 {
			continue
		}
		deep := translate("{products(distinct:[id]){id deep:sum(expr:" + value + ")}}")
		want := "invalid aggregate expression"
		if depth == 30 {
			want = "document nesting exceeds 64"
		}
		if msg := rejectDocument(t, db, api, deep); msg != want {
			t.Fatal(depth, msg)
		}
	}
	revision := "1"
	cfg.Revision = func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return revision, nil }
	cached, err := engine.New(ctx, db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	q = translate(docs[583])
	verify := func(expected []row) {
		t.Helper()
		r := cached.Execute(ctx, q, "", nil)
		got, err := json.Marshal(r.Data)
		want, _ := json.Marshal(row{"products": expected})
		if len(r.Errors) != 0 || result(got, err, want).status != "matched" {
			t.Fatal(q, r.Errors, string(got), string(want))
		}
	}
	first := totals()
	verify(first)
	exec("INSERT INTO expr_products VALUES(4,2,7,'d')")
	verify(first)
	revision = "2"
	verify(totals())
}
