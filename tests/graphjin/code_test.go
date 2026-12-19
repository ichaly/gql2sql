package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	"github.com/dosco/graphjin/codesql"
)

// GraphJin tests/codesql_live_test.go. Reuse the actual managed index and
// watcher. Only its explicitly selected public columns cross the SQL boundary.
func TestLiveCodeIndex(t *testing.T) {
	type row = map[string]any
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root, cache := t.TempDir(), t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.go", `package main
func Handler() {}
func LookupUser() {
	query := "SELECT users.email FROM users WHERE users.id = ?"
	_ = query
}
`)
	index, _, err := codesql.OpenManaged(ctx, codesql.Options{Name: "code", Root: root, CacheDir: cache, Watch: true, InferDBRefs: true, RefTargets: []codesql.DBRefTarget{{DatabaseName: "app", SchemaName: "main", TableName: "users", Columns: []string{"id", "email", "display"}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	if paths, err := filepath.Glob(filepath.Join(cache, "code-*.sqlite")); err != nil || len(paths) != 1 || paths[0] != index.CachePath {
		t.Fatal(paths, err)
	}
	api, err := engine.New(ctx, index.DB, sqlite.Dialect{}, engine.Config{
		ReadOnly: true, Refresh: 20 * time.Millisecond,
		Resources: []engine.Resource{{
			Table: "gj_code", Name: "GjCode",
			Fields:     []string{"id", "name", "kind", "symbol_kind", "language", "path", "hash", "table_name", "column_name", "ref_kind", "symbol_id", "column_catalog_item_id"},
			References: map[string]string{"columnInfo": "column_catalog_item_id"},
			Joins:      map[string]engine.Join{"symbol": {Column: "symbol_id", Table: "gj_code"}},
		}},
		Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	const symbol = `($name:String!){gjCode(where:{kind:{eq:"symbol"},name:{eq:$name}},limit:1){name symbolKind language}}`
	checkListResult(t, index.DB, api, "Handler", "query"+symbol, row{"name": "Handler"}, row{"gjCode": []row{{"name": "Handler", "symbolKind": "function", "language": "go"}}})
	const refs = `{gjCode(where:{kind:{eq:"db_reference"},tableName:{eq:"users"},columnName:{eq:"email"}}){tableName columnName kind refKind path symbolId symbol{name}}}`
	var id, name string
	if err := index.DB.QueryRowContext(ctx, `SELECT 'symbol:' || s.id,s.name FROM code_db_refs r JOIN code_symbols s ON r.symbol_id=s.id WHERE r.table_name='users' AND r.column_name='email' AND r.ref_kind='sql_string'`).Scan(&id, &name); err != nil || name != "LookupUser" {
		t.Fatal(id, name, err)
	}
	checkListResult(t, index.DB, api, "column reference", refs, nil, row{"gjCode": []row{{"tableName": "users", "columnName": "email", "kind": "db_reference", "refKind": "sql_string", "path": "main.go", "symbolId": id, "symbol": row{"name": name}}}})
	checkCatalogLinks(t, ctx, api, id)
	for _, q := range []string{`{gjCode{absPath}}`, `mutation{gjCode(id:"symbol:1",delete:true){id}}`} {
		if msg := rejectDocument(t, index.DB, api, q); msg == "" {
			t.Fatal(q)
		}
	}
	stream, err := api.Subscribe(ctx, "subscription"+symbol, "", row{"name": "watchedWorker"})
	if err != nil {
		t.Fatal(err)
	}
	next := func(want string) {
		t.Helper()
		select {
		case r := <-stream:
			if r == nil || len(r.Errors) != 0 {
				t.Fatal(r)
			}
			if b, err := json.Marshal(r.Data); err != nil || string(b) != want {
				t.Fatal(string(b), err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	next(`{"gjCode":[]}`)
	write("worker.ts", "export function watchedWorker() { return 42; }\n")
	next(`{"gjCode":[{"language":"typescript","name":"watchedWorker","symbolKind":"function"}]}`)
	if err := os.Remove(filepath.Join(root, "worker.ts")); err != nil {
		t.Fatal(err)
	}
	next(`{"gjCode":[]}`)
}

// Resolve catalog columns from the application DB, independently of the code index.
func checkCatalogLinks(t *testing.T, ctx context.Context, code *engine.Engine, id string) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, `CREATE TABLE users(id INTEGER PRIMARY KEY,email TEXT,display TEXT);
	CREATE VIEW gj_catalog AS SELECT CAST('column:app:main.users.'||name AS TEXT) AS id,
	CAST('column' AS TEXT) AS kind, CAST('users' AS TEXT) AS table_name, CAST(name AS TEXT) AS column_name, CAST(type AS TEXT) AS storage_type
	FROM pragma_table_info('users')`); err != nil {
		t.Fatal(err)
	}
	type restricted struct{}
	app, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{
		ReadOnly: true,
		Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
			if ctx.Value(restricted{}) != nil {
				return engine.Grant{Match: map[string]any{"column_name": "display"}}, nil
			}
			return engine.Grant{}, nil
		},
		Resources: []engine.Resource{{
			Table: "gj_catalog", Name: "GjCatalog", View: &engine.View{Key: "id"},
			Fields:     []string{"id", "kind", "table_name", "column_name", "storage_type"},
			References: map[string]string{"gjCode": "id"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := gateway.Compose(ctx, gateway.Config{
		Services:  []gateway.Service{{Name: "app", Local: app}, {Name: "code", Local: code}},
		Relations: map[string]string{"app.GjCatalog.gjCode": "code.GjCode.columnCatalogItemId[]", "code.GjCode.columnInfo": "app.GjCatalog.id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	check := gatewayCheck(t, ctx, h)
	const query = `{gjCatalog(where:{kind:{eq:"column"},tableName:{eq:"users"},columnName:{eq:%q}},limit:1){tableName columnName gjCode{kind refKind path symbolId}}}`
	check(fmt.Sprintf(query, "email"), fmt.Sprintf(`{"data":{"gjCatalog":[{"tableName":"users","columnName":"email","gjCode":[{"kind":"db_reference","refKind":"sql_string","path":"main.go","symbolId":%q}]}]}}`, id))
	check(fmt.Sprintf(query, "display"), `{"data":{"gjCatalog":[{"tableName":"users","columnName":"display","gjCode":[]}]}}`)
	check(fmt.Sprintf(query, "missing"), `{"data":{"gjCatalog":[]}}`)
	const reverse = `{gjCode(where:{kind:{eq:"db_reference"},tableName:{eq:"users"},columnName:{eq:"email"}}){columnName columnInfo{tableName columnName storageType}}}`
	var storage string
	if err := db.QueryRowContext(ctx, "SELECT type FROM pragma_table_info('users') WHERE name='email'").Scan(&storage); err != nil || storage != "TEXT" {
		t.Fatal(storage, err)
	}
	visible := fmt.Sprintf(`{"data":{"gjCode":[{"columnName":"email","columnInfo":{"tableName":"users","columnName":"email","storageType":%q}}]}}`, storage)
	const hidden = `{"data":{"gjCode":[{"columnName":"email","columnInfo":null}]}}`
	check(reverse, visible)
	limited := gatewayCheck(t, context.WithValue(ctx, restricted{}, true), h)
	limited(reverse, hidden)
	limited(fmt.Sprintf(query, "email"), `{"data":{"gjCatalog":[]}}`)
	limited(fmt.Sprintf(query, "display"), `{"data":{"gjCatalog":[{"tableName":"users","columnName":"display","gjCode":[]}]}}`)
	check(reverse, visible)
	// A live schema change can orphan an indexed reference before reindexing.
	if _, err := db.ExecContext(ctx, "ALTER TABLE users RENAME COLUMN email TO address"); err != nil {
		t.Fatal(err)
	}
	check(reverse, hidden)
	check(fmt.Sprintf(query, "address"), `{"data":{"gjCatalog":[{"tableName":"users","columnName":"address","gjCode":[]}]}}`)
}
