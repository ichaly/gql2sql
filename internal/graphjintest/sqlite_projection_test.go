package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

// GraphJin checks SQLite SQL spelling. Exercise both documents against real
// data, including an empty relation and a selection with no visible columns.
func TestCompilerSQLiteProjection(t *testing.T) {
	docs := compilerDocuments(t, checkedInventory(t), "core/internal/psql/sqlite_test.go", 2)
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	if _, err := db.Exec(`CREATE TABLE users(id INTEGER PRIMARY KEY);
 CREATE TABLE products(id INTEGER PRIMARY KEY,user_id INTEGER REFERENCES users(id),name TEXT);
 INSERT INTO users VALUES(2),(1);
 INSERT INTO products VALUES(2,1,'tea'),(1,1,'cup');`); err != nil {
		t.Fatal(err)
	}
	cfg := engine.Config{Discovery: &engine.Discovery{TableRelationNames: true}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	api, err := engine.New(ctx, db, sqlite.Dialect{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, tc := range []struct {
		line int
		sql  string
		role string
	}{
		{32, `SELECT json_group_array(json_object('id',CAST(id AS TEXT),'products',json((SELECT json_group_array(json_object('name',name)) FROM (SELECT name FROM products WHERE user_id=u.id ORDER BY id))))) FROM (SELECT id FROM users ORDER BY id) u`, "user"},
		{90, `SELECT json_group_array(json_object()) FROM users`, "user"},
		{90, `SELECT json_group_array(json_object('id',CAST(id AS TEXT))) FROM (SELECT id FROM users ORDER BY id)`, "anon"},
	} {
		vars := map[string]any{}
		doc, err := schema.translate(docs[tc.line], vars, nil, tc.role, nil)
		if err != nil {
			t.Fatal(err)
		}
		var want string
		if err := tx.QueryRow(tc.sql).Scan(&want); err != nil {
			t.Fatal(err)
		}
		trace := &documentTrace{Tx: tx}
		res := api.ExecuteOn(ctx, trace, doc, "", vars)
		raw, err := json.Marshal(res.Data)
		if err != nil || len(res.Errors) != 0 || string(raw) != `{"users":`+want+"}" || len(trace.queries) != 1 {
			t.Fatalf("line %d: %v %v got %s want %s SQL %v", tc.line, err, res.Errors, raw, want, trace.queries)
		}
		for _, q := range trace.queries {
			if strings.Contains(strings.ToUpper(q), "LATERAL") || tc.line == 32 && !strings.Contains(q, "json_group_array") {
				t.Fatal(q)
			}
		}
	}
}
