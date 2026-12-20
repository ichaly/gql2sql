package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
	gql "github.com/gql-go/graphql"
)

// The upstream compiler compares SQL strings. Check both forms against
// independent SQL, including an owner whose two products each satisfy
// only one predicate, exact endpoints, and an unrelated OR branch.
func checkRangePairs(t *testing.T, f fixture, cases inventory) {
	ctx := t.Context()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE products SET
  price=CASE id WHEN 1 THEN 10 WHEN 2 THEN 9 WHEN 3 THEN 20 WHEN 4 THEN 15 WHEN 5 THEN 21 ELSE 0 END,
  owner_id=CASE id WHEN 2 THEN 1 WHEN 6 THEN 5 ELSE id END`); err != nil {
		t.Fatal(err)
	}
	const bound = "price BETWEEN 10 AND 20"
	const same = "id IN (SELECT owner_id FROM products WHERE price>=10 AND id>1)"
	pairs := []struct{ root, predicate, count string }{
		{"products", bound, ""},
		{"products", bound, "count_id"},
		{"products_aggregate", bound, "count"},
		{"products", "(price>10 AND price<20) OR id=1", ""},
		{"users", "id IN (SELECT owner_id FROM products WHERE " + bound + ")", ""},
		{"users", same, ""},
		{"users", same + " OR id=1", ""},
	}
	var docs []sample
	for _, op := range cases.samples {
		if op.function == "TestMultiOperatorFilterMatchesExplicitAndAcrossDialects" {
			docs = append(docs, op)
		}
	}
	if len(docs) != 2*len(pairs) {
		t.Fatal("unexpected range document count", len(docs))
	}
	for i, tc := range pairs {
		t.Run(docs[2*i].location(), func(t *testing.T) {
			table := strings.TrimSuffix(tc.root, "_aggregate")
			rows, err := tx.QueryContext(ctx, "SELECT id FROM "+table+" WHERE "+tc.predicate+" ORDER BY id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var items []map[string]int
			for rows.Next() {
				var id int
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				items = append(items, map[string]int{"id": id})
			}
			if rows.Err() != nil || len(items) == 0 {
				t.Fatal(rows.Err(), items)
			}
			if tc.count != "" {
				items = []map[string]int{{tc.count: len(items)}}
			}
			for _, op := range docs[2*i : 2*i+2] {
				vars := map[string]any{}
				if tc.count == "count_id" {
					vars["from"], vars["to"] = 10, 20
				}
				doc, err := f.schema.explicit(op.query, vars)
				if err != nil {
					t.Fatal(err)
				}
				checkListResult(t, tx, f.api, op.location(), doc, vars, map[string]any{tc.root: items})
			}
		})
	}
}

func checkRangePredicates(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	api, err := engine.New(ctx, f.db, d, engine.Config{
		NumericScalars: true,
		Resources:      []engine.Resource{{Table: "products", Name: "Product", Fields: []string{"id", "name", "price"}, Operations: []string{"list"}}},
		Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if slices.Contains(a.Filters, "price") {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	docs := compilerDocuments(t, cases, "core/internal/qcode/multi_operator_filter_test.go", 4)
	for line, reason := range map[int]string{
		60: "access denied",
		61: `In field "invented": Unknown field`,
		62: `In field "lte": Expected type`,
	} {
		if msg := rejectDocument(t, f.db, api, docs[line]); !strings.Contains(msg, reason) {
			t.Fatal(line, msg)
		}
	}
}

func checkRangeUpdate(t *testing.T, f fixture, cases inventory, nested bool) {
	ctx := t.Context()
	op := cases.original(t, "TestMultiOperatorJSONMutationFilterPaths")
	var vars map[string]any
	if err := json.Unmarshal([]byte(`{"data":{"full_name":"Updated","products":{"where":{"id":{"gte":2,"lte":4}},"name":"Updated product"}}}`), &vars); err != nil {
		t.Fatal(err)
	}
	cost := 5
	// Exercise a second list edge without changing the upstream control.
	if nested {
		cost += 2
		var comments map[string]any
		if err := json.Unmarshal([]byte(`{"where":{"and":[{"or":[{"id":{"eq":1}},{"id":{"gte":2}}]},{"not":{"id":{"eq":4}}}]},"body":"Nested review"}`), &comments); err != nil {
			t.Fatal(err)
		}
		vars["data"].(map[string]any)["products"].(map[string]any)["comments"] = comments
	}
	doc, err := f.schema.explicit(op.query, vars)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Keep product 3 with another owner, and 1 and 5 outside the bounds.
	if _, err := tx.ExecContext(ctx, "UPDATE products SET owner_id=90 WHERE id IN (1,2,4,5)"); err != nil {
		t.Fatal(err)
	}
	c := &queryCounter{Runner: tx}
	r := f.api.ExecuteOn(ctx, c, doc, "", vars)
	if len(r.Errors) > 0 || c.statements != cost {
		t.Fatal(doc, r.Errors, c.statements)
	}
	got, err := json.Marshal(r.Data)
	if v := result(got, err, json.RawMessage(`{"users":[{"id":90,"products":[{"id":1},{"id":2},{"id":4},{"id":5},{"id":90}]}]}`)); v.status != "matched" {
		t.Fatal(v, string(got))
	}
	const check = `SELECT count(*) FROM products WHERE name=CASE WHEN id IN (2,4) THEN 'Updated product' ELSE concat('Product ',id) END AND EXISTS(SELECT 1 FROM users WHERE id=90 AND full_name='Updated')`
	var n int
	if err := tx.QueryRowContext(ctx, check).Scan(&n); err != nil || n != 100 {
		t.Fatal(n, err)
	}
	if nested {
		const reviewCheck = "SELECT count(*) FROM comments WHERE (id=2 AND body='Nested review') OR (id<>2 AND body<>'Nested review')"
		if err := tx.QueryRowContext(ctx, reviewCheck).Scan(&n); err != nil || n != 100 {
			t.Fatal(n, err)
		}
	}
}

func checkBulkRejections(t *testing.T, f fixture, cases inventory) {
	want := map[string]string{
		"missing primary key":            `row 1 requires primary key "id"`,
		"missing primary key with where": `row 1 requires primary key "id"`,
		"empty list":                     "changes requires 1 to 200 rows",
		"later row leaves out a field":   `row 2 does not set "name"`,
		"later row sets an extra field":  "row 3 has additional fields",
		"row is not an object":           "row 2 is not an object",
		"nested mutation":                `Variable "$data" got invalid value`,
		"inline list":                    `Argument "update" has invalid value`,
	}
	tx, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	c := &queryCounter{Runner: tx}
	reject := func(t *testing.T, query string, data any, reason string) {
		t.Helper()
		vars := map[string]any{"data": data}
		doc, err := f.schema.explicit(query, vars)
		if err == nil {
			r := f.api.ExecuteOn(t.Context(), c, doc, "", vars)
			if r.Data != nil || len(r.Errors) == 0 || c.statements != 0 {
				t.Fatal(doc, r.Errors, c.statements)
			}
			err = r.Errors[0]
		}
		if reason == "" || !strings.Contains(err.Error(), reason) {
			t.Fatal(err, reason)
		}
	}
	for _, tc := range cases.bulkRejections {
		t.Run(tc.name, func(t *testing.T) {
			var data any
			if err := json.Unmarshal([]byte(tc.data), &data); err != nil {
				t.Fatal(err)
			}
			reject(t, tc.query, data, want[tc.name])
			delete(want, tc.name)
		})
	}
	if len(want) != 0 {
		t.Fatal("missing upstream cases", want)
	}
	op := cases.original(t, "TestBulkUpdateWithoutWhere")
	reject(t, op.query, map[string]any{"id": 1, "name": "a"}, `Variable "$data" got invalid value`)
}

// The compiler fixture checks dialect-specific JOIN text. Exercise the same
// key matching with and without a filter against all 100 real product rows.
func checkBulkUpdates(t *testing.T, f fixture, cases inventory) {
	ctx := t.Context()
	count := 0
	for _, op := range cases.samples {
		if op.function != "TestBulkUpdateJoinsRowsByPrimaryKey" && op.function != "TestBulkUpdateWithoutWhere" {
			continue
		}
		count++
		t.Run(op.location(), func(t *testing.T) {
			// The compiler's single-letter names violate all three seed schemas.
			run := func(r engine.Runner, a, b string) *gql.Result {
				vars := map[string]any{"data": []any{map[string]any{"id": 1, "name": a}, map[string]any{"id": 2, "name": b}}}
				doc, err := f.schema.explicit(op.query, vars)
				if err != nil {
					t.Fatal(err)
				}
				if r == nil {
					return f.api.Execute(ctx, doc, "", vars)
				}
				return f.api.ExecuteOn(ctx, r, doc, "", vars)
			}
			var n int
			for _, first := range []string{"a", "aa"} {
				invalid := run(nil, first, "b")
				if invalid.Data != nil || len(invalid.Errors) != 1 || invalid.Errors[0].Message != "operation failed" || invalid.Errors[0].Extensions["inputPath"] != nil {
					t.Fatal(invalid.Data, invalid.Errors)
				}
				if err := f.db.QueryRowContext(ctx, "SELECT count(*) FROM products WHERE name=concat('Product ',id)").Scan(&n); err != nil || n != 100 {
					t.Fatal(n, err)
				}
			}
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			c := &queryCounter{Runner: tx}
			res := run(c, "aa", "bb")
			if len(res.Errors) > 0 || c.statements != 3 {
				t.Fatal(res.Errors, c.statements)
			}
			data, err := json.Marshal(res.Data)
			want := json.RawMessage(`{"products":[{"id":1,"name":"aa"},{"id":2,"name":"bb"}]}`)
			if op.function == "TestBulkUpdateWithoutWhere" {
				want = json.RawMessage(`{"products":[{"id":1},{"id":2}]}`)
			}
			if v := result(data, err, want); v.status != "matched" {
				t.Fatal(v, string(data))
			}
			const check = "SELECT count(*) FROM products WHERE name=CASE id WHEN 1 THEN 'aa' WHEN 2 THEN 'bb' ELSE concat('Product ',id) END"
			if err := tx.QueryRowContext(ctx, check).Scan(&n); err != nil || n != 100 {
				t.Fatal(n, err)
			}
		})
	}
	if count != 3 {
		t.Fatal("expected three bulk update documents", count)
	}
}

// The upstream tests compare SQL spellings. Use duplicate names, a null
// price, a boundary value and an invisible tenant to check actual grouping.
func checkAggregateForms(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx, db := t.Context(), f.db
	if _, err := db.ExecContext(ctx, `CREATE TABLE metric_products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20),price INTEGER,created_at TIMESTAMP NULL)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE metric_products"); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(ctx, `INSERT INTO metric_products VALUES
 (1,'A','a',10,'2026-01-01 00:00:00'),(2,'A','a',19,'2026-01-03 00:00:00'),
 (3,'A','b',25,'2026-01-02 00:00:00'),(4,'A','c',9,'2026-02-03 00:00:00'),
 (5,'A','c',NULL,'2026-02-04 00:00:00'),(6,'A','d',3,NULL),
 (7,'B','b',999,'2026-03-04 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d, engine.Config{Refresh: time.Second, NumericScalars: true, Resources: []engine.Resource{{
		Table: "metric_products", PublicName: "products", Tenant: "tenant", Fields: []string{"id", "name", "price", "created_at"}, Groups: []string{"id", "name", "created_at"}, Sums: []string{"price"},
	}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	var count, sum, n, minPrice, maxPrice int
	var latest, allLatest string
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*),SUM(price),MAX(created_at) FROM metric_products WHERE tenant='A' AND price>=10").Scan(&count, &sum, &latest); err != nil || count != 3 || sum != 54 || !strings.HasPrefix(latest, "2026-01-03") {
		t.Fatal(err, count, sum, latest)
	}
	if err = db.QueryRowContext(ctx, "SELECT COUNT(id),MIN(price),MAX(price),MAX(created_at) FROM metric_products WHERE tenant='A'").Scan(&n, &minPrice, &maxPrice, &allLatest); err != nil || !strings.HasPrefix(allLatest, "2026-02-04") || minPrice != 3 || n != 6 || maxPrice != 25 {
		t.Fatal(err, n, maxPrice)
	}
	rows, err := db.QueryContext(ctx, "SELECT name,SUM(price),SUM(price*2) FROM metric_products WHERE tenant='A' GROUP BY name ORDER BY SUM(price) DESC,name LIMIT 3")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	var groups []row
	var best, formula row
	for rows.Next() {
		var name string
		var total, double int
		if err = rows.Scan(&name, &total, &double); err != nil {
			t.Fatal(err)
		}
		if len(groups) == 0 {
			best = row{"name": name, "sum_price": total}
			formula = row{"name": name, "revenue": double}
		}
		groups = append(groups, row{"name": name})
	}
	if err = rows.Err(); err != nil || len(groups) != 3 || best["sum_price"] != 29 {
		t.Fatal(err, groups)
	}
	// Reject partial flattening and ambiguous aliases before the database runs.
	for _, text := range []string{
		"{products_aggregate{aggregate{sum{price} max{name}}}}",
		"{products_aggregate{count sum{price @skip(if:true)}}}",
		"{products_aggregate{count sum{amount:price}}}",
		"{products{max(column:name)}}",
		"{products(order_by:{a:desc}){name a:sum(expr:price) b:avg(expr:price)}}",
	} {
		query, err := schema.explicit(text, nil)
		if err != nil {
			continue
		}
		counter := &queryCounter{Runner: db}
		if res := api.ExecuteOn(ctx, counter, query, "", nil); len(res.Errors) == 0 || counter.statements != 0 {
			t.Fatal(text, query, res.Errors, counter.statements)
		}
	}
	// Distinguish COUNT(price) from COUNT(id) and verify that the
	// implicit primary key never splits a group with duplicate names.
	grouped, err := db.QueryContext(ctx, "SELECT name,COUNT(id),COUNT(price),MAX(price),COUNT(CASE WHEN price>10 THEN id END) FROM metric_products WHERE tenant='A' GROUP BY name ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer grouped.Close()
	metrics := map[string][]row{}
	for grouped.Next() {
		var name string
		var ids, prices, maximum, above int
		if err := grouped.Scan(&name, &ids, &prices, &maximum, &above); err != nil {
			t.Fatal(err)
		}
		metrics["distinctWithAggCount"] = append(metrics["distinctWithAggCount"], row{"name": name, "count_id": ids})
		metrics["distinctWithAggMultiple"] = append(metrics["distinctWithAggMultiple"], row{"name": name, "count_id": ids, "max_price": maximum})
		metrics["aggWithoutDistinct"] = append(metrics["aggWithoutDistinct"], row{"name": name, "count_price": prices})
		if above > 0 {
			metrics["distinctWithAggAndWhere"] = append(metrics["distinctWithAggAndWhere"], row{"name": name, "count_id": above})
		}
	}
	if grouped.Err() != nil || len(metrics["distinctWithAggCount"]) != 4 || len(metrics["distinctWithAggAndWhere"]) != 2 {
		t.Fatal(grouped.Err(), metrics)
	}
	seen := 0
	for _, op := range cases.samples {
		var vars, want row
		switch op.function {
		case "distinctWithAggCount", "distinctWithAggMultiple", "distinctWithAggAndWhere", "aggWithoutDistinct":
			want = row{"products": metrics[op.function]}
		case "TestHasuraAggregateRewrite":
			vars = row{"minimum": 10}
			want = row{"stats": []row{{"count": count, "sum_price": sum, "max_price": maxPrice, "max_created_at": latest[:10] + "T00:00:00Z"}}}
		case "TestHasuraAggregateShallowRewrite":
			want = row{"products_aggregate": []row{{"count": n, "min_price": minPrice}}}
		case "TestHasuraAggregateSQLMatchesNativeGraphJin", "TestShallowHasuraAggregateSQLMatchesWrappedAndNative":
			vars = row{"minimum": 10}
			key := "count"
			if strings.Contains(op.query, "count_id") {
				key = "count_id"
			}
			want = row{"products_aggregate": []row{{key: count, "sum_price": sum, "max_created_at": latest[:10] + "T00:00:00Z"}}}
		case "TestColumnArgAggregateSQLMatchesNative":
			want = row{"products": []row{{"count_id": n, "max_price": maxPrice}}}
		case "TestOrderByAggregateSQLKeepsGroupBy", "TestOrderByAggregateKeepsGrouping":
			want = row{"products": []row{best}}
		case "TestOrderByAliasAggregateSQL":
			want = row{"products": []row{formula}}
		case "TestOrderByAggregatePromotesGrouping":
			want = row{"products": compilerRows(t, db)("SELECT name FROM metric_products WHERE tenant='A' GROUP BY name ORDER BY SUM(price) DESC,name LIMIT 5", 4, "name")}
		case "TestOrderByPlainColumnStillProjected":
			want = row{"products": compilerRows(t, db)("SELECT name FROM metric_products WHERE tenant='A' ORDER BY price DESC,id LIMIT 3", 3, "name")}
		case "TestOrderByAggregateWithoutSelectionSQL":
			want = row{"products": groups}
		default:
			continue
		}
		t.Run(op.location(), func(t *testing.T) {
			query, err := schema.explicit(op.query, vars)
			if err != nil {
				t.Fatal(err)
			}
			checkListResult(t, db, api, op.location(), query, vars, want)
		})
		seen++
	}
	if seen != 19 {
		t.Fatal(seen)
	}
	checkAggregateContracts(t, fixture{db, api, schema}, d, cases, n, allLatest[:10]+"T00:00:00Z")
	// Exercise both branches, including SQL NULL and the exact threshold.
	if _, err := db.ExecContext(ctx, "UPDATE metric_products SET price=id*25 WHERE id IN (2,3)"); err != nil {
		t.Fatal(err)
	}
	sample := explicitSample(t, schema, cases, "TestExprCase")
	prices, err := db.QueryContext(ctx, "SELECT id,COALESCE(SUM(CASE WHEN price>50 THEN price END),0) FROM metric_products WHERE tenant='A' GROUP BY id ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer prices.Close()
	var expected []row
	for prices.Next() {
		var id, amount int
		if err := prices.Scan(&id, &amount); err != nil {
			t.Fatal(err)
		}
		expected = append(expected, row{"id": id, "big_ticket": amount})
	}
	if prices.Err() != nil || len(expected) != 6 || expected[2]["big_ticket"] != 75 {
		t.Fatal(prices.Err(), expected)
	}
	checkListResult(t, db, api, sample.location(), sample.query, sample.vars, row{"products": expected})
}

// The upstream compiler uses user_id, while the integration fixture uses
// owner_id. Keep the source documents unchanged on a separate small dataset.
func checkColumnReferences(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx, db := t.Context(), f.db
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE ref_users(id INTEGER PRIMARY KEY,email VARCHAR(80))")
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE ref_users"); err != nil {
			t.Error(err)
		}
	})
	exec("CREATE TABLE ref_products(id INTEGER PRIMARY KEY,user_id INTEGER,price INTEGER,name VARCHAR(10),FOREIGN KEY(user_id) REFERENCES ref_users(id))")
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE ref_products"); err != nil {
			t.Error(err)
		}
	})
	exec("INSERT INTO ref_users VALUES(1,'user1@example.org'),(2,'a+b@example.org'),(3,NULL),(4,'plain')")
	exec("INSERT INTO ref_products VALUES(1,1,10,'a'),(2,2,1,'b'),(3,NULL,2,'c'),(4,2,NULL,'d')")
	api, err := engine.New(ctx, db, d, engine.Config{NumericScalars: true, Resources: []engine.Resource{
		{Table: "ref_users", PublicName: "users", Fields: []string{"id", "email"}},
		{Table: "ref_products", PublicName: "products", Fields: []string{"id", "user_id", "price", "name"}, Relations: map[string]string{"user": "user_id"}},
	}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	seen, lists := 0, 0
	for _, op := range cases.samples {
		var vars map[string]any
		var table, condition string
		switch {
		case op.function == "TestInVariableRendersTextAndNumberColumns":
			lists++
			table = "users"
			values := []any{1, 4}
			condition = "id IN (1,4)"
			if strings.Contains(op.query, "email:") {
				values = []any{"a+b@example.org", "plain"}
				condition = "email IN ('a+b@example.org','plain')"
			}
			if strings.Contains(op.query, "nin:") {
				condition = "NOT (" + condition + ")"
			}
			vars = map[string]any{"v": values}
		case op.path == "core/internal/psql/colref_test.go" || op.function == "TestColRefOperand_AllSQLDialects":
			seen++
			table, condition = "products", "price<id"
			if strings.Contains(op.query, "users.id") {
				condition = "user_id=(SELECT u.id FROM ref_users u WHERE u.id=p.user_id)"
			}
		default:
			continue
		}
		t.Run(op.location(), func(t *testing.T) {
			q, err := schema.explicit(op.query, vars)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(op.function, "_Rejected") {
				c := &queryCounter{Runner: db}
				if r := api.ExecuteOn(ctx, c, q, "", nil); len(r.Errors) == 0 || c.statements != 0 {
					t.Fatal(q, r.Errors, c.statements)
				}
				return
			}
			var id int
			var name string
			columns, dest := "id", []any{&id}
			if strings.Contains(op.query, "name") {
				columns += ",name"
				dest = append(dest, &name)
			}
			rows, err := db.QueryContext(ctx, "SELECT "+columns+" FROM ref_"+table+" p WHERE "+condition+" ORDER BY id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var expected []map[string]any
			for rows.Next() {
				if err := rows.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				row := map[string]any{"id": id}
				if len(dest) > 1 {
					row["name"] = name
				}
				expected = append(expected, row)
			}
			if rows.Err() != nil || len(expected) == 0 {
				t.Fatal(rows.Err(), expected)
			}
			checkListResult(t, db, api, op.location(), q, vars, map[string]any{table: expected})
		})
	}
	if seen != 9 || lists != 4 {
		t.Fatal(seen, lists)
	}
}

// Expand both queryshape templates with the four upstream operations.
// An alias which resembles a statistic must still return individual rows.
func checkStatistics(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx, db := t.Context(), f.db
	if _, ok := d.(sqlite.Dialect); ok {
		var err error
		db, err = sql.Open(extended.Driver, ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		d = extended.Dialect{}
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE measurements(id INTEGER PRIMARY KEY,sample_value INTEGER)"); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(ctx, "DROP TABLE measurements")
	if _, err := db.ExecContext(ctx, "INSERT INTO measurements VALUES(1,2),(2,4),(3,NULL)"); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "measurements", Fields: []string{"id", "sample_value"}, Sums: []string{"sample_value"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	seen := 0
	for _, op := range cases.samples {
		if op.function != "TestStatisticalAggregateSelections" && op.function != "TestStatisticalAggregateNamesInAliasesAreNotSelections" {
			continue
		}
		check := func(text string, want []row) {
			t.Helper()
			q, err := schema.explicit(text, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkListResult(t, db, api, op.location(), q, nil, row{"measurements": want})
			seen++
		}
		if op.function == "TestStatisticalAggregateNamesInAliasesAreNotSelections" {
			const key = "stddev_pop_sample_value"
			check(op.query, []row{{key: 2}, {key: 4}, {key: nil}})
			continue
		}
		for _, fn := range []string{"stddev_pop", "stddev_samp", "var_pop", "var_samp"} {
			var value any
			if _, ok := d.(extended.Dialect); ok {
				// The two non-null values 2 and 4 have mean 3 and squared deviations 1 and 1.
				value = map[string]float64{"var_pop": 1, "var_samp": 2, "stddev_pop": 1, "stddev_samp": math.Sqrt2}[fn]
			} else {
				var text string
				if err := db.QueryRowContext(ctx, "SELECT "+fn+"(sample_value) FROM measurements").Scan(&text); err != nil {
					t.Fatal(err)
				}
				value = json.Number(text)
			}
			key := fn
			if strings.Contains(op.query, "%s_sample_value") {
				key += "_sample_value"
			}
			check(strings.Replace(op.query, "%s", fn, 1), []row{{key: value}})
		}
	}
	if seen != 9 {
		t.Fatal(seen)
	}
}

func checkAggregatePath(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx, db := t.Context(), f.db
	tables := []engine.Resource{
		{Table: "metric_users", PublicName: "users", Fields: []string{"id"}, Sums: []string{"id"}},
		{Table: "metric_customers", PublicName: "customers", Fields: []string{"id", "user_id"}, Sums: []string{"user_id"}, Relations: map[string]string{"user": "user_id"}},
		{Table: "metric_products", PublicName: "products", Fields: []string{"id", "price", "parent_id"}, Sums: []string{"price"}, Groups: []string{"id"}, Relations: map[string]string{"parent": "parent_id"}},
		{Table: "metric_purchases", PublicName: "purchases", Fields: []string{"id", "customer_id", "product_id", "quantity"}, Sums: []string{"quantity"}, Groups: []string{"id"}, Relations: map[string]string{"customer": "customer_id", "product": "product_id"}},
	}
	for i, spec := range []struct{ columns, data string }{
		{"", "(7),(9)"},
		{", user_id INTEGER,FOREIGN KEY(user_id) REFERENCES metric_users(id)", "(2,7),(3,9),(4,NULL)"},
		{", price INTEGER,parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES metric_products(id)", "(1,10,NULL),(2,20,1),(3,30,2),(4,40,3)"},
		{", customer_id INTEGER,quantity INTEGER,product_id INTEGER,FOREIGN KEY(customer_id) REFERENCES metric_customers(id),FOREIGN KEY(product_id) REFERENCES metric_products(id)", "(1,3,4,4),(2,2,3,3),(3,4,8,4),(4,NULL,7,NULL)"},
	} {
		table := tables[i].Table
		if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY" + spec.columns + ")"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.Exec("INSERT INTO " + table + " VALUES" + spec.data); err != nil {
			t.Fatal(err)
		}
	}
	var restricted, denied, column string
	visible := map[string]engine.IDSet{"products": {1, 2, 4}, "customers": {2, 4}, "users": {9}}
	api, err := engine.New(ctx, db, d, engine.Config{NumericScalars: true, Resources: tables, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if denied == a.PublicName && slices.Contains(a.Fields(), column) {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		if restricted == a.PublicName {
			return engine.Grant{Match: map[string]any{"id": visible[restricted]}}, nil
		}
		return engine.Grant{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	multi := explicitSample(t, schema, cases, "TestExprRelColMultiHop")
	one := explicitSample(t, schema, cases, "TestExprRelCol")
	rows, err := db.QueryContext(ctx, `SELECT p.id,SUM(p.quantity*u.id),SUM(p.quantity*x.price),SUM(z.price) FROM metric_purchases p
 LEFT JOIN metric_products x ON x.id=p.product_id LEFT JOIN metric_products y ON y.id=x.parent_id LEFT JOIN metric_products z ON z.id=y.parent_id
 LEFT JOIN metric_customers c ON c.id=p.customer_id LEFT JOIN metric_users u ON u.id=c.user_id GROUP BY p.id ORDER BY p.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	var want, revenue, ancestors []row
	for rows.Next() {
		var id int
		var amount, total, price *int
		if err := rows.Scan(&id, &amount, &total, &price); err != nil {
			t.Fatal(err)
		}
		want = append(want, row{"id": id, "multi": amount})
		revenue = append(revenue, row{"id": id, "revenue": total})
		ancestors = append(ancestors, row{"id": id, "value": price})
	}
	if rows.Err() != nil || len(want) != 4 {
		t.Fatal(rows.Err(), want)
	}
	checkListResult(t, db, api, one.location(), one.query, one.vars, row{"purchases": revenue})
	// TestExprTerseDotNotation constructs both queries dynamically. Only the
	// adapter handles dotted names. The public input uses a typed relation.
	for _, operand := range []string{`"products.price"`, "products.price"} {
		doc := "{purchases(distinct:[id]){id revenue:sum(expr:{mul:[quantity," + operand + "]})}}"
		q, err := schema.explicit(doc, nil)
		if err != nil || !strings.Contains(q, "related") {
			t.Fatal(operand, q, err)
		}
		checkListResult(t, db, api, "TestExprTerseDotNotation/"+operand, q, nil, row{"purchases": revenue})
	}
	checkListResult(t, db, api, multi.location(), multi.query, multi.vars, row{"purchases": want})
	// The upstream TestExprRelColTooManyHops has no four-hop fixture.
	// A real parent chain keeps both documents valid against the same schema.
	const three = `{purchases(distinct:[id]){id value:aggregate(expr:{sum:{related:{product:{related:{parent:{related:{parent:{column:price}}}}}}}})}}`
	checkListResult(t, db, api, "three hops", three, nil, row{"purchases": ancestors})
	// Restrict each hop independently. A hidden intermediate row must stop
	// traversal even when the final row would be visible.
	for _, tc := range []struct{ table, doc, alias, expr, joins string }{
		{"products", one.query, "revenue", "p.quantity*x.price", "LEFT JOIN metric_products x ON x.id=p.product_id AND x.id IN (1,2,4)"},
		{"customers", multi.query, "multi", "p.quantity*u.id", "LEFT JOIN metric_customers c ON c.id=p.customer_id AND c.id IN (2,4) LEFT JOIN metric_users u ON u.id=c.user_id"},
		{"users", multi.query, "multi", "p.quantity*u.id", "LEFT JOIN metric_customers c ON c.id=p.customer_id LEFT JOIN metric_users u ON u.id=c.user_id AND u.id=9"},
		{"products", three, "value", "z.price", "LEFT JOIN metric_products x ON x.id=p.product_id AND x.id IN (1,2,4) LEFT JOIN metric_products y ON y.id=x.parent_id AND y.id IN (1,2,4) LEFT JOIN metric_products z ON z.id=y.parent_id AND z.id IN (1,2,4)"},
	} {
		restricted = tc.table
		rows, err := db.QueryContext(ctx, "SELECT p.id,SUM("+tc.expr+") FROM metric_purchases p "+tc.joins+" GROUP BY p.id ORDER BY p.id")
		if err != nil {
			t.Fatal(err)
		}
		var expected []row
		for rows.Next() {
			var id int
			var n *int
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			expected = append(expected, row{"id": id, tc.alias: n})
		}
		if rows.Err() != nil || len(expected) != 4 {
			t.Fatal(rows.Err(), expected)
		}
		checkListResult(t, db, api, tc.table, tc.doc, nil, row{"purchases": expected})
	}
	restricted = ""
	for _, tc := range []struct{ table, column, doc string }{{"products", "price", one.query}, {"products", "price", three}, {"users", "id", multi.query}} {
		denied, column = tc.table, tc.column
		if msg := rejectDocument(t, db, api, tc.doc); msg != engine.ErrFieldDenied.Error() {
			t.Fatal(tc.table, msg)
		}
	}
	denied = ""
	four := strings.Replace(three, "column:price", "related:{parent:{column:price}}", 1)
	if msg := rejectDocument(t, db, api, four); msg != "invalid aggregate expression" {
		t.Fatal(msg)
	}
	reverse := cases.original(t, "TestExprRelColOneToManyRejected")
	if !strings.Contains(reverse.query, "purchases.quantity") {
		t.Fatal(reverse.location())
	}
	var count, total int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*),SUM(quantity) FROM metric_purchases WHERE product_id=4").Scan(&count, &total); err != nil || count != 2 || total != 12 {
		t.Fatal(err, count, total)
	}
	checkListResult(t, db, api, reverse.location(), `{products(id:4){purchases{countRows sumQuantity}}}`, nil, row{"products": []row{{"purchases": []row{{"countRows": count, "sumQuantity": total}}}}})
	if msg := rejectDocument(t, db, api, `{products(distinct:[id]){id wrong:aggregate(expr:{sum:{related:{purchases:{column:quantity}}}})}}`); !strings.Contains(msg, "purchases") {
		t.Fatal(reverse.location(), msg)
	}
}

type compositeTable struct{ table, columns, values string }

func compositeFixture(t *testing.T, db *sql.DB, d catalog.Dialect, tables []compositeTable) *engine.Engine {
	t.Helper()
	ctx := t.Context()
	for _, spec := range tables {
		if _, err := db.ExecContext(ctx, "CREATE TABLE "+spec.table+"("+spec.columns+")"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + spec.table); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.ExecContext(ctx, "INSERT INTO "+spec.table+" VALUES"+spec.values); err != nil {
			t.Fatal(err)
		}
	}
	api, err := engine.New(ctx, db, d, engine.Config{NumericScalars: true, Discovery: &engine.Discovery{CompositeReads: true}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return api
}

// Both halves of the key repeat. Either single-column join returns extra
// matches and a partial null must never select an offering.
func checkCompositeOffering(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	api := compositeFixture(t, db, d, []compositeTable{
		{"course_offering", "term_id INTEGER,course_id INTEGER,title VARCHAR(32),PRIMARY KEY(term_id,course_id)", "(1,1,'first'),(1,2,'second'),(2,2,'third')"},
		{"enrollment", "id INTEGER PRIMARY KEY,term_id INTEGER,course_id INTEGER,FOREIGN KEY(term_id,course_id) REFERENCES course_offering(term_id,course_id)", "(1,2,2),(2,1,2),(3,1,1),(4,NULL,2),(5,1,NULL)"},
	})
	rows, err := db.QueryContext(ctx, `SELECT e.id,c.term_id,c.course_id,c.title FROM enrollment e LEFT JOIN course_offering c ON c.term_id=e.term_id AND c.course_id=e.course_id ORDER BY e.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	var want []row
	for rows.Next() {
		var id int
		var term, course *int
		var title *string
		if err := rows.Scan(&id, &term, &course, &title); err != nil {
			t.Fatal(err)
		}
		var offering row
		if title != nil {
			offering = row{"termId": term, "courseId": course, "title": *title}
		}
		want = append(want, row{"id": id, "courseOffering": offering})
	}
	if rows.Err() != nil || len(want) != 5 {
		t.Fatal(rows.Err(), want)
	}
	op := cases.original(t, "TestCompositeFK_ThroughColumn_EmitsFullJoinCondition")
	doc := strings.NewReplacer(`course_offering @through(column: "course_id")`, "courseOffering", "term_id", "termId", "course_id", "courseId").Replace(op.query)
	checkListResult(t, db, api, op.location(), doc, nil, row{"enrollment": want})
	checkListResult(t, db, api, "reverse composite", `{courseOffering(id:{termId:2,courseId:2}){title enrollment{id}}}`, nil, row{"courseOffering": []row{{"title": "third", "enrollment": []row{{"id": 1}}}}})
}

// Ambiguous wrapper forms must never turn into a partial projection. Check
// the project spelling separately when the same metric can be expressed.
func checkAggregateContracts(t *testing.T, f fixture, d catalog.Dialect, cases inventory, n int, latest string) {
	ctx, db := t.Context(), f.db
	columns := compilerDocuments(t, cases, "core/internal/qcode/column_agg_test.go", 4)
	disabled, err := engine.New(ctx, db, d, engine.Config{
		NumericScalars: true,
		Resources:      []engine.Resource{{Table: "metric_products", PublicName: "products", Tenant: "tenant", Fields: []string{"id", "price"}, Operations: []string{"list"}}},
		Policy:         func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		line                  int
		api                   *engine.Engine
		original, field, hint string
	}{
		{89, f.api, "lower", "lower", ""},
		{94, f.api, "max", "maxNope", ` Did you mean "maxPrice"?`},
		{106, disabled, "max", "maxPrice", ` Did you mean "price"?`},
	} {
		for _, tc := range []struct{ doc, field, hint string }{
			{columns[probe.line], probe.original, ""},
			{"{products{id " + probe.field + "}}", probe.field, probe.hint},
		} {
			want := fmt.Sprintf(`Cannot query field %q on type "Products".`, tc.field) + tc.hint
			if msg := rejectDocument(t, db, probe.api, tc.doc); msg != want {
				t.Fatal(probe.line, msg, want)
			}
		}
	}
	docs := compilerDocuments(t, cases, "core/internal/qcode/hasura_aggregate_test.go", 16)
	for line, hint := range map[int]string{81: "Syntax Error", 99: "tickets_aggregate", 110: "aggregate", 173: "products_aggregate", 174: "products_aggregate", 175: "products_aggregate", 176: "products_aggregate", 177: "products_aggregate", 178: "products_aggregate", 179: "products_aggregate", 180: "products_aggregate"} {
		if msg := rejectDocument(t, db, f.api, docs[line]); !strings.Contains(msg, hint) {
			t.Fatalf("%d: %s", line, msg)
		}
	}
	type row = map[string]any
	for _, tc := range []struct {
		line     int
		doc, key string
		want     any
	}{
		{174, "{products{countDistinctId}}", "countDistinctId", n},
		{176, "{products{total:countRows}}", "total", n},
		{177, "{products{latest:maxCreatedAt}}", "latest", latest},
	} {
		checkListResult(t, db, f.api, docs[tc.line], tc.doc, nil, row{"products": []row{{tc.key: tc.want}}})
	}
	checkListResult(t, db, f.api, docs[175], "{totals:products{countRows}}", nil, row{"totals": []row{{"countRows": n}}})
	if msg := rejectDocument(t, db, f.api, "{products{medianPrice}}"); !strings.Contains(msg, "medianPrice") {
		t.Fatal(msg)
	}
	if msg := rejectDocument(t, db, f.api, "{product{countRows}}"); !strings.Contains(msg, `Did you mean "products"?`) {
		t.Fatal(msg)
	}
	live, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := f.target(live, "subscription{products{countRows}}", nil, true)
	want, _ := json.Marshal(row{"products": []row{{"countRows": n}}})
	if v := result(data, err, want); v.status != "matched" {
		t.Fatal(docs[180], v, string(data), err)
	}
	// A non-null column alone is not a resource identity. Neither layout
	// qualifies, even when every current value happens to be distinct.
	for line, columns := range map[int]string{125: "nullable_value TEXT,stable_value TEXT NOT NULL", 142: "nullable_value TEXT", 158: "id INTEGER PRIMARY KEY"} {
		t.Run(docs[line], func(t *testing.T) {
			table, field := "qcode_events", "nullable_value"
			if line == 158 {
				table += "_aggregate"
				field = "id"
			}
			if _, err := db.Exec("CREATE TABLE " + table + "(" + columns + ")"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := db.Exec("DROP TABLE " + table); err != nil {
					t.Error(err)
				}
			}()
			api, err := engine.New(ctx, db, d, engine.Config{NumericScalars: true, StripTablePrefixes: []string{"qcode_"}, Resources: []engine.Resource{{Name: "Event", Table: table, Fields: []string{field}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
			if line != 158 {
				if err == nil || err.Error() != "Event: one named primary key required" {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("INSERT INTO " + table + " VALUES(7)"); err != nil {
				t.Fatal(err)
			}
			checkListResult(t, db, api, docs[line], strings.ReplaceAll(docs[line], "events_aggregate", "eventsAggregate"), nil, row{"eventsAggregate": []row{{"id": 7}}})
		})
	}
}

// One upstream format string produces 12 documents. Both FK components
// designate the same relation. Publish one field per path and direction.
func checkShipmentPaths(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	op := cases.original(t, "TestThroughColumnSharedTargetCompositeFK")
	if !strings.Contains(op.query, "@through(column: %q)") {
		t.Fatal(op.query)
	}
	db := f.db
	api := compositeFixture(t, db, d, []compositeTable{
		{"warehouses", "branch_id INTEGER,warehouse_id INTEGER,name VARCHAR(10),PRIMARY KEY(branch_id,warehouse_id)", "(1,1,'north'),(1,2,'south'),(2,1,'east')"},
		{"shipments", `id INTEGER PRIMARY KEY, branch_id INTEGER,warehouse_id INTEGER,origin_branch_id INTEGER,origin_warehouse_id INTEGER,destination_branch_id INTEGER,destination_warehouse_id INTEGER,
 FOREIGN KEY(branch_id,warehouse_id) REFERENCES warehouses(branch_id,warehouse_id),
 FOREIGN KEY(origin_branch_id,origin_warehouse_id) REFERENCES warehouses(branch_id,warehouse_id),
 FOREIGN KEY(destination_branch_id,destination_warehouse_id) REFERENCES warehouses(branch_id,warehouse_id)`, "(1,1,1,1,2,2,1),(2,1,2,2,1,1,1),(3,1,1,NULL,2,2,NULL)"},
	})
	type row = map[string]any
	for _, path := range []struct{ prefix, field string }{
		{"", "BranchIdWarehouseId"}, {"origin_", "OriginBranchIdOriginWarehouseId"}, {"destination_", "DestinationBranchIdDestinationWarehouseId"},
	} {
		forward := "warehousesBy" + path.field
		reverse := "shipmentsByWarehousesBy" + path.field
		var shipments, warehouses []row
		join := "s." + path.prefix + "branch_id=w.branch_id AND s." + path.prefix + "warehouse_id=w.warehouse_id"
		rows, err := db.Query("SELECT s.id,w.name FROM shipments s LEFT JOIN warehouses w ON " + join + " ORDER BY s.id")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id int
			var name *string
			if err := rows.Scan(&id, &name); err != nil {
				t.Fatal(err)
			}
			var target row
			if name != nil {
				target = row{"name": *name}
			}
			shipments = append(shipments, row{"id": id, forward: target})
		}
		if rows.Err() != nil || len(shipments) != 3 {
			t.Fatal(rows.Err(), shipments)
		}
		rows, err = db.Query("SELECT w.name,s.id FROM warehouses w LEFT JOIN shipments s ON " + join + " ORDER BY w.branch_id,w.warehouse_id,s.id")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name string
			var id *int
			if err := rows.Scan(&name, &id); err != nil {
				t.Fatal(err)
			}
			if len(warehouses) == 0 || warehouses[len(warehouses)-1]["name"] != name {
				warehouses = append(warehouses, row{"name": name, reverse: []row{}})
			}
			if id != nil {
				r := warehouses[len(warehouses)-1]
				r[reverse] = append(r[reverse].([]row), row{"id": *id})
			}
		}
		if rows.Err() != nil || len(warehouses) != 3 {
			t.Fatal(rows.Err(), warehouses)
		}
		checkListResult(t, db, api, op.location(), fmt.Sprintf("{shipments{id %s{name}} warehouses{name %s{id}}}", forward, reverse), nil, row{"shipments": shipments, "warehouses": warehouses})
	}
}
