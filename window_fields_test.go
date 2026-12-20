package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestWindowArguments(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE samples(id INTEGER PRIMARY KEY,tenant VARCHAR(8),site SMALLINT,seq_no INTEGER NOT NULL,amount SMALLINT,label VARCHAR(8),hidden SMALLINT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE samples") })
		exec(t, db, `INSERT INTO samples VALUES
  (1,'A',1,2,4,'aa',1),(2,'A',1,1,6,'bb',1),(3,'B',1,1,99,'other',1),(4,'A',1,1,6,'cc',1),
  (5,'A',1,1,NULL,'dd',1),(6,'A',2,1,12,'ee',1),(7,'A',2,2,9,'ff',1),(8,'A',1,2,2,'gg',1)`)
		exec(t, db, "ALTER TABLE samples ADD COLUMN stamp DATE")
		exec(t, db, "UPDATE samples SET stamp='2026-01-05' WHERE id=2")
		type deny struct{}
		cfg := engine.Config{Analytics: true, NumericScalars: true, Refresh: 20 * time.Millisecond, Resources: []engine.Resource{{Table: "samples", Tenant: "tenant", Fields: []string{"id", "seq_no", "site", "amount", "label", "stamp"}, Groups: []string{"site"}, Sums: []string{"amount"}, Computed: map[string]engine.Computed{"nextStamp": {Column: "stamp", Description: "Next stamp", Window: &engine.Window{Function: "next", OrderBy: []engine.WindowOrder{{Column: "id"}}}}}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if k, ok := ctx.Value(deny{}).(string); ok && (slices.Contains(a.Reads, k) || k == "stats" && slices.Contains(a.Measures, "amount")) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		e := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `query Dynamic($rows:Int!, $order:[SamplesWindowOrder!]!, $after:ID) {
   samples(limit:3,after:$after,orderBy:{id:asc}) {
    id cursor
    w:window(partitionBy:[site],orderBy:$order){
     ...Rank
     moving:sumAmount(rows:$rows)
     running:sumAmount
     n:countAmount(rows:2)
     prior:previous{v:amount}
     next{amount}
     first{amount}
     last{amount}
    }
    other:window(orderBy:{seqNo:desc}){rank}
   }
  }
  fragment Rank on SamplesWindow {rank denseRank rowNumber}`
		const input = `{"rows":2,"order":[{"seqNo":"asc"},{"amount":"descNullsFirst"}]}`
		var vars map[string]any
		if err := json.Unmarshal([]byte(input), &vars); err != nil {
			t.Fatal(err)
		}
		checkSpecClient(t, e, map[string][]string{"dynamic": {"", "", doc, input}}, "dynamic")
		counter := &counting{Runner: db}
		var records []any
		for _, size := range []int{3, 3, 1, 0} {
			before := counter.queries.Load()
			rows := success(t, e.ExecuteOn(ctx, counter, doc, "", vars))["samples"].([]any)
			if len(rows) != size || counter.queries.Load() != before+1 {
				t.Fatal(rows)
			}
			for _, v := range rows {
				r := v.(map[string]any)
				w := r["w"].(map[string]any)
				w["id"] = r["id"]
				w["global"] = r["other"].(map[string]any)["rank"]
				w["prior"] = w["prior"].(map[string]any)["v"]
				for _, k := range []string{"next", "first", "last"} {
					w[k] = w[k].(map[string]any)["amount"]
				}
				records = append(records, w)
				vars["after"] = r["cursor"]
			}
		}
		checkWindowSQL(t, db, records, "id rank denseRank rowNumber moving running n prior next first last global", `SELECT id,RANK() OVER byvalue,DENSE_RANK() OVER byvalue,
   ROW_NUMBER() OVER win,SUM(amount) OVER trail,SUM(amount) OVER win,COUNT(amount) OVER trail,
   LAG(amount) OVER win, LEAD(amount) OVER win, FIRST_VALUE(amount) OVER fullw,LAST_VALUE(amount) OVER fullw, RANK() OVER (ORDER BY seq_no DESC)
   FROM samples WHERE tenant='A'
   WINDOW byvalue AS (PARTITION BY site ORDER BY seq_no,amount IS NULL DESC,amount DESC),
   win AS (PARTITION BY site ORDER BY seq_no,amount IS NULL DESC,amount DESC,id),
   trail AS (PARTITION BY site ORDER BY seq_no,amount IS NULL DESC,amount DESC,id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW),
   fullw AS (PARTITION BY site ORDER BY seq_no,amount IS NULL DESC,amount DESC,id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)
   ORDER BY id`)
		var day any
		if err := db.QueryRow("SELECT stamp FROM samples WHERE id=2").Scan(&day); err != nil {
			t.Fatal(err)
		}
		switch v := day.(type) {
		case time.Time:
			day = v.Format(time.RFC3339Nano)
		case []byte:
			day = string(v)
		}
		const text = `{samples(orderBy:{id:asc},limit:1){nextStamp copy:nextStamp window(orderBy:{id:asc}){next{label stamp} previous{label stamp} sumAmount(rows:1)}}}`
		data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, text, "", nil)))
		if want := fmt.Sprintf(`{"samples":[{"copy":%[1]q,"nextStamp":%[1]q,"window":{"next":{"label":"bb","stamp":%[1]q},"previous":{"label":null,"stamp":null},"sumAmount":4}}]}`, day); string(data) != want {
			t.Log(want)
			t.Fatal(string(data))
		}
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := e.Subscribe(live, `subscription{samples(orderBy:{id:asc},limit:1){window(orderBy:{id:asc}){next{amount} sumAmount(rows:1)}}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"samples":[{"window":{"next":{"amount":6},"sumAmount":4}}]}`)
		exec(t, db, "UPDATE samples SET amount=7 WHERE id=2")
		frame(t, stream, `{"samples":[{"window":{"next":{"amount":7},"sumAmount":4}}]}`)
		cancel()
		frame(t, stream, "")
		before := counter.queries.Load()
		delete(vars, "after")
		for _, k := range []string{"amount", "id", "seq_no", "site", "stats"} {
			if len(e.ExecuteOn(context.WithValue(ctx, deny{}, k), counter, doc, "", vars).Errors) == 0 {
				t.Fatal(k)
			}
		}
		if len(e.ExecuteOn(context.WithValue(ctx, deny{}, "label"), counter, text, "", nil).Errors) == 0 {
			t.Fatal("previous label visible")
		}
		for _, body := range []string{
			"window(orderBy:[]){rank}", "window(orderBy:[{id:asc},{id:desc}]){rank}", "window(orderBy:{id:asc,amount:desc}){rank}", "window(orderBy:{hidden:asc}){rank}",
			"window(partitionBy:[site,site],orderBy:{id:asc}){rank}", "window(orderBy:{id:asc}){sumAmount(rows:0)}", "window(orderBy:{id:asc}){previous{hidden}}",
			"sumAmount window(orderBy:{id:asc}){rank}",
		} {
			if len(e.ExecuteOn(ctx, counter, "{samples{"+body+"}}", "", nil).Errors) == 0 {
				t.Fatal(body)
			}
		}
		if counter.queries.Load() != before {
			t.Fatal("invalid window ran SQL")
		}
	})
}

func BenchmarkWindowArguments(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, `CREATE TABLE samples(id INTEGER PRIMARY KEY,site INTEGER,amount INTEGER);
 WITH RECURSIVE data(v) AS (VALUES(1) UNION ALL SELECT v+1 FROM data WHERE v<200)
 INSERT INTO samples SELECT v,v%4,v%20 FROM data`)
	e := setup(b, db, sqlite.Dialect{}, &engine.Config{Analytics: true, Policy: policy})
	const doc = `{samples(limit:20){id window(orderBy:[{amount:desc},{id:asc}],partitionBy:[site]){
 rank denseRank rowNumber sumAmount avgAmount(rows:5) previous{amount} next{amount} first{amount} last{amount}
 }}}`
	ctx := context.WithValue(b.Context(), identity{}, "A")
	counter := &counting{Runner: db}
	b.ReportAllocs()
	for b.Loop() {
		result := e.ExecuteOn(ctx, counter, doc, "", nil)
		if len(result.Errors) != 0 || len(result.Data.(map[string]any)["samples"].([]any)) != 20 {
			b.Fatal(result.Errors)
		}
	}
	if int(counter.queries.Load()) != b.N {
		b.Fatal(counter.queries.Load())
	}
}
