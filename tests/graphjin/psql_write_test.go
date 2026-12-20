package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestCompilerProductWrites(t *testing.T) {
	cases := checkedInventory(t)
	mutations := compilerDocuments(t, cases, "core/internal/psql/mutate_test.go", 4)
	nulls := compilerDocuments(t, cases, "core/internal/psql/null_literal_dialects_test.go", 2)
	linear := compilerDocuments(t, cases, "core/internal/psql/linear_test.go", 5)
	strict := compilerDocuments(t, cases, "core/internal/qcode/mutate_strict_test.go", 7)
	updates := compilerDocuments(t, cases, "core/internal/psql/update_test.go", 10)
	compilerDatabases(t, cases, "core/internal/psql/insert_test.go", 13, func(t *testing.T, db *sql.DB, d database, inserts map[int]string) {
		checkProductWrites(t, db, d, inserts, updates, strict, linear, nulls, mutations)
	})
}

func checkProductWrites(t *testing.T, db *sql.DB, d database, inserts, updates, strict, linear, nulls, mutations map[int]string) {
	type row = map[string]any
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"pw_"}}
	exclude, err := cfg.CatalogTables(ctx, db, d.dialect)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Discovery = &engine.Discovery{Exclude: exclude, TableRelationNames: true}
	key := map[string]string{"postgres": "SERIAL PRIMARY KEY", "mysql": "INTEGER PRIMARY KEY AUTO_INCREMENT", "sqlite": "INTEGER PRIMARY KEY"}[d.name]
	exec("CREATE TABLE pw_users(id " + key + ",email VARCHAR(80) UNIQUE,full_name VARCHAR(40),created_at TIMESTAMP NULL,updated_at TIMESTAMP NULL)")
	defer exec("DROP TABLE pw_users")
	exec("CREATE TABLE pw_products(id " + key + ",name VARCHAR(40),description VARCHAR(40),price DECIMAL(8,2),created_at TIMESTAMP NULL,updated_at TIMESTAMP NULL,user_id INTEGER,FOREIGN KEY(user_id) REFERENCES pw_users(id))")
	defer exec("DROP TABLE pw_products")
	exec("CREATE TABLE pw_comments(id INTEGER PRIMARY KEY,body VARCHAR(40),parent_id INTEGER,product_id INTEGER,FOREIGN KEY(parent_id) REFERENCES pw_comments(id),FOREIGN KEY(product_id) REFERENCES pw_products(id))")
	defer exec("DROP TABLE pw_comments")
	exec("CREATE TABLE pw_tags(id INTEGER PRIMARY KEY,name VARCHAR(40),product_id INTEGER,FOREIGN KEY(product_id) REFERENCES pw_products(id))")
	defer exec("DROP TABLE pw_tags")
	exec("CREATE TABLE pw_customers(id INTEGER PRIMARY KEY,vip BOOLEAN,user_id INTEGER DEFAULT 5,FOREIGN KEY(user_id) REFERENCES pw_users(id))")
	defer exec("DROP TABLE pw_customers")
	exec("CREATE TABLE pw_purchases(id INTEGER PRIMARY KEY,sale_type VARCHAR(20),quantity INTEGER,due_date TIMESTAMP NULL,customer_id INTEGER,product_id INTEGER,FOREIGN KEY(customer_id) REFERENCES pw_customers(id),FOREIGN KEY(product_id) REFERENCES pw_products(id))")
	defer exec("DROP TABLE pw_purchases")
	var targetEmail string
	var blockEmail bool
	preset := false
	cfg.Policy = func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if blockEmail && a.PublicName == "users" && slices.Contains(a.Filters, "email") {
			return engine.Grant{}, errors.New("email filter blocked")
		}
		if targetEmail != "" && a.PublicName == "users" {
			return engine.Grant{Match: row{"email": targetEmail}}, nil
		}
		if preset && a.PublicName == "products" {
			return engine.Grant{Match: row{"user_id": 5}}, nil
		}
		return engine.Grant{}, nil
	}
	api, err := engine.New(ctx, db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	run := func(src, decl string, vars row, want string) {
		t.Helper()
		doc := strings.Replace(src, "mutation", "mutation"+decl, 1)
		r := api.Execute(ctx, doc, "", vars)
		got, err := json.Marshal(r.Data)
		if len(r.Errors) != 0 || result(got, err, []byte(want)).status != "matched" {
			t.Fatal(doc, r.Errors, string(got), want)
		}
	}
	check := func(q string, n int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pw_"+q).Scan(&got); err != nil || got != n {
			t.Fatal(q, got, n, err)
		}
	}
	run(inserts[9], "($data:[UsersInsertRow!]!)", row{"data": []any{row{"email": "reannagreenholt@orn.com", "fullName": "Flo Barton"}}}, `{"users":[{"id":1}]}`)
	run(strings.ReplaceAll(inserts[23], "full_name:", "fullName:"), "($email1:String!,$email2:String!,$full_name1:String!,$full_name2:String!)", row{"email1": "one@test.com", "full_name1": "John One", "email2": "two@test.com", "full_name2": "John Two"}, `{"users":[{"id":2},{"id":3}]}`)
	check("users", 3)
	check("users WHERE (id=1 AND email='reannagreenholt@orn.com' AND full_name='Flo Barton') OR (id=2 AND email='one@test.com' AND full_name='John One') OR (id=3 AND email='two@test.com' AND full_name='John Two')", 3)
	// Verify persisted SQL NULL separately from the returned primary keys.
	run(strings.Replace(nulls[31], "full_name", "fullName", 1), "", nil, `{"users":[{"id":1}]}`)
	check("users WHERE id=1 AND email='reannagreenholt@orn.com' AND full_name IS NULL", 1)
	run(strings.Replace(nulls[32], "full_name", "fullName", 1), "", nil, `{"users":[{"id":4}]}`)
	check("users", 4)
	check("users WHERE id=4 AND email='a@b.c' AND full_name IS NULL", 1)
	check("users WHERE (id=2 AND email='one@test.com' AND full_name='John One') OR (id=3 AND email='two@test.com' AND full_name='John Two')", 2)
	for doc, want := range map[string]string{
		`mutation{products(id:1,insert:{name:"invalid"}){id}}`:                   "update and delete require a selector, insert and upsert forbid one",
		`mutation{products(id:1,where:{id:{eq:1}},update:{name:"invalid"}){id}}`: "id and where are mutually exclusive",
	} {
		if got := rejectDocument(t, db, api, doc); got != want {
			t.Fatal(got, want)
		}
	}
	exec("INSERT INTO pw_users(id,email,full_name) VALUES(5,'test@test.com','Owner')")
	for _, line := range []int{42, 57} {
		doc := strings.Replace(inserts[line], "id: $id, ", "", 1)
		item := row{"name": "my_name", "description": "my_desc"}
		if line == 42 {
			item["price"] = 6.95
			item["users"] = row{"connect": 5}
		}
		run(doc, "($insert:[ProductsInsertRow!]!)", row{"insert": []any{item}}, map[int]string{42: `{"products":[{"id":1,"name":"my_name"}]}`, 57: `{"products":[{"id":2,"name":"my_name"}]}`}[line])
	}
	check("products WHERE name='my_name' AND description='my_desc' AND ((id=1 AND price=6.95 AND user_id=5) OR (id=2 AND price IS NULL AND user_id IS NULL))", 2)
	preset = true
	run(inserts[72], "($data:[ProductsInsertRow!]!)", row{"data": []any{row{"name": "Tomato", "price": 5.76}}}, `{"products":[{"id":3}]}`)
	check("products WHERE id=3 AND user_id=5 AND name='Tomato' AND price=5.76", 1)
	preset = false
	exec("UPDATE pw_products SET name='before',description=NULL WHERE id=1")
	run(strings.Replace(updates[9], "id: $id, ", "", 1), "($update:ProductsPatch!)", row{"update": row{"name": "my_name", "description": "my_desc"}}, `{"products":[{"id":1,"name":"my_name"}]}`)
	check("products WHERE id=1 AND name='my_name' AND description='my_desc' AND user_id=5 AND price=6.95", 1)
	preset = true
	patch := row{"name": "Apple", "price": 1.25}
	run(updates[24], "($data:ProductsPatch!,$id:ID!)", row{"id": 1, "data": patch}, `{"products":[{"id":1}]}`)
	run(updates[24], "($data:ProductsPatch!,$id:ID!)", row{"id": 2, "data": patch}, `{"products":[]}`)
	preset = false
	exec("INSERT INTO pw_products(id,name) VALUES(4,'before')")
	run(updates[268], "($data1:ProductsPatch!,$data2:ProductsPatch!)", row{"data1": row{"name": "Product A", "price": 1.50}, "data2": row{"name": "Product B", "price": 2.50}}, `{"o516":[{"id":3,"name":"Product A"}],"o517":[{"id":4,"name":"Product B"}]}`)
	check("products", 4)
	check("products WHERE description='my_desc' AND ((id=1 AND name='Apple' AND price=1.25 AND user_id=5) OR (id=2 AND name='my_name' AND user_id IS NULL AND price IS NULL))", 2)
	check("products WHERE description IS NULL AND ((id=3 AND name='Product A' AND price=1.50 AND user_id=5) OR (id=4 AND name='Product B' AND price=2.50 AND user_id IS NULL))", 2)

	exec("INSERT INTO pw_comments(id,body) VALUES(5,'child')")
	for _, tc := range []struct {
		doc, decl string
		vars      row
	}{
		{inserts[302], "($data:[CommentsInsertRow!]!)", row{"data": []any{row{"id": 1002, "body": "hello 2"}}}},
		{updates[242], "($data:CommentsPatch!,$id:ID!)", row{"id": 1002, "data": row{"body": "hello 2"}}},
	} {
		doc := strings.NewReplacer(`comments(find: "children")`, "comments", "$data,", "$data, attach:{comments:{ids:[5]}},", "$data)", "$data, attach:{comments:{ids:[5]}})").Replace(tc.doc)
		run(doc, tc.decl, tc.vars, `{"comments":[{"id":1002,"comments":[{"id":5,"body":"child"}]}]}`)
		check("comments", 2)
		check("comments WHERE (id=5 AND parent_id=1002 AND body='child') OR (id=1002 AND parent_id IS NULL AND body='hello 2')", 2)
		if tc.vars["id"] == nil {
			exec("UPDATE pw_comments SET body='before' WHERE id=1002")
			exec("UPDATE pw_comments SET parent_id=NULL WHERE id=5")
		}
	}
	run(strings.Replace(inserts[251], "product {", "products {", 1), "($data:[CommentsInsertRow!]!)", row{"data": []any{row{"id": 6, "body": "a comment", "products": row{"connect": 1}}}}, `{"comments":[{"id":6,"products":{"id":1,"name":"Apple"}}]}`)
	check("comments WHERE id=6 AND body='a comment' AND product_id=1 AND parent_id IS NULL", 1)

	// Both upstream disconnect examples supply a scalar id, including the one named Array.
	for _, line := range []int{198, 219} {
		exec("UPDATE pw_products SET user_id=5,name='before',price=0 WHERE id=1")
		doc := strings.ReplaceAll(updates[line], "user_id", "userId")
		doc = strings.Replace(doc, "update: $data, id: $id", "where:{id:{eq:$id},userId:{eq:5}}, update:$data", 1)
		vars := row{"id": 1, "data": row{"name": "Apple", "price": 1.25, "users": nil}}
		const decl = "($data:ProductsPatch!,$id:ID!)"
		run(doc, decl, vars, `{"products":[{"id":1,"name":"Apple","userId":null}]}`)
		check("products WHERE id=1 AND user_id IS NULL AND name='Apple' AND price=1.25 AND description='my_desc'", 1)
		exec("UPDATE pw_products SET user_id=3,name='changed' WHERE id=1")
		run(doc, decl, vars, `{"products":[]}`)
		check("products WHERE id=1 AND user_id=3 AND name='changed' AND price=1.25 AND description='my_desc'", 1)
	}
	// Use a fixed UTC clock for the upstream "now" inputs.
	const now = "2026-01-02 03:04:05"
	const stamped = " AND created_at='2026-01-02 03:04:05' AND updated_at='2026-01-02 03:04:05'"
	const userDecl = "($data:[UsersInsertRow!]!)"
	const productDecl = "($data:[ProductsInsertRow!]!)"
	const userResult = `{"users":[{"id":10,"fullName":"The Dude","email":"thedude@rug.com","products":[{"id":11,"name":"Apple","price":1.25}]}]}`
	fields := strings.NewReplacer("full_name", "fullName", "user {", "users {")
	user := row{"id": 10, "email": "thedude@rug.com", "fullName": "The Dude", "createdAt": now, "updatedAt": now}
	product := row{"id": 11, "name": "Apple", "price": 1.25, "createdAt": now, "updatedAt": now}
	verifyPair := func() {
		t.Helper()
		check("users WHERE id=10 AND full_name='The Dude' AND email='thedude@rug.com'"+stamped, 1)
		check("products WHERE id=11 AND user_id=10 AND name='Apple' AND price=1.25"+stamped, 1)
	}
	user["products"] = []any{product}
	run(fields.Replace(inserts[127]), userDecl, row{"data": []any{user}}, userResult)
	verifyPair()
	delete(user, "products")
	exec("DELETE FROM pw_products WHERE id=11")
	exec("DELETE FROM pw_users WHERE id=10")
	product["users"] = row{"insert": user}
	run(fields.Replace(inserts[159]), productDecl, row{"data": []any{product}}, `{"products":[{"id":11,"name":"Apple","users":{"id":10,"fullName":"The Dude","email":"thedude@rug.com"}}]}`)
	verifyPair()
	exec("UPDATE pw_products SET name='old',price=0,created_at=NULL,updated_at=NULL WHERE id=11")
	exec("UPDATE pw_users SET email='before@test.com' WHERE id=10")
	delete(product, "users")
	delete(product, "id")
	doc := strings.Replace(fields.Replace(updates[114]), "id: $id", "id:$id,related:{users:{update:{email:\"thedude@rug.com\"}}}", 1)
	run(doc, "($data:ProductsPatch!,$id:ID!)", row{"id": 11, "data": product}, `{"products":[{"id":11,"name":"Apple","users":{"id":10,"fullName":"The Dude","email":"thedude@rug.com"}}]}`)
	verifyPair()
	exec("UPDATE pw_products SET user_id=NULL WHERE id=11")
	exec("DELETE FROM pw_users WHERE id=10")
	exec("INSERT INTO pw_products(id,name,price,user_id) VALUES(5,'Five',5.25,1),(7,'Seven',7.25,2)")
	attach := func(src string) string {
		return strings.Replace(fields.Replace(src), "users(", "users(attach:{products:{ids:[$child]}},", 1)
	}
	run(attach(inserts[190]), "($data:[UsersInsertRow!]!,$child:ID!)", row{"data": []any{user}, "child": 5}, `{"users":[{"id":10,"fullName":"The Dude","email":"thedude@rug.com","products":[{"id":5,"name":"Five","price":5.25}]}]}`)
	check("products WHERE id=5 AND user_id=10 AND name='Five' AND price=5.25", 1)
	check("users WHERE id=10 AND full_name='The Dude' AND email='thedude@rug.com'"+stamped, 1)
	exec("UPDATE pw_users SET full_name='old',email=NULL,created_at=NULL,updated_at=NULL WHERE id=10")
	delete(user, "id")
	run(strings.Replace(attach(updates[143]), "products {", "products(orderBy:{id:asc}) {", 1), "($data:UsersPatch!,$child:ID!,$id:ID!)", row{"data": user, "child": 7, "id": 10}, `{"users":[{"id":10,"fullName":"The Dude","email":"thedude@rug.com","products":[{"id":5,"name":"Five","price":5.25},{"id":7,"name":"Seven","price":7.25}]}]}`)
	check("products WHERE user_id=10 AND ((id=5 AND name='Five' AND price=5.25) OR (id=7 AND name='Seven' AND price=7.25))", 2)
	check("users WHERE id=10 AND full_name='The Dude' AND email='thedude@rug.com'"+stamped, 1)
	product["id"] = 12
	product["users"] = row{"connect": 5}
	run(fields.Replace(inserts[219]), productDecl, row{"data": []any{product}}, `{"products":[{"id":12,"name":"Apple","tags":[],"users":{"id":5,"fullName":"Owner","email":"test@test.com"}}]}`)
	check("products WHERE id=12 AND user_id=5 AND name='Apple' AND price=1.25"+stamped, 1)
	doc = strings.Replace(fields.Replace(inserts[274]), "$data", `{id:13,name:"Apple",price:1.25,users:{connect:[1,2]}}`, 1)
	if got := rejectDocument(t, db, api, doc); got != `Argument "insert" has invalid value {id: 13, name: "Apple", price: 1.25, users: {connect: [1, 2]}}.
In field "users": In field "connect": Expected type "ID", found [1, 2].` {
		t.Fatal(got)
	}
	check("products", 8)
	purchaseFields := strings.NewReplacer("sale_type", "saleType", "due_date", "dueDate", "customer {", "customers {", "user {", "users {", "product {", "products {", "full_name", "fullName")
	purchase := row{"id": 1, "saleType": "bought", "quantity": 5, "dueDate": now, "customers": row{"insert": row{"id": 1, "vip": true}}, "products": row{"insert": row{"id": 13, "name": "Apple", "price": 1.25}}}
	run(purchaseFields.Replace(inserts[86]), "($data:[PurchasesInsertRow!]!)", row{"data": []any{purchase}}, `{"purchases":[{"saleType":"bought","quantity":5,"dueDate":"2026-01-02T03:04:05Z","customers":{"id":1,"vip":true,"users":{"id":5,"fullName":"Owner"}},"products":{"id":13,"name":"Apple","price":1.25}}]}`)
	verifyPurchase := func() {
		t.Helper()
		check("purchases p JOIN pw_customers c ON c.id=p.customer_id JOIN pw_products x ON x.id=p.product_id WHERE p.id=1 AND p.sale_type='bought' AND p.quantity=5 AND p.due_date='2026-01-02 03:04:05' AND c.id=1 AND c.vip AND c.user_id=5 AND x.id=13 AND x.name='Apple' AND x.price=1.25", 1)
	}
	verifyPurchase()
	exec("UPDATE pw_purchases SET sale_type=NULL,quantity=NULL,due_date=NULL WHERE id=1")
	exec("UPDATE pw_customers SET vip=FALSE WHERE id=1")
	exec("UPDATE pw_products SET name=NULL,price=NULL WHERE id=13")
	doc = strings.Replace(purchaseFields.Replace(updates[39]), "id: $id", `id:$id,related:{customers:{update:{vip:true}},products:{update:{name:"Apple",price:1.25}}}`, 1)
	run(doc, "($data:PurchasesPatch!,$id:ID!)", row{"id": 1, "data": row{"saleType": "bought", "quantity": 5, "dueDate": now}}, `{"purchases":[{"saleType":"bought","quantity":5,"dueDate":"2026-01-02T03:04:05Z","customers":{"id":1,"users":{"fullName":"Owner","email":"test@test.com"}},"products":{"id":13,"name":"Apple","price":1.25}}]}`)
	verifyPurchase()
	// U172 supplies both the target key and an additional email predicate.
	targetEmail = "test@test.com"
	doc = fields.Replace(updates[172])
	const connectDecl = "($data:ProductsPatch!,$product_id:ID!)"
	email := row{"eq": "test@test.com"}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	raw := row{"name": "Apple", "price": 1.25, "users": row{"connect": row{"id": 5, "email": "test@test.com"}}}
	data := schema.inputKeys(raw, "ProductsPatch")
	if !reflect.DeepEqual(data, row{"name": "Apple", "price": 1.25, "users": row{"connect": 5, "expected": row{"email": email}}}) {
		t.Fatal(data)
	}
	for _, bad := range []row{{"connect": row{"id": 5, "missing": "x"}}, {"connect": row{"id": 5, "email": nil}}} {
		if got := schema.inputKeys(bad, "UsersConnect"); !reflect.DeepEqual(got, bad) {
			t.Fatal(got)
		}
	}
	email = data.(row)["users"].(row)["expected"].(row)["email"].(row)
	connectVars := row{"product_id": 2, "data": data}
	run(doc, connectDecl, connectVars, `{"products":[{"id":2,"name":"Apple","users":{"id":5,"fullName":"Owner","email":"test@test.com"}}]}`)
	check("products WHERE id=2 AND name='Apple' AND price=1.25 AND user_id=5", 1)
	// Vary only U172's selector. The SQL foreign key must change without a supplied target id.
	exec("UPDATE pw_products SET user_id=NULL WHERE id=2")
	raw["users"] = row{"connect": row{"email": "test@test.com"}}
	byEmail := schema.inputKeys(raw, "ProductsPatch")
	if !reflect.DeepEqual(byEmail, row{"name": "Apple", "price": 1.25, "users": row{"where": row{"email": email}}}) {
		t.Fatal(byEmail)
	}
	run(doc, connectDecl, row{"product_id": 2, "data": byEmail}, `{"products":[{"id":2,"name":"Apple","users":{"id":5,"fullName":"Owner","email":"test@test.com"}}]}`)
	check("products WHERE id=2 AND name='Apple' AND price=1.25 AND user_id=5", 1)
	connectVars["product_id"] = 4
	targetEmail = "one@test.com"
	reject := func(want string) {
		t.Helper()
		r := api.Execute(ctx, strings.Replace(doc, "mutation", "mutation"+connectDecl, 1), "", connectVars)
		if len(r.Errors) != 1 || r.Errors[0].Message != want || r.Data != nil {
			t.Fatal(r.Errors, r.Data)
		}
		check("products WHERE id=4 AND name='Product B' AND price=2.50 AND user_id IS NULL", 1)
	}
	reject("relation target unavailable")
	targetEmail = ""
	email["eq"] = "one@test.com"
	reject("relation target unavailable")
	email["eq"] = "test@test.com"
	blockEmail = true
	reject("access denied")
	blockEmail = false
	t.Run("selectors", func(t *testing.T) {
		tx := emptyProductTables(t, db)
		if _, err := tx.Exec("INSERT INTO pw_products(id,name,price) VALUES(2,'keep',9),(3,'A',10),(4,'B',20)"); err != nil {
			t.Fatal(err)
		}
		input := row{"id": 1, "name": "my_name", "description": "my_desc"}
		vars := row{"upsert": input}
		typed := func(line int) string {
			return strings.Replace(mutations[line], "mutation", "mutation($upsert:ProductsUpsertRow!)", 1)
		}
		check := func(doc string, variables row, want string) {
			t.Helper()
			r := api.ExecuteOn(t.Context(), tx, doc, "", variables)
			got, err := json.Marshal(r.Data)
			if len(r.Errors) != 0 || result(got, err, []byte(want)).status != "matched" {
				t.Fatal(doc, r.Errors, string(got), want)
			}
		}
		for _, line := range []int{9, 24} {
			c := &queryCounter{Runner: tx}
			r := api.ExecuteOn(t.Context(), c, typed(line), "", vars)
			if len(r.Errors) != 1 || r.Errors[0].Message != "update and delete require a selector, insert and upsert forbid one" || r.Data != nil || c.statements != 0 {
				t.Fatal(line, r.Errors, r.Data, c.statements)
			}
		}
		upsert := strings.Replace(typed(9), ", where: { id: { eq: 1} }", "", 1)
		for _, name := range []string{"my_name", "changed"} {
			input["name"] = name
			check(upsert, vars, `{"products":[{"id":1,"name":"`+name+`"}]}`)
			var saved, desc string
			if err := tx.QueryRow("SELECT name,description FROM pw_products WHERE id=1").Scan(&saved, &desc); err != nil || saved != name || desc != "my_desc" {
				t.Fatal(saved, desc, err)
			}
		}
		check(mutations[54], nil, `{"products":[{"id":1,"name":"changed"}]}`)
		check(mutations[115], nil, `{"d1":[{"id":3,"name":"A"}],"d2":[{"id":4,"name":"B"}]}`)
		var n, kept int
		if err := tx.QueryRow("SELECT COUNT(*),SUM(CASE WHEN id=2 AND name='keep' AND price=9 THEN 1 ELSE 0 END) FROM pw_products").Scan(&n, &kept); err != nil || n != 1 || kept != 1 {
			t.Fatal(n, kept, err)
		}
	})
	t.Run("strict", func(t *testing.T) {
		checkStrictWrites(t, db, api, strict)
	})
	t.Run("linear", func(t *testing.T) {
		checkLinearWrites(t, db, api, linear)
	})
	verifyPurchase()
}

func emptyProductTables(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	ctx := t.Context()
	// The test context is canceled before Cleanup. Let Cleanup own the
	// rollback so database/sql cannot discard SQLite's in-memory connection.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
	})
	for _, table := range []string{"purchases", "customers", "comments", "products", "users"} {
		if table == "comments" {
			if _, err := tx.ExecContext(ctx, "UPDATE pw_comments SET parent_id=NULL"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM pw_"+table); err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

// Check generated foreign keys and readback, not dialect-specific temporary tables.
func checkLinearWrites(t *testing.T, db *sql.DB, api *engine.Engine, docs map[int]string) {
	type row = map[string]any
	tx := emptyProductTables(t, db)
	if _, err := tx.Exec("INSERT INTO pw_products(id,name) VALUES(3,'first'),(4,'second'),(87,'a'),(88,'b')"); err != nil {
		t.Fatal(err)
	}
	check := func(line int, decl string, vars row, expected string) {
		t.Helper()
		doc := strings.Replace(strings.ReplaceAll(docs[line], "full_name", "fullName"), "mutation", "mutation"+decl, 1)
		r := api.ExecuteOn(t.Context(), tx, doc, "", vars)
		got, err := json.Marshal(r.Data)
		if line == 40 || line == 119 {
			predicate := "u.full_name='John Doe' AND u.email='john@example.com' AND p.name='Product A' AND p.price=10"
			if line == 119 {
				predicate = "u.full_name='Jane Doe' AND u.email IS NULL AND p.name='B' AND p.price IS NULL"
			}
			var id int
			if e := tx.QueryRow("SELECT u.id FROM pw_users u JOIN pw_products p ON p.user_id=u.id WHERE " + predicate).Scan(&id); e != nil || id < 1 {
				t.Fatal(line, e, id, r.Errors)
			}
			expected = fmt.Sprintf(expected, id)
		}
		if len(r.Errors) != 0 || result(got, err, []byte(expected)).status != "matched" {
			t.Fatal(line, doc, r.Errors, string(got), expected)
		}
	}
	check(287, "", nil, `{"d1":[{"id":3}],"d2":[{"id":4}]}`)
	// Check before a later insert can legitimately reuse a deleted key.
	var remaining int
	if err := tx.QueryRow("SELECT COUNT(*) FROM pw_products WHERE id IN (3,4)").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal(err, remaining)
	}
	check(266, "($d1:ProductsPatch!,$d2:ProductsPatch!)", row{"d1": row{"name": "Multi Alias Product 87"}, "d2": row{"name": "Multi Alias Product 88"}}, `{"p1":[{"id":87,"name":"Multi Alias Product 87"}],"p2":[{"id":88,"name":"Multi Alias Product 88"}]}`)
	check(40, "", nil, `{"users":[{"id":%d,"fullName":"John Doe","products":[{"name":"Product A"}]}]}`)
	check(119, "", nil, `{"users":[{"id":%d}]}`)
	check(186, "($data:[ProductsInsertRow!]!)", row{"data": []row{{"id": 2001, "name": "Product 2001", "description": "Desc", "price": 10.5}}}, `{"products":[{"id":2001,"name":"Product 2001"}]}`)
	for q, n := range map[string]int{
		"users": 2, "products": 5,
		"products WHERE (id=87 AND name='Multi Alias Product 87') OR (id=88 AND name='Multi Alias Product 88')":    2,
		"products WHERE id=2001 AND name='Product 2001' AND description='Desc' AND price=10.5 AND user_id IS NULL": 1,
	} {
		var count int
		if err := tx.QueryRow("SELECT COUNT(*) FROM pw_" + q).Scan(&count); err != nil || count != n {
			t.Fatal(q, count, n, err)
		}
	}
}

func checkStrictWrites(t *testing.T, db *sql.DB, api *engine.Engine, docs map[int]string) {
	type row = map[string]any
	ctx := t.Context()
	tx := emptyProductTables(t, db)
	if _, err := tx.ExecContext(ctx, "INSERT INTO pw_users(id,full_name) VALUES(4,'Fourth')"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		line int
		key  string
		vars row
	}{
		{39, "zzz_missing", nil}, {45, "pricee", nil}, {52, "zzz_missing", row{"data": []any{row{"id": 1, "name": "a", "zzz_missing": "x"}}}}, {78, "wormhole", nil},
	} {
		doc := strings.Replace(docs[tc.line], "$data: json", "$data: [ProductsInsertRow!]!", 1)
		c := &queryCounter{Runner: tx}
		r := api.ExecuteOn(ctx, c, doc, "", tc.vars)
		if len(r.Errors) != 1 || r.Data != nil || c.statements != 0 || !strings.Contains(r.Errors[0].Message, `In field "`+tc.key+`": Unknown field.`) {
			t.Fatal(tc.line, r.Errors, r.Data, c.statements)
		}
	}
	for _, tc := range []struct {
		line           int
		from, to, root string
		id             int
	}{
		{58, "", "", "products", 1},
		{68, `{ id: 1002, body: "hi", comments: { find: "children", id: 1003, body: "child" } }`, `[{id:1002,body:"hi",parentId:null},{id:1003,body:"child",parentId:1002}],orderBy:{id:asc}`, "comments", 1002},
		{73, "user: { connect: { id: 4 } }", "users: { connect: 4 }", "products", 2},
	} {
		doc := strings.Replace(docs[tc.line], tc.from, tc.to, 1)
		r := api.ExecuteOn(ctx, tx, doc, "", nil)
		data, err := json.Marshal(r.Data)
		rows := []row{{"id": tc.id}}
		if tc.line == 68 {
			rows = append(rows, row{"id": 1003})
		}
		want, _ := json.Marshal(row{tc.root: rows})
		if len(r.Errors) != 0 || result(data, err, want).status != "matched" {
			t.Fatal(tc.line, r.Errors, string(data))
		}
	}
	for _, q := range []string{
		"SELECT COUNT(*) FROM pw_products WHERE (id=1 AND name='a' AND price=10 AND user_id IS NULL) OR (id=2 AND name='b' AND price=5 AND user_id=4)",
		"SELECT COUNT(*) FROM pw_comments WHERE (id=1002 AND body='hi' AND parent_id IS NULL) OR (id=1003 AND body='child' AND parent_id=1002)",
		"SELECT COUNT(*) FROM pw_products", "SELECT COUNT(*) FROM pw_comments",
	} {
		var n int
		if err := tx.QueryRowContext(ctx, q).Scan(&n); err != nil || n != 2 {
			t.Fatal(q, n, err)
		}
	}
}
