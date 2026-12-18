package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
)

func TestJoinedSearch(t *testing.T) {
	for _, tc := range gatewayDatabases() {
		t.Run(tc.driver, func(t *testing.T) {
			db := tc.open(t)
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			exec("CREATE TABLE documents(id INTEGER PRIMARY KEY,tenant VARCHAR(8),owner_id INTEGER,body TEXT)")
			defer db.Exec("DROP TABLE documents")
			exec(`INSERT INTO documents VALUES (10,'a',10,'orchard trees'),(11,'a',10,'orchard orchard'),(12,'a',10,'forest'),(20,'b',20,'orchard'),(21,'a',20,'forest')`)
			search := engine.Search{Columns: []string{"body"}}
			var oracle string
			switch tc.driver {
			case "sqlite3":
				var enabled bool
				if err := db.QueryRow("SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&enabled); err != nil {
					t.Fatal(err)
				}
				if !enabled {
					t.Skip("requires -tags sqlite_fts5")
				}
				search.Config = "docs_fts"
				exec("CREATE VIRTUAL TABLE docs_fts USING fts5(body,content='documents',content_rowid='id')")
				defer db.Exec("DROP TABLE docs_fts")
				exec("INSERT INTO docs_fts(docs_fts) VALUES('rebuild')")
				oracle = "SELECT id,-bm25(docs_fts) AS score FROM documents JOIN docs_fts ON id=docs_fts.rowid WHERE docs_fts MATCH 'orchard'"
			case "pgx":
				search.Config = "simple"
				oracle = "SELECT id,ts_rank(to_tsvector('simple',body),plainto_tsquery('simple','orchard')) AS score FROM documents WHERE to_tsvector('simple',body) @@ plainto_tsquery('simple','orchard')"
			case "mysql":
				search.Config = "words"
				exec("CREATE FULLTEXT INDEX words ON documents(body)")
				oracle = "SELECT id,MATCH(body) AGAINST('orchard' IN BOOLEAN MODE) AS score FROM documents WHERE MATCH(body) AGAINST('orchard' IN BOOLEAN MODE)"
			}
			var id string
			var rank float64
			if err := db.QueryRow(oracle+" AND tenant='a' AND owner_id=10 ORDER BY score DESC,id LIMIT 1").Scan(&id, &rank); err != nil {
				t.Fatal(err)
			}
			api, err := engine.New(t.Context(), db, tc.d, engine.Config{Resources: []engine.Resource{{Table: "documents", Tenant: "tenant", Fields: []string{"id", "owner_id", "body"}, Search: search}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if ctx.Value(subject{}) == "limited" && slices.Contains(a.Filters, "body") && slices.Contains(a.Reads, "body") {
					return engine.Grant{}, errors.New("denied")
				}
				return engine.Grant{Tenant: "a"}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			f := setup(t, true)
			cfg := f.config
			cfg.Services[1] = gateway.Service{Name: "docs", URL: f.serve("docs", api)}
			for _, key := range []string{"id", "ownerId[]"} {
				cfg.Relations = map[string]string{"orders.Orders.customer": "docs.Documents." + key}
				h, err := gateway.Compose(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				if key == "id" {
					checkGuide(t, h, "Find")
				}
				doc := `query Find($term:String!){orders(orderBy:{id:asc}){customer(search:$term){id}}}`
				if key != "id" {
					doc = `query Find($term:String!){orders(orderBy:{id:asc}){customer(search:$term,orderBy:{searchRank:desc},limit:1){id searchRank}}}`
				}
				vars := map[string]any{"term": "orchard"}
				f.httpCalls.Store(0)
				got := request(t, h, "staff", doc, vars)
				if strings.Contains(got, "errors") || f.httpCalls.Load() != 1 {
					t.Fatal(got, f.httpCalls.Load())
				}
				if key == "id" {
					if !strings.Contains(got, `"orders":[{"customer":{"id":"10"}},{"customer":{"id":"10"}},{"customer":null}]`) {
						t.Fatal(got)
					}
				} else {
					type hit struct {
						ID         string
						SearchRank float32
					}
					type order struct{ Customer []hit }
					var resp struct{ Data struct{ Orders []order } }
					first := order{[]hit{{id, float32(rank)}}}
					if json.Unmarshal([]byte(got), &resp) != nil || !reflect.DeepEqual(resp.Data.Orders, []order{first, first, {[]hit{}}}) {
						t.Fatal(got, id, rank)
					}
				}
				for _, bad := range []struct{ user, term string }{{"limited", "orchard"}, {"staff", ""}} {
					if got := request(t, h, bad.user, doc, map[string]any{"term": bad.term}); !strings.Contains(got, "errors") {
						t.Fatal(got)
					}
				}
			}
		})
	}
}
