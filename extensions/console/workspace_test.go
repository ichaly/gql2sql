package console

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/runs"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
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
func mustQuery(t *testing.T, w *Workspace, doc string) map[string]any {
	t.Helper()
	v, es := query(t, w, doc)
	if len(es) != 0 {
		t.Fatal(doc, es)
	}
	return v
}

func previewID(t *testing.T, w *Workspace, doc string) string {
	t.Helper()
	raw := mustQuery(t, w, `{previewEngineConfig(input:{module:"`+w.options.Module+`",document:`+doc+`}){previewId expiresAt catalogRevision}}`)["previewEngineConfig"].(map[string]any)
	id := raw["previewId"].(string)
	if id == "" || len(raw["catalogRevision"].(string)) != 64 || raw["expiresAt"] == "" {
		t.Fatal(raw)
	}
	return id
}

func checkConcurrentAppend(t *testing.T, store versionStore) {
	store.module = "concurrent"
	if store.file != "" {
		store.file += ".concurrent"
	}
	for revision := range int64(10) {
		if _, err := store.add(t.Context(), revision+1, "draft", "future", nil, []byte("{}")); err != (changed{fmt.Sprint(revision)}) {
			t.Fatalf("future predecessor at revision %d: %v", revision, err)
		}
		start := make(chan struct{})
		results := make(chan error, 4)
		for range cap(results) {
			go func() {
				<-start
				_, err := store.add(t.Context(), revision, "draft", "writer", nil, []byte("{}"))
				results <- err
			}()
		}
		close(start)
		success := 0
		for range cap(results) {
			err := <-results
			if err == nil {
				success++
				continue
			}
			if conflict, ok := errors.AsType[changed](err); !ok || conflict.latest != fmt.Sprint(revision+1) {
				t.Errorf("revision %d: %v", revision, err)
			}
		}
		if success != 1 {
			t.Fatalf("revision %d: successful writers %d", revision, success)
		}
	}
}

func checkBusinessCoordinates(t *testing.T, source *Workspace) {
	ctx, db := t.Context(), source.store.db
	local := source.options
	allowed := true
	local.Identify = func(context.Context) (string, error) {
		if !allowed {
			return "", errors.New("revoked")
		}
		return "alice", nil
	}
	if _, err := db.Exec("CREATE TABLE profiles(id INTEGER PRIMARY KEY,engine_config VARCHAR(16),label VARCHAR(16))"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE profiles")
	if _, err := db.Exec("INSERT INTO profiles VALUES(1,'local','unchanged')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE engine_admin_profiles(id INTEGER PRIMARY KEY,label VARCHAR(16))"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE engine_admin_profiles")
	if _, err := db.Exec("INSERT INTO engine_admin_profiles VALUES(1,'business')"); err != nil {
		t.Fatal(err)
	}
	local.Module = "profiles"
	if local.File != "" {
		local.File += ".profiles"
	}
	local.Base.Resources = []engine.Resource{
		{Table: "profiles", Fields: []string{"id", "engine_config", "label"}, Conditional: []string{"engine_config"}},
		{Table: "engine_admin_profiles", Fields: []string{"id", "label"}},
	}
	w, err := Open(ctx, db, source.store.d, local)
	if err != nil {
		t.Fatal(err)
	}
	if fields := w.live.Load().fields; slices.Contains(fields, "Query.engineConfig") || slices.Contains(fields, "Mutation.publishEngineConfig") {
		t.Fatal("management roots included in business coordinates")
	}
	active := w.live.Load()
	if want := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(active.fields, "\x00")+"\x00"))); active.coordinateHash != want {
		t.Fatal(active.coordinateHash, want)
	}
	const doc = `{exclude:["profiles.engine_config","engine_admin_profiles.label"]}`
	const prefixed = `{engineAdminProfiles(id:1){id label}}`
	if got, _ := json.Marshal(mustQuery(t, w, prefixed)); string(got) != `{"engineAdminProfiles":[{"id":"1","label":"business"}]}` {
		t.Fatal(string(got))
	}
	const read = `{profiles(id:1){engineConfig label}}`
	const state = `{engineConfig(module:"profiles"){revision loadedRevision catalogRevision}}`
	mustQuery(t, w, `mutation{saveEngineConfigDraft(input:{module:"profiles",expectedRevision:"0",document:`+doc+`}){revision}}`)
	initial := mustQuery(t, w, state)
	for _, bad := range []struct{ document, reason string }{
		{`{resources:[{table:"profiles",writable:["label"]}]}`, "host disallows label"},
		{`{resources:[{table:"profiles"},{table:"profiles"}]}`, "duplicate or reserved resource"},
		{`{resources:[{table:"missing"}]}`, "unknown resource missing"},
		{`{policy:"missing"}`, "unregistered policy"},
		{`{resources:[{table:"profiles",accessMode:"unsupported"}]}`, "Unknown field"},
		{`{gateway:{connectionString:"unused"}}`, "Unknown field"},
	} {
		data, errs := query(t, w, `{previewEngineConfig(input:{module:"profiles",document:`+bad.document+`}){previewId}}`)
		if len(errs) != 1 || !strings.Contains(errs[0]["message"].(string), bad.reason) || data["previewEngineConfig"] != nil || w.previews.Len() != 0 {
			t.Fatal(bad.document, data, errs)
		}
	}
	preview := mustQuery(t, w, `{previewEngineConfig(input:{module:"profiles",document:`+doc+`}){previewId removed catalogRevision}}`)["previewEngineConfig"].(map[string]any)
	for _, field := range []string{"Profiles.engineConfig", "Profiles.engineConfig(where:)", "EngineAdminProfiles.label", "EngineAdminProfilesWhere.label"} {
		if !slices.Contains(preview["removed"].([]any), any(field)) {
			t.Fatal(field, preview)
		}
	}
	apply := `mutation{publishEngineConfig(input:{module:"profiles",expectedRevision:"1",sourceRevision:"1",previewId:"` + preview["previewId"].(string) + `"}){revision}}`
	allowed = false
	_, errs := query(t, w, apply)
	allowed = true
	if len(errs) != 1 || errs[0]["message"] != "configuration access denied" || !reflect.DeepEqual(initial, mustQuery(t, w, state)) {
		t.Fatal(errs, initial)
	}
	if got, _ := json.Marshal(mustQuery(t, w, read)); string(got) != `{"profiles":[{"engineConfig":"local","label":"unchanged"}]}` {
		t.Fatal(string(got))
	}
	mustQuery(t, w, apply)
	live := mustQuery(t, w, state)["engineConfig"].(map[string]any)
	if live["loadedRevision"] != "2" || live["catalogRevision"] != preview["catalogRevision"] {
		t.Fatal(live, preview)
	}
	if data, errs := query(t, w, read); data != nil || len(errs) != 1 || !strings.Contains(errs[0]["message"].(string), `Cannot query field "engineConfig"`) {
		t.Fatal(data, errs)
	}
	if data, errs := query(t, w, prefixed); data != nil || len(errs) != 1 || !strings.Contains(errs[0]["message"].(string), `Cannot query field "label"`) {
		t.Fatal(data, errs)
	}
	if fields := w.live.Load().fields; slices.Contains(fields, "EngineAdminState.loadedRevision") || slices.Contains(fields, "EngineAdminDocumentInput.tables") || !slices.Contains(fields, "EngineAdminProfiles.id") {
		t.Fatal("unexpected business coordinates", fields)
	}
	var value, label string
	if err := db.QueryRow("SELECT engine_config,label FROM profiles WHERE id=1").Scan(&value, &label); err != nil || value != "local" || label != "unchanged" {
		t.Fatal(value, label, err)
	}
}

func checkPublicationGuards(t *testing.T, source *Workspace) {
	// Two independent workspaces edit the same head. A stale
	// preview may neither publish nor overwrite the winning draft.
	opts := source.options
	db := source.store.db
	opts.Module = "guards"
	actor := "alice"
	opts.Identify = func(context.Context) (string, error) { return actor, nil }
	if opts.File != "" {
		opts.File += ".guards"
	}
	open := func() *Workspace {
		w, err := Open(t.Context(), db, source.store.d, opts)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	first, second := open(), open()
	var attempts [2]struct {
		value bool
		data  map[string]any
		errs  []map[string]any
	}
	t.Run("race", func(t *testing.T) {
		for i, w := range []*Workspace{first, second} {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				r := &attempts[i]
				r.value = i == 1
				r.data, r.errs = query(t, w, fmt.Sprintf(`mutation{saveEngineConfigDraft(input:{module:"guards",expectedRevision:"0",document:{readOnly:%t}}){revision}}`, r.value))
			})
		}
	})
	winner, loser := attempts[0], attempts[1]
	if len(winner.errs) != 0 {
		winner, loser = loser, winner
	}
	conflict := func(errs []map[string]any, head string) {
		t.Helper()
		if len(errs) != 1 {
			t.Fatal(errs)
		}
		fields, _ := errs[0]["extensions"].(map[string]any)
		if fields["code"] != "CONFIG_CONFLICT" || fields["latestRevision"] != head {
			t.Fatal(errs)
		}
	}
	conflict(loser.errs, "1")
	if len(winner.errs) != 0 || winner.data["saveEngineConfigDraft"].(map[string]any)["revision"] != "1" {
		t.Fatal(winner)
	}
	head, err := first.store.latest(t.Context(), "")
	var saved Document
	if err != nil || json.Unmarshal([]byte(head.Document), &saved) != nil || saved.ReadOnly != winner.value {
		t.Fatal(head, err)
	}
	firstID := previewID(t, first, fmt.Sprintf(`{readOnly:%t}`, winner.value))
	mustQuery(t, second, `mutation{saveEngineConfigDraft(input:{module:"guards",expectedRevision:"1",document:{exclude:["console_probes.secret"]}}){revision}}`)
	const apply = `mutation{publishEngineConfig(input:{module:"guards",expectedRevision:"%d",sourceRevision:"%d",previewId:"%s"}){revision}}`
	_, errs := query(t, first, fmt.Sprintf(apply, 1, 1, firstID))
	conflict(errs, "2")
	for _, source := range []int{1, 3} {
		if _, errs := query(t, first, fmt.Sprintf(apply, 2, source, firstID)); len(errs) != 1 || errs[0]["message"] != "invalid source revision" {
			t.Fatal(errs)
		}
	}
	if published, err := first.store.latest(t.Context(), "publish"); err != nil || published.Revision != "0" {
		t.Fatal(published, err)
	}
	mustQuery(t, first, `{probes{secret}}`)
	for _, id := range []string{"", firstID, previewID(t, second, "{}")} {
		if _, errs := query(t, second, fmt.Sprintf(apply, 2, 2, id)); len(errs) != 1 || errs[0]["message"] != errPreview.Error() {
			t.Fatal(errs)
		}
	}
	const draft = `{exclude:["console_probes.secret"]}`
	expired := previewID(t, second, draft)
	entry, _ := second.previews.Peek(expired)
	entry.expires = time.Time{}
	second.previews.Add(expired, entry)
	reject := func(id string) {
		t.Helper()
		if _, errs := query(t, second, fmt.Sprintf(apply, 2, 2, id)); len(errs) != 1 || errs[0]["message"] != errPreview.Error() {
			t.Fatal(errs)
		}
	}
	reject(expired)
	stale := previewID(t, second, draft)
	actor = "bob"
	reject(stale)
	actor = "alice"
	if err := second.Reload(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	reject(stale)
	if published, err := first.store.latest(t.Context(), "publish"); err != nil || published.Revision != "0" {
		t.Fatal(published, err)
	}
	valid := previewID(t, second, draft)
	entry, _ = second.previews.Peek(valid)
	mustQuery(t, second, fmt.Sprintf(apply, 2, 2, valid))
	live := mustQuery(t, second, `{engineConfig(module:"guards"){catalogRevision}}`)["engineConfig"].(map[string]any)
	if live["catalogRevision"] != entry.catalogRevision {
		t.Fatal(live)
	}
	if published, err := first.store.latest(t.Context(), "publish"); err != nil || published.Revision != "3" || published.Source == nil || *published.Source != "2" {
		t.Fatal(published, err)
	}
	if opts.File == "" {
		var saved string
		row := db.QueryRowContext(t.Context(), "SELECT document FROM "+configTable+" WHERE module='guards' AND revision=3 AND kind='publish' AND source_revision=2")
		if err := row.Scan(&saved); err != nil || saved != `{"exclude":["console_probes.secret"]}` {
			t.Fatal(saved, err)
		}
	}

}

var stores = []struct {
	name, driver, env string
	d                 catalog.Dialect
}{{"sqlite", "sqlite", "", sqlite.Dialect{}}, {"file", "sqlite", "", sqlite.Dialect{}}, {"postgres", "pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}}

func TestWorkspaceVersions(t *testing.T) {
	for _, tc := range stores {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dsn := os.Getenv(tc.env)
			tmp := t.TempDir()
			if tc.env == "" {
				dsn = filepath.Join(tmp, "business.db") + "?_pragma=busy_timeout(5000)"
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
			t.Run("analytics", func(t *testing.T) { checkAnalyticsPolicies(t, db, tc.d) })
			exec("CREATE TABLE console_probes(id INTEGER PRIMARY KEY, secret VARCHAR(20))")
			defer db.Exec("DROP TABLE console_probes")
			allowed := true
			opts := Options{Enabled: true, Module: "shop", Identify: func(context.Context) (string, error) {
				if !allowed {
					return "", errors.New("deny")
				}
				return "alice", nil
			}, Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Resources: []engine.Resource{{Name: "Probe", PublicName: "probes", Table: "console_probes", Fields: []string{"id", "secret"}, Conditional: []string{"id", "secret"}, Search: engine.Search{CrossField: true, Columns: []string{"id"}}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}}}}}
			if tc.name == "file" {
				opts.File = filepath.Join(tmp, "settings.json")
			} else {
				cols, err := catalog.TableColumns(ctx, db, tc.d, configTable)
				if err != nil || len(cols) != 0 {
					t.Fatal("requires empty test history", err)
				}
				defer db.Exec("DROP TABLE " + configTable)
			}
			open := func() *Workspace {
				t.Helper()
				w, e := Open(ctx, db, tc.d, opts)
				if e != nil {
					t.Fatal(e)
				}
				return w
			}
			a := open()
			b := open()
			t.Run("configEvents", func(t *testing.T) { checkConfigEvents(t, a) })
			t.Run("documentPublication", func(t *testing.T) { checkDocumentPublication(t, a) })
			t.Run("concurrentAppend", func(t *testing.T) { checkConcurrentAppend(t, a.store) })
			t.Run("businessCoordinates", func(t *testing.T) { checkBusinessCoordinates(t, a) })
			t.Run("publicationGuards", func(t *testing.T) { checkPublicationGuards(t, a) })
			ok := func(w *Workspace, doc string) map[string]any { t.Helper(); return mustQuery(t, w, doc) }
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
			publish := func(n int, id string) string {
				return fmt.Sprintf(`mutation{publishEngineConfig(input:{module:"shop",expectedRevision:"%d",sourceRevision:"%d",previewId:"%s"}){revision}}`, n, n, id)
			}
			allowed = false
			bad(conf)
			bad(`{engineNamespace(module:"shop"){module}}`)
			bad(`{engineCatalog(module:"shop"){estimatedRows}}`)
			bad(save(0, "{}"))
			allowed = true
			bad(`{engineCatalog(module:"another"){name}}`)
			bad(`{engineCatalog(module:"another",search:"console"){name score}}`)
			bad(`{engineNamespace(module:"other"){module}}`)
			bad(`{engineCatalog(module:"shop",limit:0){name}}`)
			bad(`{engineCatalog(module:"shop",offset:-1){name}}`)
			t.Run("namespace", func(t *testing.T) {
				exec("CREATE TABLE console_next(id INTEGER PRIMARY KEY)")
				defer db.Exec("DROP TABLE console_next")
				query := "SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'console_%' ORDER BY name"
				if tc.name == "postgres" {
					query = "SELECT tablename FROM pg_tables WHERE schemaname=current_schema() AND tablename LIKE 'console_%' ORDER BY tablename"
				}
				if tc.name == "mysql" {
					query = "SELECT table_name FROM information_schema.tables WHERE table_schema=database() AND table_name LIKE 'console_%' ORDER BY table_name"
				}
				rows, err := db.Query(query)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var names []string
				for rows.Next() {
					var name string
					if err := rows.Scan(&name); err != nil {
						t.Fatal(err)
					}
					names = append(names, name)
				}
				if rows.Err() != nil || strings.Join(names, ",") != "console_next,console_probes" {
					t.Fatal(names, rows.Err())
				}
				search := ok(a, `{exact:engineCatalog(module:"shop",search:"CONSOLE_PROBES",limit:1){name score} contains:engineCatalog(module:"shop",search:"_next"){name score} prefix:engineCatalog(module:"shop",search:"console",offset:1){name score} missing:engineCatalog(module:"shop",search:"never_matches"){name score} all:engineCatalog(module:"shop",search:" ",limit:1){name score}}`)
				if raw, _ := json.Marshal(search); string(raw) != `{"all":[{"name":"console_next","score":0}],"contains":[{"name":"console_next","score":1}],"exact":[{"name":"console_probes","score":3}],"missing":[],"prefix":[{"name":"console_probes","score":2}]}` {
					t.Fatal(string(raw))
				}
				got := ok(a, `{engineNamespace(module:"shop"){module tableCount} first:engineCatalog(module:"shop",limit:1){name} next:engineCatalog(module:"shop",limit:1,offset:1){name} end:engineCatalog(module:"shop",offset:2){name}}`)
				raw, _ := json.Marshal(got)
				if string(raw) != `{"end":[],"engineNamespace":{"module":"shop","tableCount":2},"first":[{"name":"console_next"}],"next":[{"name":"console_probes"}]}` {
					t.Fatal(string(raw))
				}
			})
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
			t.Run("catalog_cache", func(t *testing.T) {
				version := catalog.Version{Source: "shop", Revision: "001"}
				raw, err := version.Capture(ctx, db, tc.d)
				if err != nil {
					t.Fatal(err)
				}
				cached := opts
				cached.Base.Catalog, err = version.Restore(db, tc.d, raw)
				if err != nil {
					t.Fatal(err)
				}
				replica, err := Open(ctx, db, tc.d, cached)
				if err != nil {
					t.Fatal(err)
				}
				const doc = `{engineNamespace(module:"shop"){module tableCount estimatedTables} engineCatalog(module:"shop",limit:1){name comment columns{name comment} estimatedRows} engineConfig(module:"shop"){generation loadedRevision resources{table fields}}}`
				want := ok(a, doc)
				if !reflect.DeepEqual(want["engineCatalog"].([]any)[0].(map[string]any)["columns"], catalogRows[0].(map[string]any)["columns"]) {
					t.Fatal(want)
				}
				// Reload changes metadata and the executable schema as one generation.
				t.Run("replace", func(t *testing.T) {
					replica, err := Open(ctx, db, tc.d, cached)
					if err != nil {
						t.Fatal(err)
					}
					previous := replica.live.Load()
					exec("CREATE TABLE console_new(id INTEGER PRIMARY KEY)")
					defer db.Exec("DROP TABLE console_new")
					version.Revision = "002"
					updated, err := version.Capture(ctx, db, tc.d)
					if err != nil {
						t.Fatal(err)
					}
					next, err := version.Restore(db, tc.d, updated)
					if err != nil {
						t.Fatal(err)
					}
					const namespace = `{engineNamespace(module:"shop"){tableCount}}`
					count := func() float64 {
						return ok(replica, namespace)["engineNamespace"].(map[string]any)["tableCount"].(float64)
					}
					n := count()
					if replica.Reload(ctx, nil) == nil || replica.Reload(ctx, &catalog.Snapshot{}) == nil || replica.live.Load() != previous || count() != n {
						t.Fatal("invalid catalog replaced the active generation")
					}
					if err := replica.Reload(ctx, next); err != nil {
						t.Fatal(err)
					}
					if active := replica.live.Load(); active.catalog != next || active.revision != previous.revision || active.generation != previous.generation+1 || count() != n+1 {
						t.Fatal("catalog was not activated")
					}
				})
				// Snapshot catalogs intentionally exclude live row estimates.
				want["engineCatalog"].([]any)[0].(map[string]any)["estimatedRows"] = nil
				want["engineNamespace"].(map[string]any)["estimatedTables"] = float64(0)
				expected, _ := json.Marshal(want)
				old := db.Stats().MaxOpenConnections
				db.SetMaxOpenConns(1)
				defer db.SetMaxOpenConns(old)
				c, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				conn, err := db.Conn(c)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				waits := db.Stats().WaitCount
				api := replica.live.Load().engine
				for range 2 {
					res := api.Execute(c, doc, "", nil)
					data, err := json.Marshal(res.Data)
					if err != nil || len(res.Errors) > 0 || !bytes.Equal(data, expected) {
						t.Fatal(string(data), string(expected), res.Errors, err)
					}
				}
				allowed = false
				defer func() { allowed = true }()
				res := api.Execute(c, doc, "", nil)
				data, _ := json.Marshal(res.Data)
				for _, e := range res.Errors {
					if e.Message != "configuration access denied" {
						t.Fatal(e)
					}
				}
				if len(res.Errors) != 3 || bytes.Contains(data, []byte("console_probes")) || db.Stats().WaitCount != waits {
					t.Fatal(string(data), res.Errors, db.Stats().WaitCount-waits)
				}
			})
			t.Run("estimates", func(t *testing.T) {
				estimate := func() any {
					data := ok(a, `{engineCatalog(module:"shop"){name ...Stats}} fragment Stats on EngineAdminTable { estimate:estimatedRows }`)
					for _, item := range data["engineCatalog"].([]any) {
						table := item.(map[string]any)
						if table["name"] == "console_probes" {
							value, present := table["estimate"]
							if !present || len(table) != 2 {
								t.Fatal(table)
							}
							return value
						}
					}
					t.Fatal("missing table")
					return nil
				}
				if tc.driver == "sqlite" {
					if n := estimate(); n != nil {
						t.Fatal("missing statistics must be null", n)
					}
					exec("CREATE INDEX partial_count ON console_probes(id) WHERE id=1")
				}
				values := make([]string, 100)
				for i := range values {
					values[i] = fmt.Sprintf("(%d)", i+1)
				}
				exec("INSERT INTO console_probes(id) VALUES" + strings.Join(values, ","))
				defer exec("DELETE FROM console_probes")
				if tc.driver == "mysql" {
					exec("ANALYZE TABLE console_probes")
				} else {
					exec("ANALYZE console_probes")
				}
				var n int
				if err := db.QueryRow("SELECT COUNT(*) FROM console_probes").Scan(&n); err != nil || n != 100 {
					t.Fatal(n, err)
				}
				stats := ok(a, `{engineNamespace(module:"shop"){estimatedTables}}`)["engineNamespace"].(map[string]any)
				if stats["estimatedTables"] != float64(1) {
					t.Fatal(stats)
				}
				if got := estimate(); got != fmt.Sprint(n) {
					t.Fatalf("estimate=%v actual=%d", got, n)
				}
			})
			exec("CREATE VIEW console_readings AS SELECT id,secret FROM console_probes")
			defer db.Exec("DROP VIEW console_readings")
			registered := engine.Resource{Table: "console_readings", View: &engine.View{Key: "id"}, Fields: []string{"id"}}
			viewOpts := opts
			viewOpts.Module = "views"
			viewOpts.Base.Resources = []engine.Resource{opts.Base.Resources[0], registered}
			version := catalog.Version{Source: "shop", Revision: "1"}
			raw, err := version.Capture(ctx, db, tc.d, "console_readings")
			if err != nil {
				t.Fatal(err)
			}
			viewOpts.Base.Catalog, err = version.Restore(db, tc.d, raw)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "postgres":
				exec("COMMENT ON TABLE console_probes IS 'new comment'")
			case "mysql":
				exec("ALTER TABLE console_probes COMMENT='new comment'")
			}
			views, err := Open(ctx, db, tc.d, viewOpts)
			if err != nil {
				t.Fatal(err)
			}
			rows := ok(views, `{engineCatalog(module:"views"){name comment viewKey lockedFields}}`)["engineCatalog"].([]any)
			if !slices.ContainsFunc(rows, func(x any) bool {
				row := x.(map[string]any)
				return row["name"] == "console_probes" && row["comment"] == wantTable
			}) {
				t.Fatal("catalog mixed live and restored metadata", rows)
			}
			idx := slices.IndexFunc(rows, func(x any) bool { return x.(map[string]any)["name"] == "console_readings" })
			if idx < 0 || rows[idx].(map[string]any)["viewKey"] != "id" || fmt.Sprint(rows[idx].(map[string]any)["lockedFields"]) != "[secret]" {
				t.Fatal(rows)
			}
			for _, discovery := range []bool{false, true} {
				if discovery {
					views.options.Base.Resources = nil
					views.options.Base.Discovery = &engine.Discovery{Exclude: []string{"*.secret"}, Overrides: []engine.Resource{registered}}
					locked := ok(views, `{engineCatalog(module:"views"){name lockedFields}}`)["engineCatalog"].([]any)
					if !slices.ContainsFunc(locked, func(item any) bool {
						row := item.(map[string]any)
						return row["name"] == "console_probes" && fmt.Sprint(row["lockedFields"]) == "[secret]"
					}) {
						t.Fatal("missing global lock", locked)
					}
				}
				for _, tables := range []string{`["console_probes"]`, `["console_readings"]`} {
					active, err := views.candidate(ctx, []byte(`{"tables":`+tables+`}`), views.live.Load().catalog)
					if err != nil || slices.Contains(active.fields, "Query.consoleReadings") != strings.Contains(tables, "console_readings") {
						t.Fatal("view allowlist", err)
					}
				}
				if _, err := views.candidate(ctx, []byte(`{"resources":[{"table":"console_readings","operations":["update"]}]}`), views.live.Load().catalog); err == nil {
					t.Fatal("enabled writes on view")
				}
			}
			const masked = `{probes{id(where:{id:{eq:2}})}}`
			exec("INSERT INTO console_probes(id,secret) VALUES(1,'hidden')")
			if ok(a, masked)["probes"].([]any)[0].(map[string]any)["id"] != nil {
				t.Fatal("condition ignored")
			}
			const write = `mutation{probes(id:99,delete:true){id}}`
			ok(a, write)
			const search = `{probes(search:"1"){id}}`
			if len(ok(a, search)["probes"].([]any)) != 1 {
				t.Fatal("missing search match")
			}
			if _, err := a.candidate(ctx, []byte(`{"resources":[{"table":"console_probes","search":["secret"]}]}`), a.live.Load().catalog); err == nil {
				t.Fatal("extended host search columns")
			}
			verifySchema := watchSchema(t, a)
			const restricted = `{readOnly:true, exclude:["console_probes.secret"],resources:[{table:"console_probes",conditional:[],search:[]}]}`
			ok(a, save(0, restricted))
			ok(a, search)
			ok(a, `{probes{secret}}`)
			if es := bad(save(0, "{}")); es[0]["extensions"].(map[string]any)["code"] != "CONFIG_CONFLICT" {
				t.Fatal(es)
			}
			// Fragments and aliases must not split a business write and a configuration write.
			bad(`mutation{...Mixed} fragment Mixed on Mutation{a:saveEngineConfigDraft(input:{module:"shop",expectedRevision:"1",document:{}}){revision} b:saveEngineConfigDraft(input:{module:"shop",expectedRevision:"1",document:{}}){revision}}`)
			diff := ok(a, `{previewEngineConfig(input:{module:"shop",document:{resources:[{table:"console_probes",search:[]}]}}){removed}}`)["previewEngineConfig"].(map[string]any)
			if !slices.Contains(diff["removed"].([]any), any("Query.probes(search:)")) {
				t.Fatal(diff)
			}
			ok(a, publish(1, previewID(t, a, restricted)))
			verifySchema()
			t.Run("disabled", func(t *testing.T) {
				opt := opts
				opt.Enabled = false
				opt.Identify = nil
				reader, err := Open(t.Context(), db, tc.d, opt)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.live.Load().engine.Retire()
				mustQuery(t, reader, "{probes{id}}")
				for _, doc := range []string{conf, save(2, "{}"), "{probes{secret}}", write} {
					if _, errs := query(t, reader, doc); len(errs) == 0 {
						t.Fatalf("unexpected access %s", doc)
					}
				}
				if err := reader.Refresh(t.Context()); err != nil {
					t.Fatal(err)
				}
			})
			bad(search)
			bad(masked)
			bad(write)
			bad(`{probes{secret}}`)
			ok(b, `{probes{secret}}`)
			if err := b.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			if _, es := query(t, b, `{probes{secret}}`); len(es) == 0 {
				t.Fatal("second replica stale")
			}
			ok(a, save(2, `{exclude:["missing"]}`))
			bad(publish(3, previewID(t, a, "{}")))
			v := ok(open(), conf)["engineConfig"].(map[string]any)
			if v["revision"] != "3" || v["publishedRevision"] != "2" || v["loadedRevision"] != "2" {
				t.Fatal(v)
			}
			// GraphJin serv/approvals_test.go:285. Reopening the same publication
			// must rebuild the schema from the current host registrations.
			reviewSchema := func(revision string, writable bool) {
				t.Helper()
				store := runs.New(db, tc.d, "review_tasks", "review_events")
				for _, enabled := range []bool{false, true, false} {
					current := opts
					current.Base.Refresh = time.Second
					if enabled {
						current.Base.Extensions = []engine.Extension{store.Events("runEvents", current.Identify), store.Review("decide", "pending", "runEvents", current.Identify)}
					}
					w, err := Open(ctx, db, tc.d, current)
					if err != nil {
						t.Fatal(err)
					}
					schema := ok(w, `{engineConfig(module:"shop"){loadedRevision} __schema{queryType{fields{name}} mutationType{fields{name}} subscriptionType{fields{name}}}}`)
					if schema["engineConfig"].(map[string]any)["loadedRevision"] != revision {
						t.Fatal("publication changed")
					}

					check := func(root, field string, want bool) {
						t.Helper()
						typ, _ := schema["__schema"].(map[string]any)[root].(map[string]any)
						fields, ok := typ["fields"].([]any)
						if !ok || slices.ContainsFunc(fields, func(f any) bool { return f.(map[string]any)["name"] == field }) != want {
							t.Fatal(revision, root, field, want, typ)
						}
					}
					check("queryType", "pending", enabled)
					check("queryType", "runEvents", enabled)
					check("subscriptionType", "runEvents", enabled)
					check("mutationType", "decide", enabled && writable)
					for _, field := range []string{"reviewTasks", "reviewEvents"} {
						check("queryType", field, false)
						check("mutationType", field, false)
					}
				}
			}
			reviewSchema("2", false)
			ok(a, save(3, "{}"))
			ok(a, publish(4, previewID(t, a, "{}")))
			reviewSchema("5", true)
			ok(a, search)
			ok(a, masked)
			ok(a, write)
			ok(a, `{probes{secret}}`)
			ok(a, `mutation{restoreEngineConfig(input:{module:"shop",expectedRevision:"5",sourceRevision:"2",previewId:"`+previewID(t, a, restricted)+`"}){revision}}`)
			bad(search)
			bad(`{probes{secret}}`)
			bad(write)
			events := ok(a, `{engineConfigEvents(module:"shop",first:8){operation revision changeCount errorCount}}`)
			const wantEvents = `{"engineConfigEvents":[{"changeCount":3,"errorCount":0,"operation":"restoreEngineConfig","revision":"6"},{"changeCount":3,"errorCount":0,"operation":"previewEngineConfig","revision":null},{"changeCount":3,"errorCount":0,"operation":"publishEngineConfig","revision":"5"},{"changeCount":3,"errorCount":0,"operation":"previewEngineConfig","revision":null},{"changeCount":3,"errorCount":0,"operation":"saveEngineConfigDraft","revision":"4"},{"changeCount":0,"errorCount":1,"operation":"publishEngineConfig","revision":null},{"changeCount":3,"errorCount":0,"operation":"previewEngineConfig","revision":null},{"changeCount":3,"errorCount":0,"operation":"saveEngineConfigDraft","revision":"3"}]}`
			if raw, err := json.Marshal(events); err != nil || string(raw) != wantEvents {
				t.Fatal(string(raw), err)
			}
			hist := ok(a, `{engineConfigHistory(module:"shop",after:"6",first:2){revision actor}}`)["engineConfigHistory"].([]any)
			if len(hist) != 2 || hist[0].(map[string]any)["revision"] != "5" {
				t.Fatal(hist)
			}
			if tc.name != "file" {
				other := opts
				other.Module = "crm"
				second, e := Open(ctx, db, tc.d, other)
				if e != nil {
					t.Fatal(e)
				}
				v, e := second.store.latest(ctx, "")
				if e != nil || v.Revision != "0" {
					t.Fatal(v, e)
				}
				exec("DROP TABLE " + configTable)
				exec("CREATE TABLE " + configTable + "(id INTEGER PRIMARY KEY)")
				if _, err = Open(ctx, db, tc.d, opts); err == nil {
					t.Fatal("accepted unrelated table")
				}
			} else {
				if cols, _ := catalog.TableColumns(ctx, db, tc.d, configTable); len(cols) != 0 {
					t.Fatal("file storage created internal table")
				}
			}
		})
	}
}

func TestHostLimits(t *testing.T) {
	locked, err := (Document{}).apply(engine.Config{ReadOnly: true}, Registry{})
	if err != nil || !locked.ReadOnly {
		t.Fatal("host read-only restriction removed", err)
	}
	cfg := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) {
		return engine.Grant{Tenant: "A", Match: map[string]any{"owner": 5}, MatchAny: []map[string]any{}, Inherit: true}, nil
	}, Resources: []engine.Resource{{Name: "Probe", Table: "probes", Fields: []string{"id", "name"}}}, Documents: []string{"{totals:probes{countRows}}"}}
	for _, doc := range []Document{{Resources: []Resource{{Table: "probes", Operations: []string{"delete"}}}}, {Resources: []Resource{{Table: "probes", Writable: []string{"name"}}}}, {Documents: []string{}}, {Resources: []Resource{{Table: "probes", Fields: []string{"hidden"}}}}, {Actions: []string{"unregistered"}}} {
		if _, err := doc.apply(cfg, Registry{}); err == nil {
			t.Fatalf("widened host permissions: %+v", doc)
		}
	}
	var branches []map[string]any
	got, err := (Document{Policy: "staff"}).apply(cfg, Registry{Policies: map[string]engine.Policy{"staff": func(context.Context, engine.Access) (engine.Grant, error) {
		return engine.Grant{Match: map[string]any{"region": 1}, MatchAny: branches}, nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	grant, err := got.Policy(t.Context(), engine.Access{})
	if err != nil || grant.Tenant != "A" || len(grant.Match) != 2 || grant.MatchAny == nil || !grant.Inherit {
		t.Fatal(grant, err)
	}
	branches = []map[string]any{{"owner": 5}}
	if _, err := got.Policy(t.Context(), engine.Access{}); err == nil {
		t.Fatal("conflicting scope alternatives accepted")
	}
}

func TestCacheLimits(t *testing.T) {
	base := engine.Config{Resources: []engine.Resource{{Table: "items", CacheTTL: time.Minute}}, CacheTables: []string{"items"}}
	registry := Registry{Revisions: map[string]engine.Revision{"db": func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return "1", nil }}}
	for _, tc := range []struct {
		seconds int
		version string
		valid   bool
	}{
		{-1, "", false}, {0, "", true}, {30, "", true}, {60, "db", true}, {61, "db", false}, {0, "db", false},
	} {
		doc := Document{RevisionSource: tc.version, Resources: []Resource{{Table: "items", CacheSeconds: &tc.seconds}}}
		cfg, err := doc.apply(base, registry)
		if (err == nil) != tc.valid || err == nil && cfg.Resources[0].CacheTTL != time.Duration(tc.seconds)*time.Second {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	cfg, err := (Document{CacheTables: []string{}}).apply(base, registry)
	if err != nil || cfg.CacheTables == nil || len(cfg.CacheTables) != 0 || base.Resources[0].CacheTTL != time.Minute || !slices.Equal(base.CacheTables, []string{"items"}) {
		t.Fatal("cache restriction changed host configuration", err)
	}
}

func TestConfigurationFieldBounds(t *testing.T) {
	indexed := engine.Config{Resources: []engine.Resource{{Table: "notes", Fields: []string{"body"}, Search: engine.Search{Columns: []string{"body"}, Config: "words"}}}}
	if _, err := (Document{Resources: []Resource{{Table: "notes", Search: []string{"body"}}}}).apply(indexed, Registry{}); err == nil {
		t.Fatal("replaced indexed search")
	}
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

func TestHostRelationKeys(t *testing.T) {
	base := engine.Config{Resources: []engine.Resource{{Table: "users", Tenant: "tenant_id", Fields: []string{"id", "org_id", "tenant_id"}}}}
	for _, key := range []string{"org_id", "tenant_id", "secret"} {
		for _, r := range []Resource{
			{Table: "users", Joins: []LocalJoin{{Name: "org", Column: key, Table: "orgs"}}},
			{Table: "users", References: []NamedColumn{{Name: "org", Column: key}}},
			{Table: "users", Relations: []NamedColumn{{Name: "org", Column: key}}},
		} {
			d := Document{Resources: []Resource{r}}
			if key == "org_id" {
				if _, err := d.apply(base, Registry{}); err != nil {
					t.Fatal(err)
				}
				d.Exclude = []string{"users.org_id"}
			}
			if _, err := d.apply(base, Registry{}); err == nil || err.Error() != "unavailable relation key users."+key {
				t.Fatalf("key %q on %+v: %v", key, r, err)
			}
		}
	}
	if _, err := (Document{Many: []engine.Many{{Table: "private"}}}).apply(base, Registry{}); err == nil || err.Error() != "unavailable junction table private" {
		t.Fatal(err)
	}
	r := base.Resources[0]
	if len(r.Joins)+len(r.Relations)+len(r.References) != 0 || !slices.Equal(r.Fields, []string{"id", "org_id", "tenant_id"}) {
		t.Fatalf("mutated host resource: %+v", r)
	}
}

func TestWorkspaceRecovery(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	_, err = db.Exec("CREATE TABLE inventory(id INTEGER PRIMARY KEY,name text)")
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Enabled: true, Module: "inventory", Identify: func(context.Context) (string, error) { return "editor", nil }, Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}}
	w, err := Open(ctx, db, sqlite.Dialect{}, opts)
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
	execute(w, `mutation{publishEngineConfig(input:{module:"inventory",expectedRevision:"1",sourceRevision:"1",previewId:"`+previewID(t, w, `{resources:[{table:"inventory",fields:["id","name"]}]}`)+`"}){revision}}`)
	if _, err = db.Exec("ALTER TABLE inventory RENAME COLUMN name TO label"); err != nil {
		t.Fatal(err)
	}
	recovered, err := Open(ctx, db, sqlite.Dialect{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	v, es := query(t, recovered, `{engineConfig(module:"inventory"){loadedRevision publishedRevision loadedDocuments{sourceHash}}}`)
	if len(es) > 0 || v["engineConfig"].(map[string]any)["loadedRevision"] != "" || len(v["engineConfig"].(map[string]any)["loadedDocuments"].([]any)) != 0 {
		t.Fatal(v, es)
	}
	execute(recovered, `mutation{saveEngineConfigDraft(input:{module:"inventory",expectedRevision:"2",document:{}}){revision}}`)
	execute(recovered, `mutation{publishEngineConfig(input:{module:"inventory",expectedRevision:"3",sourceRevision:"3",previewId:"`+previewID(t, recovered, "{}")+`"}){revision}}`)
	execute(recovered, `{inventory{label}}`)
}

func BenchmarkWorkspaceRead(b *testing.B) {
	ctx := b.Context()
	db, err := sql.Open("sqlite", filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items VALUES(1,'item')"); err != nil {
		b.Fatal(err)
	}
	base := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	w, err := Open(ctx, db, sqlite.Dialect{}, Options{Enabled: true, Module: "bench", Base: base, Identify: func(context.Context) (string, error) { return "admin", nil }})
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

func checkAnalyticsPolicies(t *testing.T, db *sql.DB, d catalog.Dialect) {
	for _, stmt := range []string{
		"CREATE TABLE reports(id INTEGER PRIMARY KEY,tenant_id VARCHAR(5),created_at TIMESTAMP)",
		"INSERT INTO reports VALUES(1,'A','2025-02-01'),(2,'B','2025-02-01')",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	defer db.Exec("DROP TABLE reports")
	type grants struct{ host, staff bool }
	ctx := t.Context()
	base := engine.Config{Analytics: true, Resources: []engine.Resource{{Table: "reports", Name: "Report", PublicName: "reports", Tenant: "tenant_id", Fields: []string{"id", "created_at"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		g, _ := ctx.Value(grants{}).(grants)
		return engine.Grant{Tenant: "A", AllowUnboundedRead: a.Unrestricted && g.host}, nil
	}}
	registry := Registry{Policies: map[string]engine.Policy{"staff": func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		g, _ := ctx.Value(grants{}).(grants)
		return engine.Grant{AllowUnboundedRead: a.Unrestricted && g.staff}, nil
	}}}
	build := func(cfg engine.Config, doc Document) *engine.Engine {
		applied, err := doc.apply(cfg, registry)
		if err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(ctx, db, d, applied)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	report := build(base, Document{Policy: "staff"})
	regular := base
	regular.Analytics = false
	ordinary := build(regular, Document{})
	check := func(api *engine.Engine, g grants, doc string, allowed bool) {
		t.Helper()
		res := api.Execute(context.WithValue(ctx, grants{}, g), doc, "", nil)
		data, _ := json.Marshal(res.Data)
		if allowed && (len(res.Errors) != 0 || string(data) != `{"reports":[{"id":"1"}]}`) || !allowed && len(res.Errors) == 0 {
			t.Fatal(g, doc, string(data), res.Errors)
		}
	}
	const all = `{reports{id}}`
	const unrestricted = `{reports(unrestricted:true){id}}`
	check(ordinary, grants{}, all, true)
	check(ordinary, grants{true, true}, unrestricted, false)
	check(report, grants{true, true}, all, false)
	check(report, grants{}, `{reports(where:{createdAt:{lt:"2026-01-01"}}){id}}`, true)
	for _, g := range []grants{{}, {true, false}, {false, true}, {true, true}} {
		check(report, g, unrestricted, g.host && g.staff)
	}
	check(build(base, Document{}), grants{host: true}, unrestricted, true)
	check(ordinary, grants{}, all, true)
}
