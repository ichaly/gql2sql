package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestSnapshotRestore(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, fields, seed string }{
			{"shelves", "name TEXT", "(1,'A','public'),(2,'B','hidden')"},
			{"books", "title TEXT NOT NULL,note TEXT,shelf_id INTEGER,FOREIGN KEY(shelf_id) REFERENCES shelves(id)", "(1,'A','now','current',NULL),(2,'B','other',NULL,NULL)"},
			{"revisions", "book_id INTEGER,title TEXT,note TEXT,shelf_id INTEGER", "(1,'A',1,'old',NULL,1),(2,'B',1,'private',NULL,1),(3,'A',2,'wrong',NULL,NULL),(4,'A',1,'foreign',NULL,2),(5,'A',1,'clear','text',NULL),(6,'A',1,'blocked',NULL,1)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),"+table.fields+")")
			defer exec(t, db, "DROP TABLE "+table.name)
			exec(t, db, "INSERT INTO "+table.name+" VALUES "+table.seed)
		}
		type deny struct{}
		cfg := engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "revisions", Operations: []string{"list"}}}}, Extensions: []engine.Extension{func(s *engine.Schema) error {
			return s.Restore("books", "revisions", "book_id", "title", "note", "shelf_id")
		}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if a.PublicName == "revisions" {
				if ctx.Value(deny{}) == "different" {
					g.Tenant = "B"
				}
				if ctx.Value(deny{}) == "read" && slices.Contains(a.Reads, "note") {
					return g, errors.New("hidden")
				}
				g.MatchAny = []map[string]any{{"id": 1}, {"id": 2}, {"id": 3}, {"id": 4}, {"id": 5}}
			}
			if a.PublicName == "books" && a.Action == "update" && ctx.Value(deny{}) == "write" && slices.Contains(a.Inputs, "note") {
				return g, errors.New("denied")
			}
			return g, err
		}}
		bad := cfg
		for _, column := range []string{"id", "missing", "tenant_id", "book_id"} {
			bad.Extensions = []engine.Extension{func(s *engine.Schema) error { return s.Restore("books", "revisions", "book_id", column) }}
			if _, err := engine.New(t.Context(), db, d, bad); err == nil {
				t.Fatal("unexpected snapshot column", column)
			}
		}
		e := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation Recover($v:BooksRestore!){books(restore:$v){id title note shelfId}}`
		vars := func(revision int, prev string) map[string]any {
			return map[string]any{"v": map[string]any{"id": "1", "revision": fmt.Sprint(revision), "expected": map[string]any{"title": map[string]any{"eq": prev}}}}
		}
		for _, tc := range []struct {
			revision    int
			prev, block string
		}{{1, "stale", ""}, {1, "now", "read"}, {1, "now", "write"}, {2, "now", ""}, {2, "now", "different"}, {3, "now", ""}, {4, "now", ""}, {6, "now", ""}, {9, "now", ""}} {
			r := e.Execute(context.WithValue(ctx, deny{}, tc.block), doc, "", vars(tc.revision, tc.prev))
			if len(r.Errors) == 0 {
				t.Fatal(tc, r.Data)
			}
		}
		for _, q := range []string{
			`mutation{books(restore:{id:1,revision:1,expected:{title:{}}}){id}}`,
			`mutation{books(restore:{id:1,revision:1,expected:{}}){id}}`,
			`mutation{books(restore:{id:1,revision:1,expected:{title:{eq:"now"}}},delete:true){id}}`,
			`mutation{a:books(restore:{id:1,revision:1,expected:{title:{eq:"now"}}}){id} b:books(restore:{id:1,revision:4,expected:{title:{eq:"old"}}}){id}}`,
		} {
			if r := e.Execute(ctx, q, "", nil); len(r.Errors) == 0 || r.Errors[0].Extensions["inputPath"] != nil {
				t.Fatal(r.Data, r.Errors)
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, c, doc, "", vars(1, "now"))))
		if string(got) != `{"books":[{"id":"1","note":null,"shelfId":"1","title":"old"}]}` || c.queries.Load() != 4 || c.execs.Load() != 1 {
			t.Fatal(string(got), c.queries.Load(), c.execs.Load())
		}
		silent := strings.Replace(doc, "restore:$v", "restore:$v,returnRows:false", 1)
		got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, c, silent, "", vars(5, "old"))))
		if string(got) != `{"books":[]}` {
			t.Fatal(string(got))
		}
		var count int
		if err := tx.QueryRow("SELECT COUNT(*) FROM books WHERE id=1 AND tenant_id='A' AND shelf_id IS NULL AND title='clear' AND note='text'").Scan(&count); err != nil || count != 1 {
			t.Fatal(err, count)
		}
	})
}
