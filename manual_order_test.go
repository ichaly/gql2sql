package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestManualOrder(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE cards(id INTEGER PRIMARY KEY,tenant VARCHAR(8),manual_rank INT4,enabled INTEGER)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE cards") })
		exec(t, db, "INSERT INTO cards VALUES(1,'A',7,1),(2,'A',7,1),(3,'A',NULL,1),(4,'A',NULL,1),(5,'B',NULL,1),(6,'A',NULL,0)")
		type deny struct{}
		cfg := engine.Config{Resources: []engine.Resource{{Name: "Card", Table: "cards", Tenant: "tenant", Fields: []string{"id", "manual_rank", "enabled"}, Writable: []string{"manual_rank"}, SortField: "manual_rank"}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(deny{}) == a.Action && slices.Contains(a.Fields(), "manual_rank") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			g, err := policy(ctx, a)
			if a.Action == "list" {
				g.Match = map[string]any{"enabled": 1}
			}
			return g, err
		}}
		var table *engine.Table
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error { table = s.Table("cards"); return nil }}
		api := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		for _, action := range []string{"", "list", "update"} {
			field, move := table.ManualOrder(context.WithValue(ctx, deny{}, action))
			want := "manualRank"
			if action == "list" {
				want = ""
			}
			if field != want || move != (action == "") {
				t.Fatal(action, field, move)
			}
		}
		run := func(doc string, ok bool) {
			t.Helper()
			result := api.Execute(ctx, "mutation{"+doc+"}", "", nil)
			if (len(result.Errors) == 0) != ok {
				t.Fatal(doc, result.Errors)
			}
		}
		check := func(expected string) {
			t.Helper()
			rows, err := db.Query("SELECT id,manual_rank FROM cards ORDER BY id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got string
			for rows.Next() {
				var id int
				var n sql.NullInt64
				if err := rows.Scan(&id, &n); err != nil {
					t.Fatal(err)
				}
				if n.Valid {
					got += fmt.Sprintf("%d=%d ", id, n.Int64)
				}
			}
			if got != expected || rows.Err() != nil {
				t.Fatal(got, rows.Err())
			}
		}
		const move = "cards(id:4,moveTo:1){id manualRank}"
		for _, action := range []string{"update", "list"} {
			c := &counting{Runner: db}
			if res := api.ExecuteOn(context.WithValue(ctx, deny{}, action), c, "mutation{"+move+"}", "", nil); len(res.Errors) == 0 || c.queries.Load()+c.execs.Load() != 0 {
				t.Fatal(res)
			}
		}
		for _, doc := range []string{"cards(moveTo:1){id}", "cards(id:1,moveTo:5){id}", "cards(id:6,moveTo:2){id}", "cards(id:1,moveTo:2,update:{manualRank:8}){id}", "a:" + move + " b:cards(id:4,moveTo:5){id}"} {
			run(doc, false)
		}
		check("1=7 2=7 ")
		got := success(t, api.Execute(ctx, "mutation{"+move+"}", "", nil))["cards"].([]any)
		if len(got) != 1 || fmt.Sprint(got[0].(map[string]any)["manualRank"]) != "1" {
			t.Fatal(got)
		}
		check("1=2 2=3 3=4 4=1 ")
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		success(t, api.ExecuteOn(ctx, c, "mutation{cards(id:4,moveTo:3,returnRows:false){id}}", "", nil))
		if c.queries.Load() != 1 || c.execs.Load() != 1 {
			t.Fatal(c.queries.Load(), c.execs.Load())
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		check("1=1 2=2 3=3 4=4 ")
		// Both moves must commit as one of the two possible serial orders.
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, move := range []string{"id:4,moveTo:1", "id:2,moveTo:4"} {
			wg.Go(func() {
				<-start
				if result := api.Execute(ctx, "mutation{cards("+move+",returnRows:false){id}}", "", nil); len(result.Errors) > 0 {
					t.Error(result.Errors)
				}
			})
		}
		close(start)
		wg.Wait()
		switch got := string(orderedKeys(t, db, "SELECT id FROM cards WHERE tenant='A' AND enabled=1 ORDER BY manual_rank,id")); got {
		case `[{"id":"2"},{"id":"4"},{"id":"1"},{"id":"3"}]`, `[{"id":"4"},{"id":"1"},{"id":"3"},{"id":"2"}]`:
		default:
			t.Fatal(got)
		}
		exec(t, db, "UPDATE cards SET manual_rank=id WHERE tenant='A' AND enabled=1")
		// A concurrent insert either participates in null repair or remains
		// at the end until the next move. Never lose it or change other rows.
		start = make(chan struct{})
		wg.Go(func() {
			<-start
			if _, err := db.ExecContext(ctx, "INSERT INTO cards VALUES(7,'A',NULL,1)"); err != nil {
				t.Error(err)
			}
		})
		close(start)
		result := api.Execute(ctx, "mutation{"+move+"}", "", nil)
		wg.Wait()
		success(t, result)
		var last sql.NullInt64
		if err := db.QueryRow("SELECT manual_rank FROM cards WHERE id=7").Scan(&last); err != nil || last.Valid && last.Int64 != 5 {
			t.Fatal(last, err)
		}
		run("cards(id:7,moveTo:7){id}", true)
		check("1=2 2=3 3=4 4=1 7=5 ")
		exec(t, db, "UPDATE cards SET manual_rank=2147483647 WHERE id=3")
		exec(t, db, "UPDATE cards SET manual_rank=NULL WHERE id=7")
		run("cards(id:7,moveTo:4){id}", true)
		check("1=3 2=4 3=5 4=2 7=1 ")
		exec(t, db, "DELETE FROM cards WHERE id=7")
		exec(t, db, "UPDATE cards SET manual_rank=id WHERE tenant='A' AND enabled=1")
		exec(t, db, "UPDATE cards SET manual_rank=10 WHERE id=4")
		run("cards(id:2,moveTo:4){id}", true)
		check("1=1 2=10 3=2 4=9 ")
		values := make([]string, 201)
		for i := range values {
			values[i] = fmt.Sprintf("(%d,'A',NULL,1)", i+7)
		}
		exec(t, db, "INSERT INTO cards VALUES "+strings.Join(values, ","))
		run("a:cards(id:207,moveTo:1){id} b:cards(id:4,moveTo:5){id}", false)
		check("1=1 2=10 3=2 4=9 ")
		run("cards(id:207,moveTo:1){id}", true)
		var n int
		if err := db.QueryRow("SELECT count(DISTINCT manual_rank) FROM cards WHERE tenant='A' AND enabled=1 AND ((id=207 AND manual_rank=1) OR (id<>207 AND manual_rank>1))").Scan(&n); err != nil || n != 205 {
			t.Fatal(n, err)
		}
		cfg.Resources[0].SortField = "enabled"
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("accepted non-writable rank")
		}
	})
}

// Both roots finish before row validation. Reusing the scratch buffer must
// not overwrite text keys retained by the transaction.
func TestManualOrderTextKeys(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE cards(id VARCHAR(80) PRIMARY KEY,tenant VARCHAR(8),manual_rank INT4)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE cards") })
		exec(t, db, "INSERT INTO cards VALUES('001','A',1),('1','A',2),('图文专栏','A',3),('weekly-news-2026','A',4),('hidden','B',5)")
		var written []any
		cfg := engine.Config{Resources: []engine.Resource{{Name: "Card", Table: "cards", Tenant: "tenant", Fields: []string{"id", "manual_rank"}, Writable: []string{"manual_rank"}, SortField: "manual_rank"}}, Policy: policy, Extensions: []engine.Extension{func(s *engine.Schema) error {
			return s.OnWrite("cards", "核对实际调整的记录。", engine.WriteHooks{ValidateRows: func(_ context.Context, _ engine.Runner, ids []any) error {
				written = slices.Clone(ids)
				return nil
			}})
		}}}
		api := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation{
 a:cards(id:"001",moveTo:"1",returnRows:false){id}
 b:cards(id:"weekly-news-2026",moveTo:"图文专栏",returnRows:false){id}
 }`
		success(t, api.Execute(ctx, doc, "", nil))
		if !slices.Equal(written, []any{"001", "1", "图文专栏", "weekly-news-2026"}) {
			t.Fatal(written)
		}
		if got := string(orderedKeys(t, db, "SELECT id FROM cards ORDER BY manual_rank,id")); got != `[{"id":"1"},{"id":"001"},{"id":"weekly-news-2026"},{"id":"图文专栏"},{"id":"hidden"}]` {
			t.Fatal(got)
		}
	})
}

func BenchmarkManualOrder(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		exec(b, db, "CREATE TABLE cards(id INTEGER PRIMARY KEY,tenant VARCHAR(8),manual_rank INT4)")
		b.Cleanup(func() { exec(b, db, "DROP TABLE cards") })
		values := make([]string, 10000)
		for i := range values {
			values[i] = fmt.Sprintf("(%d,'A',%d)", i+1, i+1)
		}
		exec(b, db, "INSERT INTO cards VALUES "+strings.Join(values, ","))
		api := setup(b, db, d, &engine.Config{Resources: []engine.Resource{{Name: "Card", Table: "cards", Tenant: "tenant", Fields: []string{"id", "manual_rank"}, Writable: []string{"manual_rank"}, SortField: "manual_rank"}}, Policy: policy})
		ctx := context.WithValue(b.Context(), identity{}, "A")
		for _, n := range []int{2, 200, 10000} {
			b.Run(fmt.Sprint(n), func(b *testing.B) {
				doc := fmt.Sprintf("mutation{cards(id:1,moveTo:%d,returnRows:false){id}}", n)
				b.ReportAllocs()
				var statements int
				for b.Loop() {
					tx, err := db.Begin()
					if err != nil {
						b.Fatal(err)
					}
					counter := &counting{Runner: tx}
					result := api.ExecuteOn(ctx, counter, doc, "", nil)
					if err := tx.Rollback(); err != nil {
						b.Fatal(err)
					}
					success(b, result)
					statements += int(counter.queries.Load() + counter.execs.Load())
				}
				b.ReportMetric(float64(statements)/float64(b.N), "SQL/op")
			})
		}
	})
}
