package graphjintest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/console"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	gql "github.com/gql-go/graphql"
	_ "github.com/mattn/go-sqlite3"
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
	customers := pool("customers")
	if _, err := customers.Exec("ALTER TABLE customers ADD COLUMN order_id INTEGER; INSERT INTO customers VALUES (1,10),(2,10),(3,20); ALTER TABLE customers ADD COLUMN engine_config TEXT DEFAULT 'local'"); err != nil {
		t.Fatal(err)
	}
	if _, err := customers.Exec("CREATE TABLE engine_admin_notes(id INTEGER PRIMARY KEY,label TEXT); INSERT INTO engine_admin_notes VALUES(1,'entry')"); err != nil {
		t.Fatal(err)
	}
	crm := cfg
	crm.Management = &engine.Management{Queries: gql.Fields{"schemaSnapshot": {Type: gql.NewObject(gql.ObjectConfig{Name: "RemoteSnapshot", Fields: gql.Fields{"version": {Type: gql.String}}})}}}
	crm.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "customers", Search: engine.Search{Columns: []string{"id"}, CrossField: true}}}}
	remote, err := engine.New(ctx, customers, sqlite.Dialect{}, crm)
	if err != nil {
		t.Fatal(err)
	}
	opts := console.Options{Enabled: true, Module: "orders", Base: cfg, Identify: func(context.Context) (string, error) { return "editor", nil }}
	opts.Registry.Gateway = gateway.Config{Services: []gateway.Service{{Name: "crm", Local: remote}, {Name: "unused", Local: remote}}}
	orders := pool("orders")
	if _, err := orders.Exec("INSERT INTO orders VALUES (10),(30)"); err != nil {
		t.Fatal(err)
	}
	w, err := console.Open(ctx, orders, sqlite.Dialect{}, opts)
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
	sources := func(revision string, want ...string) {
		t.Helper()
		data := execute(`{engineConfig(module:"orders"){loadedRevision loadedSources bindings{services}}}`, true)
		var response struct {
			Data struct {
				EngineConfig struct {
					LoadedRevision string
					LoadedSources  []string
					Bindings       struct{ Services []string }
				}
			}
		}
		if err := json.Unmarshal([]byte(data), &response); err != nil {
			t.Fatal(err)
		}
		state := response.Data.EngineConfig
		if state.LoadedRevision != revision || !slices.Equal(state.LoadedSources, want) || !slices.Equal(state.Bindings.Services, []string{"crm", "unused"}) {
			t.Fatal(data)
		}
	}
	sources("0", "orders")
	const document = `{
        resources:[{table:"orders",references:[{name:"recipients",column:"id"}]}],
        gateway:{services:["crm"],relations:[{from:"orders.Orders.recipients",to:"crm.Customers.orderId[]"}]}
    }`
	preview := execute(`{previewEngineConfig(input:{module:"orders",document:`+document+`}){previewId added}}`, true)
	execute(`mutation{saveEngineConfigDraft(input:{module:"orders",expectedRevision:"0",document:`+document+`}){revision}}`, true)
	sources("0", "orders")
	var reviewed struct {
		Data struct {
			PreviewEngineConfig struct {
				PreviewID string
				Added     []string
			}
		}
	}
	if err := json.Unmarshal([]byte(preview), &reviewed); err != nil || reviewed.Data.PreviewEngineConfig.PreviewID == "" {
		t.Fatal(err, preview)
	}
	if strings.Contains(preview, "RemoteSnapshot.version") {
		t.Fatal(preview)
	}
	for _, coord := range []string{"Query.customers(search:)", "Orders.recipients(search:)", "Customers.engineConfig", "Query.engineAdminNotes", "EngineAdminNotes.label", "EngineAdminNotesWhere.label"} {
		if !slices.Contains(reviewed.Data.PreviewEngineConfig.Added, coord) {
			t.Fatal(coord, preview)
		}
	}
	execute(`mutation{publishEngineConfig(input:{module:"orders",expectedRevision:"1",sourceRevision:"1",previewId:"`+reviewed.Data.PreviewEngineConfig.PreviewID+`"}){revision}}`, true)
	sources("2", "orders", "crm")
	if got := execute(`{private:__type(name:"RemoteSnapshot"){name} business:__type(name:"EngineAdminNotes"){name}}`, true); !strings.Contains(got, `"private":null`) || !strings.Contains(got, `"business":{"name":"EngineAdminNotes"}`) {
		t.Fatal(got)
	}
	if got := execute(`{engineAdminNotes(id:1){id label}}`, true); !strings.Contains(got, `"engineAdminNotes":[{"id":"1","label":"entry"}]`) {
		t.Fatal(got)
	}
	if got := execute(`{customers{countRows} orders{countRows} engineConfig(module:"orders"){loadedRevision}}`, true); !strings.Contains(got, `"customers":[{"countRows":"3"}]`) || !strings.Contains(got, `"orders":[{"countRows":"2"}]`) || !strings.Contains(got, `"engineConfig":{"loadedRevision":"2"}`) {
		t.Fatal(got)
	}
	if got := execute(`{orders(orderBy:{id:asc}){recipients(search:"2"){id}}}`, true); !strings.Contains(got, `"recipients":[{"id":"2"}]`) || !strings.Contains(got, `"recipients":[]`) {
		t.Fatal(got)
	}
	if got := execute(`{orders(orderBy:{id:asc}){recipients(orderBy:{id:desc}){id}}}`, true); !strings.Contains(got, `"recipients":[{"id":"2"},{"id":"1"}]`) || !strings.Contains(got, `"recipients":[]`) {
		t.Fatal(got)
	}
	if got := execute(`mutation{saveEngineConfigDraft(input:{module:"orders",expectedRevision:"2",document:{}}){revision} customers(delete:true,where:{id:{eq:1}}){__typename}}`, false); !strings.Contains(got, "configuration mutation must execute alone") {
		t.Fatal(got)
	}
	var count int
	if err := customers.QueryRow("SELECT COUNT(*) FROM customers WHERE id=1").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if got := execute(`{engineConfig(module:"orders"){revision}}`, true); !strings.Contains(got, `"revision":"2"`) {
		t.Fatal(got)
	}
	if got := execute(`mutation{saveEngineConfigDraft(input:{module:"orders",expectedRevision:"0",document:{}}){revision}}`, false); !strings.Contains(got, "CONFIG_CONFLICT") {
		t.Fatal(got)
	}

	// A business-only instance must still use the published joins without serving either admin schema.
	opts.Enabled, opts.Identify = false, nil
	w, err = console.Open(ctx, orders, sqlite.Dialect{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := execute(`{orders(orderBy:{id:asc}){id recipients(orderBy:{id:desc}){id}}}`, true); !strings.Contains(got, `"orders":[{"id":"10","recipients":[{"id":"2"},{"id":"1"}]},{"id":"30","recipients":[]}]`) {
		t.Fatal(got)
	}
	if got := execute(`{__schema{queryType{fields{name}} mutationType{fields{name}}}}`, true); strings.Contains(got, "engineConfig") || strings.Contains(got, "schemaSnapshot") || strings.Contains(got, "saveEngineConfigDraft") {
		t.Fatal(got)
	}
	execute(`{engineConfig(module:"orders"){revision}}`, false)
}
