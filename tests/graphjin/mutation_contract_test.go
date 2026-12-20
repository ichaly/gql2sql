package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Keep compatibility spellings out of the public schema. Test the original
// documents separately from their project equivalents on the same rows.
func TestCompilerWrites(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/qcode/hasura_mutation_test.go", 15, checkCompilerWrites)
}

func checkCompilerWrites(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE qcode_products(id INTEGER NOT NULL PRIMARY KEY,name VARCHAR(20) NOT NULL)")
	defer exec("DROP TABLE qcode_products")
	exec("INSERT INTO qcode_products VALUES(1,'old'),(3,'other')")
	var cause error
	api, err := engine.New(ctx, db, d.dialect, engine.Config{
		Resources:      []engine.Resource{{Table: "qcode_products", PublicName: "products", Fields: []string{"id", "name"}, Writable: []string{"name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}}},
		NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		OnError: func(_ context.Context, err error) { cause = err },
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := func(want string) {
		t.Helper()
		r, err := db.QueryContext(ctx, "SELECT id,name FROM qcode_products ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var got []string
		for r.Next() {
			var id int
			var name string
			if err := r.Scan(&id, &name); err != nil {
				t.Fatal(err)
			}
			got = append(got, fmt.Sprintf("%d=%s", id, name))
		}
		if r.Err() != nil || strings.Join(got, ",") != want {
			t.Fatal(got, want, r.Err())
		}
	}
	reject := func(doc, msg string) {
		t.Helper()
		c := &queryCounter{Runner: db}
		cause = nil
		r := api.ExecuteOn(ctx, c, doc, "", nil)
		if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != msg || c.statements != 0 {
			t.Errorf("%s: %v %v %v SQL=%d", doc, r.Data, r.Errors, cause, c.statements)
		}
		rows("1=old,3=other")
	}
	unknown := func(name string) string {
		msg := fmt.Sprintf(`Cannot query field %q on type "Mutation".`, name)
		if strings.HasSuffix(name, "_products") || name == "product" {
			msg += ` Did you mean "products"?`
		}
		return msg
	}
	for line, q := range docs {
		if line == 122 {
			continue
		}
		_, body, _ := strings.Cut(q, "{")
		root, _, _ := strings.Cut(strings.TrimSpace(body), "(")
		reject(q, unknown(root))
	}
	for _, arg := range []string{"objects", "object"} {
		reject("mutation{insert_products("+arg+`:{id:1,name:"a"}){returning{id}}}`, unknown("insert_products"))
	}
	for _, tc := range []struct {
		line       int
		field, msg string
	}{
		{138, `products(insert:{id:1,name:"a"},onConflict:{constraint:products_pkey})`, `Argument "onConflict" has invalid value {constraint: products_pkey}.
Expected type "Conflict", found {constraint: products_pkey}.`},
		{142, `products(id:1,_inc:{price:1})`, `Unknown argument "_inc" on field "products" of type "Mutation".`},
		{146, `products(pk_columns:{id:1},update:{name:"a"})`, `Unknown argument "pk_columns" on field "products" of type "Mutation".`},
		{150, `products(id:1,where:{id:{eq:1}},update:{name:"a"})`, "id and where are mutually exclusive"},
		{154, `products(where:{nope:{eq:1}},update:{name:"a"})`, `Argument "where" has invalid value {nope: {eq: 1}}.
In field "nope": Unknown field.`},
		{158, `products(insert:{id:1,name:"a"},update:{name:"a"})`, "choose exactly one mutation operation"},
		{162, `products(where:{id:{eq:1}})`, "choose exactly one mutation operation"},
		{166, `widgets(id:1,update:{name:"a"})`, unknown("widgets")},
		{176, `products(insert:[{id:1,name:"a"}],where:{id:{eq:1}})`, "update and delete require a selector, insert and upsert forbid one"},
		{182, `product(id:3,update:{name:"a"})`, unknown("product")},
	} {
		if docs[tc.line] == "" {
			t.Fatal(tc.line)
		}
		reject("mutation{"+tc.field+"{id}}", tc.msg)
	}
	for _, tc := range []struct {
		line             int
		doc, want, after string
	}{
		{25, `mutation{products(where:{id:{eq:1}},update:{name:"a"}){id name}}`, `[{"id":1,"name":"a"}]`, "1=a,3=other"},
		{53, `mutation{products(insert:[{id:1,name:"a"}]){id}}`, `[{"id":1}]`, "1=a,3=other"},
		{72, `mutation{products(id:3,update:{name:"a"}){id name}}`, `[{"id":3,"name":"a"}]`, "1=old,3=a"},
		{72, `mutation{products(id:2,update:{name:"a"}){id name}}`, `[]`, "1=old,3=other"},
		{25, `mutation{products(where:{id:{in:[1,3]}},update:{name:"a"},orderBy:{id:desc}){id name}}`, `[{"id":3,"name":"a"},{"id":1,"name":"a"}]`, "1=a,3=a"},
		{92, `mutation{products(where:{id:{eq:1}},delete:true){id}}`, `[{"id":1}]`, "3=other"},
		{107, `mutation{products(where:{id:{eq:1}},update:{name:"a"}){id}}`, `[{"id":1}]`, "1=a,3=other"},
		{122, docs[122], `[{"id":1}]`, "1=a,3=other"},
	} {
		if tc.line != 53 && docs[tc.line] == "" {
			t.Fatal(tc.line)
		}
		exec("DELETE FROM qcode_products WHERE id=1")
		exec("UPDATE qcode_products SET name='other' WHERE id=3")
		if tc.line != 53 {
			exec("INSERT INTO qcode_products VALUES(1,'old')")
		}
		r := api.Execute(ctx, tc.doc, "", nil)
		got, err := json.Marshal(r.Data)
		if err != nil || len(r.Errors) != 0 || string(got) != `{"products":`+tc.want+"}" {
			t.Fatalf("line %d: %s %v %v %v", tc.line, got, err, r.Errors, cause)
		}
		rows(tc.after)
	}
}
