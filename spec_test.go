package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
)

type recordQuery struct {
	engine.Runner
	query string
	args  []any
}

func (my *recordQuery) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	my.query, my.args = query, args
	return my.Runner.QueryContext(ctx, query, args...)
}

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
			if docs[m[1]] != nil {
				t.Fatalf("duplicate case %s", m[1])
			}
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
		{"T01", `{"categories":[{"walk":[{"id":"7"}]}]}`},
		{"T02", `{"categories":[{"walk":[{"id":"8","products":[{"countRows":"0"}]}]}]}`},
		{"A02", `{"products":[{"categoryId":"7","countRows":"2"}]}`},
		{"Q05", `{"publicProducts":[{"name":"茶"}]}`},
		{"Q06", `{"products":[{"price":11}]}`},
		{"F01", first}, {"F02", both}, {"F03", first}, {"F04", first}, {"F05", both},
		{"O02", both}, {"O01", `{"products":[{"id":"2"},{"id":"1"}]}`}, {"P01", second}, {"P02", second},
		{"P04", `{"categories":[{"id":"7","products":[{"id":"2"}]},{"id":"8","products":[]}]}`},
		{"R04", `{"feed":[{"subject":{"__typename":"Products","name":"茶"}}]}`},
		{"R03", `{"products":[{"labels":[{"name":"热卖"}]}]}`},
		{"X01", `{"products":[{"discounted":8}]}`}, {"X02", `{"products":[{"categoryName":"饮品"}]}`},
		{"B01", `{"products":[{"id":"1"}]}`}, {"B02", `{"products":[{"tags":[]}]}`},
		{"J01", `{"products":[{"doc":{"rank":2,"title":"春"}}]}`},
		{"J02", first}, {"J04", `{"products":[{"sumRank":"3"}]}`}, {"J05", `{"products":[{"doc":{"rank":4,"title":"春"}}]}`},
		{"H01", first},
		{"H02", `{"categories":[{"id":"7","products":[{"id":"1"}]},{"id":"8","products":[]}]}`},
		{"R02", `{"categories":[{"id":"7","products":[{"id":"2"}]},{"id":"8","products":[]}]}`},
		{"A01", `{"products":[{"countRows":"2","sumPrice":"30"}]}`}, {"A03", second},
		{"M01", `{"products":[{"id":"4"},{"id":"5"}]}`}, {"M02", `{"products":[{"id":"4"}]}`},
		{"M03", `{"products":[{"id":"1","name":"绿茶"}]}`}, {"M04", `{"products":[{"id":"1","price":12}]}`},
		{"M05", `{"products":[{"name":"新茶"}]}`}, {"M06", `{"products":[{"name":"茶"}]}`}, {"M07", `{"products":[{"id":"1","price":11},{"id":"2","price":22}]}`}, {"M08", `{"first":[{"name":"茶"}],"second":[{"name":"咖啡"}]}`},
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
			{"feed", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),kind VARCHAR(32),item_id INTEGER", "(1,'A','product',1)"},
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
		texts, ints, empty, initial := "JSON", "JSON", "'[]'", `tags='["茶叶"]',scores='[9,9]'`
		if _, ok := d.(postgres.Dialect); ok {
			texts, ints, empty, initial = "TEXT[]", "INTEGER[]", "'{}'", `tags=ARRAY['茶叶'],scores=ARRAY[9,9]`
		}
		exec(t, db, "ALTER TABLE products ADD COLUMN tags "+texts)
		exec(t, db, "ALTER TABLE products ADD COLUMN scores "+ints)
		exec(t, db, "UPDATE products SET tags="+empty+" WHERE id<>1")
		exec(t, db, "UPDATE products SET "+initial+" WHERE id=1")
		exec(t, db, "ALTER TABLE products ADD COLUMN doc JSON")
		exec(t, db, `UPDATE products SET doc='{"rank":2,"title":"春"}' WHERE id=1`)
		exec(t, db, `UPDATE products SET doc='{"rank":1}' WHERE id=2`)
		exec(t, db, "CREATE VIEW public_products AS SELECT id,tenant_id,name,price FROM products")
		t.Cleanup(func() { exec(t, db, "DROP VIEW public_products") })
		type denyField struct{}
		type restricted struct{}
		type categoryScope struct{}
		type revoked struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if flag, ok := ctx.Value(revoked{}).(*atomic.Bool); ok && flag.Load() {
				return engine.Grant{}, errors.New("revoked")
			}
			if denied, ok := ctx.Value(denyField{}).(string); ok && slices.Contains(a.Fields(), denied) {
				return engine.Grant{}, errors.New("denied")
			}
			grant, err := policy(ctx, a)
			if value, ok := ctx.Value(categoryScope{}).(string); ok && a.Resource == "Categories" {
				if value == "read" && slices.Contains(a.Reads, "name") {
					return engine.Grant{}, errors.New("denied")
				}
				if value == "deny" && slices.Contains(a.Filters, "name") {
					return engine.Grant{}, errors.New("denied")
				}
				grant.Match = map[string]any{"id": 8}
			}
			if ctx.Value(restricted{}) != nil && a.Resource == "Products" {
				if a.Action == "delete" || slices.Contains(a.Reads, "price") {
					return engine.Grant{}, errors.New("denied")
				}
				grant.Match = map[string]any{"id": 1}
			}
			return grant, err
		}, Refresh: 20 * time.Millisecond, StripTablePrefixes: []string{"biz_", "biz_shop_"}, Discovery: &engine.Discovery{CompositeReads: true, Overrides: []engine.Resource{
			{Table: "feed", Writable: []string{}, Operations: []string{"list", "get", "count"}, Polymorphic: map[string]engine.Polymorphic{"subject": {Kind: "kind", ID: "item_id", Targets: map[string]string{"product": "products", "category": "categories"}}}},
			{Table: "public_products", View: &engine.View{Key: "id"}, Fields: []string{"id", "name"}},
			{Table: "products", Computed: map[string]engine.Computed{
				"categoryName": {Relation: "category", Column: "name", Description: "可见的分类名。"},
				"discounted": {Column: "price", Description: "折后价格。", Type: gql.Int, Args: map[string]engine.Parameter{"percent": {Type: gql.Int, Description: "优惠百分比，0 至 100。", Valid: func(v any) bool { n, ok := v.(int); return ok && n >= 0 && n <= 100 }}}, SQL: func(price string, bind func(string) string) string {
					return "ROUND(" + price + "*(100.0-" + bind("percent") + ")/100.0)"
				}},
			}, Arrays: map[string]engine.Array{"tags": {Type: gql.String}, "scores": {Type: gql.Int}}, JSONKeys: map[string]map[string]engine.JSONKey{"doc": {"rank": {Type: gql.Int, Aggregate: true}, "title": {Type: gql.String}}}}}}}
		e := setup(t, db, d, &cfg)
		checkSpecClient(t, e, docs)
		read := func(t *testing.T, id string) (string, map[string]any) {
			t.Helper()
			m := docs[id]
			var vars map[string]any
			if err := json.Unmarshal([]byte(m[3]), &vars); err != nil {
				t.Fatal(err)
			}
			return m[2], vars
		}
		checkIndex := func(t *testing.T, ctx context.Context, target *engine.Engine, doc string, vars map[string]any, index string) *recordQuery {
			t.Helper()
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			// Three rows normally favor a scan. Check index eligibility without relying on cost estimates.
			if _, err = tx.Exec("SET LOCAL enable_seqscan=off; SET LOCAL enable_indexscan=off"); err != nil {
				t.Fatal(err)
			}
			trace := &recordQuery{Runner: tx}
			success(t, target.ExecuteOn(ctx, trace, doc, "", vars))
			var plan string
			if err = tx.QueryRow("EXPLAIN (FORMAT JSON) "+trace.query, trace.args...).Scan(&plan); err != nil || !strings.Contains(plan, index) {
				t.Fatalf("index %s unavailable: %v %s", index, err, plan)
			}
			return trace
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
					if tc.id == "J05" && (counter.queries.Load() != 1 || counter.execs.Load() > 1) {
						t.Fatal("merge statement budget")
					}
					if tc.id == "M06" && (counter.execs.Load() != 1 || counter.queries.Load() != 1) {
						t.Fatal("insert/get statement budget")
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
				case "R04":
					check("B", `{"feed":[]}`)
				case "Q05":
					check("B", `{"publicProducts":[]}`)
				case "X01", "X02", "B01", "Q01", "Q06", "M03", "C02", "V01":
					check("B", `{"products":[]}`)
				case "T01", "T02":
					check("B", `{"categories":[]}`)
				case "F02", "F03":
					check("B", `{"products":[{"id":"3"}]}`)
				case "F05":
					check("B", `{"products":[]}`)
				}
			})
		}
		t.Run("X03", func(t *testing.T) {
			doc, vars := read(t, "X03")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			config := cfg
			disc := *cfg.Discovery
			config.Discovery = &disc
			disc.Overrides = slices.Clone(disc.Overrides)
			opts := gql.NewInputObject(gql.InputObjectConfig{Name: "ProductOptions", Fields: gql.InputObjectConfigFieldMap{
				"active": {Type: gql.NewNonNull(gql.Boolean)},
			}})
			fn := engine.TableFunction{Name: "best_products", Description: "按价格和上架状态筛选商品。", Filters: []string{"price", "active"}, Args: []engine.FunctionArgument{
				{Name: "min", Type: gql.Int, Description: "最低价格。"},
				{Name: "options", Type: opts, Description: "筛选选项。"},
			}}
			disc.Overrides[2].Functions = map[string]engine.TableFunction{"bestProducts": fn}
			reject := func() {
				t.Helper()
				if _, err := engine.New(ctx, db, d, config); err == nil {
					t.Fatal("invalid function accepted")
				}
			}
			if len(e.Execute(ctx, doc, "", vars).Errors) == 0 {
				t.Fatal("unregistered function exposed")
			}
			if _, ok := d.(postgres.Dialect); !ok {
				fn.Filters = []string{"price"}
				disc.Overrides[2].Functions["bestProducts"] = fn
				reject()
				return
			}
			exec(t, db, "ALTER TABLE products ADD COLUMN active boolean NOT NULL DEFAULT true")
			defer exec(t, db, "ALTER TABLE products DROP COLUMN active")
			exec(t, db, "UPDATE products SET active=false WHERE id=1")
			reject()
			exec(t, db, `CREATE FUNCTION best_products(integer,jsonb) RETURNS SETOF products LANGUAGE SQL STABLE AS $$
 SELECT * FROM products WHERE price >= $1 AND active=($2->>'active')::boolean $$`)
			defer exec(t, db, "DROP FUNCTION best_products(integer,jsonb)")
			config.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if a.Function != "" && (a.Function != "bestProducts" || !slices.Contains(a.Filters, "price") || !slices.Contains(a.Filters, "active")) {
					return engine.Grant{}, errors.New("bad function access")
				}
				return cfg.Policy(ctx, a)
			}
			var revisions atomic.Int32
			config.Revision = func(context.Context, engine.Runner, ...engine.Dependency) (string, error) {
				revisions.Add(1)
				return "same", nil
			}
			f := setup(t, db, d, &config)
			checkSpecClient(t, f, docs, "X03")
			success(t, f.Execute(ctx, doc, "", vars))
			if revisions.Load() != 0 {
				t.Fatal("table function used a single-table revision")
			}
			success(t, f.Execute(ctx, `{products{id}}`, "", nil))
			if revisions.Load() != 1 {
				t.Fatal("ordinary result cache disabled")
			}
			c := &counting{Runner: db}
			var expected string
			if err := db.QueryRow("SELECT json_agg(id::text ORDER BY id) FROM products WHERE tenant_id='A' AND price >= 15 AND active").Scan(&expected); err != nil || expected != `["2"]` {
				t.Fatalf("function reference: %v %s", err, expected)
			}
			record := &recordQuery{Runner: c}
			got, _ := json.Marshal(success(t, f.ExecuteOn(ctx, record, doc, "", vars)))
			if string(got) != `{"bestProducts":[{"id":"2"}]}` || c.queries.Load() != 1 || !strings.Contains(record.query, "best_products(") || strings.Contains(record.query, "15") || !slices.Contains(record.args, any(`{"active":true}`)) {
				t.Fatalf("%s %s %v", got, record.query, record.args)
			}
			q := `query($o:ProductOptions!){a:bestProducts(min:5,options:$o){id category{id}} b:bestProducts(min:10,options:{active:true}){countRows} products(id:1){id}}`
			got, _ = json.Marshal(success(t, f.ExecuteOn(ctx, c, q, "", map[string]any{"o": map[string]any{"active": false}})))
			if string(got) != `{"a":[{"category":{"id":"7"},"id":"1"}],"b":[{"countRows":"1"}],"products":[{"id":"1"}]}` || c.queries.Load() != 2 {
				t.Fatalf("batch: %s", got)
			}
			for _, pair := range []struct {
				user context.Context
				want string
			}{
				{context.WithValue(ctx, identity{}, "B"), `{"bestProducts":[{"id":"3"}]}`},
				{context.WithValue(ctx, restricted{}, true), `{"bestProducts":[]}`},
			} {
				got, _ = json.Marshal(success(t, f.Execute(pair.user, doc, "", vars)))
				if string(got) != pair.want {
					t.Fatalf("scope %s", got)
				}
			}
			token := success(t, f.Execute(ctx, `{bestProducts(min:15,options:{active:true}){cursor}}`, "", nil))["bestProducts"].([]any)[0].(map[string]any)["cursor"]
			for _, q := range []string{
				`query($a:ID!){bestProducts(min:16,options:{active:true},after:$a){id}}`,
				`query($a:ID!){bestProducts(min:15,options:{active:false},after:$a){id}}`,
				`query($a:ID!){products(after:$a){id}}`,
				`{bestProducts(min:15,options:{other:true}){id}}`,
				`{bestProducts(min:15){id}}`,
			} {
				if len(f.ExecuteOn(ctx, c, q, "", map[string]any{"a": token}).Errors) == 0 {
					t.Fatalf("invalid request accepted: %s", q)
				}
			}
			if len(f.ExecuteOn(context.WithValue(ctx, denyField{}, "price"), c, doc, "", vars).Errors) == 0 || c.queries.Load() != 2 {
				t.Fatal("denied function executed")
			}
			subctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			sub, err := f.Subscribe(subctx, "subscription "+doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case r := <-sub:
				if r == nil {
					t.Fatal("missing snapshot")
				}
				got, _ = json.Marshal(success(t, r))
				if string(got) != `{"bestProducts":[{"id":"2"}]}` {
					t.Fatalf("subscription: %s", got)
				}
			case <-subctx.Done():
				t.Fatal("subscription timed out")
			}
			cancel()
			exec(t, db, "ALTER FUNCTION best_products(integer,jsonb) SECURITY DEFINER")
			reject()
			exec(t, db, "ALTER FUNCTION best_products(integer,jsonb) SECURITY INVOKER VOLATILE")
			reject()
			exec(t, db, "DROP FUNCTION best_products(integer,jsonb)")
			exec(t, db, "CREATE FUNCTION best_products(integer,jsonb) RETURNS SETOF categories LANGUAGE SQL STABLE AS 'SELECT * FROM categories'")
			reject()
		})
		t.Run("X01 X02 boundaries", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			check := func(user context.Context, doc, want string) {
				t.Helper()
				counter := &counting{Runner: db}
				trace := &recordQuery{Runner: counter}
				data := success(t, e.ExecuteOn(user, trace, doc, "", map[string]any{"p": 25}))
				got, _ := json.Marshal(data)
				if string(got) != want || counter.queries.Load() != 1 {
					t.Fatalf("%s: %s", doc, got)
				}
				if strings.Count(trace.query, "LEFT JOIN") > 1 {
					t.Fatal("duplicate join")
				}
				if strings.Contains(doc, "$p") && !slices.Contains(trace.args, any(25)) {
					t.Fatal("missing bound parameter")
				}
			}
			check(ctx, `query($p:Int!){products(orderBy:{category:{name:asc}}){a:discounted(percent:0) b:discounted(percent:$p) c:discounted(percent:100) categoryName}}`, `{"products":[{"a":10,"b":8,"c":0,"categoryName":"饮品"},{"a":20,"b":15,"c":0,"categoryName":"饮品"}]}`)
			check(ctx, `{categories(id:7){products{ ...F }}} fragment F on Products {discounted(percent:20) n:categoryName}`, `{"categories":[{"products":[{"discounted":8,"n":"饮品"},{"discounted":16,"n":"饮品"}]}]}`)
			check(context.WithValue(ctx, categoryScope{}, "hidden"), `{products(id:1){categoryName category{name}}}`, `{"products":[{"category":null,"categoryName":null}]}`)
			check(context.WithValue(ctx, restricted{}, true), `{products{discounted(percent:10) @skip(if:true) id}}`, `{"products":[{"id":"1"}]}`)
			first, _ := read(t, "X01")
			second, _ := read(t, "X02")
			for _, pair := range [][2]string{{"price", first}, {"discounted", first}, {"categoryName", second}, {"category", second}, {"category_id", second}, {"name", second}, {"", `{products{discounted(percent:-1)}}`}, {"", `{products{discounted(percent:101)}}`}, {"", `{products{discounted(percent:10,sql:"price")}}`}, {"", `{products{countRows categoryName}}`}} {
				counter := &counting{Runner: db}
				result := e.ExecuteOn(context.WithValue(ctx, denyField{}, pair[0]), counter, pair[1], "", nil)
				if len(result.Errors) == 0 || counter.queries.Load() != 0 {
					t.Fatalf("expected rejection before SQL %v", pair)
				}
			}
		})
		t.Run("C01 C03", func(t *testing.T) {
			exec(t, db, "ALTER TABLE products ADD COLUMN status VARCHAR(16) NOT NULL DEFAULT 'published'")
			defer exec(t, db, "ALTER TABLE products DROP COLUMN status")
			exec(t, db, "UPDATE products SET status='draft' WHERE id=1")
			type role struct{}
			type failHook struct{}
			type outsideScope struct{}
			config := cfg
			disc := *cfg.Discovery
			config.Discovery = &disc
			disc.Overrides = slices.Clone(disc.Overrides)
			disc.Overrides[2] = engine.Resource{Table: "products", Fields: []string{"id", "name", "price", "status"}, Writable: []string{"name", "price"}}
			config.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				who, _ := ctx.Value(role{}).(string)
				if a.Custom && who != "publisher" && !(who == "editor" && a.Action == "submitReview") || who == "reader" && !slices.Contains([]string{"list", "get", "count"}, a.Action) {
					return engine.Grant{}, errors.New("denied")
				}
				g, err := cfg.Policy(ctx, a)
				if ctx.Value(outsideScope{}) != nil {
					g.Match = map[string]any{"id": 2}
				}
				return g, err
			}
			config.Extensions = []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"products": {
				Display: "name", StateField: "status", EditableState: "draft", PublishedValue: "published",
				Fields: map[string]cmsmeta.Label{"status": {Options: []string{"draft", "review", "published"}}},
				Transitions: []cmsmeta.Transition{
					{Name: "submitReview", From: "draft", To: "review", Zh: "送审", En: "Submit"},
					{Name: "publish", From: "review", To: "published", Zh: "发布", En: "Publish"},
					{Name: "rejectReview", From: "review", To: "draft", Zh: "驳回", En: "Reject"},
					{Name: "unpublish", From: "published", To: "draft", Zh: "撤回", En: "Withdraw"},
				},
				AfterTransition: func(ctx context.Context, r engine.Runner, g engine.Grant, step cmsmeta.Transition, id any) error {
					if ctx.Value(failHook{}) == nil {
						return nil
					}
					if _, err := r.ExecContext(ctx, "UPDATE products SET price=0 WHERE id=1"); err != nil {
						return err
					}
					return errors.New("private hook failure")
				},
			}}, nil)}
			cms := setup(t, db, d, &config)
			checkSpecClient(t, cms, docs, "C01", "C03")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			editor := context.WithValue(ctx, role{}, "editor")
			publisher := context.WithValue(ctx, role{}, "publisher")
			doc, vars := read(t, "C01")
			for _, who := range []string{"editor", "reader", "publisher"} {
				counter := &counting{Runner: db}
				data := success(t, cms.ExecuteOn(context.WithValue(ctx, role{}, who), counter, doc, "", vars))
				item := data["cms"].([]any)[0].(map[string]any)
				if item["stateField"] != "status" || item["editableState"] != "draft" || item["publishedValue"] != "published" || counter.queries.Load()+counter.execs.Load() != 0 {
					t.Fatal(item)
				}
				var actions []string
				for _, raw := range item["transitions"].([]any) {
					actions = append(actions, raw.(map[string]any)["name"].(string))
				}
				if strings.Join(actions, ",") != map[string]string{"editor": "submitReview", "reader": "", "publisher": "submitReview,publish,rejectReview,unpublish"}[who] {
					t.Fatal(who, actions)
				}
				fields := map[string]map[string]any{}
				for _, raw := range item["fields"].([]any) {
					f := raw.(map[string]any)
					fields[f["name"].(string)] = f
				}
				if len(fields) != 4 || fields["name"]["control"] != "text" || fields["name"]["writable"] != (who != "reader") || fields["status"]["writable"] != false || fields["status"]["creatable"] != false || (len(fields["price"]["metrics"].([]any)) > 0) != (who != "reader") {
					t.Fatal(who, fields)
				}
			}
			publish, _ := read(t, "C03")
			check := func(state string) {
				t.Helper()
				var count int
				if err := db.QueryRow("SELECT count(*) FROM products WHERE id=1 AND price=10 AND status="+d.Bind(1), state).Scan(&count); err != nil || count != 1 {
					t.Fatalf("expected %s: %v", state, err)
				}
			}
			reject := func(user context.Context, query string) {
				t.Helper()
				r := cms.Execute(user, query, "", nil)
				if len(r.Errors) == 0 || strings.Contains(r.Errors[0].Message, "private hook") {
					t.Fatal(query, r)
				}
			}
			reject(publisher, publish)
			reject(editor, `mutation{products(id:1,update:{status:"published"}){id}}`)
			check("draft")
			success(t, cms.Execute(editor, `mutation{submitReview(id:1)}`, "", nil))
			reject(editor, publish)
			reject(context.WithValue(publisher, identity{}, "B"), publish)
			reject(context.WithValue(publisher, outsideScope{}, true), publish)
			reject(context.WithValue(publisher, failHook{}, true), publish)
			check("review")
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			counter := &counting{Runner: tx}
			if success(t, cms.ExecuteOn(publisher, counter, publish, "", nil))["publish"] != true || counter.queries.Load() != 0 || counter.execs.Load() != 1 {
				t.Fatal("publish must use one update")
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			reject(publisher, publish)
			check("published")
		})
		t.Run("H05", func(t *testing.T) {
			type exempt struct{}
			config := cfg
			disc := *cfg.Discovery
			config.Discovery = &disc
			disc.Overrides = slices.Clone(disc.Overrides)
			config.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				g, err := cfg.Policy(ctx, a)
				g.AllowUnboundedRead = ctx.Value(exempt{}) != nil
				return g, err
			}
			disc.Overrides[2].PartitionKey = "tenant_id"
			if _, err := engine.New(t.Context(), db, d, config); err == nil {
				t.Fatal("hidden partition key accepted")
			}
			disc.Overrides[2].PartitionKey = "id"
			guarded := setup(t, db, d, &config)
			checkSpecClient(t, guarded, docs, "H05")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			check := func(user context.Context, doc, want string) {
				t.Helper()
				c := &counting{Runner: db}
				result := guarded.ExecuteOn(user, c, doc, "", nil)
				if want == "" {
					if len(result.Errors) == 0 || c.queries.Load() != 0 || !strings.Contains(result.Errors[0].Message, "requires equality") {
						t.Fatalf("unbounded read: %s %v", doc, result.Errors)
					}
					return
				}
				got, _ := json.Marshal(success(t, result))
				if string(got) != want || c.queries.Load() != 1 {
					t.Fatalf("%s: %s", doc, got)
				}
			}
			doc, _ := read(t, "H05")
			check(ctx, doc, both)
			check(context.WithValue(ctx, identity{}, "B"), doc, `{"products":[]}`)
			check(ctx, `{products(id:1){id}}`, first)
			check(ctx, `{products(where:{or:[{id:{eq:1}},{id:{in:[2,3]}}]}){id}}`, both)
			check(ctx, `{products(where:{and:[{id:{gte:1}},{id:{lt:2}}]}){id}}`, first)
			check(ctx, `{products(where:{id:{or:[{eq:1},{eq:2}]}}){id}}`, both)
			check(ctx, `{categories(id:7){products(where:{id:{eq:2}}){id}}}`, `{"categories":[{"products":[{"id":"2"}]}]}`)
			check(ctx, `{orderItems(limit:1){product{id}}}`, `{"orderItems":[{"product":{"id":"1"}}]}`)
			check(context.WithValue(ctx, restricted{}, true), `{products{id}}`, first)
			check(context.WithValue(ctx, exempt{}, true), `{products{id}}`, both)
			for _, q := range []string{
				`{products{id}}`, `{products(limit:1,orderBy:{id:asc}){id}}`, `{products{countRows}}`, `{products{sumPrice}}`,
				`{products(where:{id:{isNull:false}}){id}}`, `{products(where:{id:{in:[]}}){id}}`, `{products(where:{id:{neq:2}}){id}}`,
				`{products(where:{not:{id:{eq:2}}}){id}}`, `{products(where:{or:[{id:{eq:2}},{price:{gt:0}}]}){id}}`,
				`{products(where:{id:{or:[{gte:2},{lt:2}]}}){id}}`,
				`{categories{products{id}}}`, `{categories(where:{products:{price:{gt:0}}}){id}}`,
			} {
				check(ctx, q, "")
			}
			disc.Overrides[2].PartitionKey = "category_id"
			guarded = setup(t, db, d, &config)
			check(ctx, `{products(where:{categoryId:{eq:7}}){id}}`, both)
			check(ctx, `{categories(id:7){products{id}}}`, `{"categories":[{"products":[{"id":"1"},{"id":"2"}]}]}`)
			check(ctx, `{products(id:1){id}}`, "")
			disc.Overrides[2].PartitionKey = engine.TemporalPartition
			if _, err := engine.New(ctx, db, d, config); err == nil {
				t.Fatal("missing time column accepted")
			}
			exec(t, db, "ALTER TABLE products ADD COLUMN created_at TIMESTAMP NULL")
			defer exec(t, db, "ALTER TABLE products DROP COLUMN created_at")
			exec(t, db, "UPDATE products SET created_at='2026-01-01 12:00:00' WHERE id=1")
			guarded = setup(t, db, d, &config)
			check(ctx, `{products(where:{createdAt:{gte:"2026-01-01",lt:"2026-01-02"}}){id}}`, first)
			check(ctx, `{products(where:{createdAt:{gte:"2026-01-01"}}){id}}`, "")
			check(ctx, `{products{id}}`, "")
			schema, _ := json.Marshal(success(t, guarded.ExecuteOn(ctx, db, `{__schema{queryType{fields{name args{name description}}}}}`, "", nil)))
			if !strings.Contains(string(schema), "分区列 createdAt") {
				t.Fatal("missing partition description")
			}
		})
		t.Run("G01", func(t *testing.T) {
			doc, vars := read(t, "G01")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			if len(e.Execute(ctx, doc, "", vars).Errors) == 0 {
				t.Fatal("inside enabled without point configuration")
			}
			config := cfg
			disc := *cfg.Discovery
			config.Discovery = &disc
			disc.Overrides = slices.Clone(disc.Overrides)
			disc.Overrides[2].Point = "price"
			reject := func() {
				t.Helper()
				if _, err := engine.New(ctx, db, d, config); err == nil {
					t.Fatal("invalid point configuration accepted")
				}
			}
			reject()
			disc.Overrides[2].Point = "pos"
			_, isMySQL := d.(mysql.Dialect)
			if isMySQL {
				exec(t, db, "ALTER TABLE products ADD COLUMN pos POINT")
				defer exec(t, db, "ALTER TABLE products DROP COLUMN pos")
				reject()
				exec(t, db, "ALTER TABLE products MODIFY pos POINT SRID 4326")
				exec(t, db, "UPDATE products SET pos=ST_GeomFromText(IF(id=2,'POINT(3 3)','POINT(1 1)'),4326)")
			} else {
				if _, ok := d.(postgres.Dialect); !ok || os.Getenv("GQL2SQL_POSTGIS") != "1" {
					return
				}
				scoped, err := postgres.WithSchemas(ctx, db, "public")
				if err != nil {
					t.Fatal(err)
				}
				for _, dialect := range []postgres.Dialect{{}, scoped} {
					tables, err := dialect.Tables(ctx, db)
					if err != nil || !slices.Contains(tables, "products") || slices.Contains(tables, "spatial_ref_sys") {
						t.Fatalf("extension discovery: %v %v", tables, err)
					}
				}
				exec(t, db, "ALTER TABLE products ADD COLUMN pos geometry(Point,3857)")
				defer exec(t, db, "ALTER TABLE products DROP COLUMN pos")
				reject()
				exec(t, db, "ALTER TABLE products ALTER COLUMN pos TYPE geometry(Point,4326) USING NULL::geometry(Point,4326)")
				exec(t, db, `UPDATE products SET pos=ST_SetSRID(ST_MakePoint(CASE id WHEN 2 THEN 3 ELSE 1 END,CASE id WHEN 2 THEN 3 ELSE 1 END),4326)`)
				exec(t, db, "CREATE INDEX products_pos ON products USING gist(pos)")
			}
			disc.Exclude = append(slices.Clone(disc.Exclude), "products.pos")
			reject()
			disc.Exclude = cfg.Discovery.Exclude
			geo := setup(t, db, d, &config)
			checkSpecClient(t, geo, docs, "G01")
			check := func(user context.Context, q, want string) {
				t.Helper()
				c := &counting{Runner: db}
				r := geo.ExecuteOn(user, c, q, "", vars)
				if want == "" {
					if len(r.Errors) == 0 || c.queries.Load() != 0 {
						t.Fatalf("unexpected execution: %s", q)
					}
					return
				}
				got, _ := json.Marshal(success(t, r))
				if string(got) != want || c.queries.Load() != 1 {
					t.Fatalf("%s: %s", q, got)
				}
			}
			check(ctx, doc, first)
			check(context.WithValue(ctx, identity{}, "B"), doc, `{"products":[{"id":"3"}]}`)
			check(context.WithValue(ctx, denyField{}, "pos"), doc, "")
			check(ctx, `{products{pos}}`, "")
			check(ctx, `{products(where:{inside:{west:1,south:0,east:3,north:4}}){id}}`, `{"products":[]}`)
			check(ctx, `{categories(where:{products:{inside:{west:0.5,south:0,east:2,north:2}}}){id}}`, `{"categories":[{"id":"7"}]}`)
			for _, box := range []string{"3,0,2,2", "0,0,2,0", "0,-91,2,2", "-181,0,2,2", "0,0,181,2", "0,0,2,91"} {
				b := strings.Split(box, ",")
				check(ctx, `{products(where:{inside:{west:`+b[0]+",south:"+b[1]+",east:"+b[2]+",north:"+b[3]+`}}){id}}`, "")
			}
			var id int
			if err := db.QueryRow("SELECT id FROM products WHERE tenant_id='A' AND ST_X(pos)>0 AND ST_X(pos)<2 AND ST_Y(pos)>0 AND ST_Y(pos)<2").Scan(&id); err != nil || id != 1 {
				t.Fatalf("coordinate comparison: %v %d", err, id)
			}
			if !isMySQL {
				checkIndex(t, ctx, geo, doc, vars, "products_pos")
			}
			const near = `{products(where:{near:{longitude:1.05,latitude:1,meters:10000}}){id}}`
			check(ctx, near, first)
			check(context.WithValue(ctx, denyField{}, "pos"), near, "")
			check(ctx, `{products(where:{near:{longitude:1,latitude:1,meters:0}}){id}}`, first)
			check(ctx, `{products(where:{near:{longitude:181,latitude:1,meters:5}}){id}}`, "")
			check(ctx, `{products(where:{near:{longitude:1,latitude:1,meters:-1}}){id}}`, "")
			if isMySQL {
				exec(t, db, "UPDATE products SET pos=ST_GeomFromText('POINT(37.7749 -122.4194)',4326) WHERE id=1")
				check(ctx, `{products(where:{near:{longitude:-122.4,latitude:37.8,meters:10000}}){id}}`, first)
				check(ctx, `{products(where:{inside:{west:-122.5,south:37.7,east:-122.3,north:37.85}}){id}}`, first)
				if err := db.QueryRow("SELECT id FROM products WHERE tenant_id='A' AND ST_Distance(pos,ST_GeomFromText('POINT(37.8 -122.4)',4326))<=10000").Scan(&id); err != nil || id != 1 {
					t.Fatalf("distance comparison: %v %d", err, id)
				}
				exec(t, db, "UPDATE products SET pos=ST_GeomFromText('POINT(0 180)',4326) WHERE id=1")
				check(ctx, `{products(where:{near:{longitude:-180,latitude:0,meters:0}}){id}}`, first)
				return
			}
			if err := db.QueryRow("SELECT id FROM products WHERE tenant_id='A' AND ST_Distance(pos::geography,ST_SetSRID(ST_MakePoint(1.05,1),4326)::geography)<=10000").Scan(&id); err != nil || id != 1 {
				t.Fatalf("distance comparison: %v %d", err, id)
			}
			exec(t, db, "CREATE INDEX products_radius ON products USING gist((pos::geography))")
			checkIndex(t, ctx, geo, near, nil, "products_radius")
		})
		t.Run("S01", func(t *testing.T) {
			doc, vars := read(t, "S01")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			c := &counting{Runner: db}
			if len(e.ExecuteOn(ctx, c, doc, "", vars).Errors) == 0 || c.queries.Load() != 0 {
				t.Fatal("unconfigured search exposed")
			}
			if _, ok := d.(postgres.Dialect); !ok {
				return
			}
			exec(t, db, "ALTER TABLE products ADD COLUMN description text")
			defer exec(t, db, "ALTER TABLE products DROP COLUMN description")
			exec(t, db, `UPDATE products SET description=CASE WHEN id=2 THEN 'coffee' ELSE 'green tea' END`)
			exec(t, db, `CREATE INDEX product_search ON products USING gin(to_tsvector('pg_catalog.english'::regconfig,coalesce(description,'')))`)
			config := cfg
			disc := *cfg.Discovery
			config.Discovery = &disc
			disc.Overrides = slices.Clone(disc.Overrides)
			for _, invalid := range []engine.Search{{Columns: []string{"price"}, Config: "english"}, {Columns: []string{"description"}, Config: "missing"}} {
				disc.Overrides[2].Search = invalid
				if _, err := engine.New(ctx, db, d, config); err == nil {
					t.Fatal("invalid search configuration")
				}
			}
			disc.Overrides[2].Search = engine.Search{Columns: []string{"description"}, Config: "english"}
			search := setup(t, db, d, &config)
			checkSpecClient(t, search, docs, "S01")
			check := func(q, want string) {
				t.Helper()
				vars["q"] = q
				c := &counting{Runner: db}
				got, _ := json.Marshal(success(t, search.ExecuteOn(ctx, c, doc, "", vars)))
				if string(got) != want || c.queries.Load() != 1 {
					t.Fatalf("%s: %s", q, got)
				}
			}
			trace := checkIndex(t, ctx, search, doc, vars, "product_search")
			if strings.Contains(trace.query, "tea") || !slices.Contains(trace.args, any("tea")) {
				t.Fatal("unbound search term")
			}
			check(vars["q"].(string), `{"products":[{"id":"1"}]}`)
			check("teas green", `{"products":[{"id":"1"}]}`)
			check("茶", `{"products":[]}`)
			check("tea' | coffee", `{"products":[]}`)
			for _, q := range []any{nil, "   ", "tea"} {
				user := ctx
				if q == "tea" {
					user = context.WithValue(ctx, denyField{}, "description")
				}
				vars["q"] = q
				if len(search.ExecuteOn(user, c, doc, "", vars).Errors) == 0 || c.queries.Load() != 0 {
					t.Fatal("invalid or denied search executed")
				}
			}
			data := success(t, search.Execute(ctx, `{products(search:"tea"){cursor}}`, "", nil))
			token := data["products"].([]any)[0].(map[string]any)["cursor"]
			if len(search.Execute(ctx, `query($after:ID!){products(search:"coffee",after:$after){id}}`, "", map[string]any{"after": token}).Errors) == 0 {
				t.Fatal("search cursor reused")
			}
			for _, invalid := range []string{
				`{products{searchRank}}`,
				`{products(orderBy:{searchRank:desc}){id}}`,
				`{products(search:"tea"){searchRank countRows}}`,
			} {
				if len(search.ExecuteOn(ctx, c, invalid, "", nil).Errors) == 0 || c.queries.Load() != 0 {
					t.Fatal("invalid rank executed", invalid)
				}
			}
			exec(t, db, `UPDATE products SET description='tea tea tea' WHERE id=2`)
			const ranked = `query($after:ID){products(search:"tea",orderBy:{searchRank:desc},after:$after,limit:1){id score:searchRank cursor}}`
			if len(search.ExecuteOn(context.WithValue(ctx, denyField{}, "description"), c, ranked, "", nil).Errors) == 0 || c.queries.Load() != 0 {
				t.Fatal("denied search rank executed")
			}
			var after map[string]any
			for i, id := range []string{"2", "1"} {
				data := success(t, search.ExecuteOn(ctx, c, ranked, "", after))
				rows := data["products"].([]any)
				if len(rows) != 1 || c.queries.Load() != int32(i+1) {
					t.Fatalf("rank page %d: %v", i, rows)
				}
				row := rows[0].(map[string]any)
				var score float64
				if err := db.QueryRowContext(ctx, `SELECT ts_rank(to_tsvector('english',description),plainto_tsquery('english','tea')) FROM products WHERE id=$1`, id).Scan(&score); err != nil {
					t.Fatal(err)
				}
				got, ok := row["score"].(float64)
				if row["id"] != id || !ok || float32(got) != float32(score) {
					t.Fatalf("rank page %d: %v want id %s score %v", i, row, id, score)
				}
				after = map[string]any{"after": row["cursor"]}
			}
			exec(t, db, `ALTER TABLE products ADD COLUMN tsv tsvector GENERATED ALWAYS AS (to_tsvector('english',description)) STORED`)
			defer exec(t, db, "ALTER TABLE products DROP COLUMN tsv")
			exec(t, db, `CREATE INDEX product_vector ON products USING gin(tsv)`)
			disc.Overrides[2].Search.Columns = []string{"tsv"}
			search = setup(t, db, d, &config)
			vars["q"] = "green"
			trace = checkIndex(t, ctx, search, doc, vars, "product_vector")
			if strings.Contains(trace.query, "to_tsvector") {
				t.Fatal("recomputed stored search vector")
			}
			check("green", `{"products":[{"id":"1"}]}`)
			before := c.queries.Load()
			if len(search.ExecuteOn(context.WithValue(ctx, denyField{}, "tsv"), c, ranked, "", nil).Errors) == 0 || len(search.ExecuteOn(ctx, c, `{products{tsv}}`, "", nil).Errors) == 0 || c.queries.Load() != before {
				t.Fatal("exposed search vector")
			}
			disc.Exclude = append(slices.Clone(disc.Exclude), "products.tsv")
			if _, err := engine.New(ctx, db, d, config); err == nil {
				t.Fatal("search on excluded vector")
			}
		})
		t.Run("explicit null order", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec(`INSERT INTO products(id,tenant_id,name,category_id,doc) VALUES (11,'A','missing',7,'{}'),(12,'A','nil',7,'{"rank":null}'),(13,'B','other',7,'{}')`); err != nil {
				t.Fatal(err)
			}
			const doc = `query Page($dir:SortDirection!,$after:ID){products(orderBy:{rank:$dir},after:$after,limit:1){id cursor}}`
			counter := &counting{Runner: tx}
			for _, tc := range []struct{ dir, sql string }{
				{"ascNullsFirst", "bucket DESC,n ASC"}, {"ascNullsLast", "bucket ASC,n ASC"}, {"descNullsFirst", "bucket DESC,n DESC"}, {"descNullsLast", "bucket ASC,n DESC"},
			} {
				// Independent fixture values avoid sharing the engine's JSON extraction or ordering expressions.
				rows, err := tx.Query("SELECT id FROM (SELECT id,CASE id WHEN 1 THEN 2 WHEN 2 THEN 1 END AS n,CASE WHEN id>2 THEN 1 ELSE 0 END AS bucket FROM products WHERE tenant_id='A') fixture ORDER BY " + tc.sql + ",id")
				if err != nil {
					t.Fatal(err)
				}
				var ids []string
				for rows.Next() {
					var id string
					if err = rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					ids = append(ids, id)
				}
				if err = rows.Err(); err != nil {
					t.Fatal(err)
				}
				if len(ids) != 4 {
					t.Fatal(ids)
				}
				args := map[string]any{"dir": tc.dir}
				for _, want := range ids {
					before := counter.queries.Load()
					result := success(t, e.ExecuteOn(ctx, counter, doc, "", args))["products"].([]any)
					if len(result) != 1 || result[0].(map[string]any)["id"] != want || counter.queries.Load() != before+1 {
						t.Fatal(tc.dir, want, result)
					}
					args["after"] = result[0].(map[string]any)["cursor"]
				}
				if len(success(t, e.ExecuteOn(ctx, tx, doc, "", args))["products"].([]any)) != 0 {
					t.Fatal("cursor repeated")
				}
				const back = `query Previous($dir:SortDirection!,$after:ID!){products(orderBy:{rank:$dir},before:$after,limit:2){id cursor}}`
				for end := len(ids) - 1; end >= 0; end -= 2 {
					before := counter.queries.Load()
					got := success(t, e.ExecuteOn(ctx, counter, back, "", args))["products"].([]any)
					want := ids[max(0, end-2):end]
					if len(got) != len(want) || counter.queries.Load() != before+1 {
						t.Fatal(tc.dir, want, got)
					}
					for i, id := range want {
						if got[i].(map[string]any)["id"] != id {
							t.Fatal(tc.dir, want, got)
						}
					}
					if len(got) > 0 {
						args["after"] = got[0].(map[string]any)["cursor"]
					}
				}
				if len(success(t, e.ExecuteOn(ctx, tx, back, "", args))["products"].([]any)) != 0 {
					t.Fatal("before repeated first row")
				}
				args["dir"] = "desc"
				if len(e.ExecuteOn(ctx, tx, doc, "", args).Errors) == 0 {
					t.Fatal("cursor accepted under different null placement")
				}
				args["dir"] = tc.dir
				nested := `query Nested($dir:SortDirection!){categories(id:7){products(orderBy:{rank:$dir}){id}}}`
				children := success(t, e.ExecuteOn(ctx, tx, nested, "", args))["categories"].([]any)[0].(map[string]any)["products"].([]any)
				if len(children) != len(ids) {
					t.Fatal(children)
				}
				for i, id := range ids {
					if children[i].(map[string]any)["id"] != id {
						t.Fatal(tc.dir, children)
					}
				}
			}
		})
		t.Run("advanced filters", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec("UPDATE products SET name=CASE WHEN id=2 THEN 'Coffee' ELSE 'Green TEA' END"); err != nil {
				t.Fatal(err)
			}
			counter := &counting{Runner: tx}
			trace := &recordQuery{Runner: counter}
			check := func(doc string, vars map[string]any, want string) {
				t.Helper()
				before := counter.queries.Load()
				got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, trace, doc, "", vars)))
				if string(got) != want || counter.queries.Load() != before+1 {
					t.Fatalf("%s: %s", doc, got)
				}
			}
			reject := func(field, doc string) {
				t.Helper()
				before := counter.queries.Load()
				result := e.ExecuteOn(context.WithValue(ctx, denyField{}, field), counter, doc, "", nil)
				if len(result.Errors) == 0 || counter.queries.Load() != before || counter.execs.Load() != 0 {
					t.Fatalf("expected rejection before SQL: %s", doc)
				}
			}
			const one = `{"products":[{"id":"1"}]}`
			const two = `{"products":[{"id":"2"}]}`
			const both = `{"products":[{"id":"1"},{"id":"2"}]}`
			const empty = `{"products":[]}`
			check(`query($q:String!){products(where:{name:{iLike:$q}}){id}}`, map[string]any{"q": "%tea"}, one)
			if strings.Contains(trace.query, "%tea") || !slices.Contains(trace.args, any("%tea")) {
				t.Fatal("unbound pattern")
			}
			check(`{products(where:{name:{not:{iLike:"%t_a"}}}){id}}`, nil, two)
			check(`{categories(id:7){products(where:{name:{iLike:"green%"}}){id}}}`, nil, `{"categories":[{"products":[{"id":"1"}]}]}`)
			reject("name", `{products(where:{name:{iLike:"%"}}){id}}`)
			reject("", `{products(where:{price:{iLike:"%"}}){id}}`)
			check(`{products(where:{name:{startsWith:"Green",endsWith:"TEA"}}){id}}`, nil, one)
			check(`{products(where:{and:[{name:{iStartsWith:"grE"}},{or:[{name:{iEndsWith:"tea"}},{name:{iContains:"Fee"}}]}]}){id}}`, nil, one)
			check(`{products(where:{name:{not:{iContains:"eN t"}}}){id}}`, nil, two)
			check(`{products(where:{name:{iStartsWith:"Gr%"}}){id}}`, nil, empty)
			check(`{products(where:{name:{endsWith:"_ea"}}){id}}`, nil, empty)
			check(`query($q:String!){products(where:{name:{iContains:$q}}){id}}`, map[string]any{"q": "%_!"}, empty)
			if !slices.Contains(trace.args, any("%!%!_!!%")) {
				t.Fatal("unescaped literal")
			}
			reject("name", `{products(where:{not:{or:[{name:{iEndsWith:"tea"}}]}}){id}}`)
			reject("", `{products(where:{price:{startsWith:"1"}}){id}}`)
			reg := `{products(where:{name:{iRegex:"^green [a-z]+$"}}){id}}`
			if _, ok := d.(catalog.Regexp); ok {
				check(reg, nil, one)
				check(`{products(where:{name:{regex:"^green [a-z]+$"}}){id}}`, nil, empty)
				reject("name", reg)
			} else {
				reject("", reg)
			}
			check(`{products(where:{scores:{containsAll:[9,9]}}){id}}`, nil, one)
			check(`{products(where:{scores:{containedIn:[1,9]}}){id}}`, nil, one)
			check(`{products(where:{scores:{not:{containedIn:[9]}}}){id}}`, nil, empty)
			check(`{products(where:{tags:{containsAll:[]}}){id}}`, nil, both)
			check(`{products(where:{tags:{containedIn:[]}}){id}}`, nil, two)
			check(`{products(where:{tags:{containsAll:["茶叶","春"]}}){id}}`, nil, empty)
			check(`query($v:[String!]!){products(where:{tags:{containsAll:$v}}){id}}`, map[string]any{"v": []any{"茶叶", "茶叶"}}, one)
			reject("tags", `{products(where:{tags:{containedIn:[]}}){id}}`)
			reject("", `{products(where:{scores:{containsAll:["9"]}}){id}}`)
			check(`query($keys:[ProductsDocKey!]!){products(where:{doc:{hasAny:$keys}}){id}}`, map[string]any{"keys": []any{"title", "rank"}}, both)
			check(`{products(where:{doc:{has:[rank,title,title]}}){id}}`, nil, one)
			check(`{products(where:{doc:{not:{has:[rank,title]}}}){id}}`, nil, two)
			check(`{products(where:{doc:{hasAny:[title,rank]},name:{iLike:"C%"}}){id}}`, nil, two)
			for _, field := range []string{"doc", "doc.rank", "doc.title"} {
				reject(field, `{products(where:{doc:{hasAny:[rank,title]}}){id}}`)
				reject(field, `{products(where:{doc:{has:[rank,title]}}){id}}`)
			}
			reject("", `{products(where:{doc:{hasAny:[]}}){id}}`)
			reject("", `{products(where:{doc:{hasAny:[unknown]}}){id}}`)
		})

		t.Run("B01 B02 boundaries", func(t *testing.T) {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			ctx := context.WithValue(t.Context(), identity{}, "A")
			check := func(doc, want string) {
				t.Helper()
				got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, tx, doc, "", nil)))
				if string(got) != want {
					t.Fatalf("%s: %s", doc, got)
				}
			}
			check(`{products(where:{scores:{overlaps:[1,9]}}){scores tags}}`, `{"products":[{"scores":[9,9],"tags":["茶叶"]}]}`)
			check(`{products(where:{tags:{overlaps:[]}}){id}}`, `{"products":[]}`)
			check(`{categories(id:7){products(id:1){tags}}}`, `{"categories":[{"products":[{"tags":["茶叶"]}]}]}`)
			check(`mutation{products(id:1,update:{tags:["春"],scores:[-1,2]}){tags scores}}`, `{"products":[{"scores":[-1,2],"tags":["春"]}]}`)
			check(`mutation{products(id:1,update:{scores:null}){tags scores}}`, `{"products":[{"scores":null,"tags":["春"]}]}`)
			check(`mutation{products(changes:[{id:1,patch:{tags:["春","夏"]}},{id:2,patch:{tags:[]}}]){tags}}`, `{"products":[{"tags":["春","夏"]},{"tags":[]}]}`)
			doc, vars := read(t, "B01")
			for _, input := range []any{[]any{42}, []any{true}, []int{42}, 42} {
				vars["v"] = input
				if len(e.ExecuteOn(ctx, tx, doc, "", vars).Errors) == 0 {
					t.Fatal("non-string accepted")
				}
			}
			for _, v := range []any{"9", true, 4.5} {
				c := &counting{Runner: tx}
				result := e.ExecuteOn(ctx, c, `mutation($p:ProductsPatch!){products(id:1,update:$p){id}}`, "", map[string]any{"p": map[string]any{"scores": []any{v}}})
				if len(result.Errors) == 0 || c.queries.Load()+c.execs.Load() != 0 {
					t.Fatal("invalid nested variable executed")
				}
			}
			check(`mutation{products(id:1,update:{tags:null}){tags}}`, `{"products":[{"tags":null}]}`)
			check(`{products(where:{tags:{isNull:true}}){id}}`, `{"products":[{"id":"1"}]}`)
			for _, doc := range []string{`{products(where:{scores:{overlaps:["9"]}}){id}}`, `mutation{products(id:1,update:{tags:[null]}){id}}`, `{products(where:{tags:{eq:"春"}}){id}}`} {
				if len(e.ExecuteOn(ctx, tx, doc, "", nil).Errors) == 0 {
					t.Fatal(doc)
				}
			}
		})
		t.Run("B03", func(t *testing.T) {
			config := cfg
			disc := *cfg.Discovery
			config.Discovery = &disc
			disc.Exclude = []string{"product_labels"}
			disc.Overrides = slices.Clone(disc.Overrides)
			disc.Overrides[2].Arrays = map[string]engine.Array{"scores": {Type: gql.Int, Table: "labels"}, "tags": {Type: gql.String}}
			linked := setup(t, db, d, &config)
			checkSpecClient(t, linked, docs, "B03")
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec("INSERT INTO labels VALUES(10,'B','其他')"); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(t.Context(), identity{}, "A")
			check := func(doc, want string) {
				t.Helper()
				c := &counting{Runner: tx}
				got, _ := json.Marshal(success(t, linked.ExecuteOn(ctx, c, doc, "", nil)))
				if string(got) != want || (!strings.HasPrefix(doc, "mutation") && c.queries.Load() != 1) {
					t.Fatalf("%s: %s", doc, got)
				}
			}
			doc, _ := read(t, "B03")
			check(doc, `{"products":[{"labels":[{"id":"9"}]}]}`)
			reverse := `{labels(id:9){products(orderBy:{id:desc}){id}}}`
			check(reverse, `{"labels":[{"products":[{"id":"1"}]}]}`)
			check(`{labels(where:{products:{id:{eq:1}}}){id}}`, `{"labels":[{"id":"9"}]}`)
			for _, denied := range []string{"scores", "id"} {
				if len(linked.ExecuteOn(context.WithValue(ctx, denyField{}, denied), tx, reverse, "", nil).Errors) == 0 {
					t.Fatal("reverse array permission bypass")
				}
				c := &counting{Runner: tx}
				if len(linked.ExecuteOn(context.WithValue(ctx, denyField{}, denied), c, doc, "", nil).Errors) == 0 || c.queries.Load() != 0 {
					t.Fatal("array permission bypass")
				}
			}
			for _, bad := range []string{`{products{scores}}`, `mutation{products(id:1,update:{name:"拒绝",labels:[9,10]}){id}}`, `mutation{products(id:1,update:{labels:[99]}){id}}`} {
				if len(linked.ExecuteOn(ctx, tx, bad, "", nil).Errors) == 0 {
					t.Fatal(bad)
				}
			}
			check(`{products(where:{labels:{id:{eq:9}}}){name}}`, `{"products":[{"name":"茶"}]}`)
			check(`mutation{products(id:1,update:{labels:[]}){labels{id}}}`, `{"products":[{"labels":[]}]}`)
			check(`mutation{products(insert:{id:4,name:"新茶",labels:[9]}){labels{id}}}`, `{"products":[{"labels":[{"id":"9"}]}]}`)
		})
		t.Run("R04 boundaries", func(t *testing.T) {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec(`INSERT INTO feed VALUES(2,'A','category',7),(3,'A','product',3),(4,'A','product',99),(5,'A',NULL,NULL),(6,'A','news',1),(7,'A','PRODUCT',1)`); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(t.Context(), identity{}, "A")
			check := func(ctx context.Context, doc, want string) {
				t.Helper()
				c := &counting{Runner: tx}
				data := success(t, e.ExecuteOn(ctx, c, doc, "", map[string]any{"show": true}))
				got, _ := json.Marshal(data)
				if string(got) != want || c.queries.Load() != 1 {
					t.Fatalf("%s: %s queries=%d", doc, got, c.queries.Load())
				}
			}
			check(ctx, `query($show:Boolean!){feed{item:subject{__typename ...P ...on Categories{label:name @include(if:$show)}}}} fragment P on Products {name category{id}}`, `{"feed":[{"item":{"__typename":"Products","category":{"id":"7"},"name":"茶"}},{"item":{"__typename":"Categories","label":"饮品"}},{"item":null},{"item":null},{"item":null},{"item":null},{"item":null}]}`)
			check(ctx, `{feed(id:2){subject{... on Products{price}} other:subject{__typename}}}`, `{"feed":[{"other":{"__typename":"Categories"},"subject":{}}]}`)
			check(context.WithValue(ctx, categoryScope{}, "hidden"), `{feed(id:2){subject{__typename}}}`, `{"feed":[{"subject":null}]}`)
			check(context.WithValue(ctx, restricted{}, true), `{feed(id:1){subject{... on Products{price @skip(if:true) name}}}}`, `{"feed":[{"subject":{"name":"茶"}}]}`)
			check(ctx, `{feed(where:{subject:{products:{category:{name:{eq:"饮品"}}}}}){id}}`, `{"feed":[{"id":"1"}]}`)
			check(ctx, `{feed(where:{or:[{subject:{products:{id:{gte:1}}}},{subject:{categories:{name:{eq:"饮品"}}}}]}){id}}`, `{"feed":[{"id":"1"},{"id":"2"}]}`)
			check(ctx, `{feed(where:{not:{subject:{products:{id:{gte:1}}}}}){id}}`, `{"feed":[{"id":"2"},{"id":"3"},{"id":"4"},{"id":"5"},{"id":"6"},{"id":"7"}]}`)
			check(context.WithValue(ctx, categoryScope{}, "hidden"), `{feed(where:{subject:{categories:{id:{eq:7}}}}){id}}`, `{"feed":[]}`)
			check(context.WithValue(ctx, categoryScope{}, "deny"), `{feed(where:{subject:{products:{name:{eq:"茶"}}}}){id}}`, `{"feed":[{"id":"1"}]}`)
			for _, bad := range []string{
				`{feed(where:{subject:{}}){id}}`, `{feed(where:{subject:null}){id}}`,
				`{feed(where:{subject:{products:null}}){id}}`, `{feed(where:{subject:{news:{id:{eq:1}}}}){id}}`,
				`{feed(where:{subject:{products:{id:{eq:1}},categories:{id:{eq:7}}}}){id}}`,
				`{feed(where:{subject:{categories:{name:{eq:"饮品"}}}}){id}}`,
			} {
				c := &counting{Runner: tx}
				if r := e.ExecuteOn(context.WithValue(ctx, categoryScope{}, "deny"), c, bad, "", nil); len(r.Errors) == 0 || c.queries.Load() != 0 {
					t.Fatal(bad, r.Errors)
				}
			}
			for _, doc := range []string{`{feed{subject{...on Products{price}}}}`, `{feed{subject{...on Products{countRows}}}}`, `{feed{subject{... on News{id}}}}`, `{feed{subject{name}}}`, `{feed{subject(table:"news"){__typename}}}`} {
				c := &counting{Runner: tx}
				r := e.ExecuteOn(context.WithValue(ctx, restricted{}, true), c, doc, "", nil)
				if len(r.Errors) == 0 || c.queries.Load() != 0 {
					t.Fatal(doc, r.Errors)
				}
			}
		})
		t.Run("Q05 boundaries", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			counter := &counting{Runner: db}
			reject := func(e *engine.Engine, docs ...string) {
				t.Helper()
				for _, doc := range docs {
					if res := e.ExecuteOn(ctx, counter, doc, "", nil); len(res.Errors) == 0 || counter.queries.Load()+counter.execs.Load() != 0 {
						t.Fatal(doc, res.Errors)
					}
				}
			}
			reject(e, `{publicProducts{price}}`, `{publicProducts{tenantId}}`, `mutation{publicProducts(id:1,update:{name:"bad"}){id}}`, `mutation{publicProducts(id:1,delete:true){id}}`)
			resource := cfg.Discovery.Overrides[1]
			explicit := engine.Config{Resources: []engine.Resource{resource}, Policy: policy}
			explicit.Resources[0].View = &engine.View{}
			explicit.Resources[0].Tenant = "tenant_id"
			explicit.Resources[0].Fields = []string{"name"}
			noKey := setup(t, db, d, &explicit)
			reject(noKey, `{publicProducts(id:1){name}}`, `{publicProducts(after:"1"){name}}`, `{publicProducts{id}}`, `{publicProducts{cursor}}`)
			got, _ := json.Marshal(success(t, noKey.Execute(ctx, `{publicProducts(where:{name:{eq:"茶"}}){name}}`, "", nil)))
			if string(got) != `{"publicProducts":[{"name":"茶"}]}` {
				t.Fatal(string(got))
			}
			for _, invalid := range []engine.Resource{
				{Table: "products", View: resource.View, Fields: resource.Fields},
				{Table: "public_products", Fields: resource.Fields},
				{Table: "public_products", View: &engine.View{}},
				{Table: "public_products", View: &engine.View{Key: "unknown"}, Fields: []string{"name", "unknown"}},
				{Table: "public_products", View: resource.View, Fields: resource.Fields, Operations: []string{"delete"}},
				{Table: "public_products", View: resource.View, Fields: resource.Fields, Writable: []string{"name"}},
			} {
				explicit.Resources[0] = invalid
				if _, err := engine.New(ctx, db, d, explicit); err == nil {
					t.Fatalf("invalid view accepted: %+v", invalid)
				}
			}
			exec(t, db, "CREATE VIEW repeated_products AS SELECT id,tenant_id,name FROM products UNION ALL SELECT id,tenant_id,name FROM products")
			defer exec(t, db, "DROP VIEW repeated_products")
			duplicated := resource
			duplicated.Table = "repeated_products"
			invalidKey := setup(t, db, d, &engine.Config{DefaultLimit: 1, Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{duplicated}}})
			for _, doc := range []string{`{repeatedProducts(id:1){name}}`, `{repeatedProducts(id:1){id} products{id}}`} {
				cnt := &counting{Runner: db}
				if res := invalidKey.ExecuteOn(ctx, cnt, doc, "", nil); len(res.Errors) == 0 || cnt.queries.Load() != 1 || !strings.Contains(res.Errors[0].Message, "non-unique view key") {
					t.Fatal(doc, res.Errors)
				}
			}
			cached := setup(t, db, d, &engine.Config{Policy: policy, Discovery: cfg.Discovery, Revision: func(context.Context, engine.Runner, ...engine.Dependency) (string, error) {
				t.Fatal("view used single-table revision")
				return "", nil
			}})
			success(t, cached.Execute(ctx, `{publicProducts{id}}`, "", nil))
			automatic := setup(t, db, d, &engine.Config{Policy: policy})
			reject(automatic, `{publicProducts{name}}`)
			resource.PublicName = "products"
			if _, err := engine.New(ctx, db, d, engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{resource}}}); err == nil {
				t.Fatal("public name collision")
			}
		})
		t.Run("J03", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			doc, _ := read(t, "J03")
			counter := &counting{Runner: db}
			row := success(t, e.ExecuteOn(ctx, counter, doc, "", nil))["products"].([]any)[0].(map[string]any)
			if row["id"] != "2" || row["cursor"] == nil {
				t.Fatal(row)
			}
			doc = `query($after:ID!){products(orderBy:{rank:asc},after:$after,limit:1){id rank}}`
			next := success(t, e.ExecuteOn(ctx, counter, doc, "", map[string]any{"after": row["cursor"]}))["products"].([]any)
			if len(next) != 1 || next[0].(map[string]any)["id"] != "1" || next[0].(map[string]any)["rank"] != 2 || counter.queries.Load() != 2 {
				t.Fatal(next)
			}
		})
		t.Run("JSON boundaries", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec(`INSERT INTO products(id,tenant_id,name,doc) VALUES (11,'A','n',NULL),(12,'A','missing','{}'),(13,'A','nil','{"rank":null}'),(14,'A','text','{"rank":"8"}'),(15,'A','decimal','{"rank":3.5}'),(16,'A','overflow','{"rank":3147483647}')`); err != nil {
				t.Fatal(err)
			}
			check := func(doc, want string) {
				t.Helper()
				data := success(t, e.ExecuteOn(ctx, tx, doc, "", nil))
				got, err := json.Marshal(data["products"])
				if err != nil || string(got) != want {
					t.Fatalf("%s got %s want %s", doc, got, want)
				}
			}
			check(`{products(where:{doc:{isNull:true}}){id}}`, `[{"id":"11"}]`)
			check(`{products(where:{doc:{has:rank,rank:{isNull:true}}}){id}}`, `[{"id":"13"},{"id":"14"},{"id":"15"},{"id":"16"}]`)
			check(`{products(where:{doc:{has:rank,rank:null}}){id}}`, `[{"id":"13"},{"id":"14"},{"id":"15"},{"id":"16"}]`)
			check(`{products(where:{doc:{not:{has:rank}}}){id}}`, `[{"id":"11"},{"id":"12"}]`)
			success(t, e.ExecuteOn(context.WithValue(ctx, denyField{}, "doc.rank"), tx, `{products{title}}`, "", nil))
			check(`{products{sumRank}}`, `[{"sumRank":"3"}]`)
			check(`mutation{products(changes:[{id:1,patch:{mergeDoc:{rank:10}}},{id:11,patch:{mergeDoc:{title:"test"}}}]){rank title}}`, `[{"rank":10,"title":"春"},{"rank":null,"title":"test"}]`)
			check(`mutation{products(id:1,update:{mergeDoc:{title:null}}){rank title}}`, `[{"rank":10,"title":null}]`)
			check(`{products(where:{doc:{has:title}}){id}}`, `[{"id":"1"},{"id":"11"}]`)
			check(`mutation{products(insert:{id:17,name:"a",doc:{rank:7,title:"x"}}){rank title}}`, `[{"rank":7,"title":"x"}]`)
			check(`mutation{products(upsert:{id:17,name:"b",doc:{rank:3}}){rank title}}`, `[{"rank":3,"title":"x"}]`)
			for _, doc := range []string{`{products{doc}}`, `{products{rank}}`, `{products{sumRank}}`, `{products(orderBy:{rank:asc}){id}}`, `{products(where:{doc:{has:rank}}){id}}`, `mutation{products(id:1,update:{mergeDoc:{rank:19}}){id}}`, `mutation{products(changes:[{id:1,patch:{mergeDoc:{rank:7}}}]){id}}`} {
				for _, field := range []string{"doc", "doc.rank"} {
					cnt := &counting{Runner: tx}
					res := e.ExecuteOn(context.WithValue(ctx, denyField{}, field), cnt, doc, "", nil)
					if len(res.Errors) == 0 || cnt.queries.Load()+cnt.execs.Load() != 0 {
						t.Fatal(field, doc, res.Errors)
					}
				}
			}
			for _, doc := range []string{`{products(where:{doc:{unlisted:{eq:1}}}){id}}`, `{products(orderBy:{unlisted:asc}){id}}`, `{products(where:{rank:{eq:2}}){id}}`, `mutation{products(id:1,update:{mergeDoc:{unknown:9}}){id}}`, `mutation{products(id:1,update:{mergeDoc:{}}){id}}`, `mutation{products(id:1,update:{doc:{rank:1}}){id}}`} {
				cnt := &counting{Runner: tx}
				res := e.ExecuteOn(ctx, cnt, doc, "", nil)
				if len(res.Errors) == 0 || cnt.execs.Load() != 0 {
					t.Fatal(doc, res.Errors)
				}
			}
		})
		t.Run("walk visibility and cycles", func(t *testing.T) {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for _, stmt := range []string{
				"INSERT INTO categories VALUES(9,'A','child',8)",
				"INSERT INTO categories VALUES(10,'B','hidden',9)",
				"INSERT INTO categories VALUES(11,'A','blocked',10)",
				"UPDATE categories SET parent_id=9 WHERE id=7",
			} {
				if _, err = tx.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			ctx := context.WithValue(t.Context(), identity{}, "A")
			const page = `query TreePage($depth:Int!,$direction:Walk!,$after:ID){
 categories(id:7){
  page:walk(direction:$direction,depth:$depth,orderBy:{id:desc},limit:1,after:$after){id cursor}
  match:walk(direction:children,depth:16,where:{name:{in:["child","blocked"]}}){id}
  total:walk(direction:children,depth:16,where:{name:{in:["child","blocked"]}}){countRows}
 }
}`
			counter := &counting{Runner: tx}
			vars := map[string]any{"depth": 16, "direction": "children"}
			for i, want := range []string{"9", "8"} {
				row := success(t, e.ExecuteOn(ctx, counter, page, "", vars))["categories"].([]any)[0].(map[string]any)
				nodes := row["page"].([]any)
				match, _ := json.Marshal(row["match"])
				total, _ := json.Marshal(row["total"])
				if len(nodes) != 1 || nodes[0].(map[string]any)["id"] != want || string(match) != `[{"id":"9"}]` || string(total) != `[{"countRows":"1"}]` || counter.queries.Load() != int32(i+1) {
					t.Fatalf("walk page %d: %v", i, row)
				}
				vars["after"] = nodes[0].(map[string]any)["cursor"]
			}
			for _, bad := range []map[string]any{{"depth": 1, "direction": "children"}, {"depth": 16, "direction": "parents"}} {
				bad["after"] = vars["after"]
				if len(e.ExecuteOn(ctx, counter, page, "", bad).Errors) == 0 || counter.queries.Load() != 2 {
					t.Fatal("walk scope mismatch accepted")
				}
			}
			previous := strings.Replace(page, "after:$after", "before:$after", 1)
			parent := success(t, e.ExecuteOn(ctx, counter, previous, "", vars))["categories"].([]any)[0].(map[string]any)
			if got, _ := json.Marshal(parent["page"]); !strings.Contains(string(got), `"id":"9"`) || counter.queries.Load() != 3 {
				t.Fatal("incorrect reverse traversal", parent)
			}
			const query = `query Tree($n:Int!,$d:Walk!){categories(id:7){nodes:walk(direction:$d,depth:$n){id} total:walk(direction:children,depth:16){countRows}}}`
			for _, tc := range []struct {
				ctx   context.Context
				dir   string
				depth int
				want  string
			}{
				{ctx, "children", 1, `{"categories":[{"nodes":[{"id":"8"}],"total":[{"countRows":"2"}]}]}`},
				{ctx, "children", 16, `{"categories":[{"nodes":[{"id":"8"},{"id":"9"}],"total":[{"countRows":"2"}]}]}`},
				{ctx, "parents", 1, `{"categories":[{"nodes":[{"id":"9"}],"total":[{"countRows":"2"}]}]}`},
				{ctx, "children", 0, ""}, {ctx, "parents", 17, ""},
			} {
				counter := &counting{Runner: tx}
				res := e.ExecuteOn(tc.ctx, counter, query, "", map[string]any{"n": tc.depth, "d": tc.dir})
				if tc.want == "" {
					if len(res.Errors) == 0 || counter.queries.Load() != 0 {
						t.Fatal("invalid walk ran SQL")
					}
					continue
				}
				data, err := json.Marshal(success(t, res))
				if err != nil || string(data) != tc.want || counter.queries.Load() != 1 {
					t.Fatalf("unexpected traversal %s (%v)", data, err)
				}
			}
			const byPath = `query($path: CategoriesWalkWhere!){categories(where:{walk:$path}){id}}`
			for _, tc := range []struct {
				dir   string
				depth int
				want  string
			}{
				{"parents", 1, `{"categories":[{"id":"7"}]}`},
				{"children", 1, `{"categories":[{"id":"8"}]}`},
				{"children", 2, `{"categories":[{"id":"7"},{"id":"8"}]}`},
				{"children", 16, `{"categories":[{"id":"7"},{"id":"8"}]}`},
				{"children", 0, ""}, {"parents", 17, ""},
			} {
				path := map[string]any{"depth": tc.depth, "direction": tc.dir, "where": map[string]any{"name": map[string]any{"eq": "child"}}}
				counter := &counting{Runner: tx}
				res := e.ExecuteOn(ctx, counter, byPath, "", map[string]any{"path": path})
				if tc.want == "" {
					if len(res.Errors) == 0 || counter.queries.Load() != 0 {
						t.Fatal("invalid traversal filter ran SQL")
					}
					continue
				}
				if data, _ := json.Marshal(success(t, res)); string(data) != tc.want || counter.queries.Load() != 1 {
					t.Fatalf("path %v: %s", path, data)
				}
			}
			// Independent fixed-path oracle for 7 -> 8 -> 9 -> 10 -> 11.
			// The 9 -> 7 cycle must never contribute another match.
			const control = `SELECT COUNT(DISTINCT n.id) FROM categories a
JOIN categories b ON b.parent_id=a.id AND b.tenant_id=a.tenant_id
JOIN categories c ON c.parent_id=b.id AND c.tenant_id=a.tenant_id
LEFT JOIN categories d ON d.parent_id=c.id AND d.tenant_id=a.tenant_id AND d.id<>a.id
LEFT JOIN categories e ON e.parent_id=d.id AND e.tenant_id=a.tenant_id
JOIN categories n ON n.id IN (c.id,e.id)
WHERE a.id=7 AND a.tenant_id='A' AND n.name IN ('child','blocked')`
			const aggregate = `{categories(id:7){walk(direction:children,depth:16,where:{name:{in:["child","blocked"]}}){countRows}}}`
			for i, edit := range []string{"", "UPDATE categories SET tenant_id='A' WHERE id=10", "UPDATE categories SET tenant_id='B' WHERE id=8"} {
				if edit != "" {
					if _, err := tx.Exec(edit); err != nil {
						t.Fatal(err)
					}
				}
				var count int
				if err := tx.QueryRow(control).Scan(&count); err != nil || count != []int{1, 2, 0}[i] {
					t.Fatal(count, err)
				}
				before := counter.queries.Load()
				got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, aggregate, "", nil)))
				if string(got) != fmt.Sprintf(`{"categories":[{"walk":[{"countRows":"%d"}]}]}`, count) || counter.queries.Load() != before+1 {
					t.Fatalf("walk count %s, SQL control %d", got, count)
				}
				const negative = `{categories(where:{id:{eq:7},not:{walk:{direction:children,depth:16,where:{name:{eq:"blocked"}}}}}){id}}`
				want := `{"categories":[{"id":"7"}]}`
				if count == 2 {
					want = `{"categories":[]}`
				}
				got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, counter, negative, "", nil)))
				if string(got) != want || counter.queries.Load() != before+2 {
					t.Fatalf("negated traversal %s, SQL control %d", got, count)
				}
			}
		})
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
		t.Run("N02 children", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			const doc = `mutation Import($rows:[CategoriesInsertRow!]!){categories(insert:$rows){id products(orderBy:{id:asc}){id}}}`
			child := map[string]any{"id": 4, "name": "米"}
			vars := map[string]any{"rows": []any{
				map[string]any{"id": 9, "name": "粮食", "products": []any{child, map[string]any{"id": 5, "name": "面"}}},
				map[string]any{"id": 10, "name": "水果", "products": []any{map[string]any{"id": 6, "name": "梨"}}},
			}}
			for _, field := range []string{"categoryId", "category"} {
				child[field] = "7"
				counter := &counting{Runner: db}
				if r := e.ExecuteOn(ctx, counter, doc, "", vars); len(r.Errors) == 0 || counter.queries.Load() != 0 || counter.execs.Load() != 0 {
					t.Fatal(field, r.Errors)
				}
				delete(child, field)
			}
			child["id"] = 1
			if r := e.Execute(ctx, doc, "", vars); len(r.Errors) == 0 {
				t.Fatal("duplicate child accepted")
			}
			var n int
			if err := db.QueryRow("SELECT (SELECT count(*) FROM categories WHERE id IN (9,10))+(SELECT count(*) FROM products WHERE id IN (5,6))").Scan(&n); err != nil || n != 0 {
				t.Fatal(err, n)
			}
			child["id"] = 4
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			counter := &counting{Runner: tx}
			data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, doc, "", vars)))
			const want = `{"categories":[{"id":"9","products":[{"id":"4"},{"id":"5"}]},{"id":"10","products":[{"id":"6"}]}]}`
			if string(data) != want || counter.execs.Load() != 2 || counter.queries.Load() != 2 {
				t.Fatal(counter.execs.Load(), counter.queries.Load(), string(data))
			}
			if err := tx.QueryRow("SELECT count(*) FROM products WHERE tenant_id='A' AND ((id IN (4,5) AND category_id=9) OR (id=6 AND category_id=10))").Scan(&n); err != nil || n != 3 {
				t.Fatal(err, n)
			}
		})
		t.Run("N03 attach", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			exec(t, db, "INSERT INTO categories VALUES(11,'B','hidden',NULL)")
			defer exec(t, db, "DELETE FROM categories WHERE id=11")
			const doc = `mutation Attach($id:ID!){
				categories(insert:{id:9,name:"Root"},attach:{categories:{ids:[$id],expected:{parentId:{eq:7}}}}){id parentId categories{id parentId}}
			}`
			for _, bad := range []string{
				`mutation{categories(insert:{id:9,name:"loop"},attach:{categories:{ids:[9]}}){id}}`,
				`mutation{categories(insert:{id:9,name:"loop",parentId:8},attach:{categories:{ids:[7]}}){id}}`,
			} {
				if len(e.Execute(ctx, bad, "", nil).Errors) == 0 {
					t.Fatal(bad)
				}
			}
			for _, id := range []string{"11", "7"} {
				r := e.Execute(ctx, doc, "", map[string]any{"id": id})
				var n int
				if len(r.Errors) == 0 || db.QueryRow("SELECT count(*) FROM categories WHERE id=9 OR (id IN (7,11) AND parent_id IS NOT NULL)").Scan(&n) != nil || n != 0 {
					t.Fatal(id, r.Errors, n)
				}
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			got := success(t, e.ExecuteOn(ctx, tx, doc, "", map[string]any{"id": "8"}))
			data, _ := json.Marshal(got)
			var parent, child int
			err = tx.QueryRow("SELECT p.id,c.id FROM categories p JOIN categories c ON c.parent_id=p.id AND c.tenant_id=p.tenant_id WHERE p.id=9 AND p.parent_id IS NULL AND p.tenant_id='A'").Scan(&parent, &child)
			if err != nil || parent != 9 || child != 8 || string(data) != `{"categories":[{"categories":[{"id":"8","parentId":"9"}],"id":"9","parentId":null}]}` {
				t.Fatal(string(data), parent, child, err)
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
		t.Run("R01 target filter", func(t *testing.T) {
			ctx := context.WithValue(t.Context(), identity{}, "A")
			counter := &counting{Runner: db}
			const doc = `query($name:String!){products(id:1){
				id hit:category(where:{name:{eq:$name}}){id}
				miss:category(where:{name:{eq:"冷饮"}}){id}
			}}`
			vars := map[string]any{"name": "饮品"}
			for _, tc := range []struct {
				ctx  context.Context
				want string
			}{
				{ctx, `{"products":[{"hit":{"id":"7"},"id":"1","miss":null}]}`},
				{context.WithValue(ctx, categoryScope{}, "hidden"), `{"products":[{"hit":null,"id":"1","miss":null}]}`},
			} {
				before := counter.queries.Load()
				got, _ := json.Marshal(success(t, e.ExecuteOn(tc.ctx, counter, doc, "", vars)))
				if string(got) != tc.want || counter.queries.Load() != before+1 {
					t.Fatal(string(got))
				}
			}
			if len(e.ExecuteOn(context.WithValue(ctx, categoryScope{}, "deny"), counter, doc, "", vars).Errors) == 0 || counter.queries.Load() != 2 {
				t.Fatal("unauthorized target filter")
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
			const page = `query($after:ID){products(orderBy:{category:{name:ascNullsLast}},limit:1,after:$after){id cursor category{id}}}`
			scoped := context.WithValue(ctx, categoryScope{}, "hidden")
			before := counter.queries.Load()
			first := success(t, e.ExecuteOn(scoped, counter, page, "", nil))["products"].([]any)[0].(map[string]any)
			args := map[string]any{"after": first["cursor"]}
			for _, user := range []context.Context{ctx, context.WithValue(ctx, categoryScope{}, "read")} {
				if r := e.ExecuteOn(user, counter, page, "", args); len(r.Errors) == 0 || counter.queries.Load() != before+1 {
					t.Fatal("related grant or read permission ignored")
				}
			}
			const next = `query($after:ID!){products(orderBy:{category:{name:ascNullsLast}},limit:1,after:$after){id cursor}}`
			last := success(t, e.ExecuteOn(scoped, counter, next, "", args))["products"].([]any)[0].(map[string]any)
			args["after"] = last["cursor"]
			if first["id"] != "2" || last["id"] != "1" || len(success(t, e.ExecuteOn(scoped, counter, next, "", args))["products"].([]any)) != 0 || counter.queries.Load() != before+3 {
				t.Fatal("invalid related cursor ordering")
			}
			query := `{products(where:{price:{gt:5}},orderBy:{category:{id:desc}}){id category{id}}}`
			got, _ = json.Marshal(success(t, e.Execute(ctx, query, "", nil)))
			if string(got) != `{"products":[{"category":{"id":"8"},"id":"2"},{"category":{"id":"7"},"id":"1"}]}` {
				t.Fatal(string(got))
			}
		})
		t.Run("D01 conditional projection", func(t *testing.T) {
			ctx := context.WithValue(context.WithValue(t.Context(), identity{}, "A"), restricted{}, true)
			const doc = `query Visible($show:Boolean!){products{id ...Prices @include(if:$show) name @skip(if:$show)} hidden:products @skip(if:true){price}} fragment Prices on Products { price }`
			for _, flag := range []any{"false", "true", 0, 1, nil, true} {
				counter := &counting{Runner: db}
				r := e.ExecuteOn(ctx, counter, doc, "", map[string]any{"show": flag})
				if len(r.Errors) == 0 || counter.queries.Load() != 0 {
					t.Errorf("accepted %v or reached SQL: %v", flag, r)
				}
			}
			trace := &recordQuery{Runner: db}
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, trace, doc, "", map[string]any{"show": false})))
			if string(got) != `{"products":[{"id":"1","name":"茶"}]}` || strings.Contains(trace.query, "price") {
				t.Fatalf("%s: %s", got, trace.query)
			}
			counter := &counting{Runner: db}
			data := success(t, e.ExecuteOn(ctx, counter, `{products @skip(if:true){price}}`, "", nil))
			if len(data) != 0 || counter.queries.Load() != 0 {
				t.Fatal(data)
			}
		})
		t.Run("D02 subscription inputs", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.WithValue(context.WithValue(t.Context(), identity{}, "A"), restricted{}, true))
			defer cancel()
			const doc = `subscription Visible($show:Boolean!,$where:ProductsWhere){products(where:$where){id name price @include(if:$show)}}`
			if _, err := e.Subscribe(ctx, doc, "", map[string]any{"show": "false"}); err == nil {
				t.Fatal("accepted string for boolean")
			}
			ids := []any{"1"}
			vars := map[string]any{"show": false, "where": map[string]any{"id": map[string]any{"in": ids}}}
			stream, err := e.Subscribe(ctx, doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			vars["show"] = true
			ids[0] = "2"
			frame(t, stream, `{"products":[{"id":"1","name":"茶"}]}`)
			exec(t, db, "UPDATE products SET name='修改' WHERE id=1")
			t.Cleanup(func() { exec(t, db, "UPDATE products SET name='茶' WHERE id=1") })
			frame(t, stream, `{"products":[{"id":"1","name":"修改"}]}`)
			cancel()
			frame(t, stream, "")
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
			counter := &counting{Runner: db}
			got, _ = json.Marshal(success(t, target.ExecuteOn(ctx, counter, "", "Allowed", vars)))
			if string(got) != both || counter.queries.Load() != 1 {
				t.Fatal(string(got), counter.queries.Load())
			}
			const otherDoc = "query Allowed { products(id:2){id} }"
			copy.Documents = []string{otherDoc}
			other := setup(t, db, d, &copy)
			got, _ = json.Marshal(success(t, other.Execute(ctx, "", "Allowed", nil)))
			if string(got) != `{"products":[{"id":"2"}]}` {
				t.Fatal(string(got))
			}
			for _, r := range []*gql.Result{
				target.ExecuteOn(ctx, counter, otherDoc, "Allowed", nil),
				target.ExecuteOn(ctx, counter, "", "Missing", nil),
				target.ExecuteOn(t.Context(), counter, "", "Allowed", nil),
			} {
				if len(r.Errors) == 0 || counter.queries.Load() != 1 || counter.execs.Load() != 0 {
					t.Fatal("unregistered or unauthorized request reached SQL", r)
				}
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
					exported, err := e.Introspect(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					live := success(t, e.ExecuteOn(t.Context(), counter, engine.IntrospectionQuery, "", nil))
					want, err := json.Marshal(live)
					if err != nil || string(exported) != string(want) || counter.queries.Load()+counter.execs.Load() != 0 {
						t.Fatalf("schema export differs from live introspection or ran SQL: %v", err)
					}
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
		denied := func(t *testing.T, stream <-chan *gql.Result) {
			t.Helper()
			select {
			case r, ok := <-stream:
				if !ok || len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
					t.Fatalf("expected terminal denial, got %v", r)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no authorization refresh")
			}
			frame(t, stream, "")
		}
		t.Run("L02", func(t *testing.T) {
			doc, vars := read(t, "L02")
			plan, err := e.PrepareSubscription(t.Context(), doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			vars["last"] = "99"
			var flag atomic.Bool
			a := context.WithValue(context.WithValue(t.Context(), identity{}, "A"), revoked{}, &flag)
			b, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "B"))
			defer cancel()
			start := func(ctx context.Context) <-chan *gql.Result {
				t.Helper()
				stream, err := plan.Start(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return stream
			}
			one, two := start(a), start(b)
			next := func(ctx context.Context, stream <-chan *gql.Result, after, want string) string {
				t.Helper()
				const query = `query($last:ID!){products(after:$last,limit:1){id}}`
				rows := success(t, e.Execute(ctx, query, "", map[string]any{"last": after}))["products"].([]any)
				if len(rows) != 1 || rows[0].(map[string]any)["id"] != want {
					t.Fatal(rows)
				}
				select {
				case r, ok := <-stream:
					if !ok {
						t.Fatal("closed early")
					}
					page := success(t, r)["products"].([]any)
					if len(page) != 1 {
						t.Fatal(page)
					}
					row := page[0].(map[string]any)
					token, _ := row["cursor"].(string)
					if row["id"] != want || token == "" {
						t.Fatal(row)
					}
					return token
				case <-time.After(3 * time.Second):
					t.Fatal("no new row")
				}
				return ""
			}
			frame(t, one, `{"products":[]}`)
			last := next(b, two, "2", "3")
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec("INSERT INTO products(id,tenant_id,name) VALUES(5,'B','Rollback')"); err != nil {
				t.Fatal(err)
			}
			if err = tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			exec(t, db, "INSERT INTO products(id,tenant_id,name) VALUES(4,'A','Next')")
			t.Cleanup(func() { exec(t, db, "DELETE FROM products WHERE id IN (4,6)") })
			vars["last"] = next(a, one, "2", "4")
			flag.Store(true)
			denied(t, one)
			again, err := e.Subscribe(context.WithValue(t.Context(), identity{}, "A"), doc, "", vars)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, again, `{"products":[]}`)
			exec(t, db, "INSERT INTO products(id,tenant_id,name) VALUES(6,'B','Next')")
			next(b, two, last, "6")
			cancel()
			frame(t, two, "")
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
			denied(t, stream)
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

// N02 exercises two parents in the same mutation and a second hop back to
// the customer table. A mixed insert/connect batch must retain row pairing.
func TestNestedParents(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols string }{
			{"contacts", "name VARCHAR(24) NOT NULL"},
			{"goods", "owner_id INTEGER NOT NULL,FOREIGN KEY(owner_id) REFERENCES contacts(id)"},
			{"purchases", "customer_id INTEGER NOT NULL,product_id INTEGER NOT NULL,FOREIGN KEY(customer_id) REFERENCES contacts(id),FOREIGN KEY(product_id) REFERENCES goods(id)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,"+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
		}
		exec(t, db, "INSERT INTO contacts VALUES(1,'A','owner'),(2,'B','hidden')")
		exec(t, db, "INSERT INTO goods VALUES(1,'A',1)")
		e := setup(t, db, d, &engine.Config{Policy: policy, Discovery: &engine.Discovery{}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation Place($owner:ID!){purchases(insert:[
			{id:8,customer:{insert:{id:3,name:"new"}},product:{connect:1}},
			{id:9,customer:{connect:1},product:{insert:{id:2,owner:{connect:$owner}}}}
		]){id customer{name} product{id owner{name}}}}`
		r := e.Execute(ctx, doc, "", map[string]any{"owner": "2"})
		var rows int
		if len(r.Errors) == 0 || !strings.Contains(r.Errors[0].Message, "relation target unavailable") {
			t.Fatal(r.Errors)
		}
		if err := db.QueryRow("SELECT (SELECT count(*) FROM purchases)+(SELECT count(*) FROM goods WHERE id=2)+(SELECT count(*) FROM contacts WHERE id=3)").Scan(&rows); err != nil || rows != 0 {
			t.Fatal(err, rows)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		counter := &counting{Runner: tx}
		data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, doc, "", map[string]any{"owner": "1"})))
		const want = `{"purchases":[{"customer":{"name":"new"},"id":"8","product":{"id":"1","owner":{"name":"owner"}}},{"customer":{"name":"owner"},"id":"9","product":{"id":"2","owner":{"name":"owner"}}}]}`
		if string(data) != want || counter.execs.Load() != 3 || counter.queries.Load() != 4 {
			t.Fatal(counter.execs.Load(), counter.queries.Load(), string(data))
		}
		if err := tx.QueryRow(`SELECT count(*) FROM purchases p JOIN contacts c ON c.id=p.customer_id AND c.tenant_id=p.tenant_id
			JOIN goods g ON g.id=p.product_id AND g.tenant_id=p.tenant_id JOIN contacts o ON o.id=g.owner_id AND o.tenant_id=p.tenant_id
			WHERE p.tenant_id='A' AND o.name='owner' AND ((p.id=8 AND g.id=1 AND c.name='new') OR (p.id=9 AND g.id=2 AND c.name='owner'))`).Scan(&rows); err != nil || rows != 2 {
			t.Fatal(err, rows)
		}
	})
}
