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

func TestCompilerConflicts(t *testing.T) {
	cases := checkedInventory(t)
	sqlDocs := compilerDocuments(t, cases, "core/internal/psql/conflict_get_test.go", 2)
	compilerDatabases(t, cases, "core/internal/qcode/conflict_get_test.go", 15, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		checkConflictInputs(t, db, d, docs, sqlDocs)
	})
}
func checkConflictInputs(t *testing.T, db *sql.DB, d database, docs, sqlDocs map[int]string) {
	ctx := t.Context()
	type row = map[string]any
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exclude, err := (&engine.Config{}).CatalogTables(ctx, db, d.dialect)
	if err != nil {
		t.Fatal(err)
	}
	key := map[string]string{"postgres": "SERIAL PRIMARY KEY", "mysql": "INTEGER PRIMARY KEY AUTO_INCREMENT", "sqlite": "INTEGER PRIMARY KEY"}[d.name]
	exec("CREATE TABLE infer_users(id " + key + ",email VARCHAR(80) UNIQUE,name VARCHAR(40))")
	defer exec("DROP TABLE infer_users")
	exec("CREATE TABLE infer_memberships(account_id INTEGER NOT NULL,user_id INTEGER NOT NULL,name VARCHAR(40),PRIMARY KEY(account_id,user_id))")
	defer exec("DROP TABLE infer_memberships")
	exec("CREATE TABLE infer_profiles(id INTEGER PRIMARY KEY,user_id INTEGER,FOREIGN KEY(user_id) REFERENCES infer_users(id))")
	defer exec("DROP TABLE infer_profiles")
	var mode string
	cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"infer_"}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if mode == "preset" && a.Action == "create" {
			return engine.Grant{Match: row{"email": "preset@example.com"}}, nil
		}
		if mode == "reader" && a.Action != "create" {
			if slices.Contains(a.Reads, "name") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Match: row{"id": engine.IDSet{}}}, nil
		}
		return engine.Grant{}, nil
	}}
	open := func() *engine.Engine {
		e, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	cfg.Discovery = &engine.Discovery{CompositeReads: true, Exclude: exclude}
	api := open()
	q := func(line int) string { return strings.ReplaceAll(docs[line], "on_conflict", "onConflict") }
	for line, want := range map[int]string{
		76:  "onConflict requires a primary or unique key",
		89:  `Cannot query field "memberships" on type "Mutation".`,
		96:  `Cannot query field "memberships" on type "Mutation".`,
		110: "onConflict requires insert", 111: "onConflict requires insert", 112: "onConflict requires insert",
		113: `Argument "onConflict" has invalid value update.
Expected type "Conflict", found update.`,
		114: `Unknown argument "onConflict" on field "users" of type "Query".`,
	} {
		if msg := rejectDocument(t, db, api, q(line)); msg != want {
			t.Fatal(line, msg)
		}
	}
	verify := func(doc string, want []row, variables ...row) {
		t.Helper()
		var vars row
		if len(variables) > 0 {
			vars = variables[0]
		}
		r := api.Execute(ctx, doc, "", vars)
		got, err := json.Marshal(r.Data)
		expected, _ := json.Marshal(row{"users": want})
		if len(r.Errors) != 0 || result(got, err, expected).status != "matched" {
			t.Fatal(doc, r.Errors, string(got), string(expected))
		}
	}
	const ada = "ada@example.com"
	doc := docs[52] + "onConflict: get) { id email name } }"
	verify(doc, []row{{"id": 1, "name": "Ada", "email": ada}})
	exec("UPDATE infer_users SET name='Stored' WHERE id=1")
	stored := []row{{"id": 1, "name": "Stored", "email": ada}}
	verify(doc, stored)
	rewrite := strings.NewReplacer("on_conflict", "onConflict", "mutation { users(insert: $data", "mutation($data:[UsersInsertRow!]!) { users(insert: $data")
	verify(rewrite.Replace(sqlDocs[28]), stored)
	verify(rewrite.Replace(sqlDocs[112]), stored, row{"data": []row{{"email": ada, "name": "Ada"}}})
	if msg := rejectDocument(t, db, api, strings.Replace(doc, "onConflict", "on_conflict", 1)); !strings.Contains(msg, "on_conflict") {
		t.Fatal(msg)
	}
	verify(q(81), []row{{"id": 1}})
	verify(q(109), []row{{"id": 1}})
	verify(strings.Replace(q(108), "a@example.com", ada, 1), []row{{"id": 1}})
	bulk := strings.Replace(q(108), "]", `, {email:"b@example.com"}]`, 1)
	if msg := rejectDocument(t, db, api, bulk); msg != "onConflict requires one row" {
		t.Fatal(msg)
	}
	mode = "reader"
	r := api.Execute(ctx, q(134), "", nil)
	if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "access denied" {
		t.Fatal(r.Errors, r.Data)
	}
	verify(q(139), []row{})
	cfg.Discovery = nil
	cfg.Resources = []engine.Resource{{Table: "infer_users", Fields: []string{"id", "name", "email"}, Writable: []string{"name"}, Presets: []string{"email"}}}
	api = open()
	mode = ""
	if msg := rejectDocument(t, db, api, q(65)); msg != "missing insert preset" {
		t.Fatal(msg)
	}
	mode = "preset"
	exec("INSERT INTO infer_users VALUES(1000,'preset@example.com','Existing')")
	verify(q(65), []row{{"id": 1000, "email": "preset@example.com"}})
	var count, correct, children int
	if err := db.QueryRow(`SELECT COUNT(*), SUM(CASE WHEN (id=1 AND email='ada@example.com' AND name='Stored') OR (id=1000 AND email='preset@example.com' AND name='Existing') THEN 1 ELSE 0 END),(SELECT COUNT(*) FROM infer_profiles) FROM infer_users`).Scan(&count, &correct, &children); err != nil || count != 2 || correct != 2 || children != 0 {
		t.Fatal(count, correct, children, err)
	}
}
