package gql2sql_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestTableCompiler(t *testing.T) {
	for _, tc := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{{"sqlite3", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
		t.Run(tc.driver, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("isolated database is not configured")
			}
			if tc.env == "" {
				dsn = ":memory:"
			}
			db := database(t, tc.driver, dsn)
			db.SetMaxOpenConns(1)
			for _, stmt := range []string{
				"CREATE TABLE countries(id INTEGER PRIMARY KEY, name VARCHAR(30) NOT NULL)",
				"CREATE TABLE products(id INTEGER PRIMARY KEY, country_id INTEGER, country_code VARCHAR(10) NOT NULL,price SMALLINT, tenant_id VARCHAR(8), FOREIGN KEY(country_id) REFERENCES countries(id))",
				"INSERT INTO countries VALUES(1,'CN'),(2,'US')",
				"INSERT INTO products VALUES(1,1,'CN',20,'A'),(2,2,'US',30,'A'),(3,2,'US',NULL,'A'),(100,2,'US',10,'A'),(101,1,'CN',80,'A'),(10,1,'CN',100,'B')",
			} {
				exec(t, db, stmt)
			}
			t.Cleanup(func() { exec(t, db, "DROP TABLE products"); exec(t, db, "DROP TABLE countries") })
			denyPrice, denyJoin := false, false
			cfg := engine.Config{Refresh: 20 * time.Millisecond, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				if denyJoin && a.Resource == "Product" && slices.Contains(a.Fields, "country_id") {
					return engine.Grant{}, errors.New("denied join key")
				}
				for _, f := range a.Fields {
					if denyPrice && f == "price" {
						return engine.Grant{}, errors.New("denied")
					}
				}
				return engine.Grant{Tenant: "A"}, nil
			}, OnError: func(_ context.Context, err error) { t.Log(err) }}
			e := setup(t, db, tc.dialect, &cfg)
			counter := &counting{Runner: db}
			const report = `query Report($last:ID!){products(distinct:[country_code],where:{id:{lteq:$last}},order_by:{count_id:desc}){country:country_code count_id avg_price} countries(limit:1){name first:products(limit:1,order_by:{id:desc}){id} other:products(limit:2,order_by:{id:asc}){id country{name}}}}`
			data := success(t, e.ExecuteOn(t.Context(), counter, report, "Report", map[string]any{"last": "100"}))
			if counter.queries.Load() != 1 {
				t.Fatalf("expected one SQL statement for both roots and their relations, got %d", counter.queries.Load())
			}
			groups := data["products"].([]any)
			first := groups[0].(map[string]any)
			if len(groups) != 2 || first["country"] != "US" || first["count_id"] != "3" {
				t.Fatal(groups)
			}
			var avg float64
			if _, err := fmt.Sscan(first["avg_price"].(string), &avg); err != nil || avg != 20 {
				t.Fatal(first)
			}
			parent := data["countries"].([]any)[0].(map[string]any)
			if parent["first"].([]any)[0].(map[string]any)["id"] != "101" || len(parent["other"].([]any)) != 2 {
				t.Fatal(parent)
			}
			related := success(t, e.ExecuteOn(t.Context(), counter, `{products(where:{country:{name:{eq:"CN"}}},order_by:{id:asc}){id} countries(where:{products:{price:{gte:100}}}){name}}`, "", nil))
			if fmt.Sprint(related["products"]) != "[map[id:1] map[id:101]]" || len(related["countries"].([]any)) != 0 || counter.queries.Load() != 2 {
				t.Fatal(related)
			}
			counter.queries.Store(0)
			denyJoin = true
			for _, doc := range []string{`{countries{products{id}}}`, `{products{country{name}}}`, `{products(where:{country:{name:{eq:"CN"}}}){id}}`} {
				if r := e.ExecuteOn(t.Context(), counter, doc, "", nil); len(r.Errors) == 0 || counter.queries.Load() != 0 {
					t.Fatal("relationship bypassed key policy", doc, r)
				}
			}
			denyJoin = false
			denyPrice = true
			if r := e.ExecuteOn(t.Context(), counter, `{products(order_by:{avg_price:desc}){count_id}}`, "", nil); len(r.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal(r)
			}
			denyPrice = false
			for _, doc := range []string{`{products{unknown}}`, `{products(distinct:[country_code]){price count_id}}`, `{products(where:{price:{unknown:1}}){id}}`} {
				if len(e.ExecuteOn(t.Context(), counter, doc, "", nil).Errors) == 0 {
					t.Fatalf("accepted %s", doc)
				}
			}
			intro := success(t, e.ExecuteOn(t.Context(), counter, `{__schema{types{name fields{name description args{name description}} inputFields{name description} enumValues{name description}}}}`, "", nil))
			docs := map[string][]string{}
			for _, value := range intro["__schema"].(map[string]any)["types"].([]any) {
				typ := value.(map[string]any)
				name := typ["name"].(string)
				if strings.HasPrefix(name, "__") {
					continue
				}
				for _, kind := range []string{"fields", "inputFields", "enumValues"} {
					fields, _ := typ[kind].([]any)
					for _, value := range fields {
						field := value.(map[string]any)
						f := field["name"].(string)
						if field["description"] == nil || field["description"] == "" {
							t.Fatalf("missing description for %s.%s", name, f)
						}
						docs[name] = append(docs[name], f)
						args, _ := field["args"].([]any)
						for _, value := range args {
							arg := value.(map[string]any)
							if arg["description"] == nil || arg["description"] == "" {
								t.Fatalf("missing description for %s.%s(%v)", name, f, arg["name"])
							}
							docs[name+"."+f] = append(docs[name+"."+f], arg["name"].(string))
						}
					}
				}
			}
			for parent, expected := range map[string][]string{
				"Product":        {"country_code", "count_id", "avg_price", "country"},
				"ProductWhere":   {"id", "country", "and", "or", "not"},
				"IDComparison":   {"lteq", "in"},
				"ProductOrderBy": {"count_id", "price"}, "ProductDistinct": {"country_code"},
				"Query.products":    {"where", "distinct", "order_by", "limit", "after", "offset"},
				"Mutation.products": {"insert", "update", "upsert", "delete", "where"},
				"Subscription":      {"products", "products_by_id"},
			} {
				for _, name := range expected {
					if !slices.Contains(docs[parent], name) {
						t.Fatalf("missing %s.%s from introspection", parent, name)
					}
				}
			}
			unknown := e.ExecuteOn(t.Context(), counter, `query Filter($w:ProductWhere!){products(where:$w){id}}`, "Filter", map[string]any{"w": map[string]any{"hidden": 1}})
			if len(unknown.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal("undocumented variable field was accepted or caused SQL")
			}
			run := func(doc string) []any { return success(t, e.Execute(t.Context(), doc, "", nil))["products"].([]any) }
			add := run(`mutation{products(insert:{id:110,country_code:"CA",price:25}){id price}}`)
			if len(add) != 1 || add[0].(map[string]any)["id"] != "110" {
				t.Fatal(add)
			}
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			writes := &counting{Runner: tx}
			mod := success(t, e.ExecuteOn(t.Context(), writes, `mutation{products(update:{price:32},where:{id:{eq:110}}){id price}}`, "", nil))["products"].([]any)
			if len(mod) != 1 || mod[0].(map[string]any)["price"] != 32 || writes.queries.Load() != 1 {
				t.Fatal(mod, writes.queries.Load())
			}
			var wantExec int32
			if tc.driver == "mysql" {
				wantExec = 1 // UPDATE followed by SELECT. The other two use UPDATE RETURNING.
			}
			if writes.execs.Load() != wantExec {
				t.Fatalf("additional writes: got %d, want %d", writes.execs.Load(), wantExec)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			cleared := run(`mutation{products(update:{price:null},where:{id:{eq:110}}){price country_code}}`)
			if cleared[0].(map[string]any)["price"] != nil || cleared[0].(map[string]any)["country_code"] != "CA" {
				t.Fatal(cleared)
			}
			up := run(`mutation{products(upsert:{id:110,country_code:"CA",price:11}){price}}`)
			if len(up) != 1 || up[0].(map[string]any)["price"] != 11 {
				t.Fatal(up)
			}
			nulled := success(t, e.Execute(t.Context(), `mutation Clear($patch:ProductPatch!){products(update:$patch,where:{id:{eq:110}}){price country_code}}`, "Clear", map[string]any{"patch": map[string]any{"price": nil}}))["products"].([]any)
			if row := nulled[0].(map[string]any); row["price"] != nil || row["country_code"] != "CA" {
				t.Fatal(nulled)
			}
			if r := e.Execute(t.Context(), `mutation{a:products(update:{price:99},where:{id:{eq:110}}){id} b:products(insert:{id:110,country_code:"CA"}){id}}`, "", nil); len(r.Errors) == 0 {
				t.Fatal("expected rollback")
			}
			prev := run(`mutation{products(delete:true,where:{id:{eq:110}}){id price}}`)
			if len(prev) != 1 || prev[0].(map[string]any)["price"] != nil {
				t.Fatal(prev)
			}
			bulk := run(`mutation{products(insert:[{id:120,country_code:"GB"},{id:121,country_code:"GB"}]){id}}`)
			if len(bulk) != 2 {
				t.Fatal(bulk)
			}
			if r := e.Execute(t.Context(), `mutation{products(insert:[{id:122,country_code:"GB"},{id:120,country_code:"GB"}]){id}}`, "", nil); len(r.Errors) == 0 {
				t.Fatal("duplicate key should roll back the whole batch")
			}
			if got := success(t, e.Execute(t.Context(), `{products_by_id(id:122){id}}`, "", nil)); got["products_by_id"] != nil {
				t.Fatal(got)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sub, err := e.Subscribe(ctx, `subscription{products_by_id(id:1){country_code}}`, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case snap := <-sub:
				if !reflect.DeepEqual(success(t, snap)["products_by_id"], map[string]any{"country_code": "CN"}) {
					t.Fatal(snap)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("subscription timed out")
			}
		})
	}
}
