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
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/gateway"
	_ "github.com/mattn/go-sqlite3"
)

func TestTwoServices(t *testing.T) {
	certs := x509.NewCertPool()
	var urls []string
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
		urls = append(urls, srv.URL)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: certs, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	h, err := gateway.New(t.Context(), urls, transport)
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
