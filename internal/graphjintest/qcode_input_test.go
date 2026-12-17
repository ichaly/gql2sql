package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Replay the compiler's basic column rules on a real selection and compare
// each generated key with the committed row, including non-returned columns.
func checkCompilerInputs(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	ctx := t.Context()
	type row = map[string]any
	key := map[string]string{"postgres": "SERIAL PRIMARY KEY", "mysql": "INTEGER PRIMARY KEY AUTO_INCREMENT", "sqlite": "INTEGER PRIMARY KEY"}[d.name]
	for table, fields := range map[string]string{
		"input_products": "name VARCHAR(80),description VARCHAR(80),price INTEGER",
		"input_users":    "email VARCHAR(80),full_name VARCHAR(80),created_at TIMESTAMP NULL",
	} {
		if _, err := db.Exec("CREATE TABLE " + table + "(id " + key + "," + fields + ")"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
	}
	if _, err := db.Exec("INSERT INTO input_products(id,name,price) VALUES(15,'desk',33)"); err != nil {
		t.Fatal(err)
	}
	type onlyID struct{}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, StripTablePrefixes: []string{"input_"}, Resources: []engine.Resource{
		{Table: "input_products", Fields: []string{"id", "name", "price", "description"}, Writable: []string{"name", "description"}},
		{Table: "input_users", Fields: []string{"id", "email", "full_name", "created_at"}, Writable: []string{"email", "full_name"}},
	}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if a.PublicName == "products" && (slices.Contains(a.Reads, "price") || ctx.Value(onlyID{}) == true && slices.Contains(a.Reads, "name")) {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		return engine.Grant{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	checkListResult(t, db, api, "TestCompile1", docs[36], nil, row{"products": []row{{"id": 15, "name": "desk"}}})
	restricted := context.WithValue(ctx, onlyID{}, true)
	checkDenied(t, api, restricted, db, docs[36], nil, 0)
	price, err := schema.explicit(strings.Replace(docs[59], "product(", "products(", 1), row{"id": 15})
	if err != nil {
		t.Fatal(err)
	}
	checkDenied(t, api, restricted, db, price, row{"id": 15}, 0)
	for _, tc := range []struct {
		line                 int
		vars                 row
		table, columns, a, b string
	}{
		{90, row{"data": row{"name": "my_name", "description": "my_desc"}}, "products", "name,description", "my_name", "my_desc"},
		{104, row{"email": "reannagreenholt@orn.com", "full_name": "Flo Barton"}, "users", "email,full_name", "reannagreenholt@orn.com", "Flo Barton"},
	} {
		q, err := schema.explicit(docs[tc.line], tc.vars)
		if err != nil {
			t.Fatal(err)
		}
		if tc.line == 90 {
			r := api.Execute(restricted, q, "", tc.vars)
			if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
				t.Fatal(q, r.Errors, r.Data)
			}
			var count int
			if err := db.QueryRow("SELECT COUNT(*) FROM input_products").Scan(&count); err != nil || count != 1 {
				t.Fatal(err, count)
			}
		}
		r := api.Execute(ctx, q, "", tc.vars)
		if len(r.Errors) != 0 {
			t.Fatal(q, r.Errors)
		}
		var id, count int
		var a, b string
		if err := db.QueryRow("SELECT id,"+tc.columns+",COUNT(*) OVER() FROM input_"+tc.table+" WHERE id<>15").Scan(&id, &a, &b, &count); err != nil || count != 1 || a != tc.a || b != tc.b {
			t.Fatal(id, count, a, b, err)
		}
		item := row{"id": id}
		if tc.line == 90 {
			item["name"] = a
		}
		got, err := json.Marshal(r.Data)
		want, _ := json.Marshal(row{tc.table: []row{item}})
		if v := result(got, err, want); v.status != "matched" {
			t.Fatal(tc.line, v, string(got))
		}
	}
	fragment := strings.NewReplacer("on user {", "on Users {", "created_at", "createdAt", "full_name", "fullName").Replace(docs[474])
	checkListResult(t, db, api, "benchmark fragment", fragment, nil, row{"users": []row{{"id": 1, "fullName": "Flo Barton", "email": "reannagreenholt@orn.com", "createdAt": nil, "__typename": "Users"}}})
	for _, line := range []int{325, 342} {
		if msg := rejectDocument(t, db, api, docs[line]); msg == "" {
			t.Fatal(line)
		}
	}
}
