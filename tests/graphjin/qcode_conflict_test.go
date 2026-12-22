package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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
	var staged, committed []string
	cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
		for _, table := range []string{"infer_users", "infer_profiles"} {
			if err := s.OnWrite(table, "Report inserted keys.", engine.WriteHooks{AfterInsert: func(ctx context.Context, _ engine.Runner, ids []any) error {
				event := table + fmt.Sprint(ids)
				staged = append(staged, event)
				return engine.AfterCommit(ctx, func() { committed = append(committed, event) })
			}}); err != nil {
				return err
			}
		}
		return nil
	}}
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
	if !slices.Equal(staged, []string{"infer_users[1]"}) || !slices.Equal(committed, staged) {
		t.Fatal(staged, committed)
	}
	cfg.Extensions = nil
	cfg.Discovery = nil
	cfg.Resources = []engine.Resource{{Table: "infer_users", Fields: []string{"id", "name", "email"}, Writable: []string{"name"}, Presets: []string{"email"}}}
	published := api
	api = open()
	mode = ""
	if msg := rejectDocument(t, db, api, q(65)); msg != "missing insert preset" {
		t.Fatal(msg)
	}
	mode = "preset"
	exec("INSERT INTO infer_users VALUES(1000,'preset@example.com','Existing')")
	verify(q(65), []row{{"id": 1000, "email": "preset@example.com"}})
	checkState := func(t *testing.T, added int) {
		t.Helper()
		original := "Stored"
		if added == 1 {
			original = "one"
		}
		const query = `SELECT COUNT(*), SUM(CASE WHEN
			(id=1 AND email='ada@example.com' AND name='%s') OR
			(id=1000 AND email='preset@example.com' AND name='Existing') OR
			(id=700 AND email IS NULL AND name='two') THEN 1 ELSE 0 END),
			(SELECT COUNT(*) FROM infer_profiles),
			(SELECT COUNT(*) FROM infer_profiles WHERE id=701 AND user_id=700) FROM infer_users`
		var count, correct, children, linked int
		if err := db.QueryRowContext(ctx, fmt.Sprintf(query, original)).Scan(&count, &correct, &children, &linked); err != nil || count != 2+added || correct != count || children != added || linked != added {
			t.Fatal(count, correct, children, linked, err)
		}
	}
	checkState(t, 0)
	t.Run("nested_changes", func(t *testing.T) {
		mode = ""
		staged, committed = nil, nil
		const create = `created:users(insert:{id:700,name:"fresh",profiles:[{id:701}]},onConflict:get){id name profiles{id}}`
		const batch = `mutation($old:String!){` + create + `
			edited:users(changes:[
				{id:1,expected:{name:{eq:"Stored"}},patch:{name:"one"}},
				{id:700,expected:{name:{eq:$old}},patch:{name:"two"}}
			],orderBy:{id:desc}){id name}}`
		keys := []string{"infer_profiles[701]", "infer_users[700]"}
		failed := published.Execute(ctx, batch, "", row{"old": "stale"})
		if failed.Data != nil || len(failed.Errors) != 1 || failed.Errors[0].Message != "change target unavailable" || len(failed.Errors[0].Path) != 1 || failed.Errors[0].Path[0] != "edited" || failed.Errors[0].Extensions["inputPath"] != nil {
			t.Fatal(failed.Data, failed.Errors)
		}
		if !slices.Equal(staged, keys) || len(committed) != 0 {
			t.Fatal(staged, committed)
		}
		checkState(t, 0)
		staged = nil
		child := []row{{"id": 701}}
		for _, tc := range []struct {
			doc        string
			vars, want row
		}{
			{batch, row{"old": "fresh"}, row{"created": []row{{"id": 700, "name": "fresh", "profiles": child}}, "edited": []row{{"id": 700, "name": "two"}, {"id": 1, "name": "one"}}}},
			{"mutation{" + create + "}", nil, row{"created": []row{{"id": 700, "name": "two", "profiles": child}}}},
		} {
			r := published.Execute(ctx, tc.doc, "", tc.vars)
			got, err := json.Marshal(r.Data)
			want, _ := json.Marshal(tc.want)
			if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" || !slices.Equal(staged, keys) || !slices.Equal(committed, keys) {
				t.Fatal(r.Errors, v, string(got), staged, committed)
			}
			checkState(t, 1)
		}
	})
}
