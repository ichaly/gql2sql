package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

func query(t *testing.T, w *Workspace, doc string) (map[string]any, []map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"query": doc})
	r := httptest.NewRequest("POST", "/graphql", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	w.ServeHTTP(out, r)
	var v struct {
		Data   map[string]any
		Errors []map[string]any
	}
	if err := json.Unmarshal(out.Body.Bytes(), &v); err != nil {
		t.Fatal(out.Body.String())
	}
	return v.Data, v.Errors
}
func TestWorkspaceVersions(t *testing.T) {
	for _, tc := range []struct {
		name, driver, env string
		d                 catalog.Dialect
	}{{"sqlite", "sqlite3", "", sqlite.Dialect{}}, {"file", "sqlite3", "", sqlite.Dialect{}}, {"postgres", "pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dsn := os.Getenv(tc.env)
			tmp := t.TempDir()
			if tc.env == "" {
				dsn = filepath.Join(tmp, "business.db") + "?_busy_timeout=5000"
			} else if dsn == "" {
				t.Skip("disposable database required")
			}
			db, err := sql.Open(tc.driver, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			exec := func(q string) {
				t.Helper()
				if _, e := db.Exec(q); e != nil {
					t.Fatal(e)
				}
			}
			exec("CREATE TABLE console_probes(id INTEGER PRIMARY KEY, secret VARCHAR(20))")
			defer db.Exec("DROP TABLE console_probes")
			allowed := true
			opts := Options{Module: "shop", Identify: func(context.Context) (string, error) {
				if !allowed {
					return "", errors.New("deny")
				}
				return "alice", nil
			}, Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Resources: []engine.Resource{{Name: "Probe", PublicName: "probes", Table: "console_probes", Fields: []string{"id", "secret"}}}}}
			if tc.name == "file" {
				opts.File = filepath.Join(tmp, "settings.json")
			} else {
				cols, err := tc.d.Columns(ctx, db, configTable)
				if err != nil || len(cols) != 0 {
					t.Fatal("requires empty test history", err)
				}
				defer db.Exec("DROP TABLE " + configTable)
			}
			open := func() *Workspace {
				t.Helper()
				w, e := OpenWorkspace(ctx, db, tc.d, opts)
				if e != nil {
					t.Fatal(e)
				}
				return w
			}
			a := open()
			b := open()
			ok := func(w *Workspace, doc string) map[string]any {
				t.Helper()
				v, es := query(t, w, doc)
				if len(es) != 0 {
					t.Fatal(doc, es)
				}
				return v
			}
			bad := func(doc string) []map[string]any {
				t.Helper()
				_, es := query(t, a, doc)
				if len(es) == 0 {
					t.Fatalf("expected rejection: %s", doc)
				}
				return es
			}
			conf := `{engineConfig(module:"shop"){revision publishedRevision loadedRevision}}`
			save := func(n int, doc string) string {
				return fmt.Sprintf(`mutation{saveEngineConfigDraft(input:{module:"shop",expectedRevision:"%d",document:%s}){revision}}`, n, doc)
			}
			publish := func(n int) string {
				return fmt.Sprintf(`mutation{publishEngineConfig(input:{module:"shop",expectedRevision:"%d",sourceRevision:"%d"}){revision}}`, n, n)
			}
			allowed = false
			bad(conf)
			bad(save(0, "{}"))
			allowed = true
			bad(`{engineCatalog(module:"another"){name}}`)
			wantTable, wantColumn := "", ""
			switch tc.name {
			case "postgres":
				exec("COMMENT ON TABLE console_probes IS 'probe table'")
				exec("COMMENT ON COLUMN console_probes.secret IS 'probe column'")
				wantTable, wantColumn = "probe table", "probe column"
			case "mysql":
				exec("ALTER TABLE console_probes COMMENT='probe table'")
				exec("ALTER TABLE console_probes MODIFY secret VARCHAR(20) COMMENT 'probe column'")
				wantTable, wantColumn = "probe table", "probe column"
			}
			catalogRows := ok(a, `{engineCatalog(module:"shop"){name comment columns{name comment}}}`)["engineCatalog"].([]any)
			found := false
			for _, item := range catalogRows {
				table := item.(map[string]any)
				if table["name"] != "console_probes" {
					continue
				}
				columns := table["columns"].([]any)
				if table["comment"] != wantTable || columns[0].(map[string]any)["comment"] != "" || columns[1].(map[string]any)["comment"] != wantColumn {
					t.Fatalf("unexpected catalog comments: %v", table)
				}
				found = true
			}
			if !found {
				t.Fatal("missing console_probes")
			}
			exec("CREATE VIEW console_readings AS SELECT id,secret FROM console_probes")
			defer db.Exec("DROP VIEW console_readings")
			registered := engine.Resource{Table: "console_readings", View: &engine.View{Key: "id"}, Fields: []string{"id"}}
			viewOpts := opts
			viewOpts.Module = "views"
			viewOpts.Base.Resources = []engine.Resource{opts.Base.Resources[0], registered}
			views, err := OpenWorkspace(ctx, db, tc.d, viewOpts)
			if err != nil {
				t.Fatal(err)
			}
			rows := ok(views, `{engineCatalog(module:"views"){name viewKey lockedFields}}`)["engineCatalog"].([]any)
			idx := slices.IndexFunc(rows, func(x any) bool { return x.(map[string]any)["name"] == "console_readings" })
			if idx < 0 || rows[idx].(map[string]any)["viewKey"] != "id" || fmt.Sprint(rows[idx].(map[string]any)["lockedFields"]) != "[secret]" {
				t.Fatal(rows)
			}
			for _, discovery := range []bool{false, true} {
				if discovery {
					views.options.Base.Resources = nil
					views.options.Base.Discovery = &engine.Discovery{Overrides: []engine.Resource{registered}}
				}
				for _, tables := range []string{`["console_probes"]`, `["console_readings"]`} {
					active, err := views.candidate(ctx, []byte(`{"tables":`+tables+`}`))
					if err != nil || slices.Contains(active.fields, "Query.consoleReadings") != strings.Contains(tables, "console_readings") {
						t.Fatal("view allowlist", err)
					}
				}
				if _, err := views.candidate(ctx, []byte(`{"resources":[{"table":"console_readings","operations":["update"]}]}`)); err == nil {
					t.Fatal("enabled writes on view")
				}
			}
			ok(a, save(0, `{exclude:["console_probes.secret"]}`))
			ok(a, `{probes{secret}}`)
			if es := bad(save(0, "{}")); es[0]["extensions"].(map[string]any)["code"] != "CONFIG_CONFLICT" {
				t.Fatal(es)
			}
			// Fragments and aliases must not split a business write and a configuration write.
			bad(`mutation{...Mixed} fragment Mixed on Mutation{a:saveEngineConfigDraft(input:{module:"shop",expectedRevision:"1",document:{}}){revision} b:saveEngineConfigDraft(input:{module:"shop",expectedRevision:"1",document:{}}){revision}}`)
			ok(a, publish(1))
			bad(`{probes{secret}}`)
			ok(b, `{probes{secret}}`)
			if err := b.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			if _, es := query(t, b, `{probes{secret}}`); len(es) == 0 {
				t.Fatal("second replica stale")
			}
			ok(a, save(2, `{exclude:["missing"]}`))
			bad(publish(3))
			v := ok(open(), conf)["engineConfig"].(map[string]any)
			if v["revision"] != "3" || v["publishedRevision"] != "2" || v["loadedRevision"] != "2" {
				t.Fatal(v)
			}
			ok(a, save(3, "{}"))
			ok(a, publish(4))
			ok(a, `{probes{secret}}`)
			ok(a, `mutation{restoreEngineConfig(input:{module:"shop",expectedRevision:"5",sourceRevision:"2"}){revision}}`)
			bad(`{probes{secret}}`)
			hist := ok(a, `{engineConfigHistory(module:"shop",after:"6",first:2){revision actor}}`)["engineConfigHistory"].([]any)
			if len(hist) != 2 || hist[0].(map[string]any)["revision"] != "5" {
				t.Fatal(hist)
			}
			if tc.name != "file" {
				start := make(chan struct{})
				ends := make(chan error, 2)
				for _, w := range []*Workspace{a, b} {
					go func() { <-start; _, e := w.store.add(ctx, 6, "draft", "racer", nil, []byte("{}")); ends <- e }()
				}
				close(start)
				x, y := <-ends, <-ends
				if (x == nil) == (y == nil) {
					t.Fatal("writers", x, y)
				}
				other := opts
				other.Module = "crm"
				second, e := OpenWorkspace(ctx, db, tc.d, other)
				if e != nil {
					t.Fatal(e)
				}
				v, e := second.store.latest(ctx, "")
				if e != nil || v.Revision != "0" {
					t.Fatal(v, e)
				}
				exec("DROP TABLE " + configTable)
				exec("CREATE TABLE " + configTable + "(id INTEGER PRIMARY KEY)")
				if _, err = OpenWorkspace(ctx, db, tc.d, opts); err == nil {
					t.Fatal("accepted unrelated table")
				}
			} else {
				if cols, _ := tc.d.Columns(ctx, db, configTable); len(cols) != 0 {
					t.Fatal("file storage created internal table")
				}
			}
		})
	}
}

func TestHostLimits(t *testing.T) {
	cfg := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) {
		return engine.Grant{Tenant: "A", Match: map[string]any{"owner": 5}}, nil
	}, Resources: []engine.Resource{{Name: "Probe", Table: "probes", Fields: []string{"id", "name"}}}, Documents: []string{"{totals:probes{countRows}}"}}
	for _, doc := range []Document{{Resources: []Resource{{Table: "probes", Writable: []string{"name"}}}}, {Documents: []string{}}, {Resources: []Resource{{Table: "probes", Fields: []string{"hidden"}}}}, {Actions: []string{"unregistered"}}} {
		if _, err := doc.apply(cfg, Registry{}); err == nil {
			t.Fatalf("widened host permissions: %+v", doc)
		}
	}
	got, err := (Document{Policy: "staff"}).apply(cfg, Registry{Policies: map[string]engine.Policy{"staff": func(context.Context, engine.Access) (engine.Grant, error) {
		return engine.Grant{Match: map[string]any{"region": 1}}, nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	grant, err := got.Policy(t.Context(), engine.Access{})
	if err != nil || grant.Tenant != "A" || len(grant.Match) != 2 {
		t.Fatal(grant, err)
	}
}

func TestConfigurationFieldBounds(t *testing.T) {
	base := engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "users", Fields: []string{"id"}}}}}
	doc := Document{Resources: []Resource{{Table: "users", References: []NamedColumn{{Name: "account", Column: "secret"}}}}}
	if _, err := doc.apply(base, Registry{}); err == nil {
		t.Fatal("reference exposes a hidden host field")
	}
	base = engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id", "name"}}}}
	for _, exclude := range [][]string{{"users", "users.name"}, {"users.name", "users"}} {
		cfg, err := (Document{Exclude: exclude}).apply(base, Registry{})
		if err != nil || cfg.Resources == nil || len(cfg.Resources) != 0 {
			t.Fatal(exclude, cfg, err)
		}
	}
}

func TestWorkspaceRecovery(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	_, err = db.Exec("CREATE TABLE inventory(id INTEGER PRIMARY KEY,name text)")
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Module: "inventory", Identify: func(context.Context) (string, error) { return "editor", nil }, Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}}
	w, err := OpenWorkspace(ctx, db, sqlite.Dialect{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	execute := func(w *Workspace, q string) {
		t.Helper()
		_, es := query(t, w, q)
		if len(es) != 0 {
			t.Fatal(es)
		}
	}
	execute(w, `mutation{saveEngineConfigDraft(input:{module:"inventory",expectedRevision:"0",document:{resources:[{table:"inventory",fields:["id","name"]}]}}){revision}}`)
	execute(w, `mutation{publishEngineConfig(input:{module:"inventory",expectedRevision:"1",sourceRevision:"1"}){revision}}`)
	if _, err = db.Exec("ALTER TABLE inventory RENAME COLUMN name TO label"); err != nil {
		t.Fatal(err)
	}
	recovered, err := OpenWorkspace(ctx, db, sqlite.Dialect{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	v, es := query(t, recovered, `{engineConfig(module:"inventory"){loadedRevision publishedRevision}}`)
	if len(es) > 0 || v["engineConfig"].(map[string]any)["loadedRevision"] != "" {
		t.Fatal(v, es)
	}
	execute(recovered, `mutation{saveEngineConfigDraft(input:{module:"inventory",expectedRevision:"2",document:{}}){revision}}`)
	execute(recovered, `mutation{publishEngineConfig(input:{module:"inventory",expectedRevision:"3",sourceRevision:"3"}){revision}}`)
	execute(recovered, `{inventory{label}}`)
}

func BenchmarkWorkspaceRead(b *testing.B) {
	ctx := b.Context()
	db, err := sql.Open("sqlite3", filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items VALUES(1,'item')"); err != nil {
		b.Fatal(err)
	}
	base := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	w, err := OpenWorkspace(ctx, db, sqlite.Dialect{}, Options{Module: "bench", Base: base, Identify: func(context.Context) (string, error) { return "admin", nil }})
	if err != nil {
		b.Fatal(err)
	}
	direct, err := engine.New(ctx, db, sqlite.Dialect{}, base)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		handler http.Handler
	}{{"direct", direct}, {"workspace", w}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				req := httptest.NewRequest("POST", "/graphql", strings.NewReader(`{"query":"{items{id name}}"}`))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				tc.handler.ServeHTTP(w, req)
				if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"item"`) {
					b.Fatal(w.Body.String())
				}
			}
		})
	}
}
