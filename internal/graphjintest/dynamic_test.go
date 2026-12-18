package graphjintest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/console"
)

// The dynamic call on line 41 replays both static literals. Inspect the
// committed values after every mutation, including the row not being changed.
func TestCompilerNullLiteral(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/null_literal_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		if _, err := db.Exec("CREATE TABLE gj_notes(id INTEGER PRIMARY KEY,body TEXT,score INTEGER)"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE gj_notes")
		if _, err := db.Exec("INSERT INTO gj_notes VALUES(1,'kept',3)"); err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "gj_notes", PublicName: "notes", Fields: []string{"id", "body", "score"}, Writable: []string{"body", "score"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct{ line, id, count int }{{38, 1, 1}, {39, 2, 2}, {51, 1, 2}} {
			q := docs[step.line]
			r := api.Execute(t.Context(), q, "", nil)
			raw, err := json.Marshal(r.Data)
			if err != nil || len(r.Errors) != 0 || string(raw) != fmt.Sprintf(`{"notes":[{"id":%d}]}`, step.id) {
				t.Fatal(q, string(raw), err, r.Errors)
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM gj_notes").Scan(&n); err != nil || n != step.count {
				t.Fatal(q, n, err)
			}
			for id := 1; id <= n; id++ {
				var body sql.NullString
				var score sql.NullInt64
				var want sql.NullString
				if step.line == 51 && id == 1 {
					want = sql.NullString{String: "null", Valid: true}
				}
				if err := db.QueryRow("SELECT body,score FROM gj_notes WHERE id="+d.dialect.Bind(1), id).Scan(&body, &score); err != nil || body != want || score.Valid {
					t.Fatal(q, id, body, score, err)
				}
			}
		}
	})
}

// Schema changes become visible only on publication. A second workspace
// follows the same persisted revision without a timer or a second DDL path.
func TestCompilerSchemaPublication(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/watcher_test.go", 3, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		ctx := t.Context()
		cfg := engine.Config{StripTablePrefixes: []string{"gj_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(ctx, db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{Exclude: exclude}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
		exec("CREATE TABLE gj_customers(id INTEGER PRIMARY KEY,name VARCHAR(60))")
		defer db.Exec("DROP TABLE gj_customers")
		exec("INSERT INTO gj_customers VALUES(1,'Ada')")
		opts := console.Options{Enabled: true, Base: cfg, Module: "watch", File: filepath.Join(t.TempDir(), "history.json"), Identify: func(context.Context) (string, error) { return "operator", nil }}
		open := func() *console.Workspace {
			w, err := console.Open(ctx, db, d.dialect, opts)
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		writer, reader := open(), open()
		checkWorkspace(t, reader, "{customers{name}}", `{"customers":[{"name":"Ada"}]}`)
		preview := func() string {
			t.Helper()
			var review struct{ PreviewEngineConfig struct{ PreviewID string } }
			data, errs := workspaceRequest(t, writer, `{previewEngineConfig(input:{module:"watch",document:{}}){previewId}}`)
			if len(errs) != 0 || json.Unmarshal(data, &review) != nil || review.PreviewEngineConfig.PreviewID == "" {
				t.Fatal(string(data), errs)
			}
			return review.PreviewEngineConfig.PreviewID
		}
		for i, step := range []struct{ ddl, column, value string }{
			{"ADD COLUMN email VARCHAR(80) DEFAULT 'ada@example.test'", "email", "ada@example.test"},
			{"RENAME COLUMN name TO full_name", "full_name", "Ada"},
		} {
			q := strings.Replace(docs[49+i], "full_name", "fullName", 1)
			stale := preview()
			exec("ALTER TABLE gj_customers " + step.ddl)
			var value string
			if err := db.QueryRow("SELECT " + step.column + " FROM gj_customers WHERE id=1").Scan(&value); err != nil || value != step.value {
				t.Fatal(value, err)
			}
			rev := 2 * i
			checkWorkspace(t, writer, fmt.Sprintf(`mutation{saveEngineConfigDraft(input:{module:"watch",expectedRevision:"%d",document:{}}){revision}}`, rev), fmt.Sprintf(`{"saveEngineConfigDraft":{"revision":"%d"}}`, rev+1))
			checkWorkspace(t, writer, q, "")
			publish := func(id string) string {
				return fmt.Sprintf(`mutation{publishEngineConfig(input:{module:"watch",expectedRevision:"%d",sourceRevision:"%d",previewId:%q}){revision}}`, rev+1, rev+1, id)
			}
			if _, errs := workspaceRequest(t, writer, publish(stale)); len(errs) != 1 || errs[0].Message != "configuration preview expired or changed" {
				t.Fatal(errs)
			}
			checkWorkspace(t, writer, q, "")
			checkWorkspace(t, writer, publish(preview()), fmt.Sprintf(`{"publishEngineConfig":{"revision":"%d"}}`, rev+2))
			want := fmt.Sprintf(`{"customers":[{"%s":%q}]}`, []string{"email", "fullName"}[i], value)
			checkWorkspace(t, writer, q, want)
			checkWorkspace(t, reader, q, "")
			for range 2 {
				if err := reader.Refresh(ctx); err != nil {
					t.Fatal(err)
				}
				checkWorkspace(t, reader, q, want)
				checkWorkspace(t, reader, `{engineConfig(module:"watch"){loadedRevision}}`, fmt.Sprintf(`{"engineConfig":{"loadedRevision":"%d"}}`, rev+2))
			}
		}
		checkWorkspace(t, reader, "{customers{name}}", "")
		checkWorkspace(t, reader, docs[50], "")
	})
}

func workspaceRequest(t *testing.T, w *console.Workspace, q string) (json.RawMessage, []struct{ Message string }) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"query": q})
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	w.ServeHTTP(out, req)
	var res struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := json.Unmarshal(out.Body.Bytes(), &res); err != nil {
		t.Fatal(err, out.Body.String())
	}
	return res.Data, res.Errors
}
func checkWorkspace(t *testing.T, w *console.Workspace, q, want string) {
	t.Helper()
	data, errs := workspaceRequest(t, w, q)
	if want == "" {
		if len(errs) != 1 || !strings.Contains(errs[0].Message, "Cannot query field") || (len(data) > 0 && string(data) != "null") {
			t.Fatal(q, string(data), errs)
		}
	} else if len(errs) != 0 || string(data) != want {
		t.Fatal(q, string(data), errs, want)
	}
}

// A catalog change need not change any GraphQL coordinate. Compare physical SQL too.
func TestCompilerCatalogReload(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/runtime_schema_snapshot_test.go", 1, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		ctx := t.Context()
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"snap_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(ctx, db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{Exclude: exclude}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		old, next := d.dialect.Quote("Name"), d.dialect.Quote("name")
		exec("CREATE TABLE snap_da(id INTEGER PRIMARY KEY," + old + " VARCHAR(24))")
		defer db.Exec("DROP TABLE snap_da")
		exec("INSERT INTO snap_da VALUES(1,'Ada')")
		const want = `{"da":[{"id":1,"name":"Ada"}]}`
		const status = `{engineConfig(module:"snap"){generation loadedRevision resources{fields table}}}`
		var workspace *console.Workspace
		for i, column := range []string{old, next} {
			if i > 0 {
				exec("ALTER TABLE snap_da RENAME COLUMN " + old + " TO temp_name")
				exec("ALTER TABLE snap_da RENAME COLUMN temp_name TO " + next)
			}
			version := catalog.Version{Source: "snap", Revision: fmt.Sprint(i)}
			raw, err := version.Capture(ctx, db, d.dialect)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Catalog, err = version.Restore(db, d.dialect, raw)
			if err != nil {
				t.Fatal(err)
			}
			offline, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			conn, err := db.Conn(offline)
			if err != nil {
				t.Fatal(err)
			}
			waits := db.Stats().WaitCount
			if i == 0 {
				workspace, err = console.Open(offline, db, d.dialect, console.Options{Enabled: true, Base: cfg, Module: "snap", File: filepath.Join(t.TempDir(), "snap.json"), Identify: func(context.Context) (string, error) { return "operator", nil }})
			} else {
				err = workspace.Reload(offline, cfg.Catalog)
			}
			conn.Close()
			if err != nil || waits != db.Stats().WaitCount {
				t.Fatal(err, db.Stats().WaitCount-waits)
			}
			checkWorkspace(t, workspace, docs[182], want)
			state := fmt.Sprintf(`{"engineConfig":{"generation":"%d","loadedRevision":"0","resources":[{"fields":["id","%s"],"table":"snap_da"}]}}`, i+1, []string{"Name", "name"}[i])
			checkWorkspace(t, workspace, status, state)
			broken, err := version.Restore(db, d.dialect, raw[:len(raw)/2])
			if err == nil || workspace.Reload(ctx, broken) == nil || workspace.Reload(ctx, &catalog.Snapshot{}) == nil {
				t.Fatal("accepted broken catalog")
			}
			checkWorkspace(t, workspace, status, state)
			checkWorkspace(t, workspace, docs[182], want)
			api, err := engine.New(ctx, db, d.dialect, cfg)
			if err != nil {
				t.Fatal(err)
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			trace := &documentTrace{Tx: tx}
			r := api.ExecuteOn(ctx, trace, docs[182], "", nil)
			var name string
			err = tx.QueryRow("SELECT " + column + " FROM snap_da WHERE id=1").Scan(&name)
			tx.Rollback()
			if err != nil || name != "Ada" || len(r.Errors) > 0 || len(trace.queries) != 1 || !strings.Contains(trace.queries[0], "."+column) {
				t.Fatal(err, name, r.Errors, trace.queries)
			}
		}
	})
}
