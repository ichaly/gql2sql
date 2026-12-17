package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
)

// One line may contain both a document and its expected projection.
func (my inventory) documentAt(t *testing.T, path string, line, column int) string {
	t.Helper()
	for _, op := range my.samples {
		if op.path == path && op.line == line && op.column == column && op.query != "" {
			return op.query
		}
	}
	t.Fatalf("missing document at %s:%d:%d", path, line, column)
	return ""
}

func compilerDocuments(t *testing.T, cases inventory, source string, count int) map[int]string {
	t.Helper()
	docs := map[int]string{}
	for _, op := range cases.samples {
		if op.path == source {
			if _, exists := docs[op.line]; exists {
				t.Fatalf("%s contains multiple samples on one line, select by column", op.location())
			}
			docs[op.line] = op.query
		}
	}
	if len(docs) != count {
		t.Fatal(source, len(docs))
	}
	return docs
}

func compilerDatabases(t *testing.T, cases inventory, source string, count int, check func(*testing.T, *sql.DB, database, map[int]string)) {
	t.Helper()
	docs := compilerDocuments(t, cases, source, count)
	for _, d := range replayDatabases {
		t.Run(d.name, func(t *testing.T) {
			dsn := os.Getenv("GRAPHJIN_TEST_" + strings.ToUpper(d.name))
			if d.name == "sqlite" {
				dsn = ":memory:"
			}
			if dsn == "" {
				t.Skip("requires disposable upstream database")
			}
			db, err := sql.Open(d.driver, dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			db.SetMaxOpenConns(1)
			check(t, db, d, docs)
		})
	}
}

func TestCompilerQCode(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/qcode/qcode_test.go", 47, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		t.Run("foreign_keys", func(t *testing.T) { checkForeignKeys(t, db, d, docs) })
		t.Run("inputs", func(t *testing.T) { checkCompilerInputs(t, db, d, docs) })
		t.Run("reporting", func(t *testing.T) { checkCompilerReporting(t, db, d, docs) })
	})
}

func checkForeignKeys(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	ctx := t.Context()
	type row = map[string]any
	// Exclude unrelated tables from the upstream seed before stripping prefixes.
	cfg := engine.Config{Refresh: 20 * time.Millisecond, NumericScalars: true, StripTablePrefixes: []string{"fk_"}}
	exclude, err := cfg.CatalogTables(ctx, db, d.dialect)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Discovery = &engine.Discovery{TableRelationNames: true, Exclude: exclude}
	cfg.Many = []engine.Many{{Table: "fk_graph_edge", From: engine.End{Table: "fk_graph_node", Column: "src_node", Field: "dstNode"}, To: engine.End{Table: "fk_graph_node", Column: "dst_node", Field: "srcNode"}}}
	type denied struct{}
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if ctx.Value(denied{}) == a.PublicName {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		return engine.Grant{}, nil
	}
	for _, tc := range []struct{ table, columns, values string }{
		{"users", "id INTEGER PRIMARY KEY,email VARCHAR(60)", "(5,'test@test.com'),(6,'other'),(7,NULL)"},
		{"customers", "id INTEGER PRIMARY KEY,user_id INTEGER,FOREIGN KEY(user_id) REFERENCES fk_users(id)", "(5,6),(6,5)"},
		{"products", "id INTEGER PRIMARY KEY,name VARCHAR(30),user_id INTEGER,FOREIGN KEY(user_id) REFERENCES fk_users(id)", "(10,'desk',6),(15,'chair',5)"},
		{"purchases", "id INTEGER PRIMARY KEY,customer_id INTEGER,product_id INTEGER,quantity INTEGER,sale_type VARCHAR(20),FOREIGN KEY(customer_id) REFERENCES fk_customers(id),FOREIGN KEY(product_id) REFERENCES fk_products(id)", "(1,5,15,4,'store'),(2,6,10,3,'web'),(3,5,10,2,'sale')"},
		{"organization", "org_key INTEGER PRIMARY KEY,name VARCHAR(30)", "(11,'West'),(12,'East')"},
		{"employees", "id INTEGER PRIMARY KEY,org_key INTEGER,FOREIGN KEY(org_key) REFERENCES fk_organization(org_key)", "(1,12),(2,NULL),(3,11)"},
		{"graph_node", "id VARCHAR(10) PRIMARY KEY", "('a'),('b'),('c')"},
		{"graph_edge", "id INTEGER PRIMARY KEY,src_node VARCHAR(10) NOT NULL,dst_node VARCHAR(10) NOT NULL,FOREIGN KEY(src_node) REFERENCES fk_graph_node(id),FOREIGN KEY(dst_node) REFERENCES fk_graph_node(id)", "(1,'b','a'),(2,'a','c'),(3,'a','b')"},
	} {
		name := "fk_" + tc.table
		if _, err := db.Exec("CREATE TABLE " + name + "(" + tc.columns + ")"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + name); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.Exec("INSERT INTO " + name + " VALUES" + tc.values); err != nil {
			t.Fatal(err)
		}
	}
	api, err := engine.New(ctx, db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	// A forbidden target must not participate when only its scalar FK is used.
	t.Run("filter", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, tc := range []struct {
			line                                       int
			table, field, control, forbidden, required string
		}{
			{135, "purchases", "quantity", "SELECT id,quantity FROM fk_purchases WHERE customer_id=5 ORDER BY id", "customers", ""},
			{153, "purchases", "sale_type", "SELECT id,sale_type FROM fk_purchases WHERE product_id=10 ORDER BY id", "products", ""},
			{173, "products", "name", "SELECT p.id,p.name FROM fk_products p JOIN fk_users u ON p.user_id=u.id WHERE u.email='test@test.com' ORDER BY p.id", "", "users"},
			{194, "purchases", "quantity", "SELECT p.id,p.quantity FROM fk_purchases p JOIN fk_customers c ON p.customer_id=c.id WHERE c.user_id=5 ORDER BY p.id", "users", "customers"},
		} {
			q, err := schema.explicit(docs[tc.line], nil)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := tx.QueryContext(ctx, tc.control)
			if err != nil {
				t.Fatal(err)
			}
			var expected []row
			for rows.Next() {
				var id, n int
				var text string
				var dest any = &text
				if tc.field == "quantity" {
					dest = &n
				}
				if err := rows.Scan(&id, dest); err != nil {
					t.Fatal(err)
				}
				expected = append(expected, row{"id": id, tc.field: dest})
			}
			if rows.Err() != nil || len(expected) == 0 {
				t.Fatal(rows.Err(), tc.line)
			}
			trace := &documentTrace{Tx: tx}
			r := api.ExecuteOn(context.WithValue(ctx, denied{}, tc.forbidden), trace, q, "", nil)
			got, err := json.Marshal(r.Data)
			want, _ := json.Marshal(row{tc.table: expected})
			if v := result(got, err, want); v.status != "matched" || len(r.Errors) != 0 || len(trace.queries) != 1 {
				t.Fatal(tc.line, q, r.Errors, v, string(got))
			}
			statement := trace.queries[0]
			if tc.forbidden != "" && strings.Contains(statement, "fk_"+tc.forbidden) {
				t.Fatal(tc.line, statement)
			}
			if tc.required != "" {
				if !strings.Contains(statement, "fk_"+tc.required) {
					t.Fatal(tc.line, statement)
				}
				checkDenied(t, api, context.WithValue(ctx, denied{}, tc.required), tx, q, nil, 0)
			}
		}
	})
	t.Run("links", func(t *testing.T) {
		rewrite := strings.NewReplacer("org_key", "orgKey", "graph_node", "graphNode", "src_node", "srcNode", "dst_node", "dstNode")
		checkListResult(t, db, api, "org_key", rewrite.Replace(docs[259]), nil, row{"employees": []row{
			{"orgKey": 12, "organization": row{"name": "East"}}, {"orgKey": nil, "organization": nil}, {"orgKey": 11, "organization": row{"name": "West"}},
		}})
		if msg := rejectDocument(t, db, api, rewrite.Replace(docs[272])); !strings.Contains(msg, "orgKey") {
			t.Fatal(msg)
		}
		a, b, c := row{"id": "a"}, row{"id": "b"}, row{"id": "c"}
		checkListResult(t, db, api, "graph_node", rewrite.Replace(docs[301]), nil, row{"graphNode": []row{
			{"id": "a", "srcNode": []row{b}, "dstNode": []row{b, c}},
			{"id": "b", "srcNode": []row{a}, "dstNode": []row{a}},
			{"id": "c", "srcNode": []row{a}, "dstNode": []row{}},
		}})
		checkListResult(t, db, api, "graph_edge", "{graphEdge{srcNode dstNode srcNodeRef{id} dstNodeRef{id}}}", nil, row{"graphEdge": []row{
			{"srcNode": "b", "dstNode": "a", "srcNodeRef": b, "dstNodeRef": a},
			{"srcNode": "a", "dstNode": "c", "srcNodeRef": a, "dstNodeRef": c},
			{"srcNode": "a", "dstNode": "b", "srcNodeRef": a, "dstNodeRef": b},
		}})
	})

	t.Run("where", func(t *testing.T) {
		variable := func(root string, line int) string {
			field, ok := findField(schema[root].Fields, "users")
			arg, found := findField(field.Args, "where")
			if !ok || !found || arg.Type.base() != "UsersWhere" {
				t.Fatal(root, arg)
			}
			return strings.Replace(docs[line], "UsersWhereInput", arg.Type.String(), 1)
		}
		q, live := variable("Query", 210), variable("Subscription", 228)
		vars := row{"where": row{"email": row{"eq": "other"}}}
		checkListResult(t, db, api, "where", q, vars, row{"users": []row{{"id": 6}}})
		checkDenied(t, api, context.WithValue(ctx, denied{}, "users"), db, q, vars, 0)
		for _, tc := range []struct {
			where row
			msg   string
		}{
			{row{"email": row{"eq": "other"}, "unknown": true}, `In field "unknown": Unknown field.`},
			{row{"id": row{"eq": true}}, "invalid scalar value in $where"},
		} {
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, counter, q, "", row{"where": tc.where})
			if len(r.Errors) != 1 || !strings.HasSuffix(r.Errors[0].Message, tc.msg) || r.Data != nil || counter.statements != 0 {
				t.Fatal(r.Errors, r.Data, counter.statements)
			}
		}
		watch, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		stream, err := api.Subscribe(watch, live, "", vars)
		if err != nil {
			t.Fatal(err)
		}
		// Subscription arguments are captured by value, including nested objects.
		vars["where"].(row)["email"].(row)["eq"] = "test@test.com"
		for _, frame := range []struct{ want, change string }{
			{`{"users":[{"id":6}]}`, "UPDATE fk_users SET email=NULL WHERE id=6"},
			{`{"users":[]}`, "UPDATE fk_users SET email='other' WHERE id=7"},
			{`{"users":[{"id":7}]}`, ""},
		} {
			select {
			case r := <-stream:
				if r == nil || len(r.Errors) != 0 {
					t.Fatal(r)
				}
				got, err := json.Marshal(r.Data)
				if err != nil || string(got) != frame.want {
					t.Fatal(string(got), err)
				}
			case <-watch.Done():
				t.Fatal(watch.Err(), frame.want)
			}
			if frame.change == "" {
				break
			}
			if _, err := db.ExecContext(watch, frame.change); err != nil {
				t.Fatal(err)
			}
		}
	})
}
