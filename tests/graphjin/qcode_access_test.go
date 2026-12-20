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

func TestCompilerPredicates(t *testing.T) {
	cases := checkedInventory(t)
	filters := compilerDocuments(t, cases, "core/internal/qcode/where_contract_test.go", 8)
	orders := compilerDocuments(t, cases, "core/internal/qcode/orderby_auth_test.go", 19)
	compilerDatabases(t, cases, "core/internal/qcode/where_auth_test.go", 16, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		ctx := t.Context()
		type row = map[string]any
		for _, table := range []struct{ name, cols, values string }{
			{"users", "full_name VARCHAR(30),email VARCHAR(60)", "(1,'Alice','test@example.com'),(2,'Bob',NULL)"},
			{"products", "user_id INTEGER,name VARCHAR(30),price INTEGER,FOREIGN KEY(user_id) REFERENCES filter_users(id)", "(1,1,'Widget',100),(2,2,'Widget',130),(3,1,'Desk',120)"},
		} {
			name := "filter_" + table.name
			if _, err := db.Exec("CREATE TABLE " + name + "(id INTEGER PRIMARY KEY," + table.cols + ")"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE " + name); err != nil {
					t.Error(err)
				}
			})
			if _, err := db.Exec("INSERT INTO " + name + " VALUES" + table.values); err != nil {
				t.Fatal(err)
			}
		}
		var blocked string
		if !strings.Contains(docs[270], "user_id") {
			t.Fatal(docs[270])
		}
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"filter_"}, Resources: []engine.Resource{
			{Table: "filter_users", Fields: []string{"id", "full_name", "email"}, Writable: []string{"full_name"}},
			{Table: "filter_products", Conditional: []string{"id"}, Fields: []string{"id", "name", "price", "user_id"}, Relations: map[string]string{"users": "user_id"}},
		}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName == blocked || slices.Contains(a.Fields(), blocked) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			if blocked == "user_id" && a.PublicName == "products" {
				return engine.Grant{Match: row{"user_id": 1}}, nil
			}
			return engine.Grant{}, nil
		}}
		api, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		rewrite := strings.NewReplacer("sum_price", "sumPrice", "sum_id", "sumId", "includeIf", "where", "order_by", "orderBy", "full_name", "fullName", "user_id", "userId", "encrypted_password", "encryptedPassword", `id: { gt: { col: "price" } }`, "compare:{id:{gt:price}}", "$data", `{fullName:"Updated"}`)
		deny := func(field, q string) {
			t.Helper()
			blocked = field
			checkDenied(t, api, ctx, db, rewrite.Replace(q), nil, 0)
		}
		for _, line := range []int{24, 60, 61, 202, 249} {
			deny("price", docs[line])
		}
		deny("email", docs[143])
		deny("users", docs[179])
		deny("price", orders[365])
		deny("price", orders[366])
		for _, doc := range []string{docs[228], orders[117]} {
			if msg := rejectDocument(t, db, api, rewrite.Replace(doc)); !strings.Contains(msg, "encryptedPassword") {
				t.Fatal(doc, msg)
			}
		}
		control := compilerRows(t, db)
		for _, tc := range []struct {
			line, count int
			field, q    string
			cols        []string
		}{
			{36, 2, "price", "SELECT id FROM filter_products WHERE name='Widget' ORDER BY id", []string{"id"}},
			{60, 3, "", "SELECT price FROM filter_products ORDER BY id", []string{"price"}},
			{61, 2, "", "SELECT id FROM filter_products WHERE price>100 ORDER BY id", []string{"id"}},
			{155, 2, "email", "SELECT p.id FROM filter_products p JOIN filter_users u ON p.user_id=u.id WHERE u.full_name='Alice' ORDER BY p.id", []string{"id"}},
			{276, 2, "user_id", "SELECT id,name FROM filter_products WHERE user_id=1 ORDER BY id", []string{"id", "name"}},
			{308, 2, "", "SELECT id FROM filter_products WHERE price>100 ORDER BY id", []string{"id"}},
		} {
			blocked = tc.field
			checkListResult(t, db, api, tc.q, rewrite.Replace(docs[tc.line]), nil, row{"products": control(tc.q, tc.count, tc.cols...)})
		}
		deny("user_id", docs[284])
		blocked = ""
		for _, line := range []int{63, 184, 305} {
			q := rewrite.Replace(orders[line])
			field := "sumPrice"
			if line == 184 {
				field = "sumId"
			}
			if msg := rejectDocument(t, db, api, q); !strings.Contains(msg, field) {
				t.Fatal(line, msg)
			}
		}
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		t.Run("comparisons", func(t *testing.T) {
			normalize := strings.NewReplacer("email: null", "email: { eq: null }", "_eq:", "eq:")
			for line := 21; line <= 26; line++ {
				text := "{users(where:" + normalize.Replace(filters[line]) + "){id}}"
				q, err := schema.explicit(text, nil)
				if err != nil || !strings.Contains(q, "isNull") {
					t.Fatal(line, text, q, err)
				}
				condition := "IS NOT NULL"
				if line >= 23 && line <= 25 {
					condition = "IS NULL"
				}
				checkListResult(t, db, api, text, q, nil, row{"users": control("SELECT id FROM filter_users WHERE email "+condition, 1, "id")})
			}
			checkListResult(t, db, api, "literal", filters[60], nil, row{"users": []row{}})
			counter := &queryCounter{Runner: db}
			invalid := func(doc, want string) string {
				t.Helper()
				r := api.ExecuteOn(ctx, counter, doc, "", nil)
				if r.Data != nil || len(r.Errors) != 1 || counter.statements != 0 {
					t.Fatal(doc, r.Data, r.Errors, counter.statements)
				}
				issue := r.Errors[0]
				hint, _ := issue.Extensions["hint"].(string)
				if len(issue.Locations) != 1 || hint != want {
					t.Fatal(doc, issue, issue.Locations, issue.Extensions)
				}
				return issue.Message
			}
			if msg := invalid(filters[44], "Query max of id first, then pass the returned scalar to gte."); msg != `Argument "where" has invalid value {id: {gte: {max: id}}}.
In field "id": In field "gte": Expected type "ID", found {max: id}.` {
				t.Fatal(msg)
			}
			for _, pair := range [][2]string{{"min", "gt"}, {"avg", "lt"}, {"sum", "lte"}, {"count", "eq"}, {"max", "neq"}} {
				agg, op := pair[0], pair[1]
				invalid(`{products(where:{and:[{price:{`+op+`:{`+agg+`:"price"}}}]}){id}}`, "Query "+agg+" of price first, then pass the returned scalar to "+op+".")
			}
			for _, invalidValue := range []string{`{max: id, min: id}`, `{other: id}`, `{max: 3}`, `{max: "a b"}`} {
				invalid(`{users(where:{id:{gte:`+invalidValue+`}}){id}}`, "")
			}
			// A typed scalar comparison requires the value from the first request.
			top := api.Execute(ctx, "{users(orderBy:{id:desc},limit:1){id}}", "", nil)
			got, err := json.Marshal(top.Data)
			want, _ := json.Marshal(row{"users": control("SELECT MAX(id) FROM filter_users", 1, "id")})
			if len(top.Errors) != 0 || result(got, err, want).status != "matched" {
				t.Fatal(top.Errors, string(got))
			}
			maxID := top.Data.(row)["users"].([]any)[0].(row)["id"]
			checkListResult(t, db, api, "bound", `query($bound:ID!){users(where:{id:{gte:$bound}}){id}}`, row{"bound": maxID}, row{"users": control("SELECT id FROM filter_users WHERE id>=(SELECT MAX(id) FROM filter_users)", 1, "id")})
		})
		cursor, err := schema.explicit(strings.Replace(orders[329], "first:", "limit:", 1), row{"cursor": ""})
		if err != nil {
			t.Fatal(err)
		}
		blocked = "id"
		checkListResult(t, db, api, "cursor", cursor, row{"cursor": nil}, row{"products": control("SELECT name FROM filter_products ORDER BY name,id", 3, "name")})
		blocked = ""
		cfg.Resources[1].Groups = []string{"id"}
		cfg.Resources[1].Sums = []string{"price"}
		reports, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		reportSchema, err := discover(ctx, reports)
		if err != nil {
			t.Fatal(err)
		}
		alias, err := reportSchema.explicit(orders[416], nil)
		if err != nil {
			t.Fatal(err)
		}
		checkListResult(t, db, reports, "alias", alias, nil, row{"products": control("SELECT id,SUM(price*2) AS revenue FROM filter_products GROUP BY id ORDER BY revenue DESC", 3, "id", "revenue")})
		blocked = "price"
		checkDenied(t, reports, ctx, db, alias, nil, 0)

		prices := control("SELECT price FROM filter_products WHERE user_id=1 ORDER BY id", 2, "price")
		for _, tc := range []struct {
			doc      string
			products []row
		}{
			{docs[77], prices}, {docs[81], control("SELECT id FROM filter_products WHERE user_id=1 AND price>100", 1, "id")},
			{orders[373], prices}, {orders[377], control("SELECT id FROM filter_products WHERE user_id=1 ORDER BY price DESC", 2, "id")},
		} {
			doc := rewrite.Replace(tc.doc)
			for _, field := range []string{"price", ""} {
				blocked = field
				r := api.Execute(ctx, doc, "", nil)
				name := "Alice"
				if field != "" {
					if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
						t.Fatal(doc, r.Errors, r.Data)
					}
				} else {
					name = "Updated"
					got, err := json.Marshal(r.Data)
					want, _ := json.Marshal(row{"users": []row{{"id": 1, "products": tc.products}}})
					if len(r.Errors) != 0 || result(got, err, want).status != "matched" {
						t.Fatal(doc, r.Errors, string(got), string(want))
					}
				}
				var stored, other string
				if err := db.QueryRow("SELECT a.full_name,b.full_name FROM filter_users a JOIN filter_users b ON b.id=2 WHERE a.id=1").Scan(&stored, &other); err != nil || stored != name || other != "Bob" {
					t.Fatal(doc, stored, other, err)
				}
			}
			if _, err := db.Exec("UPDATE filter_users SET full_name='Alice' WHERE id=1"); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// Independent SQL supplies every list, including the nested update response.
func compilerRows(t *testing.T, db *sql.DB) func(string, int, ...string) []map[string]any {
	type row = map[string]any
	return func(q string, count int, fields ...string) []row {
		t.Helper()
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		want := make([]row, 0, count)
		for rows.Next() {
			r := row{}
			dest := make([]any, len(fields))
			for i, field := range fields {
				if field == "name" || field == "region" || field == "requestedShipDate" {
					dest[i] = new(string)
				} else {
					dest[i] = new(int)
				}
				r[field] = dest[i]
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			want = append(want, r)
		}
		if rows.Err() != nil || len(want) != count {
			t.Fatal(q, rows.Err(), want)
		}
		return want
	}
}

func TestCompilerUnionRole(t *testing.T) {
	cases := checkedInventory(t)
	filters := compilerDocuments(t, cases, "core/internal/qcode/role_union_internal_test.go", 3)
	if filters[14] != `{ price: { gt: 10 } }` || filters[15] != `{ name: { eq: "x" } }` || filters[16] != `{ user_id: { eq: $user_id } }` {
		t.Fatal(filters)
	}
	compilerDatabases(t, cases, "core/internal/qcode/role_union_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		if docs[16] != `{ price: { gt: 50 } }` || docs[21] != `{ name: { like: "a%" } }` {
			t.Fatal(docs)
		}
		if _, err := db.Exec("CREATE TABLE union_products(id INTEGER PRIMARY KEY,name VARCHAR(24),price INTEGER,user_id INTEGER)"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE union_products"); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.Exec("INSERT INTO union_products VALUES (1,'apple',50,7),(2,'pear',51,8),(3,'apricot',80,7),(4,'melon',50,8),(5,NULL,NULL,8),(6,'x',10,8),(7,'low',1,7)"); err != nil {
			t.Fatal(err)
		}
		type fields = map[string]bool
		type branch struct {
			match  map[string]any
			grants []fields
		}
		id, name, price := fields{"id": true}, fields{"name": true}, fields{"price": true}
		money := branch{map[string]any{"price": engine.ReadComparison{Operator: "gt", Value: 50}}, []fields{id, name, price}}
		sales := branch{map[string]any{"name": engine.ReadComparison{Operator: "like", Value: "a%"}}, []fields{id, name}}
		type finance struct{}
		rules := []branch{money, sales}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, StripTablePrefixes: []string{"union_"}, Resources: []engine.Resource{{Table: "union_products", Sums: []string{"price"}, Fields: []string{"id", "name", "price", "user_id"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			active := rules
			if ctx.Value(finance{}) == true {
				active = []branch{money}
			}
			g := engine.Grant{MatchAny: make([]map[string]any, 0, len(active))}
			for _, r := range active {
				if !a.CoversFields(a.Fields(), r.grants...) {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				g.MatchAny = append(g.MatchAny, r.match)
			}
			return g, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		checkListResult(t, db, api, "merged", docs[26], nil, map[string]any{"products": control("SELECT id,name FROM union_products WHERE price>50 OR name LIKE 'a%' ORDER BY id", 3, "id", "name")})
		checkDenied(t, api, t.Context(), db, docs[35], nil, 0)
		for _, tc := range []struct {
			doc, query string
			count      int
			fields     []string
		}{
			{docs[35], "SELECT id,price FROM union_products WHERE price>50 ORDER BY id", 2, []string{"id", "price"}},
			{"{products{sumPrice}}", "SELECT SUM(price) FROM union_products WHERE price>50", 1, []string{"sumPrice"}},
		} {
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(context.WithValue(t.Context(), finance{}, true), c, tc.doc, "", nil)
			got, err := json.Marshal(r.Data)
			want, _ := json.Marshal(map[string]any{"products": control(tc.query, tc.count, tc.fields...)})
			if len(r.Errors) != 0 || result(got, err, want).status != "matched" || c.statements != 1 {
				t.Fatal(r.Errors, string(got), string(want), c.statements)
			}
		}

		// Grants may cover a row together only when their predicate is identical.
		threshold := branch{map[string]any{"price": engine.ReadComparison{Operator: "gt", Value: 10}}, []fields{id, name}}
		named := branch{map[string]any{"name": "x"}, []fields{id, name}}
		owner := branch{map[string]any{"user_id": 7}, []fields{id, name}}
		for _, tc := range []struct {
			branches []branch
			where    string
			count    int
		}{
			{[]branch{threshold}, "price>10", 4},
			{[]branch{threshold, named}, "price>10 OR name='x'", 5},
			{[]branch{owner, named}, "user_id=7 OR name='x'", 4},
			{[]branch{owner, named, threshold}, "user_id=7 OR name='x' OR price>10", 6},
		} {
			rules = tc.branches
			checkListResult(t, db, api, tc.where, docs[26], nil, map[string]any{"products": control("SELECT id,name FROM union_products WHERE "+tc.where+" ORDER BY id", tc.count, "id", "name")})
		}
		rules = []branch{money, named}
		for _, doc := range []string{docs[35], "{products(orderBy:{price:asc}){id}}", "{products(where:{price:{gt:10}}){id}}", "{products{sumPrice}}"} {
			checkDenied(t, api, t.Context(), db, doc, nil, 0)
		}
		rules = []branch{{threshold.match, []fields{id}}, {named.match, []fields{name}}}
		checkDenied(t, api, t.Context(), db, docs[26], nil, 0)
		rules = nil
		checkListResult(t, db, api, "empty", docs[26], nil, map[string]any{"products": []any{}})
	})
}
