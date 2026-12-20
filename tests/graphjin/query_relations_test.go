package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	gql "github.com/gql-go/graphql"
)

// Keep the product owner, customer account and comment author distinct.
// Repeated comments must not duplicate a product in an existence filter.
func checkQueryRelations(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	exec := func(t *testing.T, q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []struct{ name, columns, values string }{
		{"users", "email VARCHAR(60),full_name VARCHAR(20),avatar VARCHAR(20)", "(1,'http','Ada','a'),(2,'.com','Bo',NULL),(3,'test@test.com','Cy','c'),(4,NULL,'Di',NULL)"},
		{"customers", "user_id INTEGER,vip INTEGER,FOREIGN KEY(user_id) REFERENCES path_users(id)", "(1,1,1),(2,2,3),(3,1,2)"},
		{"products", "user_id INTEGER,customer_id INTEGER,name VARCHAR(20),price INTEGER,FOREIGN KEY(user_id) REFERENCES path_users(id),FOREIGN KEY(customer_id) REFERENCES path_customers(id)", "(1,2,1,'alpha',11),(2,1,2,'beta',2),(3,NULL,3,'gamma',NULL),(4,2,3,'delta',14)"},
		{"comments", "product_id INTEGER,user_id INTEGER,FOREIGN KEY(product_id) REFERENCES path_products(id),FOREIGN KEY(user_id) REFERENCES path_users(id)", "(1,1,3),(2,1,3),(3,2,1),(4,3,3),(5,4,NULL)"},
		{"tags", "name VARCHAR(20)", "(1,'red'),(2,'blue'),(3,'gray')"},
		{"links", "product_id INTEGER NOT NULL,customer_id INTEGER NOT NULL,UNIQUE(product_id,customer_id),FOREIGN KEY(product_id) REFERENCES path_products(id),FOREIGN KEY(customer_id) REFERENCES path_customers(id)", "(1,1,2),(2,1,1),(3,2,1)"},
		{"notifications", "kind VARCHAR(20),item_id INTEGER", "(1,'product',1),(2,'user',1),(3,'user',99)"},
		{"thread", "parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES path_thread(id)", "(6,NULL),(1,6),(2,1),(3,6)"},
	} {
		name := "path_" + table.name
		exec(t, "CREATE TABLE "+name+"(id INTEGER PRIMARY KEY,"+table.columns+")")
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + name); err != nil {
				t.Error(err)
			}
		})
		exec(t, "INSERT INTO "+name+" VALUES"+table.values)
	}
	storage, first, second := "VARCHAR(200)", "'[2,1,2]'", "'[1]'"
	if _, pg := d.(postgres.Dialect); pg {
		storage, first, second = "INTEGER[]", "ARRAY[2,1,2]", "ARRAY[1]"
	}
	exec(t, "ALTER TABLE path_products ADD COLUMN tag_ids "+storage)
	exec(t, "ALTER TABLE path_products ADD COLUMN tag_count JSON")
	exec(t, `UPDATE path_products SET tag_ids=`+first+`,tag_count='[{"tag_id":2,"count":3},{"tag_id":99,"count":1}]' WHERE id=1`)
	exec(t, `UPDATE path_products SET tag_ids=`+second+`,tag_count='[]' WHERE id=2`)
	type row = map[string]any
	namesOnly := []row{{"id": 1, "name": "alpha"}, {"id": 2, "name": "beta"}, {"id": 3, "name": "gamma"}, {"id": 4, "name": "delta"}}
	open := func(t *testing.T, cfg engine.Config) (*engine.Engine, clientSchema) {
		t.Helper()
		cfg.NumericScalars = true
		cfg.StripTablePrefixes = []string{"path_"}
		api, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		return api, schema
	}

	docs := map[string]string{}

	for _, op := range cases.samples {
		if op.path == "core/internal/psql/query_test.go" {
			docs[op.function] = op.query
		}
	}
	names := strings.NewReplacer("on user {", "on Users {", "full_name", "fullName", "on product {", "on Products {", "on users {", "on Users {", "on products {", "on Products {")
	if len(docs) != 47 {
		t.Fatal(len(docs))
	}
	const parsePath = "core/internal/graph/parse_test.go"
	docs["parseRange"] = strings.Replace(cases.documentAt(t, parsePath, 7, 18), "AND:", "and:", 1)
	// Three qcode fixtures are byte-identical copies. Bind each pair to
	// one data assertion without granting a pass to the upstream replay.
	for i := 1; i <= 8; i++ {
		path := fmt.Sprintf("core/corpus/%d", i)
		doc := cases.documentAt(t, path, 1, 1)
		if i <= 3 && doc != cases.documentAt(t, fmt.Sprintf("core/internal/qcode/corpus/%03d.gql", i), 1, 1) {
			t.Fatal("corpus pair diverged", path)
		}
		docs[path] = doc
	}
	bind := func(t *testing.T, api *engine.Engine, schema clientSchema, expected int) (func(string, row) string, func(string, row, row) string) {
		seen := map[string]bool{}
		t.Cleanup(func() {
			if len(seen) != expected {
				t.Errorf("checked %d of %d documents: %v", len(seen), expected, seen)
			}
		})
		translate := func(fn string, vars row) string {
			t.Helper()
			original := docs[fn]
			seen[fn] = true
			if original == "" {
				t.Fatal(fn)
			}
			// GraphJin resolves table names implicitly. This schema has one
			// published name per link and uses the actual introspected type.
			switch fn {
			case "core/corpus/5":
				// With an additional predicate, both keys belong in where.
				original = strings.Replace(original, "product(id: $PRODUCT_ID, where: {", "products(where: { id: {eq: $PRODUCT_ID},", 1)
			case "core/corpus/6":
				original = strings.Replace(original, "product(", "products(", 1)
			case "withNestedWhere":
				original = strings.Replace(original, "users:", "commenter:", 1)
			case "oneToManyReverse":
				original = strings.Replace(original, "users {", "user {", 1)
			}
			original = names.Replace(original)
			doc, err := schema.translate(original, vars, pageBridge{}, "", nil)
			if err != nil {
				t.Fatal(fn, err)
			}
			return doc
		}
		check := func(fn string, vars row, want row) string {
			t.Helper()
			doc := translate(fn, vars)
			checkListResult(t, db, api, fn, doc, vars, want)
			return doc
		}
		return translate, check
	}
	t.Run("direct", func(t *testing.T) {
		deny := ""
		api, schema := open(t, engine.Config{Refresh: time.Second, Resources: []engine.Resource{
			{Table: "path_users", Groups: []string{"email"}, Fields: []string{"id", "email", "full_name", "avatar"}},
			{Table: "path_customers", Fields: []string{"id", "user_id", "vip"}, Relations: map[string]string{"user": "user_id"}},
			{Table: "path_products", Search: engine.Search{CrossField: true, Columns: []string{"name"}}, Groups: []string{"id", "name", "price"}, Sums: []string{"price"}, Fields: []string{"id", "user_id", "customer_id", "name", "price"}, Relations: map[string]string{"user": "user_id", "customer": "customer_id"}},
			{Table: "path_comments", Fields: []string{"id", "user_id", "product_id"}, Relations: map[string]string{"commenter": "user_id", "product": "product_id"}},
		}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if deny == "anonymous" && a.PublicName == "users" {
				return engine.Grant{MatchAny: []map[string]any{}}, nil
			}
			if a.PublicName == deny || deny == "stats" && a.Action == "stats" || deny == "price" && slices.Contains(a.Fields(), "price") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{}, nil
		}})
		t.Run("TestMockDB", func(t *testing.T) {
			// Execute the upstream projection against deterministic rows, including empty child lists.
			doc := names.Replace(cases.original(t, "TestMockDB").query)
			doc = strings.NewReplacer("users {", "users(orderBy:{id:asc}) {", "products {", "products(orderBy:{id:asc}) {").Replace(doc)
			checkListResult(t, db, api, "TestMockDB", doc, nil, row{"users": []row{
				{"id": 1, "fullName": "Ada", "email": "http", "products": []row{{"name": "beta", "price": 2}}},
				{"id": 2, "fullName": "Bo", "email": ".com", "products": []row{{"name": "alpha", "price": 11}, {"name": "delta", "price": 14}}},
				{"id": 3, "fullName": "Cy", "email": "test@test.com", "products": []row{}},
				{"id": 4, "fullName": "Di", "email": nil, "products": []row{}},
			}})
		})
		translate, check := bind(t, api, schema, 43)
		// Independent relational controls. Scalar inputs stay numeric on all
		// dialects and a missing single-valued edge must be JSON null.
		products := func(query string, project func(*sql.Rows) row) row {
			t.Helper()
			records, err := db.QueryContext(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer records.Close()
			products := []row{}
			for records.Next() {
				products = append(products, project(records))
			}
			if records.Err() != nil {
				t.Fatal(records.Err())
			}
			return row{"products": products}
		}
		owners := func(suffix string) row {
			return products("SELECT p.id,u.id FROM path_products p LEFT JOIN path_users u ON p.user_id=u.id "+suffix, func(records *sql.Rows) row {
				var id int
				var owner *int
				if err := records.Scan(&id, &owner); err != nil {
					t.Fatal(err)
				}
				r := row{"id": id, "user": nil}
				if owner != nil {
					r["user"] = row{"id": *owner}
				}
				return r
			})
		}
		check("simpleQuery", nil, owners("ORDER BY p.id"))
		ordered := owners("JOIN path_customers c ON c.id=p.customer_id JOIN path_users a ON a.id=c.user_id WHERE a.email='http' AND a.email<>'.com' ORDER BY c.vip DESC,p.id")
		doc := check("withNestedOrderBy", nil, ordered)
		deny = "customers"
		checkDenied(t, api, ctx, db, doc, nil, 0)
		deny = ""
		ids := func(q string) row {
			return products(q, func(records *sql.Rows) row {
				var id int
				if err := records.Scan(&id); err != nil {
					t.Fatal(err)
				}
				return row{"id": id}
			})
		}
		via := ids("SELECT DISTINCT c.product_id FROM path_comments c JOIN path_users a ON a.id=c.user_id WHERE a.email='test@test.com' ORDER BY c.product_id")
		doc = check("withNestedWhere", row{"email": "test@test.com"}, via)
		deny = "users"
		checkDenied(t, api, ctx, db, doc, row{"email": "test@test.com"}, 0)
		deny = ""
		check("withNestedWhere", row{"email": "unknown"}, row{"products": []row{}})
		check("withVariableLimit", row{"limit": 100}, ids("SELECT id FROM path_products ORDER BY id LIMIT 100"))
		check("withWhereIn", row{"list": []any{1, 2, 3}}, ids("SELECT id FROM path_products WHERE id IN(1,2,3) ORDER BY id"))
		check("withAlternateName", nil, row{"comments": []row{
			{"id": 1, "commenter": row{"email": "test@test.com"}},
			{"id": 2, "commenter": row{"email": "test@test.com"}},
			{"id": 3, "commenter": row{"email": "http"}},
			{"id": 4, "commenter": row{"email": "test@test.com"}},
			{"id": 5, "commenter": nil}}})
		check("withWhereOnRelations", nil, row{"users": []row{{"id": 1, "email": "http"}, {"id": 3, "email": "test@test.com"}, {"id": 4, "email": nil}}})
		check("oneToMany", nil, row{"users": []row{
			{"email": "http", "products": []row{{"name": "beta", "price": 2}}},
			{"email": ".com", "products": []row{{"name": "alpha", "price": 11},
				{"name": "delta", "price": 14}}},
			{"email": "test@test.com", "products": []row{}},
			{"email": nil, "products": []row{}}}})
		check("oneToManyReverse", nil, row{"products": []row{
			{"name": "alpha", "price": 11, "user": row{"email": ".com"}},
			{"name": "beta", "price": 2, "user": row{"email": "http"}},
			{"name": "gamma", "price": nil, "user": nil},
			{"name": "delta", "price": 14, "user": row{"email": ".com"}}}})
		users := row{"users": []row{
			{"id": 1, "email": "http", "fullName": "Ada", "avatar": "a"},
			{"id": 2, "email": ".com", "fullName": "Bo", "avatar": nil},
			{"id": 3, "email": "test@test.com", "fullName": "Cy", "avatar": "c"},
			{"id": 4, "email": nil, "fullName": "Di", "avatar": nil}}}
		for _, fn := range []string{"withFragment1", "withFragment2", "withFragment3", "withFragment4"} {
			check(fn, nil, users)
		}

		for _, fn := range []string{"withWhereAndList", "withWhereIsNull", "withWhereMultiOr", "core/corpus/2", "core/corpus/3", "core/corpus/4"} {
			condition := "id IS NOT NULL AND price>10"
			if fn == "withWhereMultiOr" || fn == "core/corpus/2" {
				condition = "id IS NOT NULL OR price>10 OR price<20"
			}
			want := products("SELECT id,name,price FROM path_products WHERE "+condition+" ORDER BY id", func(records *sql.Rows) row {
				var id int
				var name string
				var price *int
				if err := records.Scan(&id, &name, &price); err != nil {
					t.Fatal(err)
				}
				return row{"id": id, "name": name, "price": price}
			})
			check(fn, nil, want)
		}
		check("aggFunctionWithFilter", nil, row{"products": []row{}})
		check("aggFunction", nil, row{"products": []row{
			{"name": "alpha", "count_price": 1}, {"name": "beta", "count_price": 1},
			{"name": "delta", "count_price": 1}, {"name": "gamma", "count_price": 0},
		}})
		for fn, rule := range map[string]string{"aggFunctionBlockedByCol": "price", "aggFunctionDisabled": "stats", "blockedFunctions": "stats"} {
			deny = rule
			checkDenied(t, api, ctx, db, translate(fn, nil), nil, 0)
		}
		deny = ""
		for _, tc := range []struct {
			fn   string
			vars row
		}{
			{"queryWithVariables", row{"PRODUCT_ID": 1, "PRODUCT_PRICE": 11}},
			{"blockedQuery", row{"id": 4}},
		} {
			q := translate(tc.fn, tc.vars)
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, counter, q, "", tc.vars)
			if len(r.Errors) != 1 || r.Errors[0].Message != "id cannot be combined with other arguments" || r.Data != nil || counter.statements != 0 {
				t.Fatal(q, r.Errors, r.Data, counter.statements)
			}
		}
		deny = "users"
		checkDenied(t, api, ctx, db, "{users(where:{id:{gt:3}}){id fullName email}}", nil, 0)
		deny = ""

		// The caller cannot turn an anonymous root into an authenticated
		// association by supplying the upstream user variable.
		deny = "anonymous"
		hidden := []row{}
		for _, r := range namesOnly {
			hidden = append(hidden, row{"id": r["id"], "name": r["name"], "user": nil})
		}
		check("nullForAuthRequiredInAnon", row{"user_id": 2}, row{"products": hidden})
		deny = ""
		check("withSkipAndIncludeDirectives", row{"test": true}, row{"products": namesOnly})
		check("withSkipAndIncludeDirectives", row{"test": false}, row{"users": []row{{"id": 1}, {"id": 2}, {"id": 3}}})
		for _, id := range []int{2, 99} {
			want, people := []row{}, []row{}
			if id == 2 {
				want = namesOnly[1:2]
				people = []row{{"id": 2, "email": ".com"}}
			}
			vars := row{"id": id}
			check("fetchByID", vars, row{"products": want})
			live, cancel := context.WithTimeout(ctx, 5*time.Second)
			got, err := (fixture{db, api, schema}).target(live, translate("subscription", vars), vars, true)
			cancel()
			expected, _ := json.Marshal(row{"users": people})
			if v := result(got, err, expected); v.status != "matched" {
				t.Fatal(v, string(got), err)
			}
		}

		for fn, want := range map[string]row{
			"multiRootSameTable": {"q1": namesOnly[2:3], "q2": namesOnly[3:]},
			"multiRoot": {
				"products": []row{
					{"id": 1, "name": "alpha", "customer": row{"vip": 1}},
					{"id": 2, "name": "beta", "customer": row{"vip": 3}},
					{"id": 3, "name": "gamma", "customer": row{"vip": 2}},
					{"id": 4, "name": "delta", "customer": row{"vip": 2}}},
				"users":     []row{{"id": 1, "email": "http"}, {"id": 2, "email": ".com"}, {"id": 3, "email": "test@test.com"}, {"id": 4, "email": nil}},
				"customers": []row{{"id": 1}, {"id": 2}, {"id": 3}},
			},
		} {
			check(fn, nil, want)
		}
		check("searchQuery", row{"query": "alp"}, row{"products": namesOnly[:1]})
		check("searchQuery", row{"query": "absent"}, row{"products": []row{}})
		productNames := func(suffix string) row {
			return products("SELECT id,name FROM path_products "+suffix, func(records *sql.Rows) row {
				var id int
				var name string
				if err := records.Scan(&id, &name); err != nil {
					t.Fatal(err)
				}
				return row{"id": id, "name": name}
			})
		}
		orderedNames := productNames("ORDER BY price DESC,id")
		check("warehouseColumnProjection", nil, orderedNames)
		// Upstream uses a sibling cursor. Check every row token before
		// resuming from each successive position, including the null price.
		vars := row{"cursor": ""}
		page := translate("withCursor", vars)
		counter := &queryCounter{Runner: db}
		bad := api.ExecuteOn(ctx, counter, page, "", row{"cursor": "0,1"})
		if len(bad.Errors) != 1 || bad.Errors[0].Message != "a raw cursor requires ascending primary-key order without offset" || bad.Data != nil || counter.statements != 0 {
			t.Fatal(page, bad, counter.statements)
		}
		expected := orderedNames["products"].([]row)
		for i := range expected {
			r := api.ExecuteOn(ctx, counter, page, "", vars)
			if len(r.Errors) != 0 || counter.statements != i+1 {
				t.Fatal(page, r.Errors, counter.statements)
			}
			rows := r.Data.(row)["products"].([]any)
			if len(rows) != len(expected)-i {
				t.Fatal(rows)
			}
			for j, v := range rows {
				item := v.(row)
				if len(item) != 2 || item["name"] != expected[i+j]["name"] || item[bridgeCursor] == nil || item[bridgeCursor] == "" {
					t.Fatal(expected, item)
				}
			}
			vars["cursor"] = rows[0].(row)[bridgeCursor]
		}
		checkListResult(t, db, api, "withCursor", page, vars, row{"products": []row{}})
		// Use boundary values and a duplicate price to discriminate
		// per-price selection from ordinary sorting.
		defer exec(t, "DELETE FROM path_products WHERE id>=15")
		exec(t, "INSERT INTO path_products(id,name,price) VALUES (15,'Imperial Tea',10),(16,'Imperial Pen',12)")
		for _, price := range []int{10, 12} {
			check("core/corpus/5", row{"PRODUCT_ID": 15, "PRODUCT_PRICE": price}, productNames(fmt.Sprintf("WHERE id=15 AND price=%d", price)))
		}
		check("core/corpus/6", nil, productNames("WHERE id=15"))
		check("core/corpus/7", nil, productNames("WHERE name LIKE '%Imperial%' ORDER BY id"))
		exec(t, "DELETE FROM path_products WHERE id=15")
		check("core/corpus/6", nil, row{"products": []row{}})
		deny = "products"
		checkDenied(t, api, ctx, db, translate("core/corpus/7", nil), nil, 0)
		deny = ""
		exec(t, "INSERT INTO path_products(id,user_id,name,price) VALUES (19,1,'before',99),(20,1,'start',23),(21,2,'tie',23),(27,2,'end',24),(28,1,'after',98)")
		for _, fn := range []string{"withComplexArgs", "core/corpus/1", "parseRange"} {
			check(fn, nil, row{"products": []row{{"id": 27, "name": "end", "price": 24}, {"id": 20, "name": "start", "price": 23}}})
		}
		for _, fn := range []string{"(package)", "core/corpus/8"} {
			check(fn, nil, row{"products": []row{
				{"id": 27, "name": "end", "price": 24, "user": row{"fullName": "Bo", "picture": nil}},
				{"id": 20, "name": "start", "price": 23, "user": row{"fullName": "Ada", "picture": "a"}},
				{"id": 21, "name": "tie", "price": 23, "user": row{"fullName": "Bo", "picture": nil}},
			}})
		}
	})
	t.Run("fragment_typename", func(t *testing.T) {
		// This parser fixture selects a separate first and last name, unlike the webshop seed.
		exec(t, "CREATE TABLE path_people(id INTEGER PRIMARY KEY,email VARCHAR(40),first_name VARCHAR(20),last_name VARCHAR(20),created_at INTEGER)")
		defer exec(t, "DROP TABLE path_people")
		exec(t, "INSERT INTO path_people VALUES(7,'a@example.invalid','Ada','Li',100)")
		api, _ := open(t, engine.Config{Resources: []engine.Resource{{Table: "path_people", Name: "Users", PublicName: "users", Fields: []string{"id", "email", "first_name", "last_name", "created_at"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		doc := strings.NewReplacer("on user {", "on Users {", "first_name", "firstName", "last_name", "lastName", "created_at", "createdAt").Replace(cases.documentAt(t, parsePath, 28, 31))
		checkListResult(t, db, api, parsePath, doc, nil, row{"users": []row{{"id": 7, "email": "a@example.invalid", "firstName": "Ada", "lastName": "Li", "createdAt": 100, "__typename": "Users"}}})
	})
	t.Run("collections", func(t *testing.T) {
		// The upstream many-to-many pair uses a junction, not the direct
		// customer link. Publish only this path in the second schema.
		api, schema := open(t, engine.Config{
			StripTablePrefixes: []string{"path_"},
			Resources: []engine.Resource{
				{Table: "path_users", Fields: []string{"id", "email", "full_name"}},
				{Table: "path_customers", Fields: []string{"id", "user_id"}, Relations: map[string]string{"user": "user_id"}},
				{Table: "path_products", Fields: []string{"id", "name", "price", "tag_ids", "tag_count"},
					Arrays:   map[string]engine.Array{"tag_ids": {Type: gql.Int, Table: "path_tags"}},
					JSONRows: map[string]engine.JSONRows{"tag_count": {Fields: map[string]engine.JSONKey{"tag_id": {Type: gql.Int}, "count": {Type: gql.Int}}, Joins: map[string]engine.Join{"tags": {Table: "path_tags", Column: "tag_id"}}}}},
				{Table: "path_tags", Fields: []string{"id", "name"}},
				{Table: "path_thread", PublicName: "comments", Fields: []string{"id", "parent_id"}, Relations: map[string]string{"parent": "parent_id"}},
				{Table: "path_notifications", Fields: []string{"id", "kind", "item_id"}, Polymorphic: map[string]engine.Polymorphic{"subject": {Kind: "kind", ID: "item_id", Targets: map[string]string{"product": "path_products", "user": "path_users"}}}},
			},
			Many:   []engine.Many{{Table: "path_links", From: engine.End{Table: "path_products", Column: "product_id"}, To: engine.End{Table: "path_customers", Column: "customer_id"}}},
			Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		})
		_, check := bind(t, api, schema, 7)
		ada := row{"email": "http", "fullName": "Ada"}
		bo := row{"email": ".com", "fullName": "Bo"}
		check("manyToMany", nil, row{"products": []row{
			{"name": "alpha", "customers": []row{{"user": ada}, {"user": bo}}},
			{"name": "beta", "customers": []row{{"user": ada}}},
			{"name": "gamma", "customers": []row{}}, {"name": "delta", "customers": []row{}},
		}})
		check("manyToManyReverse", nil, row{"customers": []row{
			{"user": ada, "products": []row{{"name": "alpha"}, {"name": "beta"}}},
			{"user": bo, "products": []row{{"name": "alpha"}}},
			{"user": ada, "products": []row{}},
		}})
		check("recursiveTableParents", row{"id": 2}, row{"reply": []row{{"id": 2, "comments": []row{{"id": 1}, {"id": 6}}}}})
		check("recursiveTableChildren", row{"id": 6}, row{"comments": []row{{"id": 6, "replies": []row{{"id": 1}, {"id": 2}, {"id": 3}}}}})
		check("withPolymorphicUnion", nil, row{"notifications": []row{
			{"id": 1, "subject": row{"id": 1, "name": "alpha"}},
			{"id": 2, "subject": row{"id": 1, "email": "http"}},
			{"id": 3, "subject": nil},
		}})
		check("oneToManyArray", nil, row{"products": []row{
			{"name": "alpha", "price": 11, "tags": []row{{"id": 1, "name": "red"}, {"id": 2, "name": "blue"}}},
			{"name": "beta", "price": 2, "tags": []row{{"id": 1, "name": "red"}}},
			{"name": "gamma", "price": nil, "tags": []row{}}, {"name": "delta", "price": 14, "tags": []row{}},
		}, "tags": []row{
			{"name": "red", "products": []row{{"name": "alpha"}, {"name": "beta"}}},
			{"name": "blue", "products": []row{{"name": "alpha"}}},
			{"name": "gray", "products": []row{}},
		}})
		check("jsonColumnAsTable", nil, row{"products": []row{
			{"id": 1, "name": "alpha", "tag_count": []row{{"count": 3, "tags": row{"name": "blue"}}, {"count": 1, "tags": nil}}},
			{"id": 2, "name": "beta", "tag_count": []row{}}, {"id": 3, "name": "gamma", "tag_count": []row{}}, {"id": 4, "name": "delta", "tag_count": []row{}},
		}})
	})
	t.Run("scope", func(t *testing.T) {
		exec(t, "ALTER TABLE path_products ADD COLUMN created_at TIMESTAMP NULL")
		exec(t, "UPDATE path_products SET created_at='2026-01-03 12:00:00' WHERE id=1")
		// Me is a read-only resource scoped by the host. Do not publish
		// an unrestricted users root alongside it.
		var principal int
		api, schema := open(t, engine.Config{
			Analytics: true, Resources: []engine.Resource{
				{Table: "path_users", PublicName: "me", Fields: []string{"id", "email"}, Operations: []string{"list"}, PartitionKey: engine.NoPartition},
				{Table: "path_products", PublicName: "products", Fields: []string{"id", "name", "created_at"}, Operations: []string{"list"}, PartitionKey: "created_at"},
			},
			Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				if a.PublicName == "me" {
					if principal == 0 {
						return engine.Grant{}, engine.ErrFieldDenied
					}
					return engine.Grant{Match: row{"id": principal}}, nil
				}
				return engine.Grant{}, nil
			},
		})
		translate, _ := bind(t, api, schema, 2)
		me := translate("syntheticTables", nil)
		checkDenied(t, api, ctx, db, me, row{"user_id": 2}, 0)
		for id, email := range map[int]string{1: "http", 2: ".com"} {
			principal = id
			checkListResult(t, db, api, "syntheticTables", me, row{"user_id": 3}, row{"me": []row{{"email": email}}})
		}
		if msg := rejectDocument(t, db, api, translate("partitionFilterInSQL", nil)); msg != "products requires a partition filter on createdAt (created_at)" {
			t.Fatal(msg)
		}
		checkListResult(t, db, api, "partitionFilterInSQL", `{products(where:{createdAt:{gte:"2026-01-01T00:00:00Z"}}){id name}}`, nil, row{"products": namesOnly[:1]})
	})
}
