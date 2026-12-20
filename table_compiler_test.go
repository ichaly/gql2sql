package gql2sql_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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
	}{{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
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
				"ALTER TABLE products ADD COLUMN payload JSON",
				"ALTER TABLE products ADD COLUMN exact_total DECIMAL(22,2)",
				"INSERT INTO countries VALUES(1,'CN'),(2,'US')",
				"INSERT INTO products(id,country_id,country_code,price,tenant_id) VALUES(1,1,'CN',20,'A'),(2,2,'US',30,'A'),(3,2,'US',NULL,'A'),(100,2,'US',10,'A'),(101,1,'CN',80,'A'),(10,1,'CN',100,'B')",
				"UPDATE products SET exact_total=1.25 WHERE id=1",
			} {
				exec(t, db, stmt)
			}
			t.Cleanup(func() { exec(t, db, "DROP TABLE products"); exec(t, db, "DROP TABLE countries") })
			denyPrice, denyJoin := false, false
			cfg := engine.Config{Refresh: 20 * time.Millisecond, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				if denyJoin && a.Resource == "Products" && slices.Contains(a.Fields(), "country_id") {
					return engine.Grant{}, errors.New("denied join key")
				}
				for _, f := range a.Fields() {
					if denyPrice && f == "price" {
						return engine.Grant{}, errors.New("denied")
					}
				}
				return engine.Grant{Tenant: "A"}, nil
			}, OnError: func(_ context.Context, err error) { t.Log(err) }}
			e := setup(t, db, tc.dialect, &cfg)
			counter := &counting{Runner: db}
			const report = `query Report($last:ID!){products(distinct:[countryCode],where:{id:{lte:$last}},orderBy:{countId:desc}){country:countryCode countId avgPrice} countries(limit:1){name first:products(limit:1,orderBy:{id:desc}){id} other:products(limit:2,orderBy:{id:asc}){id country{name}}}}`
			data := success(t, e.ExecuteOn(t.Context(), counter, report, "Report", map[string]any{"last": "100"}))
			if counter.queries.Load() != 1 {
				t.Fatalf("expected one SQL statement for both roots and their relations, got %d", counter.queries.Load())
			}
			groups := data["products"].([]any)
			first := groups[0].(map[string]any)
			if len(groups) != 2 || first["country"] != "US" || first["countId"] != "3" {
				t.Fatal(groups)
			}
			var avg float64
			if _, err := fmt.Sscan(first["avgPrice"].(string), &avg); err != nil || avg != 20 {
				t.Fatal(first)
			}
			parent := data["countries"].([]any)[0].(map[string]any)
			if parent["first"].([]any)[0].(map[string]any)["id"] != "101" || len(parent["other"].([]any)) != 2 {
				t.Fatal(parent)
			}
			related := success(t, e.ExecuteOn(t.Context(), counter, `{products(where:{country:{name:{eq:"CN"}}},orderBy:{id:asc}){id} countries(where:{products:{price:{gte:100}}}){name}}`, "", nil))
			if fmt.Sprint(related["products"]) != "[map[id:1] map[id:101]]" || len(related["countries"].([]any)) != 0 || counter.queries.Load() != 2 {
				t.Fatal(related)
			}
			counter.queries.Store(0)
			numberCfg := cfg
			numberCfg.NumericScalars, numberCfg.DefaultLimit = true, 2
			numberEngine := setup(t, db, tc.dialect, &numberCfg)
			numberDoc := `{products(distinct:[countryCode],where:{id:{and:{gte:1,not:{eq:100}},or:[{lt:3},{gte:101}]}},orderBy:{price:desc}){id countryCode country{name}} total:products{countRows} countries{name}}`
			page := success(t, numberEngine.ExecuteOn(t.Context(), counter, numberDoc, "", nil))
			result, err := json.Marshal(page)
			if err != nil || string(result) != `{"countries":[{"name":"CN"},{"name":"US"}],"products":[{"country":{"name":"CN"},"countryCode":"CN","id":101},{"country":{"name":"US"},"countryCode":"US","id":2}],"total":[{"countRows":5}]}` || counter.queries.Load() != 1 {
				t.Fatal(string(result), counter.queries.Load(), err)
			}
			exact := success(t, numberEngine.Execute(t.Context(), `{products(where:{exactTotal:{eq:1.25}}){exactTotal}}`, "", nil))
			result, err = json.Marshal(exact)
			if err != nil || string(result) != `{"products":[{"exactTotal":1.25}]}` {
				t.Fatal(string(result), err)
			}
			singleDoc := `mutation {products(id:101,update:{price:80}){id price} missing:products(id:499,update:{price:1}){id}}`
			single := success(t, numberEngine.Execute(t.Context(), singleDoc, "", nil))
			result, err = json.Marshal(single)
			if err != nil || string(result) != `{"missing":[],"products":[{"id":101,"price":80}]}` {
				t.Fatal(string(result), err)
			}
			jsonValue := map[string]any{"ids": []any{json.Number("9007199254740993"), "1", nil}, "visible": false}
			success(t, numberEngine.Execute(t.Context(), `mutation Update($v:JSON!){products(id:1,update:{payload:$v}){payload}}`, "Update", map[string]any{"v": jsonValue}))
			for _, query := range []string{`{products(where:{id:{eq:1}}){payload}}`, `{products(where:{payload:{isNull:false}}){payload} countries(limit:1){products(limit:1){payload}}}`} {
				counter.queries.Store(0)
				data := success(t, numberEngine.ExecuteOn(t.Context(), counter, query, "", nil))
				body, err := json.Marshal(data["products"].([]any)[0].(map[string]any)["payload"])
				if err != nil {
					t.Fatal(err)
				}
				dec := json.NewDecoder(bytes.NewReader(body))
				dec.UseNumber()
				var got any
				if err := dec.Decode(&got); err != nil || !reflect.DeepEqual(jsonValue, got) || counter.queries.Load() != 1 {
					t.Fatal(string(body), got, err)
				}
			}
			inline := success(t, numberEngine.Execute(t.Context(), `mutation {products(id:1,update:{payload:["42",{ok:true},null]}){payload}}`, "", nil))
			body, err := json.Marshal(inline)
			if err != nil || string(body) != `{"products":[{"payload":["42",{"ok":true},null]}]}` {
				t.Fatal(string(body), err)
			}
			shapes := success(t, numberEngine.Execute(t.Context(), `{__type(name:"Products"){fields{name type{name ofType{name}}}} __schema{queryType{fields{name args{name defaultValue}}}}}`, "", nil))
			published := false
			for _, entry := range shapes["__type"].(map[string]any)["fields"].([]any) {
				field := entry.(map[string]any)
				if field["name"] == "id" {
					published = field["type"].(map[string]any)["ofType"].(map[string]any)["name"] == "DatabaseNumber"
				}
			}
			if !published {
				t.Fatal("numeric key missing from introspection")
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
			if r := e.ExecuteOn(t.Context(), counter, `{products(orderBy:{avgPrice:desc}){countId}}`, "", nil); len(r.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal(r)
			}
			denyPrice = false
			for _, doc := range []string{`{products{unknown}}`, `{products(distinct:[countryCode]){price countId}}`, `{products(where:{price:{unknown:1}}){id}}`} {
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
			textComparison := "TextComparison"
			if _, ok := tc.dialect.(catalog.Regexp); ok {
				textComparison = "RegexTextComparison"
				if _, ok := tc.dialect.(catalog.Similar); ok {
					textComparison = "SimilarTextComparison"
				}
			}
			for parent, expected := range map[string][]string{
				"Products":               {"countryCode", "countId", "countDistinctCountryCode", "sumDistinctPrice", "avgDistinctPrice", "avgPrice", "country", "aggregate"},
				"Products.aggregate":     {"expr"},
				"ProductsExpression":     {"column", "value", "add", "sub", "mul", "div", "min", "max", "sum", "avg"},
				"ProductsNumberColumn":   {"price"},
				"ProductsWhere":          {"id", "country", "and", "or", "not", "compare"},
				"ProductsCompare":        {"price", "id", "countryId"},
				"ProductsNumericOperand": {"price", "id", "countryId"},
				"ProductsNumericVia":     {"country"},
				"CountriesNumericPeer":   {"eq", "lt"},
				"Products.country":       {"where"},
				"IDComparison":           {"lte", "in"},
				textComparison:           {"contains", "startsWith", "endsWith", "iContains", "iStartsWith", "iEndsWith", "like", "iLike"},
				"ProductsOrderBy":        {"countId", "countDistinctCountryCode", "sumDistinctPrice", "avgDistinctPrice", "price"}, "ProductsDistinct": {"countryCode"},
				"Query.products":                 {"where", "distinct", "orderBy", "limit", "after", "offset"},
				"Mutation.products":              {"insert", "update", "upsert", "delete", "where", "related"},
				"CountriesRelatedProductsUpdate": {"where", "update"},
				"Subscription":                   {"products"},
			} {
				for _, name := range expected {
					if !slices.Contains(docs[parent], name) {
						t.Fatalf("missing %s.%s from introspection", parent, name)
					}
				}
			}
			unknown := e.ExecuteOn(t.Context(), counter, `query Filter($w:ProductsWhere!){products(where:$w){id}}`, "Filter", map[string]any{"w": map[string]any{"hidden": 1}})
			if len(unknown.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal("undocumented variable field was accepted or caused SQL")
			}
			run := func(doc string) []any { return success(t, e.Execute(t.Context(), doc, "", nil))["products"].([]any) }
			add := run(`mutation{products(insert:{id:110,countryCode:"CA",price:25}){id price}}`)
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
			cleared := run(`mutation{products(update:{price:null},where:{id:{eq:110}}){price countryCode}}`)
			if cleared[0].(map[string]any)["price"] != nil || cleared[0].(map[string]any)["countryCode"] != "CA" {
				t.Fatal(cleared)
			}
			up := run(`mutation{products(upsert:{id:110,countryCode:"CA",price:11}){price}}`)
			if len(up) != 1 || up[0].(map[string]any)["price"] != 11 {
				t.Fatal(up)
			}
			nulled := success(t, e.Execute(t.Context(), `mutation Clear($patch:ProductsPatch!){products(update:$patch,where:{id:{eq:110}}){price countryCode}}`, "Clear", map[string]any{"patch": map[string]any{"price": nil}}))["products"].([]any)
			if row := nulled[0].(map[string]any); row["price"] != nil || row["countryCode"] != "CA" {
				t.Fatal(nulled)
			}
			if r := e.Execute(t.Context(), `mutation{a:products(update:{price:99},where:{id:{eq:110}}){id} b:products(insert:{id:110,countryCode:"CA"}){id}}`, "", nil); len(r.Errors) == 0 {
				t.Fatal("expected rollback")
			}
			prev := run(`mutation{products(delete:true,where:{id:{eq:110}}){id price}}`)
			if len(prev) != 1 || prev[0].(map[string]any)["price"] != nil {
				t.Fatal(prev)
			}
			bulk := run(`mutation{products(insert:[{id:120,countryCode:"GB"},{id:121,countryCode:"GB"}]){id}}`)
			if len(bulk) != 2 {
				t.Fatal(bulk)
			}
			if r := e.Execute(t.Context(), `mutation{products(insert:[{id:122,countryCode:"GB"},{id:120,countryCode:"GB"}]){id}}`, "", nil); len(r.Errors) == 0 {
				t.Fatal("duplicate key should roll back the whole batch")
			}
			if got := success(t, e.Execute(t.Context(), `{products(id:122){id}}`, "", nil)); len(got["products"].([]any)) != 0 {
				t.Fatal(got)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sub, err := e.Subscribe(ctx, `subscription{products(id:1){countryCode}}`, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case snap := <-sub:
				if !reflect.DeepEqual(success(t, snap)["products"], []any{map[string]any{"countryCode": "CN"}}) {
					t.Fatal(snap)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("subscription timed out")
			}
		})
	}
}

func TestPostgresScopedCompositeRead(t *testing.T) {
	dsn := os.Getenv("GQL2SQL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("isolated PostgreSQL is not configured")
	}
	db := database(t, "pgx", dsn)
	ctx := t.Context()
	exec(t, db, "CREATE SCHEMA stock_test")
	t.Cleanup(func() { exec(t, db, "DROP SCHEMA stock_test CASCADE") })
	exec(t, db, "CREATE SCHEMA orders_test")
	t.Cleanup(func() { exec(t, db, "DROP SCHEMA orders_test CASCADE") })
	for _, q := range []string{
		"CREATE DOMAIN stock_test.item_name AS varchar(30) DEFAULT 'missing'",
		"CREATE DOMAIN stock_test.display_name AS stock_test.item_name NOT NULL",
		"CREATE TABLE stock_test.offers(offer int, item int, label stock_test.display_name, price money, PRIMARY KEY(offer,item) INCLUDE (label))",
		"CREATE TABLE orders_test.lines(id int PRIMARY KEY, ref_offer int, ref_item int, shipping money, FOREIGN KEY(ref_offer,ref_item) REFERENCES stock_test.offers(offer,item))",
		"CREATE VIEW stock_test.offer_prices AS SELECT offer,label,price FROM stock_test.offers WHERE item=20",
		"INSERT INTO stock_test.offers VALUES (1,10,'first',1.23),(1,20,'second',4.56),(2,20,'other',7.89)",
		"CREATE MATERIALIZED VIEW stock_test.snapshot AS SELECT offer,price,label FROM stock_test.offer_prices",
		"CREATE MATERIALIZED VIEW stock_test.hidden_snapshot AS SELECT * FROM stock_test.offers",
		"INSERT INTO orders_test.lines(id,ref_offer,ref_item) VALUES(1,1,20),(2,2,20),(3,NULL,20)",
	} {
		exec(t, db, q)
	}
	d, err := postgres.WithSchemas(ctx, db, "stock_test", "orders_test")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"lines", "offers", "snapshot"}
	cols, err := d.Columns(ctx, db, names)
	if err != nil || len(cols) != 3 || len(cols["offers"]) != 4 {
		t.Fatal("scoped columns", cols, err)
	}
	if label := cols["offers"][2]; label.Name != "label" || label.Type != "varchar" || !label.Required || !label.Default || label.Primary || label.View {
		t.Fatal("domain constraints or INCLUDE column", label)
	}
	keys, err := d.UniqueKeys(ctx, db, names)
	if err != nil || len(keys) != 2 || !reflect.DeepEqual(keys.Columns("lines"), [][]string{{"id"}}) || !reflect.DeepEqual(keys.Columns("offers"), [][]string{{"offer", "item"}}) || names[0] != "lines" {
		t.Fatal("scoped indexes or INCLUDE columns", keys, err)
	}
	deny := false
	cfg := engine.Config{NumericScalars: true, Discovery: &engine.Discovery{CompositeReads: true, Overrides: []engine.Resource{
		{Table: "offer_prices", View: &engine.View{Key: "offer"}, Fields: []string{"offer", "price"}},
		{Table: "snapshot", View: &engine.View{Key: "offer"}, Fields: []string{"offer", "price"}},
	}}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if deny && a.Resource == "Offers" && slices.Contains(a.Filters, "item") {
			return engine.Grant{}, errors.New("restricted item key")
		}
		return engine.Grant{}, nil
	}}
	e := setup(t, db, d, &cfg)
	e = restoredEngine(t, db, d, cfg, e, "offer_prices", "snapshot")
	counter := &counting{Runner: db}
	prices := success(t, e.Execute(ctx, `{offerPrices(id:1){price}}`, "", nil))
	if got, _ := json.Marshal(prices); string(got) != `{"offerPrices":[{"price":4.56}]}` {
		t.Fatal(string(got))
	}
	for _, q := range []string{`{hiddenSnapshot{offer}}`, `{snapshot{label}}`, `mutation{snapshot(id:1,delete:true){offer}}`} {
		if len(e.Execute(ctx, q, "", nil).Errors) == 0 {
			t.Fatal(q)
		}
	}
	exec(t, db, "UPDATE stock_test.offers SET price=5.67 WHERE item=20 AND offer=1")
	const read = `{snapshot(id:1){price} offerPrices(id:1){price}}`
	for _, expected := range []string{"4.56", "5.67"} {
		if expected == "5.67" {
			exec(t, db, "REFRESH MATERIALIZED VIEW stock_test.snapshot")
		}
		got, _ := json.Marshal(success(t, e.Execute(ctx, read, "", nil)))
		if string(got) != `{"offerPrices":[{"price":5.67}],"snapshot":[{"price":`+expected+`}]}` {
			t.Fatal(string(got))
		}
	}
	exec(t, db, "UPDATE stock_test.offers SET price=4.56 WHERE item=20 AND offer=1")
	const query = `{lines { id offers { label price } } offers(where:{label:{eq:"second"},price:{gt:2}}){lines{id}}}`
	data := success(t, e.ExecuteOn(ctx, counter, query, "", nil))
	b, _ := json.Marshal(data)
	const want = `{"lines":[{"id":1,"offers":{"label":"second","price":4.56}},{"id":2,"offers":{"label":"other","price":7.89}},{"id":3,"offers":null}],"offers":[{"lines":[{"id":1}]}]}`
	if string(b) != want || counter.queries.Load() != 1 {
		t.Fatalf("data %s, queries %d", b, counter.queries.Load())
	}
	updated := success(t, e.Execute(ctx, `mutation{lines(id:1,update:{shipping:4.75}){shipping}}`, "", nil))
	value, err := json.Marshal(updated)
	if err != nil || string(value) != `{"lines":[{"shipping":4.75}]}` {
		t.Fatal(updated, err)
	}
	for _, doc := range []string{`{offers(id:1){label}}`, `{offers(after:"1"){label}}`, `mutation{offers(delete:true){label}}`} {
		if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal(doc)
		}
	}
	deny = true
	if len(e.ExecuteOn(ctx, counter, `{lines(where:{offers:{label:{eq:"second"}}}){id}}`, "", nil).Errors) == 0 || counter.queries.Load() != 1 {
		t.Fatal("missing permission check on second foreign key")
	}
	cfg.Discovery.Exclude = []string{"lines.ref_item"}
	e = setup(t, db, d, &cfg)
	if len(e.Execute(ctx, `{lines{offers{label}}}`, "", nil).Errors) == 0 {
		t.Fatal("excluded key exposed a partial relationship")
	}
	exec(t, db, "CREATE VIEW orders_test.offer_prices AS SELECT id FROM orders_test.lines")
	if _, err := postgres.WithSchemas(ctx, db, "orders_test", "stock_test"); err == nil {
		t.Fatal("ambiguous view accepted")
	}
	exec(t, db, "DROP VIEW orders_test.offer_prices")
	exec(t, db, "CREATE TABLE orders_test.offers(id int primary key)")
	if _, err := postgres.WithSchemas(ctx, db, "orders_test", "stock_test"); err == nil {
		t.Fatal("ambiguous table accepted")
	}
}

func TestCompositeRelations(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE variants(product_id SMALLINT, code SMALLINT, title VARCHAR(20),PRIMARY KEY(product_id,code))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE variants") })
		target := "variants(product_id,code)"
		if _, ok := d.(sqlite.Dialect); ok {
			target = "variants"
		}
		exec(t, db, "CREATE TABLE purchases(id INTEGER PRIMARY KEY, item SMALLINT, sku SMALLINT, FOREIGN KEY(item,sku) REFERENCES "+target+")")
		t.Cleanup(func() { exec(t, db, "DROP TABLE purchases") })
		exec(t, db, "INSERT INTO variants VALUES (1,1,'small'),(1,2,'large'),(2,2,'other')")
		exec(t, db, "INSERT INTO purchases VALUES (1,1,2),(2,2,2),(3,NULL,2)")
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Discovery: &engine.Discovery{CompositeReads: true}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		e := setup(t, db, d, &cfg)
		e = restoredEngine(t, db, d, cfg, e)
		const doc = `{purchases{id variants{title}} variants(where:{productId:{eq:1},code:{eq:2}}){title purchases{id}}}`
		counter := &counting{Runner: db}
		got := success(t, e.ExecuteOn(ctx, counter, doc, "", nil))
		b, _ := json.Marshal(got)
		var title string
		if err := db.QueryRow("SELECT v.title FROM purchases p JOIN variants v ON v.product_id=p.item AND v.code=p.sku WHERE p.id=1").Scan(&title); err != nil {
			t.Fatal(err)
		}
		if string(b) != fmt.Sprintf(`{"purchases":[{"id":"1","variants":{"title":%q}},{"id":"2","variants":{"title":"other"}},{"id":"3","variants":null}],"variants":[{"purchases":[{"id":"1"}],"title":%q}]}`, title, title) || counter.queries.Load() != 1 {
			t.Fatalf("%s in %d queries", b, counter.queries.Load())
		}
		const lookup = `query($key:VariantsPrimaryKey!){variants(id:$key){title purchases{id}}}`
		key := map[string]any{"key": map[string]any{"productId": 1, "code": 2}}
		lookups := &counting{Runner: db}
		rowsByKey, _ := json.Marshal(success(t, e.ExecuteOn(ctx, lookups, lookup, "", key)))
		if string(rowsByKey) != fmt.Sprintf(`{"variants":[{"purchases":[{"id":"1"}],"title":%q}]}`, title) || lookups.queries.Load() != 1 {
			t.Fatal(string(rowsByKey))
		}
		for _, invalid := range []string{`{variants(id:1){title}}`, `{variants(id:{productId:1}){title}}`, `{variants(id:{productId:1,code:2},limit:1){title}}`} {
			if len(e.ExecuteOn(ctx, lookups, invalid, "", nil).Errors) == 0 || lookups.queries.Load() != 1 {
				t.Fatal(invalid)
			}
		}
		live, stop := context.WithCancel(ctx)
		defer stop()
		stream, err := e.Subscribe(live, `subscription($key:VariantsPrimaryKey!){variants(id:$key){title}}`, "", key)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"variants":[{"title":"large"}]}`)
		exec(t, db, "UPDATE variants SET title='changed' WHERE product_id=1 AND code=2")
		frame(t, stream, `{"variants":[{"title":"changed"}]}`)
		stop()
		frame(t, stream, "")
		exec(t, db, "UPDATE variants SET title='large' WHERE product_id=1 AND code=2")
		var denied bool
		cfg.Policy = func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "get" && a.PublicName == "variants" && slices.Equal(a.Filters, []string{"code", "product_id"}) {
				denied = true
				return engine.Grant{}, errors.New("denied")
			}
			if a.Related {
				return engine.Grant{Match: map[string]any{"title": title}}, nil
			}
			return engine.Grant{Inherit: true}, nil
		}
		scoped := setup(t, db, d, &cfg)
		if len(scoped.ExecuteOn(ctx, lookups, lookup, "", key).Errors) == 0 || !denied || lookups.queries.Load() != 1 {
			t.Fatal("composite lookup did not check both columns before SQL")
		}
		rows, _ := json.Marshal(success(t, scoped.ExecuteOn(ctx, counter, "{purchases{id}}", "", nil)))
		if string(rows) != `{"purchases":[{"id":"1"}]}` || counter.queries.Load() != 2 {
			t.Fatalf("composite inheritance %s / %d SQL", rows, counter.queries.Load())
		}
		cfg.Discovery.Exclude = []string{"purchases.sku", "variants.code"}
		e = setup(t, db, d, &cfg)
		if success(t, e.Execute(ctx, `{__type(name:"VariantsPrimaryKey"){name}}`, "", nil))["__type"] != nil {
			t.Fatal("partial key exposed")
		}
		if len(e.ExecuteOn(ctx, counter, `{purchases{variants{title}}}`, "", nil).Errors) == 0 || counter.queries.Load() != 2 {
			t.Fatal("partial join exposed")
		}
	})
}
