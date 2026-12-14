package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Read operations and variables directly from the versioned specification.
func TestSpecification(t *testing.T) {
	docs := map[string][]string{}
	files, err := filepath.Glob("docs/spec/[0-2][0-9]-*.md")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile("(?ms)^## ([A-Z][0-9]{2}) [^\n]*\n.*?\x60\x60\x60graphql\n(.*?)\n\x60\x60\x60\n\n- 变量 \x60([^\x60]+)\x60")
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range block.FindAllStringSubmatch(string(data), -1) {
			docs[m[1]] = m
		}
	}
	if len(docs) != 72 {
		t.Fatalf("parsed %d cases", len(docs))
	}
	const first = `{"products":[{"id":"1"}]}`
	const second = `{"products":[{"id":"2"}]}`
	const both = `{"products":[{"id":"1"},{"id":"2"}]}`
	results := []struct{ id, want string }{
		{"Q01", `{"products":[{"id":"1","name":"茶"}]}`},
		{"Q02", `{"list":[{"__typename":"Products","id":"1"},{"__typename":"Products","id":"2"}],"news":[{"id":"1"}]}`},
		{"Q03", `{"a":[{"id":"1"}],"b":[]}`}, {"Q04", `{"orderItems":[{"line":2}]}`},
		{"I04", `{"orderItems":[{"line":1,"orderId":"7"},{"line":2,"orderId":"7"}]}`},
		{"R01", `{"orderItems":[{"line":1,"product":{"category":{"name":"饮品"},"name":"茶"}},{"line":2,"product":{"category":{"name":"饮品"},"name":"咖啡"}}]}`},
		{"A02", `{"products":[{"categoryId":"7","countRows":"2"}]}`},
		{"Q06", `{"products":[{"price":11}]}`},
		{"F01", first}, {"F02", both}, {"F03", first}, {"F04", first}, {"F05", both},
		{"O02", both}, {"O01", `{"products":[{"id":"2"},{"id":"1"}]}`}, {"P01", second}, {"P02", second},
		{"P04", `{"categories":[{"id":"7","products":[{"id":"2"}]},{"id":"8","products":[]}]}`},
		{"R03", `{"products":[{"labels":[{"name":"热卖"}]}]}`},
		{"J01", `{"products":[{"doc":{"rank":2,"title":"春"}}]}`},
		{"H01", first},
		{"H02", `{"categories":[{"id":"7","products":[{"id":"1"}]},{"id":"8","products":[]}]}`},
		{"R02", `{"categories":[{"id":"7","products":[{"id":"2"}]},{"id":"8","products":[]}]}`},
		{"A01", `{"products":[{"countRows":"2","sumPrice":"30"}]}`}, {"A03", second},
		{"M01", `{"products":[{"id":"4"},{"id":"5"}]}`}, {"M02", `{"products":[{"id":"4"}]}`},
		{"M03", `{"products":[{"id":"1","name":"绿茶"}]}`}, {"M04", `{"products":[{"id":"1","price":12}]}`},
		{"M05", `{"products":[{"name":"新茶"}]}`}, {"M07", `{"products":[{"id":"1","price":11},{"id":"2","price":22}]}`}, {"M08", `{"first":[{"name":"茶"}],"second":[{"name":"咖啡"}]}`},
		{"M09", `{"a":[{"price":11}],"b":[{"price":12}]}`},
		{"N01", `{"products":[{"category":{"id":"7"}}]}`},
		{"N02", `{"products":[{"category":{"name":"粮食"}}]}`},
		{"N03", `{"categories":[{"id":"9"},{"id":"10"}]}`}, {"N04", `{"products":[{"category":{"name":"冷饮"}}]}`},
		{"D01", `{"products":[{"id":"1","name":"茶"},{"id":"2","name":"咖啡"}]}`},
		{"V01", `{"products":[{"name":"茶"}]}`}, {"V02", `{"a":[{"id":"1","name":"茶"}],"b":[{"id":"2","name":"咖啡"}]}`},
		{"C02", `{"products":[{"category":{"name":"饮品"},"id":"1","name":"茶"}]}`},
	}
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols, rows string }{
			{"news", "id INTEGER PRIMARY KEY, tenant_id VARCHAR(8)", "(1,'A')"},
			{"categories", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(32),parent_id INTEGER, FOREIGN KEY(parent_id) REFERENCES categories(id)", "(7,'A','饮品',NULL),(8,'A','冷饮',7)"},
			{"products", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,name VARCHAR(32) NOT NULL CHECK(trim(name)<>''),price SMALLINT, category_id INTEGER, FOREIGN KEY(category_id) REFERENCES categories(id)", "(1,'A','茶',10,7),(2,'A','咖啡',20,7),(3,'B','茶',30,NULL)"},
			{"labels", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(32)", "(9,'A','热卖')"},
			{"product_labels", "product_id INTEGER NOT NULL,label_id INTEGER NOT NULL,tenant_id VARCHAR(8) NOT NULL,PRIMARY KEY(product_id,label_id),FOREIGN KEY(product_id) REFERENCES products(id) ON DELETE CASCADE, FOREIGN KEY(label_id) REFERENCES labels(id) ON DELETE CASCADE", "(1,9,'A')"},
			{"orders", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(8)", "(7,'A')"},
			{"biz_shop_order_items", "order_id INTEGER NOT NULL,line SMALLINT NOT NULL,product_id INTEGER,tenant_id VARCHAR(8),PRIMARY KEY(order_id,line),FOREIGN KEY(order_id) REFERENCES orders(id),FOREIGN KEY(product_id) REFERENCES products(id) ON DELETE CASCADE", "(7,1,1,'A'),(7,2,2,'A')"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"("+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
			exec(t, db, "INSERT INTO "+table.name+" VALUES "+table.rows)
		}
		exec(t, db, "ALTER TABLE products ADD COLUMN doc JSON")
		exec(t, db, `UPDATE products SET doc='{"rank":2,"title":"春"}' WHERE id=1`)
		type restricted struct{}
		type categoryScope struct{}
		type revoked struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if flag, ok := ctx.Value(revoked{}).(*atomic.Bool); ok && flag.Load() {
				return engine.Grant{}, errors.New("revoked")
			}
			grant, err := policy(ctx, a)
			if value, ok := ctx.Value(categoryScope{}).(string); ok && a.Resource == "Category" {
				if value == "deny" && slices.Contains(a.Filters, "name") {
					return engine.Grant{}, errors.New("denied")
				}
				grant.Match = map[string]any{"id": 8}
			}
			if ctx.Value(restricted{}) != nil && a.Resource == "Product" {
				if a.Action == "delete" || slices.Contains(a.Reads, "price") {
					return engine.Grant{}, errors.New("denied")
				}
				grant.Match = map[string]any{"id": 1}
			}
			return grant, err
		}, Refresh: 20 * time.Millisecond, StripTablePrefixes: []string{"biz_", "biz_shop_"}, Discovery: &engine.Discovery{CompositeReads: true}}
		e := setup(t, db, d, &cfg)
		read := func(t *testing.T, id string) (string, map[string]any) {
			t.Helper()
			m := docs[id]
			var vars map[string]any
			if err := json.Unmarshal([]byte(m[3]), &vars); err != nil {
				t.Fatal(err)
			}
			return m[2], vars
		}
		for _, tc := range results {
			t.Run(tc.id, func(t *testing.T) {
				tx, err := db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if stmt := map[string]string{"F04": "UPDATE products SET price=NULL WHERE id=2", "Q06": "UPDATE products SET price=11 WHERE id=1"}[tc.id]; stmt != "" {
					if _, err := tx.Exec(stmt); err != nil {
						t.Fatal(err)
					}
				}
				doc, vars := read(t, tc.id)
				check := func(tenant, want string) {
					counter := &counting{Runner: tx}
					ctx := context.WithValue(t.Context(), identity{}, tenant)
					if tc.id == "H01" || tc.id == "H02" {
						ctx = context.WithValue(ctx, restricted{}, true)
					}
					data := success(t, e.ExecuteOn(ctx, counter, doc, "", vars))
					got, err := json.Marshal(data)
					if err != nil || string(got) != want {
						t.Fatalf("got %s, want %s (%v)", got, want, err)
					}
					if tc.id == "M07" && (counter.queries.Load() != 2 || counter.execs.Load() != 1) {
						t.Fatal("batch statement budget")
					}
					if !strings.HasPrefix(doc, "mutation") && (counter.queries.Load() != 1 || counter.execs.Load() != 0) {
						t.Fatal("expected one query")
					}
				}
				check("A", tc.want)
				switch tc.id {
				case "Q01", "Q06", "M03", "C02", "V01":
					check("B", `{"products":[]}`)
				case "F02", "F03":
					check("B", `{"products":[{"id":"3"}]}`)
				case "F05":
					check("B", `{"products":[]}`)
				}
			})
		}
		t.Run("M07 validation", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			for _, id := range []string{"1", "3"} {
				q := `mutation{products(changes:[{id:1,patch:{price:5}},{id:` + id + `,patch:{name:"Hidden"}}]){id}}`
				counter := &counting{Runner: db}
				if r := e.ExecuteOn(ctx, counter, q, "", nil); len(r.Errors) == 0 || counter.execs.Load() != 0 {
					t.Fatal(r.Errors)
				}
			}
		})
		t.Run("N03 reversed", func(t *testing.T) {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			counter := &counting{Runner: tx}
			doc := `mutation{categories(insert:[{id:10,name:"Child",parentId:9},{id:9,name:"Parent",parentId:7}]){id parentId}}`
			data := success(t, e.ExecuteOn(context.WithValue(t.Context(), identity{}, "A"), counter, doc, "", nil))
			got, _ := json.Marshal(data)
			if string(got) != `{"categories":[{"id":"9","parentId":"7"},{"id":"10","parentId":"9"}]}` || counter.execs.Load() != 1 {
				t.Fatal(string(got), counter.execs.Load())
			}
		})
		t.Run("nested rollback", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			for _, test := range []struct{ doc, expected string }{
				{`mutation{products(insert:{id:4,name:"水",category:{connect:7,insert:{id:9,name:"粮食"}}}){id}}`, "choose exactly one"},
				{`mutation{categories(insert:[{id:9,parentId:10},{id:10,parentId:9}]){id}}`, "cyclic insert"},
				{`mutation{products(insert:{id:4,name:"水",category:{connect:99}}){id}}`, "relation target unavailable"},
				{`mutation{products(insert:{id:1,name:"水",category:{insert:{id:9,name:"粮食"}}}){id}}`, ""},
			} {
				r := e.Execute(ctx, test.doc, "", nil)
				if len(r.Errors) == 0 || !strings.Contains(r.Errors[0].Message, test.expected) {
					t.Fatal(r.Errors)
				}
				var count int
				if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM categories WHERE id=9)+(SELECT COUNT(*) FROM products WHERE id=4)").Scan(&count); err != nil || count != 0 {
					t.Fatal(err, count)
				}
			}
		})
		t.Run("O02 scope", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			counter := &counting{Runner: db}
			doc, vars := read(t, "O02")
			if r := e.ExecuteOn(context.WithValue(ctx, categoryScope{}, "deny"), counter, doc, "", vars); len(r.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal("expected denial before SQL")
			}
			got, _ := json.Marshal(success(t, e.ExecuteOn(context.WithValue(ctx, categoryScope{}, "hidden"), counter, doc, "", vars)))
			if string(got) != both || counter.queries.Load() != 1 {
				t.Fatal(string(got))
			}
			if r := e.Execute(ctx, "{categories(orderBy:{products:{name:asc}}){id}}", "", nil); len(r.Errors) == 0 {
				t.Fatal("collection ordering accepted")
			}
			exec(t, db, "UPDATE products SET category_id=8 WHERE id=2")
			t.Cleanup(func() { exec(t, db, "UPDATE products SET category_id=7 WHERE id=2") })
			query := `{products(where:{price:{gt:5}},orderBy:{category:{id:desc}}){id category{id}}}`
			got, _ = json.Marshal(success(t, e.Execute(ctx, query, "", nil)))
			if string(got) != `{"products":[{"category":{"id":"8"},"id":"2"},{"category":{"id":"7"},"id":"1"}]}` {
				t.Fatal(string(got))
			}
		})
		for _, id := range []string{"D02", "H03"} {
			t.Run(id, func(t *testing.T) {
				doc, vars := read(t, id)
				ctx := context.WithValue(context.WithValue(t.Context(), identity{}, "A"), restricted{}, true)
				counter := &counting{Runner: db}
				r := e.ExecuteOn(ctx, counter, doc, "", vars)
				if len(r.Errors) == 0 || !strings.Contains(r.Errors[0].Message, "access denied") || counter.queries.Load()+counter.execs.Load() != 0 {
					t.Fatal(r.Errors)
				}
			})
		}
		t.Run("H04", func(t *testing.T) {
			doc, vars := read(t, "H04")
			copy := cfg
			copy.Documents = []string{doc}
			target := setup(t, db, d, &copy)
			ctx := context.WithValue(t.Context(), identity{}, "A")
			got, _ := json.Marshal(success(t, target.Execute(ctx, doc, "", vars)))
			if string(got) != both {
				t.Fatal(string(got))
			}
			for _, id := range []string{"Q01", "M03"} {
				q, v := read(t, id)
				r := target.Execute(ctx, q, "", v)
				if len(r.Errors) == 0 || r.Errors[0].Message != "unregistered document" {
					t.Fatal(r.Errors)
				}
			}
		})
		t.Run("H06", func(t *testing.T) {
			doc, vars := read(t, "H06")
			other := setup(t, db, d, &cfg)
			for i := range 12 {
				t.Run("tenant", func(t *testing.T) {
					t.Parallel()
					tenant, want := "A", first
					if i%2 == 1 {
						tenant, want = "B", `{"products":[]}`
					}
					target := e
					if i%3 == 1 {
						target = other
					}
					data := success(t, target.Execute(context.WithValue(t.Context(), identity{}, tenant), doc, "", vars))
					got, _ := json.Marshal(data)
					if string(got) != want {
						t.Fatalf("tenant %s got %s", tenant, got)
					}
				})
			}
		})
		for _, id := range []string{"I01", "I02", "I03"} {
			t.Run(id, func(t *testing.T) {
				counter := &counting{Runner: db}
				doc, vars := read(t, id)
				data := success(t, e.ExecuteOn(t.Context(), counter, doc, "", vars))
				if counter.queries.Load()+counter.execs.Load() != 0 {
					t.Fatal("introspection ran SQL")
				}
				keys := func(list any) map[string]map[string]any {
					out := map[string]map[string]any{}
					for _, item := range list.([]any) {
						m := item.(map[string]any)
						out[m["name"].(string)] = m
					}
					return out
				}
				switch id {
				case "I01":
					for _, root := range []string{"Query", "Mutation", "Subscription"} {
						if data["__schema"].(map[string]any)[strings.ToLower(root)+"Type"].(map[string]any)["name"] != root {
							t.Fatal(root)
						}
					}
				case "I02":
					roots := keys(data["__type"].(map[string]any)["fields"])
					f := roots["products"]
					if roots["products_by_id"] != nil || keys(f["args"])["id"]["description"] == nil {
						t.Fatal(roots)
					}
					typ := f["type"].(map[string]any)
					for _, kind := range []string{"NON_NULL", "LIST", "NON_NULL"} {
						if typ["kind"] != kind {
							t.Fatal(typ)
						}
						typ = typ["ofType"].(map[string]any)
					}
					if typ["name"] != "Products" {
						t.Fatal(typ)
					}
				case "I03":
					fields := keys(data["__type"].(map[string]any)["inputFields"])
					directives := keys(data["__schema"].(map[string]any)["directives"])
					if fields["price"] == nil || fields["tenantId"] != nil || directives["skip"] == nil || directives["include"] == nil {
						t.Fatal(data)
					}
				}
			})
		}
		t.Run("P03", func(t *testing.T) {
			doc, vars := read(t, "P03")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			counter := &counting{Runner: db}
			page := success(t, e.ExecuteOn(ctx, counter, doc, "", vars))["products"].([]any)
			row := page[0].(map[string]any)
			if len(page) != 1 || row["id"] != "2" || counter.queries.Load() != 1 {
				t.Fatal(page)
			}
			next := `query($last:ID!){products(after:$last,orderBy:{price:desc},limit:1){id}}`
			vars["last"] = row["cursor"]
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, next, "", vars)))
			if string(got) != first || counter.queries.Load() != 2 {
				t.Fatal(string(got))
			}
			for _, invalid := range []string{strings.Replace(next, "desc", "asc", 1), strings.Replace(next, "limit:1", "where:{id:{eq:1}}", 1), next} {
				tenant := ctx
				if invalid == next {
					tenant = context.WithValue(ctx, identity{}, "B")
				}
				if len(e.ExecuteOn(tenant, counter, invalid, "", vars).Errors) == 0 || counter.queries.Load() != 2 {
					t.Fatal("cursor accepted outside scope")
				}
			}
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec("INSERT INTO products(id,tenant_id,name,price) VALUES (4,'A','Low',10),(5,'A','Missing',NULL),(6,'A','Missing',NULL)"); err != nil {
				t.Fatal(err)
			}
			for _, direction := range []string{"asc", "desc"} {
				query := "query($after:ID){products(orderBy:{price:" + direction + "},limit:1,after:$after){id cursor}}"
				all := success(t, e.ExecuteOn(ctx, tx, "{products(orderBy:{price:"+direction+"}){id}}", "", nil))["products"].([]any)
				values := map[string]any{}
				for _, want := range all {
					batch := success(t, e.ExecuteOn(ctx, tx, query, "", values))["products"].([]any)
					if len(batch) != 1 || batch[0].(map[string]any)["id"] != want.(map[string]any)["id"] {
						t.Fatal(direction, batch, want)
					}
					values["after"] = batch[0].(map[string]any)["cursor"]
				}
				if len(success(t, e.ExecuteOn(ctx, tx, query, "", values))["products"].([]any)) != 0 {
					t.Fatal("cursor repeated last row")
				}
			}
		})
		t.Run("L02", func(t *testing.T) {
			doc, vars := read(t, "L02")
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
			defer cancel()
			stream, err := e.Subscribe(ctx, doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, stream, `{"products":[]}`)
			exec(t, db, "INSERT INTO products(id,tenant_id,name) VALUES(4,'A','Next')")
			t.Cleanup(func() { exec(t, db, "DELETE FROM products WHERE id=4") })
			select {
			case r := <-stream:
				row := success(t, r)["products"].([]any)[0].(map[string]any)
				if row["id"] != "4" || row["cursor"] == nil {
					t.Fatal(row)
				}
				cancel()
				frame(t, stream, "")
				vars["last"] = row["cursor"]
				again, err := e.Subscribe(context.WithValue(t.Context(), identity{}, "A"), doc, "", vars)
				if err != nil {
					t.Fatal(err)
				}
				frame(t, again, `{"products":[]}`)
			case <-time.After(3 * time.Second):
				t.Fatal("no new row")
			}
		})
		t.Run("L03 revoke during subscription", func(t *testing.T) {
			doc, vars := read(t, "L03")
			var flag atomic.Bool
			ctx := context.WithValue(context.WithValue(t.Context(), identity{}, "A"), revoked{}, &flag)
			stream, err := e.Subscribe(ctx, doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, stream, first)
			flag.Store(true)
			select {
			case r, ok := <-stream:
				if !ok || len(r.Errors) == 0 || r.Data != nil {
					t.Fatalf("expected terminal denial, got %v", r)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no authorization refresh")
			}
			frame(t, stream, "")
		})
		t.Run("L03", func(t *testing.T) {
			doc, vars := read(t, "L03")
			a, stop := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
			defer stop()
			one, err := e.Subscribe(a, doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			two, err := e.Subscribe(context.WithValue(t.Context(), identity{}, "B"), doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, one, first)
			frame(t, two, `{"products":[{"id":"3"}]}`)
			stop()
			frame(t, one, "")
			exec(t, db, "DELETE FROM products WHERE id=3")
			frame(t, two, `{"products":[]}`)
		})
		t.Run("L01", func(t *testing.T) {
			doc, vars := read(t, "L01")
			stream, err := e.Subscribe(context.WithValue(t.Context(), identity{}, "A"), doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, stream, `{"products":[{"id":"1","price":10}]}`)
			exec(t, db, "UPDATE products SET price=11 WHERE id=1")
			frame(t, stream, `{"products":[{"id":"1","price":11}]}`)
			exec(t, db, "DELETE FROM products WHERE id=1")
			frame(t, stream, `{"products":[]}`)
		})
	})
}
func frame(t *testing.T, stream <-chan *gql.Result, want string) {
	t.Helper()
	select {
	case r, ok := <-stream:
		if !ok && want == "" {
			return
		}
		if !ok {
			t.Fatal("closed early")
		}
		got, err := json.Marshal(success(t, r))
		if err != nil || string(got) != want {
			t.Fatalf("got %s want %s", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subscription timeout")
	}
}
