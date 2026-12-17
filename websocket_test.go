package gql2sql_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestGraphiQLWebSocket(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	c := configured()
	c.Refresh = 10 * time.Millisecond
	e := setup(t, db, sqlite.Dialect{}, c)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, "A")))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{Subprotocols: []string{"graphql-transport-ws"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	type frame struct {
		ID      string          `json:"id,omitempty"`
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload,omitempty"`
	}
	send := func(kind, id, query string) {
		t.Helper()
		f := frame{ID: id, Type: kind}
		if query != "" {
			f.Payload, _ = json.Marshal(map[string]string{"query": query})
		}
		if err := wsjson.Write(ctx, conn, f); err != nil {
			t.Fatal(err)
		}
	}
	receive := func(kind, id string) string {
		t.Helper()
		var f frame
		if err := wsjson.Read(ctx, conn, &f); err != nil {
			t.Fatal(err)
		}
		if f.Type != kind || f.ID != id {
			t.Fatalf("unexpected frame %+v", f)
		}
		return string(f.Payload)
	}
	send("connection_init", "", "")
	receive("connection_ack", "")
	send("subscribe", "live", "subscription{products{name}}")
	if got := receive("next", "live"); !strings.Contains(got, `"products":[]`) {
		t.Fatal(got)
	}
	exec(t, db, "INSERT INTO products VALUES(1,'A','fresh'),(2,'B','private')")
	if got := receive("next", "live"); !strings.Contains(got, "fresh") || strings.Contains(got, "private") {
		t.Fatal(got)
	}
	send("complete", "live", "")
	send("subscribe", "live", "{products{countRows}}")
	receive("next", "live")
	receive("complete", "live")
	send("subscribe", "bad", "{products{unknown_field}}")
	receive("error", "bad")
	const doc = "subscription{products(id:1){name}}"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
	for i, q := range []string{"", doc, ""} {
		id := fmt.Sprint(i)
		if err := wsjson.Write(ctx, conn, frame{ID: id, Type: "subscribe", Payload: json.RawMessage(persistedBody(q, hash, 1, 1))}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if got := receive("error", id); !strings.Contains(got, "PERSISTED_QUERY_NOT_FOUND") {
				t.Fatal(got)
			}
			continue
		}
		if got := receive("next", id); !strings.Contains(got, "fresh") {
			t.Fatal(got)
		}
		send("complete", id, "")
	}
	send("ping", "", "")
	receive("pong", "")
	send("subscribe", "active", doc)
	if got := receive("next", "active"); got != `{"data":{"products":[{"name":"fresh"}]}}` {
		t.Fatal(got)
	}
	e.Retire()
	receive("complete", "active")
	for _, q := range []string{doc, "{products{id}}", `mutation{products(id:1,update:{name:"stale"}){id}}`} {
		send("subscribe", "old", q)
		if got := receive("error", "old"); !strings.Contains(got, "engine configuration changed; reconnect") {
			t.Fatal(got)
		}
	}
	var name string
	if err := db.QueryRow("SELECT name FROM products WHERE id=1").Scan(&name); err != nil || name != "fresh" {
		t.Fatal(name, err)
	}
}
