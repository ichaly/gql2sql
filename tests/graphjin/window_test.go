package graphjintest

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
	"github.com/gql-go/graphql/language/printer"
)

func windowRoot(t *testing.T, query string) (*ast.Document, *ast.Field) {
	t.Helper()
	doc, err := parser.Parse(parser.ParseParams{Source: query})
	if err != nil {
		t.Fatal(err)
	}
	return doc, doc.Definitions[0].(*ast.OperationDefinition).SelectionSet.Selections[0].(*ast.Field)
}

// Translate only the pinned compiler fixture. Its user_id is owner_id in
// the webshop and its directives become named fields on the live schema.
func windowDocument(t *testing.T, source sample, fields map[string]engine.Computed, suffix string) (string, []string) {
	doc, root := windowRoot(t, source.query)
	var names []string
	grouped := suffix == "ByTime"
	if grouped {
		// The upstream parser checks grouping only. Make both the partition and
		// time axis explicit so the window spans group totals on all three engines.
		keys := ast.NewListValue(&ast.ListValue{})
		for _, name := range []string{"ownerId", "createdAt"} {
			keys.Values = append(keys.Values, ast.NewEnumValue(&ast.EnumValue{Value: name}))
		}
		root.Arguments = append(root.Arguments, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: "distinct"}), Value: keys}))
	}
	for _, selection := range root.SelectionSet.Selections {
		field := selection.(*ast.Field)
		if field.Name.Value == "user_id" {
			field.Name.Value = "ownerId"
		}
		if field.Alias != nil {
			names = append(names, field.Alias.Value)
		} else {
			names = append(names, field.Name.Value)
		}
		if len(field.Directives) == 0 {
			continue
		}
		directive := field.Directives[0]
		op := directive.Name.Value
		column := field.Name.Value
		if grouped {
			column = "sumPrice"
		}
		w := &engine.Window{Function: op}
		for _, arg := range directive.Arguments {
			switch arg.Name.Value {
			case "by":
				keys := []ast.Value{arg.Value}
				if list, ok := arg.Value.(*ast.ListValue); ok {
					keys = list.Values
				}
				for _, item := range keys {
					key := item.GetValue().(string)
					switch key {
					case "user_id":
						key = "owner_id"
					case "id":
					default:
						t.Fatal(key)
					}
					w.PartitionBy = append(w.PartitionBy, key)
				}
			case "order":
				w.OrderBy = []engine.WindowOrder{{Column: column, Descending: arg.Value.GetValue() == "desc"}}
			case "orderBy":
				for _, order := range arg.Value.(*ast.ObjectValue).Fields {
					col := order.Name.Value
					if col == "user_id" {
						col = "owner_id"
					}
					dir := order.Value.GetValue()
					if dir != "asc" && dir != "desc" {
						t.Fatal(dir)
					}
					w.OrderBy = append(w.OrderBy, engine.WindowOrder{Column: col, Descending: dir == "desc"})
				}
			case "aggregate":
				w.Function = arg.Value.GetValue().(string)
			case "rows":
				rows, err := strconv.Atoi(arg.Value.GetValue().(string))
				if err != nil || rows < 1 {
					t.Fatal(arg, err)
				}
				w.Frame = &engine.WindowFrame{Start: new(1 - rows), End: new(0)}
			default:
				t.Fatal(arg.Name.Value)
			}
		}
		name := op + "Price" + suffix
		fields[name] = engine.Computed{Window: w, Column: column, Description: printer.Print(directive).(string)}
		field.Name.Value = name
		field.Directives = nil
	}
	return printer.Print(doc).(string), names
}
func checkWindows(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	fields := map[string]engine.Computed{}
	detail, names := windowDocument(t, cases.original(t, "TestAnalytics_DialectRendering"), fields, "")
	grouped, groupNames := windowDocument(t, cases.original(t, "TestAnalytics_MixedAggregatesAndAnalytics"), fields, "ByTime")
	type example struct {
		source, suffix, sql string
		doc                 string
		fields              []string
	}
	extra := []example{
		{source: "TestAnalytics_RendersRunningOverClause", suffix: "ById", sql: "SELECT id,price,SUM(price) OVER (PARTITION BY id ORDER BY price DESC ROWS UNBOUNDED PRECEDING)"},
		{source: "TestAnalytics_RendersMovingFrame", suffix: "ById", sql: "SELECT id,AVG(price) OVER (PARTITION BY id ORDER BY created_at ROWS BETWEEN 5 PRECEDING AND CURRENT ROW)"},
		{source: "TestAnalytics_RunningDirectiveParsed", suffix: "Reverse", sql: "SELECT id,price,SUM(price) OVER (PARTITION BY owner_id ORDER BY created_at DESC,id ROWS UNBOUNDED PRECEDING)"},
		{source: "TestAnalytics_MovingDirectiveParsed", suffix: "Six", sql: "SELECT AVG(price) OVER (PARTITION BY owner_id ORDER BY created_at,id ROWS BETWEEN 5 PRECEDING AND CURRENT ROW)"},
	}
	for i, tc := range extra {
		extra[i].doc, extra[i].fields = windowDocument(t, cases.original(t, tc.source), fields, tc.suffix)
	}
	// The qcode fixture constructs these documents in loops. Restore its
	// concrete arguments without treating the templates as static samples.
	add := func(label, directive, expr string) {
		tc := example{source: label, sql: "SELECT " + expr}
		tc.doc, tc.fields = windowDocument(t, sample{query: "{products{metric:price @" + directive + "}}"}, fields, "Case"+strconv.Itoa(len(extra)))
		extra = append(extra, tc)
	}
	// MySQL text protocol rounds AVG(FLOAT(7,1)) to five decimal places.
	// Preserve the independent mean for both running and moving windows.
	const precisePrice = "CAST(price AS DECIMAL(24,12))"
	for _, fn := range []string{"sum", "avg", "count", "min", "max"} {
		column := "price"
		if fn == "avg" {
			column = precisePrice
		}
		add("TestAnalytics_AggregateChoicesAndOptionalBy/"+fn, "running(aggregate:"+fn+",order:asc)", fn+"("+column+") OVER (ORDER BY price,id ROWS UNBOUNDED PRECEDING)")
	}
	for _, tc := range []struct{ name, expr string }{
		{"previous", "LAG(price)"}, {"next", "LEAD(price)"}, {"first", "FIRST_VALUE(price)"}, {"last", "LAST_VALUE(price)"},
		{"rank", "RANK()"}, {"denseRank", "DENSE_RANK()"}, {"rowNumber", "ROW_NUMBER()"},
	} {
		args, order := "orderBy:{created_at:asc}", "created_at,id"
		label := "TestAnalytics_ValueDirectivesParsed/"
		switch tc.name {
		case "first", "last":
			order += " ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING"
		case "rank", "denseRank":
			args, order = "order:desc", "price DESC"
			fallthrough
		case "rowNumber":
			label = "TestAnalytics_RankingDirectivesParsed/"
		}
		add(label+tc.name, tc.name+`(by:"user_id",`+args+")", tc.expr+" OVER (PARTITION BY owner_id ORDER BY "+order+")")
	}
	if len(fields) != 26 {
		t.Fatal(fields)
	}
	add("orderedPeers", "rank(by:user_id,orderBy:{created_at:asc,price:desc})", "RANK() OVER (PARTITION BY owner_id ORDER BY created_at,price DESC)")
	add("runningByTimeAndPrice", "running(aggregate:sum,orderBy:{created_at:desc,price:asc})", "SUM(price) OVER (ORDER BY created_at DESC,price,id ROWS UNBOUNDED PRECEDING)")
	var restrictProducts, denyPrice bool
	api, err := engine.New(ctx, db, d, engine.Config{DefaultLimit: 100, NumericScalars: true, Resources: []engine.Resource{
		{Table: "products", Fields: []string{"id", "owner_id", "price", "created_at"}, Groups: []string{"owner_id", "created_at"}, Sums: []string{"price"}, Computed: fields, Relations: map[string]string{"owner": "owner_id"}},
		{Table: "users", Fields: []string{"id", "phone"}, Groups: []string{"phone"}, Sums: []string{"id"}, Computed: map[string]engine.Computed{
			"runningId":    {Column: "id", Description: "累计编号", Window: &engine.Window{Function: "sum", OrderBy: []engine.WindowOrder{{Column: "id"}}}},
			"runningTotal": {Column: "sumId", Description: "各组编号累计", Window: &engine.Window{Function: "sum", OrderBy: []engine.WindowOrder{{Column: "phone"}}}},
		}},
	}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if a.PublicName == "products" {
			if denyPrice && slices.Contains(a.Filters, "price") && slices.Contains(a.Fields(), "price") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			if restrictProducts {
				return engine.Grant{Match: map[string]any{"id": engine.IDSet{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}}, nil
			}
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
	for _, field := range []string{"rank", "rowNumber", "denseRank", "lagPrice", "leadPrice", "firstValuePrice", "lastValuePrice"} {
		if message := rejectDocument(t, db, api, "{products{"+field+"}}"); !strings.Contains(message, field) {
			t.Fatal(field, message)
		}
	}
	docs := compilerDocuments(t, cases, "core/internal/qcode/window_test.go", 15)
	for _, line := range []int{209, 302, 307, 312, 333, 338, 343, 348, 353, 358, 363} {
		doc := docs[line]
		if doc == "" {
			t.Fatal("missing window document", line)
		}
		doc = strings.NewReplacer("sum_price", "sumPrice", "row_number", "rowNumber").Replace(doc)
		message := rejectDocument(t, db, api, doc)
		if line == 363 {
			if !strings.Contains(message, "rowNumber") {
				t.Fatal(line, message)
			}
		} else if _, rest, ok := strings.Cut(doc, "@"); !ok || !strings.Contains(strings.ToLower(message), "directive") || !strings.Contains(message, strings.SplitN(rest, "(", 2)[0]) {
			t.Fatal(line, message)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE products SET owner_id=1+(id%4),price=(id%7)*3,created_at='2025-01-01 00:00:00'"); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE products SET created_at='2025-01-02 00:00:00' WHERE id>50"); err != nil {
		t.Fatal(err)
	}
	check := func(doc string, names []string, size int, control string) {
		t.Helper()
		query, err := schema.explicit(doc, nil)
		if err != nil {
			t.Fatal(err)
		}
		parsed, root := windowRoot(t, query)
		root.SelectionSet.Selections = append(root.SelectionSet.Selections, ast.NewField(&ast.Field{Name: ast.NewName(&ast.Name{Value: "cursor"})}))
		read := func() []any {
			t.Helper()
			text := printer.Print(parsed).(string)
			c := &queryCounter{Runner: tx}
			r := api.ExecuteOn(ctx, c, text, "", nil)
			if len(r.Errors) > 0 || c.statements != 1 {
				t.Fatal(text, r.Errors, c.statements)
			}
			return r.Data.(map[string]any)[root.Name.Value].([]any)
		}
		got := read()
		if len(got) != size {
			t.Fatal(len(got), query)
		}
		args := append(root.Arguments, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: "limit"}), Value: ast.NewIntValue(&ast.IntValue{Value: "3"})}))
		for _, tc := range []struct {
			direction string
			boundary  int
		}{{"after", 2}, {"before", 6}} {
			token := got[tc.boundary].(map[string]any)["cursor"].(string)
			root.Arguments = append(args, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: tc.direction}), Value: ast.NewStringValue(&ast.StringValue{Value: token})}))
			if page := read(); !reflect.DeepEqual(page, got[3:6]) {
				t.Fatalf("%s window page differs from rows 4–6, got %d rows", tc.direction, len(page))
			}
		}
		rows, err := tx.QueryContext(ctx, control)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		values := make([]any, len(names))
		for i := range values {
			values[i] = new(sql.NullFloat64)
		}
		for i, item := range got {
			if !rows.Next() {
				t.Fatal(i, rows.Err())
			}
			if err := rows.Scan(values...); err != nil {
				t.Fatal(err)
			}
			for j, name := range names {
				want := values[j].(*sql.NullFloat64)
				actual, ok := item.(map[string]any)[name]
				var n float64
				_, err := fmt.Sscan(fmt.Sprint(actual), &n)
				if !ok || !want.Valid && actual != nil || want.Valid && (err != nil || math.Abs(n-want.Float64) > 1e-6) {
					t.Fatalf("row %d %s: got %v want %v", i, name, actual, want)
				}
			}
		}
		if rows.Next() || rows.Err() != nil {
			t.Fatal(rows.Err())
		}
	}
	for _, tc := range extra {
		t.Log(tc.source)
		check(tc.doc, tc.fields, 100, tc.sql+" FROM products ORDER BY id")
	}
	const detailSQL = `SELECT id, ROW_NUMBER() OVER seqw, RANK() OVER pricew, DENSE_RANK() OVER pricew,
 LAG(price) OVER seqw, LEAD(price) OVER seqw, FIRST_VALUE(price) OVER entire, LAST_VALUE(price) OVER entire,
 SUM(price) OVER seqw, AVG(` + precisePrice + `) OVER trailw
 FROM products WINDOW seqw AS (PARTITION BY owner_id ORDER BY created_at,id),
 pricew AS (PARTITION BY owner_id ORDER BY price DESC),
 entire AS (PARTITION BY owner_id ORDER BY created_at,id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING),
 trailw AS (PARTITION BY owner_id ORDER BY created_at,id ROWS BETWEEN 2 PRECEDING AND CURRENT ROW) ORDER BY id`
	const groupedSQL = `WITH totals AS (SELECT owner_id,created_at,SUM(price) AS total FROM products GROUP BY owner_id,created_at)
 SELECT owner_id,total,SUM(total) OVER (PARTITION BY owner_id ORDER BY created_at) FROM totals ORDER BY owner_id,created_at`
	check(detail, names, 100, detailSQL)
	check(grouped, groupNames, 8, groupedSQL)

	// Apply both upstream spellings before grouping and before computing
	// windows. The endpoints and the OR branch must select different rows.
	if _, err := tx.ExecContext(ctx, "UPDATE products SET price=CASE id WHEN 2 THEN 10 ELSE 20 END WHERE id IN (2,3)"); err != nil {
		t.Fatal(err)
	}
	filters := compilerDocuments(t, cases, "core/internal/psql/multi_operator_filter_test.go", 14)
	filtered := func(line int, query string) string {
		_, filter := windowRoot(t, filters[line])
		doc, root := windowRoot(t, query)
		root.Arguments = append(root.Arguments, filter.Arguments...)
		return printer.Print(doc).(string)
	}
	for _, tc := range []struct {
		line, size int
		where      string
	}{
		{9, 44, "price BETWEEN 10 AND 20"},
		{15, 43, "(price>10 AND price<20) OR id=1"},
	} {
		for _, line := range []int{tc.line, tc.line + 1} {
			from := "FROM products WHERE " + tc.where
			check(filtered(line, detail), names, tc.size, strings.Replace(detailSQL, "FROM products", from, 1))
			check(filtered(line, grouped), groupNames, 8, strings.Replace(groupedSQL, "FROM products", from, 1))
		}
	}
	// Owner 1 has the two required columns on different products. Owner
	// 2 straddles the price range without any single price inside it.
	for _, stmt := range []string{
		"UPDATE users SET phone=100+id%10",
		`UPDATE products SET owner_id=CASE WHEN id<=2 THEN 1 WHEN id<=4 THEN 2 WHEN id<=20 THEN id-2 ELSE 3 END,
 price=CASE WHEN id IN (2,3) THEN 9 WHEN id=4 THEN 21 WHEN id=1 OR id>20 THEN 10 ELSE 20 END`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	const same = "id IN (SELECT owner_id FROM products WHERE price>=10 AND id>1)"
	for _, tc := range []struct {
		line, size int
		where      string
	}{
		{17, 17, "id IN (SELECT owner_id FROM products WHERE price BETWEEN 10 AND 20)"},
		{21, 17, same},
		{23, 18, same + " OR id=1"},
	} {
		for _, line := range []int{tc.line, tc.line + 1} {
			rows := filtered(line, "{users{id runningId}}")
			groups := filtered(line, "{users(distinct:[phone]){phone sumId runningTotal}}")
			for _, limited := range []bool{false, true} {
				restrictProducts = limited
				where, size, buckets := tc.where, tc.size, 10
				if limited {
					where = strings.Replace(where, "FROM products WHERE", "FROM products WHERE id<=10 AND", 1)
					size -= 10
					buckets = size
				}
				from := " FROM users WHERE " + where
				check(rows, []string{"id", "runningId"}, size, "SELECT id,SUM(id) OVER (ORDER BY id)"+from+" ORDER BY id")
				check(groups, []string{"phone", "sumId", "runningTotal"}, buckets,
					"WITH totals AS (SELECT phone,SUM(id) AS total"+from+" GROUP BY phone) SELECT phone,total,SUM(total) OVER (ORDER BY phone) FROM totals ORDER BY phone")
			}
			denyPrice = true
			for _, doc := range []string{rows, groups} {
				query, err := schema.explicit(doc, nil)
				if err != nil {
					t.Fatal(err)
				}
				if msg := rejectDocument(t, tx, api, query); msg != engine.ErrFieldDenied.Error() {
					t.Fatal(line, msg)
				}
			}
			denyPrice = false
		}
	}

}

// Keep the upstream ISO text representation: comparison of RFC3339 strings
// is distinct from converting a native timestamp into calendar buckets.
func checkDateWindows(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	const fn = "TestDateWindowMultipleOperatorsSQLite"
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "CREATE TABLE usage_events(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8) NOT NULL, occurred_at TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE usage_events"); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(ctx, `INSERT INTO usage_events VALUES
 (1,'A','2026-10-06T11:59:59Z'),(2,'A','2026-10-06T12:00:00Z'),
 (3,'A','2026-10-08T12:00:00Z'),(4,'A','2026-10-11T12:00:00Z'),
 (5,'A','2026-10-11T12:00:01Z'),(6,'B','2026-10-08T12:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE anchor_accounts(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),created_at TIMESTAMP NULL,plan VARCHAR(16))"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE anchor_accounts"); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(ctx, `INSERT INTO anchor_accounts VALUES
    (1,'A','2026-10-09 11:59:59','paid'),(2,'A','2026-10-09 12:00:00','paid'),
    (3,'A','2026-10-10 12:00:00','free'),(4,'A','2026-10-11 12:00:00','paid'),
    (5,'B','2026-12-01 12:00:00','paid')`); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d, engine.Config{DefaultLimit: 1, NumericScalars: true, Resources: []engine.Resource{
		{Table: "usage_events", Tenant: "tenant_id", Fields: []string{"id", "occurred_at"}},
		{Table: "anchor_accounts", PublicName: "accounts", Tenant: "tenant_id", Fields: []string{"id", "created_at", "plan"}, Groups: []string{"created_at"}},
	}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	var inclusive, exclusive int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*),SUM(CASE WHEN occurred_at IN ('2026-10-06T12:00:00Z','2026-10-11T12:00:00Z') THEN 0 ELSE 1 END) FROM usage_events WHERE tenant_id='A' AND occurred_at BETWEEN '2026-10-06T12:00:00Z' AND '2026-10-11T12:00:00Z'`).Scan(&inclusive, &exclusive); err != nil || inclusive != 3 || exclusive != 1 {
		t.Fatal(inclusive, exclusive, err)
	}
	seen := 0
	for _, sample := range cases.samples {
		if sample.function != fn || sample.query == "" {
			continue
		}
		var vars map[string]any
		key, field, want := "usage_events", "count_id", inclusive
		switch {
		case strings.Contains(sample.query, "$from"):
			vars = map[string]any{"from": "2026-10-06T12:00:00Z", "to": "2026-10-11T12:00:00Z"}
		case strings.Contains(sample.query, "_aggregate"):
			key, field = "usage_events_aggregate", "count"
		case strings.Contains(sample.query, "gt:"):
			want = exclusive
		}
		q, err := schema.explicit(sample.query, vars)
		if err != nil {
			t.Fatal(sample.location(), err)
		}
		checkListResult(t, db, api, sample.location(), q, vars, map[string]any{key: []map[string]int{{field: want}}})
		seen++
	}
	if seen != 4 {
		t.Fatalf("expected four upstream date windows, got %d", seen)
	}

	// Use the original evaluation query to anchor a two-day plan filter.
	const anchorCase = "TestWindowedFilterAnchorsToTheTablesOwnLatestDate"
	q, err := schema.explicit(cases.original(t, anchorCase).query, nil)
	if err != nil {
		t.Fatal(err)
	}
	counter := &queryCounter{Runner: db}
	r := api.ExecuteOn(ctx, counter, q, "", nil)
	if len(r.Errors) != 0 || counter.statements != 1 {
		t.Fatal(q, r.Errors, counter.statements)
	}
	value := r.Data.(map[string]any)["accounts"].([]any)[0].(map[string]any)["max_created_at"]
	last, err := time.Parse(time.RFC3339, fmt.Sprint(value))
	if err != nil || !last.Equal(time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)) {
		t.Fatal(value, err)
	}
	var total int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM anchor_accounts WHERE tenant_id='A' AND plan='paid' AND created_at >= '2026-10-09 12:00:00'`).Scan(&total); err != nil || total != 2 {
		t.Fatal(total, err)
	}
	checkListResult(t, db, api, anchorCase, `query($from:String!){accounts(where:{createdAt:{gte:$from},plan:{eq:"paid"}}){countRows}}`, map[string]any{"from": last.AddDate(0, 0, -2).UTC().Format(time.DateTime)}, map[string]any{"accounts": []map[string]int{{"countRows": total}}})
}

// A physical column may have a window function's name. Without a column or
// registered computation those same field names are absent from introspection.
func TestWindowColumnNames(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/qcode/window_test.go", 15, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cols := []string{"id", "rank", "row_number", "dense_rank", "lag_price", "lead_price", "first_value_price", "last_value_price"}
		public := []string{"id", "rank", "rowNumber", "denseRank", "lagPrice", "leadPrice", "firstValuePrice", "lastValuePrice"}
		doc := docs[271]
		var names, definitions []string
		for i, col := range cols {
			names = append(names, d.dialect.Quote(col))
			definitions = append(definitions, names[i]+" INTEGER")
			doc = strings.ReplaceAll(doc, col, public[i])
		}
		definitions[0] += " PRIMARY KEY"
		if _, err := db.Exec("CREATE TABLE gj_metrics(" + strings.Join(definitions, ",") + ")"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE gj_metrics")
		if _, err := db.Exec("INSERT INTO gj_metrics VALUES(1,7,3,2,42,41,40,43),(2,5,4,3,35,33,30,39)"); err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "gj_metrics", PublicName: "metrics", Fields: cols}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		want := compilerRows(t, db)("SELECT "+strings.Join(names, ",")+" FROM gj_metrics ORDER BY id", 2, public...)
		checkListResult(t, db, api, "TestAnalytics_InternalNamesDoNotShadowColumns", doc, nil, map[string]any{"metrics": want})
	})
}
