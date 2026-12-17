package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func benchmarkDatabases(b *testing.B, run func(*testing.B, *sql.DB, catalog.Dialect)) {
	for _, test := range []struct {
		name, env string
		d         catalog.Dialect
	}{{"sqlite3", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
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
		success(b, e.Execute(ctx, doc, "", nil))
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
	})
}
