package gql2sql_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestRegisteredOperations(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY, tenant TEXT, name TEXT)")
	exec(t, db, "INSERT INTO products VALUES(1,'A','tea'),(2,'B','other')")
	const doc = `fragment Row on Products{id name}
 query Read($id:ID!){products(id:$id){...Row}}
 mutation Write($id:ID!,$name:String!){products(id:$id,update:{name:$name}){...Row}}`
	const stream = "subscription Watch{products{id name}}"
	cfg := configured()
	cfg.Refresh = 20 * time.Millisecond
	cfg.Documents = []string{doc, "query Read{products{id}}"}
	if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, *cfg); err == nil || !strings.Contains(err.Error(), "duplicate registered operation") {
		t.Fatal(err)
	}
	cfg.Documents = []string{doc, doc, stream}
	cfg.MaxRegisteredDefinitions = -1
	if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, *cfg); err == nil || !strings.Contains(err.Error(), "cannot be negative") {
		t.Fatal(err)
	}
	cfg.MaxRegisteredDefinitions = 4
	cfg.Documents = append(cfg.Documents, "{products{id}}")
	if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, *cfg); err != nil {
		if limit, ok := errors.AsType[*engine.DocumentLimitError](err); !ok || limit.Limit != 4 {
			t.Fatal(err)
		}
	} else {
		t.Fatal("anonymous operation exceeded registration limit")
	}
	cfg.Documents = cfg.Documents[:3]
	api := setup(t, db, sqlite.Dialect{}, cfg)
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 5*time.Second)
	defer cancel()
	for _, name := range []string{"Row", "Watch", "Unknown", ""} {
		if len(api.Execute(ctx, "", name, nil).Errors) == 0 {
			t.Fatal(name)
		}
	}
	if _, err := api.Subscribe(ctx, "", "Read", nil); err == nil {
		t.Fatal("query via subscription")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, "A")))
	}))
	defer server.Close()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{Subprotocols: []string{"graphql-transport-ws"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	frame := func(kind, body string) {
		t.Helper()
		var r struct {
			Type    string
			Payload json.RawMessage
		}
		if err := wsjson.Read(ctx, conn, &r); err != nil || r.Type != kind || !strings.Contains(string(r.Payload), body) || strings.Contains(string(r.Payload), "other") {
			t.Fatal(err, r.Type, string(r.Payload))
		}
	}
	send := func(data string) {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageText, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	send(`{"type":"connection_init"}`)
	frame("connection_ack", "")
	send(`{"id":"live","type":"subscribe","payload":{"operationName":"Watch"}}`)
	frame("next", "tea")
	for _, body := range []string{
		`{"operationName":"Write","variables":{"id":1,"name":"coffee"}}`,
		`{"operationName":"Read","variables":{"id":1}}`,
	} {
		req := httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if got := strings.TrimSpace(w.Body.String()); got != `{"data":{"products":[{"id":"1","name":"coffee"}]}}` {
			t.Fatal(got)
		}
	}
	frame("next", "coffee")
}

func BenchmarkDocumentBinding(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY, tenant TEXT, name TEXT)")
	cfg := configured()
	base := setup(b, db, sqlite.Dialect{}, cfg)
	cfg.Documents = []string{"query Product{products(id:1){id name}}"}
	b.Run("rebuild", func(b *testing.B) {
		for b.Loop() {
			_ = setup(b, db, sqlite.Dialect{}, cfg)
		}
	})
	b.Run("shared", func(b *testing.B) {
		for b.Loop() {
			if _, err := base.WithDocuments(cfg.Documents); err != nil {
				b.Fatal(err)
			}
		}
	})
}
