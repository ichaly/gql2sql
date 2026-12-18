package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
)

func TestReferences(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY, tenant VARCHAR(8), name VARCHAR(24))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES (1,'A','one'),(2,'A','two'),(3,'B','other')")
		api := setup(t, db, d, configured())
		counter := &counting{Runner: db}
		sources := cmsmeta.Sources{"products": {"name"}}
		type row = map[string]any
		ref := func(id string) row { return row{"products": row{"id": id, "fields": []any{"name"}}} }
		items := make([]any, 10)
		for i := range items {
			items[i] = ref(fmt.Sprint(2 - i%2))
		}
		items[0].(row)["products"].(row)["element"] = "heading"
		items[1] = row{"prompt": "quote"}
		resolve, err := sources.Bind(api, counter, row{"attachments": items})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		check := func(first string) {
			t.Helper()
			before := counter.queries.Load()
			got, err := resolve(ctx)
			if err != nil || counter.queries.Load() != before+1 {
				t.Fatal(err, counter.queries.Load())
			}
			records := got.(row)["attachments"].([]row)
			if len(records) != 10 {
				t.Fatal(records)
			}
			for i, r := range records {
				want := row{"collection": "products", "id": fmt.Sprint(2 - i%2), "snapshot": row{"id": fmt.Sprint(2 - i%2), "name": []string{first, "one"}[i%2]}}
				if i == 0 {
					want["element"] = "heading"
					want["fields"] = []string{"name"}
				}
				if i == 1 {
					want = row{"prompt": "quote"}
				}
				a, _ := json.Marshal(r)
				b, _ := json.Marshal(want)
				if string(a) != string(b) {
					t.Fatalf("%d got %s want %s", i, a, b)
				}
			}
		}
		check("two")
		exec(t, db, "UPDATE products SET name='changed' WHERE id=2")
		check("changed")
		if got, err := resolve(context.WithValue(ctx, identity{}, "B")); err == nil || got != nil {
			t.Fatal(got, err)
		}
		for _, v := range []row{{}, {"attachments": append(items, ref("1"))}, {"attachments": []any{row{"prompt": " "}}}, {"attachments": []any{row{"products": row{"id": "1", "fields": []any{"tenant"}}}}}, {"attachments": []any{row{"prompt": "x", "products": ref("1")}}}} {
			if _, err := sources.Bind(api, counter, v); err == nil {
				t.Fatal(v)
			}
		}
		for _, v := range []row{{"page": row{"collection": "products", "item": "3"}}, {"attachments": []any{ref("1"), ref("3")}}} {
			load, err := sources.Bind(api, counter, v)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := load(ctx); err == nil || got != nil {
				t.Fatal(got, err)
			}
		}
	})
}

func BenchmarkReferences(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		b.Cleanup(func() { exec(b, db, "DROP TABLE products") })
		type row = map[string]any
		items := []any{}
		for i := 10; i > 0; i-- {
			exec(b, db, fmt.Sprintf("INSERT INTO products VALUES(%d,'A','row%d')", i, i))
			items = append(items, row{"products": row{"id": fmt.Sprint(i), "fields": []any{"name"}}})
		}
		api := setup(b, db, d, configured())
		ctx := context.WithValue(b.Context(), identity{}, "A")
		sources := cmsmeta.Sources{"products": {"name"}}
		for _, n := range []int{1, 10} {
			b.Run(fmt.Sprintf("batch%d", n), func(b *testing.B) {
				counter := &counting{Runner: db}
				var loads []func(context.Context) (any, error)
				for i := 0; i < len(items); i += n {
					fn, err := sources.Bind(api, counter, row{"attachments": items[i : i+n]})
					if err != nil {
						b.Fatal(err)
					}
					loads = append(loads, fn)
				}
				index := 10
				for _, load := range loads {
					got, err := load(ctx)
					if err != nil {
						b.Fatal(err)
					}
					for _, a := range got.(row)["attachments"].([]row) {
						snap := a["snapshot"].(row)
						if snap["id"] != fmt.Sprint(index) || snap["name"] != fmt.Sprint("row", index) {
							b.Fatal(snap)
						}
						index--
					}
				}
				if index != 0 {
					b.Fatal(index)
				}
				counter.queries.Store(0)
				b.ReportAllocs()
				for b.Loop() {
					for _, load := range loads {
						if _, err := load(ctx); err != nil {
							b.Fatal(err)
						}
					}
				}
				b.ReportMetric(float64(counter.queries.Load())/float64(b.N), "SQL/op")
			})
		}
	})
}
