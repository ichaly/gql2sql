package gql2sql_test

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
)

func TestAggregateExpression(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE rates(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),price SMALLINT,enabled SMALLINT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE rates") })
		exec(t, db, "CREATE TABLE sales(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),rate_id INTEGER,bucket VARCHAR(8),qty SMALLINT,cost SMALLINT,score SMALLINT,FOREIGN KEY(rate_id) REFERENCES rates(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE sales") })
		exec(t, db, "INSERT INTO rates VALUES(1,'A',10,1),(2,'A',99,0),(3,'B',70,1)")
		exec(t, db, "INSERT INTO sales VALUES(1,'A',1,'x',3,4,1),(2,'A',2,'y',2,3,1),(3,'A',3,'y',5,1,4),(4,'A',NULL,'x',1,NULL,NULL),(5,'B',3,'z',9,10,9)")
		type block struct{}
		type countOnly struct{}
		type allRates struct{}
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if ctx.Value(countOnly{}) != nil && a.Action != "count" {
				return g, errors.New("only global counts are allowed")
			}
			if a.Action == "list" && ctx.Value(allRates{}) == nil && slices.Contains(a.Filters, "price") {
				g.Match = map[string]any{"enabled": 1}
			}
			if a.Action == "stats" && ctx.Value(allRates{}) == nil && slices.Contains(a.Measures, "price") {
				g.Match = map[string]any{"enabled": 1}
			}
			if key, ok := ctx.Value(block{}).(string); ok && (slices.Contains(a.Measures, key) || slices.Contains(a.Reads, key) || slices.Contains(a.Filters, key)) {
				return g, errors.New("denied")
			}
			return g, err
		}}
		e := setup(t, db, d, &cfg)
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		counter := &counting{Runner: db}
		check := func(doc, want string, args map[string]any) {
			t.Helper()
			before := counter.queries.Load()
			r := e.ExecuteOn(ctx, counter, doc, "", args)
			got, _ := json.Marshal(success(t, r))
			if string(got) != want || counter.queries.Load() != before+1 {
				t.Fatalf("%s got %s in %d statements", doc, got, counter.queries.Load()-before)
			}
		}
		t.Run("shared order projection", func(t *testing.T) {
			cfg := cfg
			cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "sales", Conditional: []string{"qty"}}}}
			e := setup(t, db, d, &cfg)
			const grouped = `groups:sales(orderBy:[{sumQty:desc},{cost:ascNullsLast}],limit:2,after:$after){cost total:sumQty cursor}`
			const guarded = `items:sales(orderBy:{qty:desc}){id shown:qty(where:{id:{eq:2}})}`
			// Only the unmodified aggregate may serve as both result and sort key.
			for _, other := range []string{"", guarded} {
				doc := "query($after:ID){" + grouped + other + "}"
				vars := map[string]any{}
				for _, offset := range []int{0, 2} {
					trace := &recordQuery{Runner: counter}
					before := counter.queries.Load()
					data := success(t, e.ExecuteOn(ctx, trace, doc, "", vars))
					if counter.queries.Load() != before+1 || strings.Count(trace.query, "SUM(") != 1 {
						t.Fatalf("expected one statement and one SUM: %s", trace.query)
					}
					groups := data["groups"].([]any)
					checkWindowSQL(t, db, groups, "cost total", fmt.Sprintf("SELECT cost,SUM(qty) FROM sales WHERE tenant_id='A' GROUP BY cost ORDER BY SUM(qty) DESC, (cost IS NULL),cost LIMIT 2 OFFSET %d", offset))
					if other != "" {
						checkWindowSQL(t, db, data["items"].([]any), "id shown", "SELECT id,CASE WHEN id=2 THEN qty END FROM sales WHERE tenant_id='A' ORDER BY qty DESC,id")
					}
					vars["after"] = groups[1].(map[string]any)["cursor"].(string)
				}
			}
		})
		t.Run("operators", func(t *testing.T) {
			enum, _ := d.(catalog.ScalarCasts).ScalarCasts()
			doc := `query Formula($factor:Float!,$kind:` + enum + `!){
 sales{
  converted:aggregate(expr:{sum:{cast:{expr:{column:qty},as:$kind}}})
  twice:aggregate(expr:{cast:{as:double,expr:{sum:{column:cost}}}})
  present:aggregate(expr:{count:{nullIf:[{column:cost},{value:3}]}})
  filled:aggregate(expr:{sum:{coalesce:[{column:cost},{column:score},{value:$factor}]}})
  delta:aggregate(expr:{sum:{sub:[{column:qty},{column:cost},{value:$factor}]}})
  product:aggregate(expr:{sum:{mul:[{column:cost},{value:$factor},{column:qty}]}})
  total:aggregate(expr:{sum:{add:[{column:qty},{column:cost},{value:$factor}]}})
  share:aggregate(expr:{div:[{count:{column:cost}},{count:{column:qty}},{value:$factor}]})
  remainder:aggregate(expr:{sum:{mod:[{neg:{column:qty}},{value:4},{value:$factor}]}})
  negative:aggregate(expr:{neg:{sum:{coalesce:[{column:qty}]}}})
  visible:aggregate(expr:{sum:{coalesce:[{related:{rate:{column:price}}},{value:-1}]}})
  empty:aggregate(expr:{count:{mod:[{column:qty},{value:0}]}})
  zero:aggregate(expr:{div:[{sum:{column:qty}},{value:3},{value:0}]})
  same:aggregate(expr:{nullIf:[{sum:{column:qty}},{value:11}]})
 }
}`
			const control = `SELECT SUM(qty),SUM(cost),COUNT(NULLIF(cost,3)), SUM(COALESCE(cost,score,2)), SUM(qty-cost-2),
 SUM(cost*2*qty),SUM(qty+cost+2),COUNT(cost)*1.0/COUNT(qty)/2,SUM((-qty)%4%2),-SUM(qty),
 SUM(COALESCE(rates.price,-1)),COUNT(NULL),NULL,NULLIF(SUM(qty),11)
 FROM sales LEFT JOIN rates ON rates.id=sales.rate_id AND rates.tenant_id=sales.tenant_id AND rates.enabled=1
 WHERE sales.tenant_id='A'`
			args := map[string]any{"factor": 2.0, "kind": "integer"}
			before := counter.queries.Load()
			rows := success(t, e.ExecuteOn(ctx, counter, doc, "", args))["sales"].([]any)
			if len(rows) != 1 || len(rows[0].(map[string]any)) != 14 || counter.queries.Load() != before+1 {
				t.Fatal(rows)
			}
			checkWindowSQL(t, db, rows, "converted twice present filled delta product total share remainder negative visible empty zero same", control)
			checkSpecClient(t, e, map[string][]string{"formula": {"", "", doc, `{"factor":2,"kind":"integer"}`}}, "formula")
			check(`{sales(where:{id:{eq:999}}){n:aggregate(expr:{count:{column:cost}}) s:aggregate(expr:{sum:{neg:{column:qty}}})}}`, `{"sales":[{"n":0,"s":null}]}`, nil)
			before = counter.queries.Load()
			for _, key := range []string{"cost", "qty", "price", "score"} {
				if len(e.ExecuteOn(context.WithValue(ctx, block{}, key), counter, doc, "", args).Errors) == 0 {
					t.Fatal("forbidden formula", key)
				}
			}
			for _, op := range []string{"cast:{expr:{column:qty},as:unknown}", "coalesce:[]", "mod:[{column:qty}]", "nullIf:[{column:qty}]", "nullIf:[{column:qty},{value:1},{value:2}]", "count:{column:qty}", "neg:{sum:{column:qty}}"} {
				if len(e.ExecuteOn(ctx, counter, "{sales{aggregate(expr:{sum:{"+op+"}})}}", "", nil).Errors) == 0 {
					t.Fatal(op)
				}
			}
			if counter.queries.Load() != before {
				t.Fatal("invalid formula ran SQL")
			}
		})
		const conditional = `query Conditional($n:Int!){
 sales{
  total:aggregate(expr:{sum:{case:{arms:[
   {when:{qty:{gte:$n}},then:{mul:[{column:qty},{value:2}]}}
   {when:{bucket:{eq:"y"}},then:{column:cost}}
  ],else:{value:-1}}}})
  matched:aggregate(expr:{sum:{case:{arms:[{when:{cost:{isNull:true}},then:{value:1}}],else:{value:0}}}})
  missing:aggregate(expr:{avg:{case:{arms:[{when:{qty:{gt:100}},then:{column:qty}}]}}})
 }
}`
		var total, matched int
		if err := db.QueryRow("SELECT SUM(CASE WHEN qty>=3 THEN qty*2 WHEN bucket='y' THEN cost ELSE -1 END),COUNT(*)-COUNT(cost) FROM sales WHERE tenant_id='A'").Scan(&total, &matched); err != nil || total != 18 || matched != 1 {
			t.Fatal(err, total, matched)
		}
		params := map[string]any{"n": 3}
		check(conditional, fmt.Sprintf(`{"sales":[{"matched":%d,"missing":null,"total":%d}]}`, matched, total), params)
		beforeCase := counter.queries.Load()
		if len(e.ExecuteOn(context.WithValue(ctx, block{}, "bucket"), counter, conditional, "", params).Errors) == 0 {
			t.Fatal("case bypassed filter policy")
		}
		for _, expr := range []string{
			"case:{arms:[{when:{qty:{gt:1}},then:{value:1}}]}",
			"sum:{case:{arms:[]}}",
			"sum:{case:{arms:[{when:{},then:{value:1}}]}}",
			"sum:{case:{arms:[{when:{qty:{gt:1}},then:{sum:{column:qty}}}]}}",
		} {
			if len(e.ExecuteOn(ctx, counter, "{sales{aggregate(expr:{"+expr+"})}}", "", nil).Errors) == 0 {
				t.Fatal(expr)
			}
		}
		if counter.queries.Load() != beforeCase {
			t.Fatal("invalid case reached SQL")
		}
		var unique int
		if err := db.QueryRow("SELECT COUNT(DISTINCT bucket) FROM sales WHERE tenant_id='A'").Scan(&unique); err != nil {
			t.Fatal(err)
		}
		check(`{sales{countRows countBucket countDistinctBucket countDistinctCost}}`, fmt.Sprintf(`{"sales":[{"countBucket":"4","countDistinctBucket":"%d","countDistinctCost":"3","countRows":"4"}]}`, unique), nil)
		check(`{sales(where:{id:{lt:0}}){countDistinctBucket}}`, `{"sales":[{"countDistinctBucket":"0"}]}`, nil)
		check(`{sales(orderBy:{countDistinctCost:desc}){bucket countDistinctCost}}`, `{"sales":[{"bucket":"y","countDistinctCost":"2"},{"bucket":"x","countDistinctCost":"1"}]}`, nil)
		var sum, avg float64
		if err := db.QueryRow("SELECT SUM(DISTINCT score),AVG(DISTINCT score) FROM sales WHERE tenant_id='A'").Scan(&sum, &avg); err != nil {
			t.Fatal(err)
		}
		before := counter.queries.Load()
		values := success(t, e.ExecuteOn(ctx, counter, `{sales{sumScore sumDistinctScore avgDistinctScore}}`, "", nil))["sales"].([]any)[0].(map[string]any)
		var mean float64
		if _, err := fmt.Sscan(values["avgDistinctScore"].(string), &mean); err != nil || mean != avg || values["sumDistinctScore"] != fmt.Sprint(sum) || values["sumScore"] != "6" || counter.queries.Load() != before+1 {
			t.Fatal(values, err)
		}
		check(`{sales(where:{id:{eq:4}}){sumDistinctScore avgDistinctScore}}`, `{"sales":[{"avgDistinctScore":null,"sumDistinctScore":null}]}`, nil)
		var revenue int
		if err := db.QueryRow("SELECT SUM(s.qty*r.price) FROM sales s LEFT JOIN rates r ON r.id=s.rate_id AND r.tenant_id='A' AND r.enabled=1 WHERE s.tenant_id='A'").Scan(&revenue); err != nil {
			t.Fatal(err)
		}
		const scaled = `query($factor:Float!=2){sales{aggregate(expr:{mul:[{sum:{column:qty}},{value:$factor}]})}}`
		check(scaled, `{"sales":[{"aggregate":22}]}`, nil)
		for _, factor := range []any{float32(1.5), float64(1.5), json.Number("1.5")} {
			check(scaled, `{"sales":[{"aggregate":16.5}]}`, map[string]any{"factor": factor})
		}
		beforeInvalid := counter.queries.Load()
		for _, factor := range []any{"2", true, math.Inf(1), math.NaN(), float32(math.Inf(-1))} {
			bad := map[string]any{"factor": factor}
			if len(e.ExecuteOn(ctx, counter, scaled, "", bad).Errors) == 0 {
				t.Errorf("accepted Float %T %v", factor, factor)
			}
			expr := map[string]any{"mul": []any{map[string]any{"sum": map[string]any{"column": "qty"}}, map[string]any{"value": factor}}}
			if len(e.ExecuteOn(ctx, counter, `query($e:SalesExpression!){sales{aggregate(expr:$e)}}`, "", map[string]any{"e": expr}).Errors) == 0 {
				t.Errorf("accepted nested Float %T %v", factor, factor)
			}
		}
		if n := counter.queries.Load() - beforeInvalid; n != 0 {
			t.Fatalf("invalid Float reached SQL %d times", n)
		}
		const rel = `{sum:{mul:[{column:qty},{related:{rate:{column:price}}}]}}`
		const local = `{sum:{mul:[{column:qty},{column:cost}]}}`
		const query = `{sales{amount:aggregate(expr:` + rel + `) total:aggregate(expr:` + local + `) ratio:aggregate(expr:{div:[{sum:{column:qty}},{value:2}]}) zero:aggregate(expr:{div:[{avg:{column:qty}},{value:0}]})}}`
		check(query, fmt.Sprintf(`{"sales":[{"amount":%d,"ratio":5.5,"total":23,"zero":null}]}`, revenue), nil)
		check(`query($e:SalesExpression!){sales(distinct:[bucket],orderBy:{aggregate:desc}){bucket aggregate(expr:$e)}}`, `{"sales":[{"aggregate":14,"bucket":"y"},{"aggregate":8,"bucket":"x"}]}`, map[string]any{"e": map[string]any{"sum": map[string]any{"mul": []any{map[string]any{"column": "qty"}, map[string]any{"value": 2}}}}})
		check(`{sales(where:{id:{eq:42}}){aggregate(expr:`+local+`)}}`, `{"sales":[{"aggregate":null}]}`, nil)
		check(`{a:sales{aggregate(expr:`+rel+`)} b:sales{aggregate(expr:`+local+`)}}`, `{"a":[{"aggregate":30}],"b":[{"aggregate":23}]}`, nil)
		// The single ascending page key must reference the selected formula, even after another slot.
		check(`{a:sales(orderBy:{aggregate:asc}){countRows amount:aggregate(expr:`+rel+`)} b:sales(where:{id:{eq:42}},orderBy:{aggregate:asc}){aggregate(expr:`+local+`)}}`, fmt.Sprintf(`{"a":[{"amount":%d,"countRows":"4"}],"b":[{"aggregate":null}]}`, revenue), nil)
		check(`{rates(id:1){sales(orderBy:{aggregate:asc}){aggregate(expr:`+local+`)}}}`, `{"rates":[{"sales":[{"aggregate":12}]}]}`, nil)
		check(`{rates(id:1){sales{aggregate(expr:`+local+`)}}}`, `{"rates":[{"sales":[{"aggregate":12}]}]}`, nil)
		check(`{sales{aggregate(expr:{sub:[{max:{related:{rate:{column:price}}}},{min:{related:{rate:{column:price}}}}]})}}`, `{"sales":[{"aggregate":0}]}`, nil)
		check(`{sales(distinct:[bucket],orderBy:{aggregate:descNullsLast}){bucket x:aggregate(expr:`+rel+`)}}`, `{"sales":[{"bucket":"x","x":30},{"bucket":"y","x":null}]}`, nil)
		check(`{sales{bucket x:aggregate(expr:`+local+`)}}`, `{"sales":[{"bucket":"x","x":12},{"bucket":"y","x":11}]}`, nil)
		check(`{sales(orderBy:{rateId:ascNullsFirst}){rateId rate{id} countRows}}`, `{"sales":[{"countRows":"1","rate":null,"rateId":null},{"countRows":"1","rate":{"id":"1"},"rateId":"1"},{"countRows":"1","rate":{"id":"2"},"rateId":"2"},{"countRows":"1","rate":null,"rateId":"3"}]}`, nil)
		// Formula cursors bind normalized operands and both scopes of a related measure.
		const page = `query($c:ID){sales(after:$c,limit:1,orderBy:{aggregate:descNullsLast}){bucket amount:aggregate(expr:` + rel + `) cursor}}`
		const guarded = `{sum:{case:{arms:[{when:{rate:{price:{gt:5}}},then:{column:qty}}],else:{value:0}}}}`
		conditionalPage := strings.Replace(page, rel, guarded, 1)
		head := success(t, e.Execute(ctx, conditionalPage, "", nil))["sales"].([]any)[0].(map[string]any)
		if head["bucket"] != "x" || head["amount"] != float64(3) {
			t.Fatal(head)
		}
		after := map[string]any{"c": head["cursor"]}
		check(strings.Replace(conditionalPage, " cursor", "", 1), `{"sales":[{"amount":0,"bucket":"y"}]}`, after)
		beforeScope := counter.queries.Load()
		if len(e.ExecuteOn(context.WithValue(ctx, allRates{}, true), counter, conditionalPage, "", after).Errors) == 0 || counter.queries.Load() != beforeScope {
			t.Fatal("case cursor ignored related predicate grant")
		}
		first := success(t, e.Execute(ctx, page, "", nil))["sales"].([]any)[0].(map[string]any)
		vars := map[string]any{"c": first["cursor"]}
		next := strings.Replace(strings.Replace(page, "amount:", "next:", 1), " cursor", "", 1)
		check(next, `{"sales":[{"bucket":"y","next":null}]}`, vars)
		second := success(t, e.Execute(ctx, page, "", vars))["sales"].([]any)[0].(map[string]any)
		check(strings.Replace(next, "after:", "before:", 1), `{"sales":[{"bucket":"x","next":30}]}`, map[string]any{"c": second["cursor"]})
		const weighted = `{sum:{mul:[{column:qty},{value:2}]}}`
		weightedPage := strings.Replace(page, rel, weighted, 1)
		weightedPage = strings.Replace(weightedPage, "orderBy:{aggregate:descNullsLast}", "orderBy:[{aggregate:descNullsLast},{aggregate:asc}]", 1)
		top := success(t, e.Execute(ctx, weightedPage, "", nil))["sales"].([]any)[0].(map[string]any)
		scaledVars := map[string]any{"c": top["cursor"]}
		batch := strings.Replace(strings.Replace(next, rel, weighted, 1), "{sales(", "{all:sales{countRows} sales(", 1)
		check(batch, `{"all":[{"countRows":"4"}],"sales":[{"bucket":"x","next":8}]}`, scaledVars)
		start := counter.queries.Load()
		if r := e.ExecuteOn(ctx, counter, strings.Replace(batch, "value:2", "value:3", 1), "", scaledVars); len(r.Errors) == 0 || start != counter.queries.Load() {
			t.Fatal(r)
		}
		for _, test := range []struct {
			ctx context.Context
			doc string
		}{
			{ctx, strings.Replace(next, rel, local, 1)},
			{context.WithValue(ctx, allRates{}, true), next},
			{context.WithValue(ctx, block{}, "price"), next},
		} {
			if res := e.ExecuteOn(test.ctx, counter, test.doc, "", vars); len(res.Errors) == 0 || start != counter.queries.Load() {
				t.Fatal(res)
			}
		}
		// The join key is not selected, but still determines the group.
		const byRate = `{sales(orderBy:{rateId:ascNullsFirst}){rate{id} countRows}}`
		rows, err := db.Query("SELECT r.id,COUNT(*) FROM sales s LEFT JOIN rates r ON r.id=s.rate_id AND r.tenant_id='A' WHERE s.tenant_id='A' GROUP BY s.rate_id,r.id ORDER BY CASE WHEN s.rate_id IS NULL THEN 0 ELSE 1 END,s.rate_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var expected []map[string]any
		for rows.Next() {
			var id sql.NullInt64
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				t.Fatal(err)
			}
			row := map[string]any{"rate": nil, "countRows": fmt.Sprint(n)}
			if id.Valid {
				row["rate"] = map[string]string{"id": fmt.Sprint(id.Int64)}
			}
			expected = append(expected, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(map[string]any{"sales": expected})
		check(byRate, string(want), nil)
		restricted := cfg
		restricted.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "sales", Groups: []string{"bucket"}}}}
		narrow := setup(t, db, d, &restricted)
		beforeGroup := counter.queries.Load()
		for _, doc := range []string{byRate, `{sales{countDistinctCost}}`, `{sales{sumDistinctCost}}`, `{sales{avgDistinctCost}}`, `{sales{qty countRows}}`, `{sales(orderBy:{qty:desc}){bucket countRows}}`, `{sales(distinct:[]){bucket countRows}}`} {
			if len(narrow.ExecuteOn(ctx, counter, doc, "", nil).Errors) == 0 {
				t.Fatal("unauthorized group", doc)
			}
		}
		if len(e.ExecuteOn(context.WithValue(ctx, block{}, "rate_id"), counter, byRate, "", nil).Errors) == 0 || counter.queries.Load() != beforeGroup {
			t.Fatal("grouping bypassed authorization")
		}
		const report = `query Report($split:Boolean!){sales{...Dimension countRows}} fragment Dimension on Sales {label:bucket @include(if:$split)}`
		check(report, `{"sales":[{"countRows":"2","label":"x"},{"countRows":"2","label":"y"}]}`, map[string]any{"split": true})
		check(report, `{"sales":[{"countRows":"4"}]}`, map[string]any{"split": false})
		limited := context.WithValue(ctx, countOnly{}, true)
		success(t, e.ExecuteOn(limited, counter, report, "", map[string]any{"split": false}))
		beforeGroup = counter.queries.Load()
		if len(e.ExecuteOn(limited, counter, report, "", map[string]any{"split": true}).Errors) == 0 || counter.queries.Load() != beforeGroup {
			t.Fatal("grouped counts require stats")
		}
		for _, denied := range []context.Context{limited, context.WithValue(ctx, block{}, "cost")} {
			for _, doc := range []string{`{sales{countDistinctCost}}`, `{sales{sumDistinctCost}}`, `{sales(orderBy:{avgDistinctCost:desc}){bucket countRows}}`, `{sales(orderBy:{countDistinctCost:desc}){bucket countRows}}`} {
				if len(e.ExecuteOn(denied, counter, doc, "", nil).Errors) == 0 || counter.queries.Load() != beforeGroup {
					t.Fatal("unauthorized distinct count", doc)
				}
			}
		}
		other := context.WithValue(ctx, identity{}, "B")
		got, _ := json.Marshal(success(t, e.Execute(other, `{sales{aggregate(expr:`+rel+`)}}`, "", nil)))
		if string(got) != `{"sales":[{"aggregate":630}]}` {
			t.Fatal(string(got))
		}
		wide := "{column:qty}"
		for range 6 {
			wide = "{add:[" + wide + "," + wide + "]}"
		}
		before = counter.queries.Load()
		for _, bad := range []string{"{sum:" + wide + "}", `{column:qty}`, `{sum:{sum:{column:qty}}}`, `{value:1}`, `{sum:{column:bucket}}`, `{sum:{column:qty,value:1}}`, `{sum:{mul:[{column:qty}]}}`, `{sum:{related:{rate:{column:enabled},other:{column:price}}}}`, strings.Repeat("{add:[{value:2},", 12) + local + strings.Repeat("]}", 12)} {
			if len(e.ExecuteOn(ctx, counter, `{sales{aggregate(expr:`+bad+`)}}`, "", nil).Errors) == 0 {
				t.Fatal("accepted", bad)
			}
		}
		for _, doc := range []string{
			`{sales(orderBy:{aggregate:desc}){countRows}}`,
			`{sales(orderBy:{aggregate:asc}){a:aggregate(expr:` + local + `) b:aggregate(expr:` + rel + `)}}`,
			`{sales(distinct:[bucket]){id aggregate(expr:` + local + `)}}`,
			`{sales{aggregate(expr:{sum:{column:id}})}}`,
			`{sales{aggregate(expr:{sum:{related:{rate:{column:tenantId}}}})}}`,
		} {
			if len(e.ExecuteOn(ctx, counter, doc, "", nil).Errors) == 0 {
				t.Fatal("accepted", doc)
			}
		}
		for _, key := range []string{"price", "qty", "rate", "rate_id"} {
			if len(e.ExecuteOn(context.WithValue(ctx, block{}, key), counter, query, "", nil).Errors) == 0 {
				t.Fatal("ignored restriction", key)
			}
		}
		if counter.queries.Load() != before {
			t.Fatal("rejected expression reached database")
		}
		stream, err := e.Subscribe(ctx, `subscription{sales{aggregate(expr:`+rel+`)}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"sales":[{"aggregate":30}]}`)
		exec(t, db, "UPDATE rates SET price=12 WHERE id=1")
		frame(t, stream, `{"sales":[{"aggregate":36}]}`)
		byBucket, err := e.Subscribe(ctx, `subscription{sales{bucket countRows countDistinctCost}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, byBucket, `{"sales":[{"bucket":"x","countDistinctCost":"1","countRows":"2"},{"bucket":"y","countDistinctCost":"2","countRows":"2"}]}`)
		exec(t, db, "UPDATE sales SET bucket='y' WHERE id=1")
		frame(t, byBucket, `{"sales":[{"bucket":"x","countDistinctCost":"0","countRows":"1"},{"bucket":"y","countDistinctCost":"3","countRows":"3"}]}`)
	})
}

func benchmarkSales(b *testing.B, doc string) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE sales(id INTEGER PRIMARY KEY,tenant_id TEXT,qty INTEGER,cost INTEGER)")
	exec(b, db, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1000) INSERT INTO sales SELECT i,'A',i,2 FROM n")
	e := setup(b, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(b.Context(), identity{}, "A")
	rows, queries := benchmarkRead(b, ctx, e, db, doc, "sales", nil)
	if strings.Contains(doc, "sumQty") {
		checkWindowSQL(b, db, rows, "cost sumQty countRows", "SELECT cost,sum(qty),count(*) FROM sales WHERE tenant_id='A' GROUP BY cost")
	}
	b.ReportAllocs()
	for b.Loop() {
		success(b, e.Execute(ctx, doc, "", nil))
	}
	b.ReportMetric(float64(queries), "SQL/op")
}

func BenchmarkAggregateExpression(b *testing.B) {
	const doc = `{sales{aggregate(expr:{sum:{mul:[{column:qty},{column:cost}]}})}}`
	benchmarkSales(b, doc)
}

func BenchmarkGrouping(b *testing.B) {
	for _, tc := range []struct{ name, args string }{
		{"Inferred", ""},
		{"Explicit", "(distinct:[cost])"},
	} {
		b.Run(tc.name, func(b *testing.B) { benchmarkSales(b, `{sales`+tc.args+`{cost sumQty countRows}}`) })
	}
}

func BenchmarkColumnCount(b *testing.B) {
	for _, field := range []string{"countQty", "countDistinctQty", "countDistinctCost"} {
		b.Run(field, func(b *testing.B) { benchmarkSales(b, `{sales{`+field+`}}`) })
	}
}

func TestStatisticalAggregates(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		_, plain := d.(sqlite.Dialect)
		if plain {
			db = database(t, extended.Driver, ":memory:")
			db.SetMaxOpenConns(1)
			d = extended.Dialect{}
		}
		exec(t, db, "CREATE TABLE measurements(id INTEGER PRIMARY KEY,tenant VARCHAR(8),bucket VARCHAR(8),sample_value BIGINT,factor SMALLINT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE measurements") })
		exec(t, db, "INSERT INTO measurements VALUES(1,'A','x',1000000001,2),(2,'A','x',1000000003,4),(3,'A','x',NULL,6),(4,'A','y',1000000005,8),(5,'B','x',7,10)")
		type blocked struct{}
		cfg := &engine.Config{Resources: []engine.Resource{{Table: "measurements", Tenant: "tenant", Fields: []string{"id", "sample_value", "bucket", "factor"}, Sums: []string{"sample_value", "factor"}, Groups: []string{"bucket"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(blocked{}) != nil && slices.Contains(a.Measures, "sample_value") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api := setup(t, db, d, cfg)
		counter := &counting{Runner: db}
		const metrics = "stddevPopSampleValue stddevSampSampleValue varPopSampleValue varSampSampleValue"
		const doc = "{measurements(orderBy:{varPopSampleValue:desc}){bucket " + metrics + "}}"
		rows := success(t, api.ExecuteOn(ctx, counter, doc, "", nil))["measurements"].([]any)
		if len(rows) != 2 || counter.queries.Load() != 1 {
			t.Fatal(rows, counter.queries.Load())
		}
		var squares, sample float64
		if err := db.QueryRow(`SELECT SUM((sample_value-m)*(sample_value-m)) FROM measurements
    CROSS JOIN (SELECT AVG(sample_value) AS m FROM measurements WHERE tenant='A' AND bucket='x') means
    WHERE tenant='A' AND bucket='x'`).Scan(&squares); err != nil || squares != 2 {
			t.Fatal(err, squares)
		}
		x, y := rows[0].(map[string]any), rows[1].(map[string]any)
		if x["bucket"] != "x" || y["bucket"] != "y" {
			t.Fatal(rows)
		}
		for i, key := range strings.Fields(metrics) {
			want := []float64{math.Sqrt(squares / 2), math.Sqrt(squares), squares / 2, squares}[i]
			if _, err := fmt.Sscan(fmt.Sprint(x[key]), &sample); err != nil || math.Abs(sample-want) > 1e-9 {
				t.Fatal(key, x[key], want, err)
			}
			if i%2 == 1 {
				if y[key] != nil {
					t.Fatal(y)
				}
			} else if _, err := fmt.Sscan(fmt.Sprint(y[key]), &sample); err != nil || sample != 0 {
				t.Fatal(y)
			}
		}
		for _, id := range []string{"3", "9"} {
			values := success(t, api.ExecuteOn(ctx, counter, "{measurements(where:{id:{eq:"+id+"}}){"+metrics+"}}", "", nil))["measurements"].([]any)
			if len(values) != 1 {
				t.Fatal(values)
			}
			for _, v := range values[0].(map[string]any) {
				if v != nil {
					t.Fatal(values)
				}
			}
		}
		denied := context.WithValue(ctx, blocked{}, true)
		for _, query := range []string{doc, "{measurements(orderBy:{stddevSampSampleValue:asc}){bucket countRows}}", "{measurements{varPopBucket}}"} {
			if len(api.ExecuteOn(denied, counter, query, "", nil).Errors) == 0 || counter.queries.Load() != 3 {
				t.Fatal(query, counter.queries.Load())
			}
		}
		const formula = `query Spread($base:Float!,$scale:Float!){
 measurements(where:{bucket:{eq:"x"}}){
 spread:aggregate(expr:{stddevPop:{mul:[{sub:[{column:sampleValue},{value:$base}]},{column:factor}]}})
 sample:aggregate(expr:{varSamp:{mul:[{sub:[{column:sampleValue},{value:$base}]},{column:factor}]}})
 scaled:aggregate(expr:{varPop:{mul:[{value:$scale},{sub:[{column:sampleValue},{value:$base}]}]}})
 ratio:aggregate(expr:{div:[{stddevSamp:{column:factor}},{value:2}]})
 empty:aggregate(expr:{varPop:{div:[{column:factor},{value:0}]}})
 }}`
		vars := map[string]any{"base": 1e9, "scale": 3.0}
		for _, expr := range []string{"sum:{varSamp:{column:factor}}", "varPop:{avg:{column:factor}}"} {
			if len(api.ExecuteOn(ctx, counter, "{measurements{aggregate(expr:{"+expr+"})}}", "", nil).Errors) == 0 {
				t.Fatal(expr)
			}
		}
		if len(api.ExecuteOn(denied, counter, formula, "", vars).Errors) == 0 || counter.queries.Load() != 3 {
			t.Fatal("unexpected SQL")
		}
		result := success(t, api.ExecuteOn(ctx, counter, formula, "", vars))["measurements"].([]any)
		if len(result) != 1 || counter.queries.Load() != 4 {
			t.Fatal(result, counter.queries.Load())
		}
		got := result[0].(map[string]any)
		var delta float64
		if err := db.QueryRow(`SELECT MAX((sample_value-1000000000)*factor)-MIN((sample_value-1000000000)*factor) FROM measurements WHERE tenant='A' AND bucket='x'`).Scan(&delta); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]float64{"spread": delta / 2, "sample": delta * delta / 2, "scaled": 9, "ratio": 1} {
			if v, ok := got[name].(float64); !ok || math.Abs(v-want) > 1e-9 {
				t.Fatal(name, got, want)
			}
		}
		if got["empty"] != nil {
			t.Fatal(got)
		}
		if plain && len(setup(t, db, sqlite.Dialect{}, cfg).Execute(ctx, formula, "", vars).Errors) == 0 {
			t.Fatal("plain SQLite exposed statistical expressions")
		}
		if plain && len(setup(t, db, sqlite.Dialect{}, cfg).Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal("plain SQLite exposed statistical aggregates")
		}
	})
}

func TestAggregatePaths(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),parent_id INTEGER,amount SMALLINT,enabled SMALLINT,FOREIGN KEY(parent_id) REFERENCES nodes(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE nodes") })
		exec(t, db, "INSERT INTO nodes VALUES(1,'A',NULL,2,1),(2,'A',1,3,1),(3,'A',2,5,1),(4,'A',3,7,1),(5,'B',2,9,1),(6,'A',5,11,1),(7,'A',2,13,0),(8,'A',7,17,1)")
		type restricted struct{}
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			grant, err := policy(ctx, a)
			if slices.Contains(a.Measures, "parent") && ctx.Value(restricted{}) == "deny" && !slices.Contains(a.Measures, "id") {
				return grant, engine.ErrFieldDenied
			}
			if a.Action == "stats" && slices.Contains(a.Measures, "parent") && ctx.Value(restricted{}) != "all" {
				grant.Match = map[string]any{"enabled": 1}
			}
			return grant, err
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		ref := func(n int) string {
			s := "{column:amount}"
			for range n {
				s = "{related:{parent:" + s + "}}"
			}
			return s
		}
		var want int
		if err := db.QueryRow(`SELECT SUM(a.amount*b.amount*c.amount) FROM nodes n
  JOIN nodes a ON n.parent_id=a.id JOIN nodes b ON a.parent_id=b.id JOIN nodes c ON b.parent_id=c.id
  WHERE n.tenant_id='A' AND a.tenant_id='A' AND b.tenant_id='A' AND c.tenant_id='A'
  AND n.enabled=1 AND a.enabled=1 AND b.enabled=1`).Scan(&want); err != nil || want != 30 {
			t.Fatal(err, want)
		}
		expr := "{sum:{mul:[" + ref(1) + ",{mul:[" + ref(2) + "," + ref(3) + "]}]}}"
		doc := "{nodes{total:aggregate(expr:" + expr + ") again:aggregate(expr:{max:" + ref(3) + "})}}"
		counter := &counting{Runner: db}
		plan := &recordQuery{Runner: counter}
		r := success(t, api.ExecuteOn(ctx, plan, doc, "", nil))["nodes"].([]any)[0].(map[string]any)
		if r["total"] != float64(want) || r["again"] != float64(2) || counter.queries.Load() != 1 || strings.Count(plan.query, " LEFT JOIN ") != 3 {
			t.Fatal(r, plan.query)
		}
		page := "query($c:ID){nodes(limit:1,after:$c,orderBy:{aggregate:descNullsLast}){id total:aggregate(expr:" + expr + ") cursor}}"
		first := success(t, api.Execute(ctx, page, "", nil))["nodes"].([]any)[0].(map[string]any)
		if first["id"] != "4" {
			t.Fatal(first)
		}
		vars := map[string]any{"c": first["cursor"]}
		for _, mode := range []string{"all", "deny"} {
			if len(api.ExecuteOn(context.WithValue(ctx, restricted{}, mode), counter, page, "", vars).Errors) == 0 {
				t.Fatal(mode)
			}
		}
		for _, input := range []string{ref(4), "{related:{nodes:{column:amount}}}", "{related:{parent:{column:amount,related:{parent:{column:amount}}}}}"} {
			if len(api.ExecuteOn(ctx, counter, "{nodes{aggregate(expr:{sum:"+input+"})}}", "", nil).Errors) == 0 {
				t.Fatal(input)
			}
		}
		if counter.queries.Load() != 1 {
			t.Fatal(counter.queries.Load())
		}
	})
}

func TestScalarExpression(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE rates(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),factor VARCHAR(16))")
		defer exec(t, db, "DROP TABLE rates")
		exec(t, db, "CREATE TABLE samples(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),rate_id INTEGER,code VARCHAR(16),stamp DATE,price SMALLINT,secret VARCHAR(8), FOREIGN KEY(rate_id) REFERENCES rates(id))")
		defer exec(t, db, "DROP TABLE samples")
		exec(t, db, "INSERT INTO rates VALUES(1,'A','3'),(2,'B','7')")
		exec(t, db, `INSERT INTO samples VALUES
   (1,'A',1,'10.5','2026-01-01',3,'9'),(2,'A',1,'skip',NULL,4,'9'),(3,'A',NULL,NULL,'2026-02-01',5,'9'),(4,'A',2,'2.5',NULL,6,'9'),(5,'B',2,'100',NULL,8,'9')`)
		type block struct{}
		cfg := engine.Config{Resources: []engine.Resource{
			{Table: "samples", Tenant: "tenant_id", Fields: []string{"id", "rate_id", "code", "stamp", "price", "secret"}, Groups: []string{"stamp", "code"}, Sums: []string{"price"}, Relations: map[string]string{"rate": "rate_id"}},
			{Table: "rates", Tenant: "tenant_id", Fields: []string{"id", "factor"}, Groups: []string{"factor"}, Sums: []string{}},
		}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if key, ok := ctx.Value(block{}).(string); ok && (slices.Contains(a.Measures, key) || slices.Contains(a.Reads, key)) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		cfg.OnError = func(_ context.Context, err error) { t.Log(err) }
		api := restoredEngine(t, db, d, cfg, setup(t, db, d, &cfg))
		ctx := context.WithValue(t.Context(), identity{}, "A")
		enum, types := d.(catalog.ScalarCasts).ScalarCasts()
		doc := `query Scalar($skip:String!,$type:` + enum + `!){
    samples{
      total:aggregate(expr:{sum:{cast:{as:$type,expr:{nullIf:[{attribute:code},{text:$skip}]}}}})
      typed:aggregate(expr:{count:{cast:{as:text,expr:{attribute:stamp}}}})
      hits:aggregate(expr:{count:{attribute:code}})
      fallback:aggregate(expr:{count:{coalesce:[{attribute:code},{text:"missing"}]}})
      numeric:aggregate(expr:{sum:{mul:[{cast:{as:integer,expr:{related:{rate:{attribute:factor}}}}},{column:price}]}})
      choice:aggregate(expr:{count:{case:{arms:[{when:{price:{lt:5}},then:{attribute:code}}]}}})
    }
    rates{total:aggregate(expr:{sum:{cast:{as:integer,expr:{attribute:factor}}}})}
  }`
		const variables = `{"skip":"skip","type":"decimal"}`
		checkSpecClient(t, api, map[string][]string{"scalar": {"", "", doc, variables}}, "scalar")
		vars := map[string]any{"type": "decimal", "skip": "skip"}
		count := &counting{Runner: db}
		values := success(t, api.ExecuteOn(ctx, count, doc, "", vars))
		checkWindowSQL(t, db, values["samples"].([]any), "total typed hits fallback numeric choice", `SELECT
  SUM(CAST(NULLIF(s.code,'skip') AS DECIMAL(10,2))), COUNT(s.stamp),COUNT(s.code),COUNT(COALESCE(s.code,'missing')),SUM(CAST(r.factor AS DECIMAL(10,2))*s.price),COUNT(CASE WHEN price<5 THEN code END)
  FROM samples s LEFT JOIN rates r ON s.rate_id=r.id AND r.tenant_id='A' WHERE s.tenant_id='A'`)
		checkWindowSQL(t, db, values["rates"].([]any), "total", "SELECT SUM(CAST(factor AS DECIMAL(10,2))) FROM rates WHERE tenant_id='A'")
		if count.queries.Load() != 1 {
			t.Fatal(count.queries.Load())
		}
		if _, ok := types["date"]; ok {
			date := success(t, api.ExecuteOn(ctx, count, `{samples{n:aggregate(expr:{count:{cast:{as:date,expr:{attribute:stamp}}}})}}`, "", nil))
			checkWindowSQL(t, db, date["samples"].([]any), "n", "SELECT count(stamp) FROM samples WHERE tenant_id='A'")
		}
		before := count.queries.Load()
		for _, col := range []string{"factor", "stamp", "code", "rate_id"} {
			res := api.ExecuteOn(context.WithValue(ctx, block{}, col), count, doc, "", vars)
			if len(res.Errors) == 0 {
				t.Fatal(col)
			}
		}
		for _, op := range []string{
			"sum:{attribute:code}", "sum:{mul:[{attribute:code},{column:price}]}", "sum:{cast:{as:text,expr:{column:price}}}",
			"count:{attribute:secret}", "count:{attribute:id}", "count:{attribute:price}", "count:{attribute:tenantId}",
			"sum:{cast:{as:double,expr:{attribute:rateId}}}", "count:{neg:{attribute:code}}", "sum:{add:[{column:price},{boolean:true}]}", "count:{mul:[{attribute:code},{value:2}]}",
		} {
			if res := api.ExecuteOn(ctx, count, "{samples{aggregate(expr:{"+op+"})}}", "", nil); len(res.Errors) == 0 {
				t.Fatal(op, res.Data)
			}
		}
		if before != count.queries.Load() {
			t.Fatal("rejected formula ran SQL", count.queries.Load()-before)
		}
	})
}
