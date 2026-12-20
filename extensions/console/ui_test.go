package console

import (
	"bytes"
	"context"
	"database/sql"
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestProxyPrefix(t *testing.T) {
	h := &Workspace{options: Options{Enabled: true, Prefix: "/apps/catalog/", Module: "catalog", Identify: func(context.Context) (string, error) { return "editor", nil }}}
	h.page = h.editor()
	assets, err := fs.Glob(assets, "static/dist/assets/*.js")
	if err != nil || len(assets) == 0 {
		t.Fatal("missing bundle", err)
	}
	for _, prefix := range []string{"/apps/catalog/console/", "/console/"} {
		for _, tc := range []struct {
			method, path string
			status       int
			body         string
		}{
			{"GET", "resources/products", 200, `<base href="/apps/catalog/console/">`},
			{"GET", strings.TrimPrefix(assets[0], "static/dist/"), 200, ""},
			{"HEAD", "history", 200, ""},
			{"GET", "assets/missing.css", 404, ""},
			{"POST", "", 405, ""},
		} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, prefix+tc.path, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || tc.method == "HEAD" && w.Body.Len() != 0 {
				t.Fatalf("%s %s: %d", tc.method, prefix+tc.path, w.Code)
			}
		}
	}
}

func TestConsoleAccess(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY); INSERT INTO items VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	opts := Options{Module: "shop", Prefix: "/apps/shop/", Base: engine.Config{
		Refresh: time.Hour,
		Policy:  func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
	}}
	open := func(o Options) *Workspace {
		t.Helper()
		w, err := Open(t.Context(), db, sqlite.Dialect{}, o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.live.Load().engine.Retire)
		return w
	}
	opts.Base.Management = &engine.Management{Queries: gql.Fields{
		"schemaSnapshot": {Type: gql.String, Resolve: func(gql.ResolveParams) (any, error) { return "snapshot", nil }},
	}}
	off := open(opts)
	if err = off.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	mustQuery(t, off, "{items{id}}")
	raw, err := off.live.Load().engine.Introspect(t.Context())
	if err != nil || bytes.Contains(raw, []byte("engineConfig")) || bytes.Contains(raw, []byte("EngineAdmin")) {
		t.Fatal("disabled console exposed management schema", err)
	}
	opts.Enabled = true
	if _, err = Open(t.Context(), db, sqlite.Dialect{}, opts); err == nil {
		t.Fatal("enabled without administrator verification")
	}
	if cols, err := catalog.TableColumns(t.Context(), db, sqlite.Dialect{}, configTable); err != nil || len(cols) != 0 {
		t.Fatal("unexpected configuration table", err)
	}
	actor := ""
	opts.Identify = func(context.Context) (string, error) {
		if actor == "member" {
			return "", engine.ErrFieldDenied
		}
		return actor, nil
	}
	on := open(opts)
	for _, w := range []*Workspace{off, on, open(opts)} {
		if got := mustQuery(t, w, "{schemaSnapshot}")["schemaSnapshot"]; got != "snapshot" {
			t.Fatalf("host management field returned %v", got)
		}
	}
	if len(opts.Base.Management.Queries) != 1 {
		t.Fatal("console modified host management fields")
	}
	opts.Base.Management = &engine.Management{Queries: gql.Fields{"engineConfig": {Type: gql.String}}}
	if _, err = Open(t.Context(), db, sqlite.Dialect{}, opts); err == nil || !strings.Contains(err.Error(), "duplicate management field engineConfig") {
		t.Fatalf("management field conflict: %v", err)
	}
	bundle, err := fs.Glob(assets, "static/dist/assets/*.js")
	if err != nil || len(bundle) == 0 {
		t.Fatal("missing assets", err)
	}
	for _, tc := range []struct {
		user string
		code int
	}{{"", 401}, {"member", 403}, {"editor", 200}, {"member", 403}} {
		actor = tc.user
		for _, file := range []string{"", "resources/items", strings.TrimPrefix(bundle[0], "static/dist/")} {
			for _, h := range []*Workspace{off, on} {
				req := httptest.NewRequest("GET", "/apps/shop/console/"+file, nil)
				out := httptest.NewRecorder()
				h.ServeHTTP(out, req)
				want := tc.code
				if h == off {
					want = 404
				}
				if out.Code != want || out.Header().Get("Cache-Control") != "no-store" || want == 200 && out.Body.Len() == 0 {
					t.Fatalf("user %q, file %q: %d, expected %d", actor, file, out.Code, want)
				}
			}
		}
		mustQuery(t, on, "{items{id}}")
		_, errs := query(t, on, `{engineConfig(module:"shop"){revision}}`)
		if tc.code == 200 {
			if len(errs) != 0 {
				t.Fatal(errs)
			}
		} else {
			if len(errs) != 1 || errs[0]["message"] != "configuration access denied" {
				t.Fatal(errs)
			}
			if _, errs = query(t, on, `mutation{saveEngineConfigDraft(input:{module:"shop",expectedRevision:"0",document:{}}){revision}}`); len(errs) != 1 || errs[0]["message"] != "configuration access denied" {
				t.Fatal(errs)
			}
		}
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + configTable).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
