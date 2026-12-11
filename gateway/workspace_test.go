package gateway_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/gateway"
)

func TestWorkspaceComposition(t *testing.T) {
	ctx := t.Context()
	pool := func(table string) *sql.DB {
		db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "data.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if _, err = db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		return db
	}
	cfg := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	remote, err := engine.New(ctx, pool("customers"), sqlite.Dialect{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	opts := admin.Options{Module: "orders", Base: cfg, Identify: func(context.Context) (string, error) { return "editor", nil }}
	if err = gateway.Register(&opts.Registry, gateway.Config{Services: []gateway.Service{{Name: "crm", Local: remote}}}); err != nil {
		t.Fatal(err)
	}
	w, err := admin.OpenWorkspace(ctx, pool("orders"), sqlite.Dialect{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	execute := func(doc string, success bool) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"query": doc})
		r := httptest.NewRequest("POST", "/graphql", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		w.ServeHTTP(out, r)
		var resp struct {
			Data   map[string]any
			Errors []any
		}
		if err := json.Unmarshal(out.Body.Bytes(), &resp); err != nil || success != (len(resp.Errors) == 0) || success && len(resp.Data) == 0 {
			t.Fatalf("%s: %s", doc, out.Body.String())
		}
		return out.Body.String()
	}
	execute(`mutation{saveEngineConfigDraft(input:{module:"orders",expectedRevision:"0",document:{gateway:{services:["crm"]}}}){revision}}`, true)
	execute(`mutation{publishEngineConfig(input:{module:"orders",expectedRevision:"1",sourceRevision:"1"}){revision}}`, true)
	execute(`{customers{count_rows} orders{count_rows} engineConfig(module:"orders"){loadedRevision}}`, true)
	execute(`mutation{saveEngineConfigDraft(input:{module:"orders",expectedRevision:"2",document:{}}){revision} customers(delete:true,where:{id:{eq:1}}){__typename}}`, false)
	if got := execute(`mutation{saveEngineConfigDraft(input:{module:"orders",expectedRevision:"0",document:{}}){revision}}`, false); !strings.Contains(got, "CONFIG_CONFLICT") {
		t.Fatal(got)
	}
}
