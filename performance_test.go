package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func benchmarkDatabases(b *testing.B, run func(*testing.B, *sql.DB, catalog.Dialect)) {
	for _, test := range []struct {
		name, env string
		d         catalog.Dialect
	}{{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
		b.Run(test.name, func(b *testing.B) {
			var db *sql.DB
			if test.env == "" {
				db = sqliteDB(b)
			} else {
				dsn := os.Getenv(test.env)
				if dsn == "" {
					b.Skip(test.env)
				}
				db = database(b, test.name, dsn)
			}
			run(b, db, test.d)
		})
	}
}

// Probe the same document outside the timed loop. Keep the normal pooled
// Execute path for timing and verify it returns the same page as ExecuteOn.
func benchmarkRead(b *testing.B, ctx context.Context, e *engine.Engine, db *sql.DB, doc, root string, vars map[string]any) ([]any, int32) {
	b.Helper()
	rows := success(b, e.Execute(ctx, doc, "", vars))[root].([]any)
	c := &counting{Runner: db}
	got := success(b, e.ExecuteOn(ctx, c, doc, "", vars))[root]
	if !reflect.DeepEqual(rows, got) || c.queries.Load() != 1 || c.execs.Load() != 0 {
		b.Fatalf("%s: %d queries, %d writes, pooled %v, counted %v", doc, c.queries.Load(), c.execs.Load(), rows, got)
	}
	return rows, c.queries.Load()
}

func BenchmarkPlanPoint(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text);INSERT INTO products VALUES(1,'A','pen'),(2,'B','hidden')")
	e := setup(b, db, sqlite.Dialect{}, configured())
	ctx := context.WithValue(b.Context(), identity{}, "A")
	for _, tc := range []struct {
		name, doc, id string
		vars          map[string]any
	}{
		{"Literal", "{products(id:1){id name}}", "1", nil},
		{"Variable", "query($id:ID!){products(id:$id){id name}}", "1", map[string]any{"id": "1"}},
		{"Default", "query($id:ID!=1){products(id:$id){id name}}", "1", nil},
		{"Miss", "{products(id:2){id name}}", "2", nil},
	} {
		b.Run(tc.name, func(b *testing.B) {
			page, queries := benchmarkRead(b, ctx, e, db, tc.doc, "products", tc.vars)
			checkProductPage(b, db, page, "SELECT id,name FROM products WHERE tenant='A' AND id="+tc.id)
			b.ReportAllocs()
			for b.Loop() {
				success(b, e.Execute(ctx, tc.doc, "", tc.vars))
			}
			b.ReportMetric(float64(queries), "SQL/op")
		})
	}
}

// The index and data distribution are fixed so benchstat runs are comparable.
func BenchmarkConcurrentPage(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		exec(b, db, "CREATE TABLE bench_products(id INTEGER PRIMARY KEY,tenant VARCHAR(40),name VARCHAR(60))")
		b.Cleanup(func() { exec(b, db, "DROP TABLE bench_products") })
		exec(b, db, "CREATE INDEX bench_page ON bench_products(tenant,id)")
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		defer tx.Rollback()
		for i := range 100 {
			values := ""
			for j := range 100 {
				if j > 0 {
					values += ","
				}
				id := i*100 + j
				values += fmt.Sprintf("(%d,'tenant%d','item')", id, id%16)
			}
			if _, err = tx.Exec("INSERT INTO bench_products VALUES " + values); err != nil {
				b.Fatal(err)
			}
		}
		if err = tx.Commit(); err != nil {
			b.Fatal(err)
		}
		c := configured()
		c.Resources[0].Table = "bench_products"
		c.StripTablePrefixes = []string{"bench_"}
		e := setup(b, db, d, c)
		db.SetMaxOpenConns(8)
		ctx := context.WithValue(b.Context(), identity{}, "tenant1")
		const doc = "{products(limit:50){id name}}"
		page, queries := benchmarkRead(b, ctx, e, db, doc, "products", nil)
		checkProductPage(b, db, page, "SELECT id,name FROM bench_products WHERE tenant='tenant1' ORDER BY id LIMIT 50")
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				r := e.Execute(ctx, doc, "", nil)
				if len(r.Errors) > 0 {
					b.Error(r.Errors)
					return
				}
			}
		})
		b.StopTimer()
		b.ReportMetric(float64(queries), "SQL/op")
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "pages/s")
	})
}

// Compare the complete page before starting the benchmark timer.
func checkProductPage(b *testing.B, db *sql.DB, page []any, query string) {
	b.Helper()
	rows, err := db.Query(query)
	if err != nil {
		b.Fatal(err)
	}
	defer rows.Close()
	for _, item := range page {
		var id, name string
		if !rows.Next() {
			b.Fatal("unexpected product", item, rows.Err())
		}
		if err := rows.Scan(&id, &name); err != nil {
			b.Fatal(err)
		}
		row := item.(map[string]any)
		if row["id"] != id || row["name"] != name {
			b.Fatal(row, id, name)
		}
	}
	if rows.Next() || rows.Err() != nil {
		b.Fatal("incomplete page", rows.Err())
	}
}

// Start both subscribers before receiving either page. The ticker must not
// contribute polling delays to the measured startup and teardown cost.
func BenchmarkSharedSubscription(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		exec(b, db, "CREATE TABLE feed_rows(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8))")
		b.Cleanup(func() { exec(b, db, "DROP TABLE feed_rows") })
		exec(b, db, "INSERT INTO feed_rows VALUES(1,'A'),(2,'A'),(3,'B'),(4,'A')")
		e := setup(b, db, d, &engine.Config{Policy: policy, Refresh: time.Hour})
		plan, err := e.PrepareSubscription(b.Context(), `subscription{feedRows(follow:true,after:2,limit:1){id}}`, "", nil)
		if err != nil {
			b.Fatal(err)
		}
		var want [2]string
		for i, tenant := range []string{"A", "B"} {
			if err := db.QueryRow("SELECT id FROM feed_rows WHERE tenant_id="+d.Bind(1)+" AND id>2 ORDER BY id LIMIT 1", tenant).Scan(&want[i]); err != nil {
				b.Fatal(err)
			}
		}
		start := func(ctx context.Context, tenant string) <-chan *gql.Result {
			stream, err := plan.Start(context.WithValue(ctx, identity{}, tenant))
			if err != nil {
				b.Fatal(err)
			}
			return stream
		}
		b.ReportAllocs()
		for b.Loop() {
			ctx, cancel := context.WithCancel(b.Context())
			streams := [...]<-chan *gql.Result{start(ctx, "A"), start(ctx, "B")}
			for i, stream := range streams {
				result, ok := <-stream
				if !ok {
					b.Fatal("missing first frame")
				}
				rows := success(b, result)["feedRows"].([]any)
				if len(rows) != 1 || rows[0].(map[string]any)["id"] != want[i] {
					b.Fatal(rows)
				}
			}
			cancel()
			for _, stream := range streams {
				if _, ok := <-stream; ok {
					b.Fatal("frame after cancellation")
				}
			}
		}
		if n := db.Stats().InUse; n != 0 {
			b.Fatal("connections still in use", n)
		}
	})
}

// Same rows and policy for every workload. The mixed workload interleaves
// recurring operations with a scan larger than the document cache.
func BenchmarkDocumentTraffic(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant TEXT,name TEXT); WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<512) INSERT INTO products SELECT i,'A','item-'||i FROM n")
	ctx := context.WithValue(b.Context(), identity{}, "A")
	for _, kind := range []string{"Variables", "LongTemplate", "Literals", "Mixed"} {
		b.Run(kind, func(b *testing.B) {
			e := setup(b, db, sqlite.Dialect{}, configured())
			defer e.Retire()
			suffix := ""
			if kind == "LongTemplate" {
				// Increase the document size without changing the result or SQL.
				suffix = " #" + strings.Repeat("x", 4096)
			}
			var docs [1024]string
			var vars [1024]map[string]any
			for i := range docs {
				id := 1 + i%512
				if kind == "Mixed" {
					id = 1 + i/2
				}
				switch {
				case kind == "Literals" || kind == "Mixed" && i%2 != 0:
					docs[i] = fmt.Sprintf("query Product{products(id:%d){id name}}", id)
				default:
					name := "Product"
					if kind == "Mixed" {
						name += fmt.Sprint(i / 2 % 160)
					}
					docs[i] = "query " + name + "($id:ID!){products(id:$id){id name}}" + suffix
					vars[i] = map[string]any{"id": id}
				}
				rows := success(b, e.Execute(ctx, docs[i], "", vars[i]))["products"].([]any)
				if len(rows) != 1 || rows[0].(map[string]any)["id"] != fmt.Sprint(id) || rows[0].(map[string]any)["name"] != fmt.Sprint("item-", id) {
					b.Fatal(kind, i, rows)
				}
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				success(b, e.Execute(ctx, docs[i], "", vars[i]))
				i = (i + 1) % len(docs)
			}
		})
	}
}
