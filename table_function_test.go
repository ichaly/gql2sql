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
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	gql "github.com/gql-go/graphql"
)

func TestFunctionResult(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(postgres.Dialect); !ok {
			t.Skip("PostgreSQL function catalog")
		}
		exec(t, db, "CREATE TABLE sales(id bigint PRIMARY KEY,tenant_id text,amount int,secret text)")
		defer exec(t, db, "DROP TABLE sales")
		exec(t, db, "INSERT INTO sales VALUES(1,'A',10,'a'),(2,'A',20,'b'),(3,'B',30,'c')")
		exec(t, db, `CREATE FUNCTION sales_report(bigint,text) RETURNS TABLE(id bigint,tenant_id text,tag_name text,total int,secret text)
 LANGUAGE SQL STABLE AS $$ SELECT s.id,s.tenant_id,$2,s.amount*2,s.secret FROM sales s WHERE s.id<=$1 $$`)
		defer exec(t, db, "DROP FUNCTION sales_report(bigint,text)")
		exec(t, db, `CREATE TYPE sale_line AS (id bigint, tenant_id text, total int)`)
		defer exec(t, db, "DROP TYPE sale_line")
		exec(t, db, `CREATE FUNCTION sale_lines() RETURNS SETOF sale_line LANGUAGE SQL STABLE AS $$SELECT id,tenant_id,amount FROM sales$$`)
		defer exec(t, db, "DROP FUNCTION sale_lines()")
		exec(t, db, `CREATE FUNCTION missing_scope() RETURNS TABLE(id bigint,total int) LANGUAGE SQL STABLE AS $$SELECT id,amount FROM sales$$`)
		defer exec(t, db, "DROP FUNCTION missing_scope()")
		exec(t, db, `CREATE FUNCTION sale_by_id(bigint) RETURNS sales LANGUAGE SQL STABLE AS $$SELECT * FROM sales WHERE id=$1$$`)
		defer exec(t, db, "DROP FUNCTION sale_by_id(bigint)")
		exec(t, db, `CREATE FUNCTION sale_summary(bigint) RETURNS sale_line LANGUAGE SQL STABLE AS $$SELECT id,tenant_id,amount FROM sales WHERE id=$1$$`)
		defer exec(t, db, "DROP FUNCTION sale_summary(bigint)")
		fn := engine.TableFunction{Name: "sales_report", Description: "销售报表", Fields: []string{"id", "tag_name", "total"}, Key: "id", Filters: []string{"id", "amount"}, Args: []engine.FunctionArgument{{Name: "maxId", Description: "截止编号", Type: gql.ID}, {Name: "tag", Description: "标签", Type: gql.String}}}
		lines := engine.TableFunction{Name: "sale_lines", Description: "销售明细", Fields: []string{"id", "total"}, Filters: []string{"amount"}}
		fns := map[string]engine.TableFunction{"salesReport": fn, "saleLines": lines}
		single := engine.TableFunction{Name: "sale_by_id", Description: "单笔销售", Filters: []string{"id"}, Args: []engine.FunctionArgument{{Name: "saleId", Description: "销售编号", Type: gql.ID}}}
		fns["saleById"] = single
		summary := single
		summary.Name, summary.Fields = "sale_summary", lines.Fields
		fns["saleSummary"] = summary
		exec(t, db, `CREATE FUNCTION sale_record(bigint, OUT id bigint, OUT tenant_id text, OUT total int)
 LANGUAGE SQL STABLE AS $$SELECT id,tenant_id,amount FROM sales WHERE id=$1$$`)
		defer exec(t, db, "DROP FUNCTION sale_record(bigint)")
		exec(t, db, `CREATE FUNCTION opaque_sale(bigint) RETURNS record LANGUAGE SQL STABLE AS $$SELECT id,tenant_id,amount FROM sales WHERE id=$1$$`)
		defer exec(t, db, "DROP FUNCTION opaque_sale(bigint)")
		summary.Name = "sale_record"
		fns["saleRecord"] = summary
		exec(t, db, `CREATE FUNCTION sale_payload() RETURNS TABLE(id bigint,tenant_id text,payload jsonb)
 LANGUAGE SQL STABLE AS $$SELECT id,tenant_id,jsonb_build_object('net_total',amount*2) FROM sales$$`)
		defer exec(t, db, "DROP FUNCTION sale_payload()")
		payload := engine.TableFunction{Name: "sale_payload", Description: "金额明细", Fields: []string{"id", "payload"}, Filters: []string{"amount"},
			JSONKeys: map[string]map[string]engine.JSONKey{"payload": {"net_total": {Type: gql.Int, Aggregate: true}}}}
		fns["salePayload"] = payload
		type scope struct{}
		cfg := engine.Config{Resources: []engine.Resource{{Name: "Sale", Table: "sales", Fields: []string{"id", "amount"}, Tenant: "tenant_id", Functions: fns}}, Refresh: 20 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if a.Function == "salesReport" && (a.Resource != "Sale" || !slices.Contains(a.Filters, "amount")) {
				return engine.Grant{}, errors.New("incorrect source access")
			}
			switch ctx.Value(scope{}) {
			case "match":
				g.Match = map[string]any{"id": int64(2)}
			case "absent":
				g.Match = map[string]any{"amount": 20}
			case "deny":
				if slices.Contains(a.Fields(), "total") || slices.Contains(a.Fields(), "payload.net_total") {
					return engine.Grant{}, errors.New("denied")
				}
			}
			return g, err
		}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		e := setup(t, db, d, &cfg)
		checkOperationGuide(t, e, "functions")
		t.Run("typed JSON result", func(t *testing.T) {
			const doc = `{rows:salePayload(where:{payload:{netTotal:{gte:30}}}){netTotal} totals:salePayload{sumNetTotal}}`
			c := &counting{Runner: db}
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, c, doc, "", nil)))
			var total, sum int
			if err := db.QueryRow("SELECT MAX(amount*2),SUM(amount*2) FROM sales WHERE tenant_id='A'").Scan(&total, &sum); err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf(`{"rows":[{"netTotal":%d}],"totals":[{"sumNetTotal":"%d"}]}`, total, sum)
			if string(got) != want || c.queries.Load() != 1 {
				t.Fatal(string(got), want, c.queries.Load())
			}
			for _, q := range []string{
				`{salePayload{netTotal}}`, `{salePayload{payload}}`, `{salePayload{sumNetTotal}}`,
				`{salePayload(where:{payload:{netTotal:{eq:20}}}){id}}`, `{salePayload(orderBy:{netTotal:asc}){id}}`,
			} {
				if r := e.ExecuteOn(context.WithValue(ctx, scope{}, "deny"), c, q, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || c.queries.Load() != 1 {
					t.Fatal(q, r.Errors, c.queries.Load())
				}
			}
		})
		const doc = `query Report($tag:String!){salesReport(tag:$tag,maxId:3,where:{total:{gte:20}},orderBy:{id:desc}){id tagName total}}`
		vars := map[string]any{"tag": "a'b"}
		counter := &counting{Runner: db}
		got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, doc, "", vars))["salesReport"])
		var want string
		if err := db.QueryRow(`SELECT json_agg(s ORDER BY s.id DESC)::text FROM (SELECT id::text,$1::text AS "tagName",amount*2 AS total FROM sales WHERE tenant_id='A' AND id<=3 AND amount>=10) s`, vars["tag"]).Scan(&want); err != nil {
			t.Fatal(err)
		}
		var ref any
		if err := json.Unmarshal([]byte(want), &ref); err != nil {
			t.Fatal(err)
		}
		expect, _ := json.Marshal(ref)
		if string(got) != string(expect) || counter.queries.Load() != 1 {
			t.Fatalf("%s vs %s", got, expect)
		}
		const both = `{salesReport(maxId:3,tag:"x"){sumTotal} saleLines(orderBy:{id:asc}){total}}`
		data, _ := json.Marshal(success(t, e.ExecuteOn(context.WithValue(ctx, scope{}, "match"), counter, both, "", nil)))
		if string(data) != `{"saleLines":[{"total":20}],"salesReport":[{"sumTotal":"40"}]}` || counter.queries.Load() != 2 {
			t.Fatal(string(data))
		}
		for _, req := range []struct{ key, doc string }{{"absent", doc}, {"deny", doc}, {"deny", both}, {"", `{salesReport(maxId:3,tag:"x"){secret}}`}, {"", `{saleLines{cursor}}`}, {"", `{saleLines{tenantId}}`}} {
			if len(e.ExecuteOn(context.WithValue(ctx, scope{}, req.key), counter, req.doc, "", vars).Errors) == 0 || counter.queries.Load() != 2 {
				t.Fatal(req)
			}
		}
		t.Run("one row", func(t *testing.T) {
			const q = `query($key:ID!){saleById(saleId:$key){id amount} saleSummary(saleId:$key){id total} saleRecord(saleId:$key){id total} n:saleById(saleId:$key){countRows}}`
			counter := &counting{Runner: db}
			for i, key := range []string{"2", "3", "99"} {
				var control string
				if err := db.QueryRow(`WITH visible AS (SELECT id::text,amount FROM sales WHERE tenant_id='A' AND id=$1)
SELECT json_build_object('saleById',rows_json,'saleSummary',details,'saleRecord',details,
 'n',json_build_array(json_build_object('countRows',n)))::text
FROM (SELECT coalesce(json_agg(visible),'[]') rows_json,
 coalesce(json_agg(json_build_object('id',id,'total',amount)),'[]') details,
 count(*)::text n FROM visible) control`, key).Scan(&control); err != nil {
					t.Fatal(err)
				}
				var ref any
				if err := json.Unmarshal([]byte(control), &ref); err != nil {
					t.Fatal(err)
				}
				want, _ := json.Marshal(ref)
				got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, q, "", map[string]any{"key": key})))
				if string(got) != string(want) || counter.queries.Load() != int32(i+1) {
					t.Fatalf("%s vs %s", got, want)
				}
			}
			for _, bad := range []string{`{saleById(saleId:1){secret}}`, `{saleSummary(saleId:1){total}}`, `{saleRecord(saleId:1){total}}`, `{saleRecord(saleId:1){tenantId}}`, `{saleById{id}}`} {
				if len(e.ExecuteOn(context.WithValue(ctx, scope{}, "deny"), counter, bad, "", nil).Errors) == 0 || counter.queries.Load() != 3 {
					t.Fatal(bad)
				}
			}
			live, cancel := context.WithCancel(ctx)
			defer cancel()
			stream, err := e.Subscribe(live, `subscription{saleById(saleId:4){amount}}`, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, stream, `{"saleById":[]}`)
			exec(t, db, "INSERT INTO sales VALUES(4,'A',40,NULL)")
			frame(t, stream, `{"saleById":[{"amount":40}]}`)
			exec(t, db, "UPDATE sales SET tenant_id='B' WHERE id=4")
			frame(t, stream, `{"saleById":[]}`)
			cancel()
			frame(t, stream, "")
			exec(t, db, "DELETE FROM sales WHERE id=4")
		})
		const page = `query($a:ID){salesReport(maxId:3,tag:"x",limit:1,after:$a){id cursor}}`
		cursor := success(t, e.Execute(ctx, page, "", nil))["salesReport"].([]any)[0].(map[string]any)["cursor"]
		next := map[string]any{"a": cursor}
		second := success(t, e.Execute(ctx, page, "", next))["salesReport"].([]any)[0].(map[string]any)
		previous := strings.Replace(page, "after:", "before:", 1)
		back := success(t, e.Execute(ctx, previous, "", map[string]any{"a": second["cursor"]}))["salesReport"].([]any)
		if len(back) != 1 || back[0].(map[string]any)["cursor"] != cursor {
			t.Fatal("wrong function page", back)
		}
		if second["id"] != "2" || len(e.Execute(ctx, strings.Replace(page, "maxId:3", "maxId:2", 1), "", next).Errors) == 0 {
			t.Fatal("function cursor scope")
		}
		live, stop := context.WithCancel(context.WithValue(ctx, identity{}, "B"))
		stream, err := e.Subscribe(live, strings.Replace(doc, "query", "subscription", 1), "", vars)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		defer stop()
		frame(t, stream, `{"salesReport":[{"id":"3","tagName":"a'b","total":60}]}`)
		stop()
		frame(t, stream, "")
		for _, mode := range []string{"SECURITY DEFINER", "SECURITY INVOKER VOLATILE"} {
			exec(t, db, "ALTER FUNCTION sale_by_id(bigint) "+mode)
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal("accepted single row function", mode)
			}
		}
		exec(t, db, "ALTER FUNCTION sale_by_id(bigint) STABLE")
		for _, bad := range []engine.TableFunction{
			{Name: "opaque_sale", Description: "匿名结果", Args: single.Args, Fields: lines.Fields, Filters: []string{"id"}},
			{Name: payload.Name, Description: "未公开的结果列", Fields: []string{"id"}, Filters: []string{}, JSONKeys: payload.JSONKeys},
			{Name: single.Name, Description: "原表不接受独立结果设置", Args: single.Args, Filters: []string{}, JSONKeys: payload.JSONKeys},
			{Name: "missing_scope", Description: "租户缺失", Fields: []string{"id"}, Filters: []string{}},
			{Name: lines.Name, Description: "缺白名单", Filters: []string{}},
			{Name: lines.Name, Description: "未知键", Fields: lines.Fields, Key: "absent", Filters: []string{}},
			{Name: fn.Name, Description: "不可见列", Args: fn.Args, Fields: []string{"secret"}, Filters: []string{}},
		} {
			fns["salesReport"] = bad
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(bad)
			}
		}
	})
}

// PostgreSQL stores a one-column RETURNS TABLE as a scalar return type
// with a named TABLE argument. An unnamed SETOF scalar has no row contract.
func TestSingleColumnFunction(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(postgres.Dialect); !ok {
			t.Skip("PostgreSQL function catalog")
		}
		exec(t, db, "CREATE TABLE scores(id int PRIMARY KEY, points int)")
		defer exec(t, db, "DROP TABLE scores")
		exec(t, db, "INSERT INTO scores VALUES(1,5),(2,10),(3,20),(4,20),(5,30)")
		exec(t, db, `CREATE FUNCTION score_levels(minimum int) RETURNS TABLE(point_value int)
 LANGUAGE SQL STABLE AS $$ SELECT DISTINCT points FROM scores WHERE points >= minimum $$`)
		defer exec(t, db, "DROP FUNCTION score_levels(int)")
		exec(t, db, "CREATE FUNCTION raw_points(int) RETURNS SETOF int LANGUAGE SQL STABLE AS $$ SELECT points FROM scores $$")
		defer exec(t, db, "DROP FUNCTION raw_points(int)")
		fn := engine.TableFunction{Name: "score_levels", Description: "分值列表", Fields: []string{"point_value"}, Filters: []string{"points"}, Args: []engine.FunctionArgument{{Name: "minimum", Type: gql.Int, Description: "最低分值"}}}
		fns := map[string]engine.TableFunction{"scoreLevels": fn}
		deny := false
		cfg := engine.Config{Resources: []engine.Resource{{Name: "Score", Table: "scores", Fields: []string{"id", "points"}, Functions: fns}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Function == "scoreLevels" && (deny || !slices.Contains(a.Filters, "points")) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		}}
		ctx := t.Context()
		api := setup(t, db, d, &cfg)
		checkOperationGuide(t, api, "levels")
		const doc = `query Levels($min:Int!){scoreLevels(minimum:$min,where:{pointValue:{lte:20}},orderBy:{pointValue:desc}){pointValue} totals:scoreLevels(minimum:$min){sumPointValue countRows}}`
		for _, min := range []int{10, 20} {
			var expected string
			if err := db.QueryRow(`SELECT json_build_object(
 'scoreLevels',json_agg(json_build_object('pointValue',v) ORDER BY v DESC) FILTER (WHERE v<=20),
 'totals',json_build_array(json_build_object('sumPointValue',sum(v)::text,'countRows',count(*)::text)))
 FROM (SELECT DISTINCT points v FROM scores WHERE points >= $1) q`, min).Scan(&expected); err != nil {
				t.Fatal(err)
			}
			var want any
			if err := json.Unmarshal([]byte(expected), &want); err != nil {
				t.Fatal(err)
			}
			c := &counting{Runner: db}
			got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, c, doc, "", map[string]any{"min": min})))
			ref, _ := json.Marshal(want)
			if string(got) != string(ref) || c.queries.Load() != 1 {
				t.Fatal(string(got), string(ref), c.queries.Load())
			}
		}
		deny = true
		c := &counting{Runner: db}
		if r := api.ExecuteOn(ctx, c, doc, "", map[string]any{"min": 5}); len(r.Errors) == 0 || c.queries.Load() != 0 {
			t.Fatal(r, c.queries.Load())
		}
		fn.Name = "raw_points"
		fns["scoreLevels"] = fn
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("unnamed scalar set accepted")
		}
	})
}
