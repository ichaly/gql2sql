package admin_test

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/mattn/go-sqlite3"
)

func TestPublish(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, label_id INTEGER, secondary_id INTEGER REFERENCES labels(id));CREATE TABLE labels(id INTEGER PRIMARY KEY); INSERT INTO items(id,label_id) VALUES(1,5);INSERT INTO labels VALUES(5)"); err != nil {
		t.Fatal(err)
	}
	allowed := true
	path := filepath.Join(t.TempDir(), "relations.json")
	open := func() *admin.Server {
		s, err := admin.Open(t.Context(), db, sqlite.Dialect{}, engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}, path, func(context.Context) bool { return allowed })
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	config := func(method, url, body, tag string, code int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", tag)
		w := httptest.NewRecorder()
		s.Settings(w, req)
		if w.Code != code {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		return w
	}
	allowed = false
	config("GET", "/", "", "", 403)
	allowed = true
	if body := config("GET", "/?catalog", "", "", 200).Body.String(); !strings.Contains(body, "label_id") || !strings.Contains(body, `"Target":"id"`) {
		t.Fatal(body)
	}
	tag := config("GET", "/", "", "", 200).Header().Get("ETag")
	valid := `{"joins":{"items":{"label":{"column":"label_id","table":"labels"}}}}`
	config("PUT", "/", valid, "", 428)
	config("PUT", "/", `{"policy":{}}`, tag, 422)
	config("PUT", "/", strings.Replace(valid, "label_id", "absent", 1), tag, 422)
	newTag := config("PUT", "/", valid, tag, 204).Header().Get("ETag")
	config("PUT", "/", "{}", tag, 412)
	config("PUT", "/", `{"many":[{}]}`, newTag, 422)
	for _, server := range []*admin.Server{s, open()} {
		req := httptest.NewRequest("POST", "/graphql", strings.NewReader(`{"query":"{items_by_id(id:1){label{id}}}"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), `"label":{"id":"5"}`) {
			t.Fatal(w.Body.String())
		}
	}
	// Simulate a filesystem failure after successful validation.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	config("PUT", "/", "{}", newTag, 500)
	if tag := config("GET", "/", "", "", 200).Header().Get("ETag"); tag != newTag {
		t.Fatal("failed persistence replaced live config")
	}

}
