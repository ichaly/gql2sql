// Local end-to-end fixture. The SQLite database is disposable and bound to loopback.
package main

import (
	"context"
	"database/sql"
	"errors"
	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
	"gitee.com/ichaly/gql2sql/console"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/mattn/go-sqlite3"
	"log"
	"net/http"
	"os"
	"path/filepath"
)

type identity struct{}

func main() {
	dir, err := os.MkdirTemp("", "gql2sql-console-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite3", filepath.Join(dir, "test.db")+"?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE TABLE categories(id INTEGER PRIMARY KEY,name TEXT); CREATE TABLE products(id INTEGER PRIMARY KEY,name TEXT,cost_price SMALLINT,category_id INTEGER,stock INTEGER NOT NULL DEFAULT 0);CREATE TABLE tags(id INTEGER PRIMARY KEY,name TEXT); CREATE TABLE product_tags(product_id INTEGER NOT NULL,tag_id INTEGER NOT NULL,PRIMARY KEY(product_id,tag_id)); INSERT INTO tags VALUES(1,'新品'); INSERT INTO product_tags VALUES(1,1); INSERT INTO categories VALUES(1,'文具'); INSERT INTO products(id,name,cost_price,category_id) VALUES(1,'铅笔',3,1)")
	if err != nil {
		log.Fatal(err)
	}
	opts := admin.Options{Module: "catalog", Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}, Identify: func(ctx context.Context) (string, error) {
		if ctx.Value(identity{}) == "editor" {
			return "editor", nil
		}
		return "", errors.New("unauthorized")
	}}
	w, err := admin.OpenWorkspace(context.Background(), db, sqlite.Dialect{}, opts)
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, base := range []string{"/", "/tools/gql/"} {
		ui, err := console.UI(base, "catalog")
		if err != nil {
			log.Fatal(err)
		}
		mux.Handle(base+"console/", ui)
		mux.HandleFunc(base+"graphql", func(out http.ResponseWriter, r *http.Request) {
			w.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), identity{}, r.Header.Get("X-Test-Actor"))))
		})
	}
	port := os.Getenv("GQL2SQL_TEST_PORT")
	if port == "" {
		port = "18473"
	}
	log.Fatal(http.ListenAndServe("127.0.0.1:"+port, mux))
}
