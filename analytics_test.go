package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestAnalytics(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8),created_at TIMESTAMP)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE teams") })
		exec(t, db, "CREATE TABLE visits(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), team_id INTEGER,created_at TIMESTAMP, FOREIGN KEY(team_id) REFERENCES teams(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE visits") })
		exec(t, db, "INSERT INTO teams VALUES(1,'A',NULL),(2,'B',NULL)")
		values := []string{"(258,'B',2,'2025-01-01')"}
		for i := range 257 {
			values = append(values, fmt.Sprintf("(%d,'A',1,'2025-01-01')", i+1))
		}
		exec(t, db, "INSERT INTO visits VALUES "+strings.Join(values, ","))
		type reporter struct{}
		cfg := engine.Config{Analytics: true, Refresh: 20 * time.Millisecond, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "teams", PartitionKey: engine.NoPartition}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			g.AllowUnboundedRead = a.Unrestricted && ctx.Value(reporter{}) == true
			return g, err
		}}
		e := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		privileged := context.WithValue(ctx, reporter{}, true)
		reference := func(order string, n int) string {
			t.Helper()
			rows, err := db.Query("SELECT id FROM visits WHERE tenant_id='A' AND created_at<'2026-01-01' ORDER BY " + order)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var expected []map[string]string
			for rows.Next() {
				var id string
				if err = rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				expected = append(expected, map[string]string{"id": id})
			}
			if err = rows.Err(); err != nil || len(expected) != n {
				t.Fatalf("reference query %d: %v", len(expected), err)
			}
			b, _ := json.Marshal(expected)
			return string(b)
		}
		ids := reference("id", 257)
		counter := &counting{Runner: db}
		check := func(user context.Context, doc, want string) {
			t.Helper()
			n := counter.queries.Load()
			r := e.ExecuteOn(user, counter, doc, "", nil)
			if want == "" {
				if len(r.Errors) == 0 || counter.queries.Load() != n {
					t.Fatalf("expected rejection before SQL: %s", doc)
				}
				return
			}
			got, _ := json.Marshal(success(t, r))
			if string(got) != want || counter.queries.Load() != n+1 {
				t.Fatalf("%s: got %.160s (%d queries)", doc, got, counter.queries.Load()-n)
			}
		}
		const filter = `where:{createdAt:{lt:"2026-01-01"}}`
		pages := map[string]engine.PageInfo{}
		observed := engine.WithQueryObserver(ctx, engine.QueryObserver{Page: func(page engine.PageInfo) { pages[page.Path] = page }})
		check(observed, `{visits(`+filter+`){id}}`, `{"visits":`+ids+`}`)
		if p := pages["visits"]; !p.NoLimit || p.Rows != 257 || p.MayBeTruncated() {
			t.Fatal(p)
		}
		clear(pages)
		check(observed, `{visits(limit:1){id}}`, "")
		if len(pages) != 0 {
			t.Fatal("rejected query published page counts")
		}
		check(ctx, `{teams{id visits(`+filter+`){id}}}`, `{"teams":[{"id":"1","visits":`+ids+`}]}`)
		check(ctx, `{visits(`+filter+`,distinct:[id]){id}}`, `{"visits":`+ids+`}`)
		check(ctx, `{visits(`+filter+`,orderBy:{idList:[258,7,2,7]},limit:4){id}}`, `{"visits":`+reference("(id=7) DESC,(id=2) DESC,id LIMIT 4", 4)+`}`)
		check(ctx, `{teams{id visits(`+filter+`,orderBy:{idList:[3,2]},limit:2){id}}}`, `{"teams":[{"id":"1","visits":[{"id":"3"},{"id":"2"}]}]}`)
		for _, order := range []string{"{idList:[]}", "{idList:[" + strings.Repeat("1,", 200) + "1]}", "[{idList:[1]},{idList:[2]}]"} {
			check(ctx, `{visits(`+filter+`,orderBy:`+order+`){id}}`, "")
		}
		check(ctx, `{visits(`+filter+`,offset:256){id}}`, `{"visits":[{"id":"257"}]}`)
		check(ctx, `{visits(`+filter+`,limit:0){id}}`, `{"visits":[]}`)
		check(ctx, `{visits(where:{or:[{createdAt:{gte:"2027-01-01"}},{createdAt:{lt:"2026-01-01"}}]}){countRows}}`, `{"visits":[{"countRows":"257"}]}`)
		const daily = `bucket:{createdAt:day},timeZone:"Asia/Shanghai"`
		const totals = `{"visits":[{"countRows":"257","createdAt":"2025-01-01"}]}`
		check(ctx, `{visits(`+daily+`){createdAt countRows}}`, "")
		check(ctx, `{visits(`+daily+`,`+filter+`){createdAt countRows}}`, totals)
		check(privileged, `{visits(`+daily+`,unrestricted:true){createdAt countRows}}`, totals)
		check(privileged, `{visits(unrestricted:true,bucket:{createdAt:day},timeZone:"America/New_York"){createdAt countRows}}`, "")
		check(privileged, `{visits(unrestricted:true){countRows}}`, `{"visits":[{"countRows":"257"}]}`)
		check(context.WithValue(privileged, identity{}, "B"), `{visits(unrestricted:true){id}}`, `{"visits":[{"id":"258"}]}`)
		for _, doc := range []string{`{visits(limit:1){id}}`, `{teams{visits{id}}}`, `{visits(unrestricted:true){id}}`, `{visits(` + filter + `,limit:201){id}}`, `{visits(` + filter + `,limit:-1){id}}`, `{visits(where:{or:[{createdAt:{gt:"2024-01-01"}},{id:{eq:1}}]}){id}}`} {
			check(ctx, doc, "")
		}
		check(privileged, `{visits{countRows}}`, "")
		arguments := func() map[string]any {
			intro := success(t, e.ExecuteOn(ctx, counter, `{__type(name:"Query"){fields{name args{name defaultValue description}}}}`, "", nil))
			args := map[string]any{}
			for _, x := range intro["__type"].(map[string]any)["fields"].([]any) {
				f := x.(map[string]any)
				if f["name"] == "visits" {
					for _, a := range f["args"].([]any) {
						arg := a.(map[string]any)
						args[arg["name"].(string)] = arg
					}
				}
			}
			return args
		}
		args := arguments()
		if args["unrestricted"] == nil || args["limit"].(map[string]any)["defaultValue"] != nil || !strings.Contains(args["where"].(map[string]any)["description"].(string), "createdAt") {
			t.Fatal(args)
		}
		live, cancel := context.WithCancel(privileged)
		stream, err := e.Subscribe(live, `subscription{visits(unrestricted:true){countRows}}`, "", nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		defer cancel()
		frame(t, stream, `{"visits":[{"countRows":"257"}]}`)
		exec(t, db, "DELETE FROM visits WHERE id=1")
		frame(t, stream, `{"visits":[{"countRows":"256"}]}`)
		cancel()
		cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "visits", PartitionKey: "created_at"})
		e = setup(t, db, d, &cfg)
		check(privileged, `{visits(unrestricted:true){id}}`, "")
		check(ctx, `{visits(`+filter+`){countRows}}`, `{"visits":[{"countRows":"256"}]}`)
		for _, limits := range []struct {
			analytics bool
			size, max int
		}{{true, 20, 0}, {true, 0, 2}, {false, 0, -1}, {false, 0, 201}, {false, 3, 2}} {
			cfg.Analytics, cfg.DefaultLimit, cfg.MaxLimit = limits.analytics, limits.size, limits.max
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatalf("accepted invalid page limits %+v", limits)
			}
		}
		cfg.Analytics, cfg.DefaultLimit, cfg.MaxLimit = false, 0, 2
		cfg.Discovery.Overrides = nil
		e = setup(t, db, d, &cfg)
		limit := arguments()["limit"].(map[string]any)
		if limit["defaultValue"] != "2" || !strings.Contains(limit["description"].(string), "最多返回 2 条") {
			t.Fatal(limit)
		}
		page := reference("id LIMIT 2 OFFSET 1", 2)
		check(ctx, `{visits(offset:1){id}}`, `{"visits":`+page+`}`)
		check(ctx, `{visits(limit:200,offset:1,distinct:[id]){id}}`, `{"visits":`+page+`}`)
		check(ctx, `{visits(limit:0){id}}`, `{"visits":[]}`)
		check(ctx, `{visits(limit:201){id}}`, "")
		check(ctx, `{visits(limit:50){countRows}}`, `{"visits":[{"countRows":"256"}]}`)
		const nested = `teams{visits(limit:$n,offset:1){id}}`
		want := `{"teams":[{"visits":` + page + `}]}`
		vars := map[string]any{"n": 50}
		n := counter.queries.Load()
		got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, `query($n:Int!){`+nested+`}`, "", vars)))
		if string(got) != want || counter.queries.Load() != n+1 {
			t.Fatalf("nested page %s", got)
		}
		// Exact-size pages may have more rows. A user-requested ranking
		// suppresses the signal only when the server did not lower its limit.
		clear(pages)
		n = counter.queries.Load()
		success(t, e.ExecuteOn(observed, counter, `query($n:Int!){
			parents:teams{kids:visits(limit:$n,offset:1){id}}
			short:visits(limit:2,offset:255){id}
			none:visits(limit:0){id}
			one:visits(id:2){id}
			total:visits{countRows}
			groups:visits{id countRows}
			top:visits(limit:2,orderBy:{id:desc}){id}
			capped:visits(limit:$n,orderBy:{id:desc}){id}
			ordered:visits(orderBy:{id:desc}){id}
			ignored:visits @skip(if:true){id}
		}`, "", vars))
		if counter.queries.Load() != n+1 || len(pages) != 10 {
			t.Fatal(pages)
		}
		for path, want := range map[string]engine.PageInfo{
			"parents":      {Rows: 1, Limit: 2},
			"parents.kids": {Rows: 2, Limit: 2},
			"short":        {Rows: 1, Limit: 2},
			"none":         {},
			"one":          {Rows: 1, Limit: 2, Singular: true},
			"total":        {Rows: 1, NoLimit: true, Aggregate: true},
			"groups":       {Rows: 2, Limit: 2, Aggregate: true},
			"top":          {Rows: 2, Limit: 2, TopN: true},
			"capped":       {Rows: 2, Limit: 2},
			"ordered":      {Rows: 2, Limit: 2},
		} {
			want.Path = path
			full := path == "parents.kids" || path == "groups" || path == "capped" || path == "ordered"
			if p := pages[path]; p != want || p.MayBeTruncated() != full {
				t.Errorf("%s: got %+v, want %+v", path, p, want)
			}
		}
		// Two single-row child pages are not one full two-row page.
		exec(t, db, "INSERT INTO teams VALUES(3,'A',NULL)")
		exec(t, db, "UPDATE visits SET team_id=3 WHERE id=3")
		clear(pages)
		check(observed, `{teams{visits(where:{id:{lte:3}}){id}}}`, `{"teams":[{"visits":[{"id":"2"}]},{"visits":[{"id":"3"}]}]}`)
		if p := pages["teams.visits"]; p.Rows != 1 || p.MayBeTruncated() || !pages["teams"].MayBeTruncated() {
			t.Fatal(pages)
		}
		exec(t, db, "UPDATE visits SET team_id=1 WHERE id=3")
		exec(t, db, "DELETE FROM teams WHERE id=3")
		sub, stop := context.WithCancel(engine.WithQueryObserver(ctx, engine.QueryObserver{Page: func(engine.PageInfo) { t.Error("subscription published a page") }}))
		defer stop()
		stream, err = e.Subscribe(sub, `subscription($n:Int!){`+nested+`}`, "", vars)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, want)
	})
}
