package gateway_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	_ "github.com/mattn/go-sqlite3"
)

func TestTwoServices(t *testing.T) {
	certs := x509.NewCertPool()
	var services []gateway.Service
	for _, name := range []string{"Book", "Product"} {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		defer db.Close()
		if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY);INSERT INTO items VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		e, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Refresh: time.Second, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Resources: []engine.Resource{{Name: name, PublicName: strings.ToLower(name) + "s", Table: "items", Fields: []string{"id"}}}})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewTLSServer(e)
		defer srv.Close()
		certs.AddCert(srv.Certificate())
		services = append(services, gateway.Service{Name: name, URL: srv.URL})
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: certs, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	h, err := gateway.Compose(t.Context(), gateway.Config{Services: services, Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	schema := httptest.NewRequest("POST", "/", strings.NewReader(`{"query":"{__schema{directives{name}}}"}`))
	schema.Header.Set("Content-Type", "application/json")
	introspection := httptest.NewRecorder()
	h.ServeHTTP(introspection, schema)
	if body := introspection.Body.String(); !strings.Contains(body, `"include"`) || strings.Contains(body, `"columns"`) || strings.Contains(body, `"errors"`) {
		t.Fatal(body)
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"query":"{books{countRows} products{countRows}}"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var body struct {
		Data map[string][]map[string]string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Data["books"][0]["countRows"] != "1" || body.Data["products"][0]["countRows"] != "1" {
		t.Fatal(w.Code, w.Body.String(), err)
	}
}

func TestGatewayPublicSchema(t *testing.T) {
	f := setup(t, true)
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	const doc = `{__schema{queryType{fields{name}} directives{name}} __type(name:"Node"){name}}`
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got := request(t, h, "staff", doc, nil)
			for _, bad := range []string{`"name":"node"`, `"name":"Node"`, `"name":"defer"`, `"name":"columns"`, `"errors"`} {
				if strings.Contains(got, bad) {
					t.Error(got)
				}
			}
			if !strings.Contains(got, `"__type":null`) || !strings.Contains(got, `"name":"orders"`) || !strings.Contains(got, `"name":"customers"`) {
				t.Error(got)
			}
		})
	}
	wg.Wait()
	if got := request(t, h, "staff", `{node:orders(id:1){id}}`, nil); got != `{"data":{"node":[{"id":"1"}]}}` {
		t.Fatal(got)
	}
	for _, q := range []string{`{node(id:"123"){id}}`, `{orders{... on Orders @defer {id}}}`} {
		got := request(t, h, "staff", q, nil)
		if !strings.Contains(got, `"data":null`) || !strings.Contains(got, "GRAPHQL_VALIDATION_FAILED") {
			t.Fatal(got)
		}
	}
}

func TestNodeResource(t *testing.T) {
	db := gatewayDatabases()[0].open(t)
	if _, err := db.Exec("CREATE TABLE node(id INTEGER PRIMARY KEY,name TEXT);INSERT INTO node VALUES(1,'real')"); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{{Table: "node", Fields: []string{"id", "name"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer api.Retire()
	if h, err := gateway.Compose(t.Context(), gateway.Config{Services: []gateway.Service{{Name: "graph", Local: api}}}); h != nil || err == nil || !strings.Contains(err.Error(), "Query.node conflicts") {
		t.Fatal(h, err)
	}
}
