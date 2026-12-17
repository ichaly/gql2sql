package graphjintest

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

func TestCompilerSystemSubscriptions(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/system_subs_test.go", 6, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		if docs[178] != docs[183] || !strings.Contains(docs[160], "owner_ref") || !strings.Contains(docs[89], "gj_event_test_cursor") {
			t.Fatal("unexpected subscription fixtures")
		}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		exec("CREATE TABLE stream_docs(id VARCHAR(8) PRIMARY KEY,owner_ref VARCHAR(20) NOT NULL,title VARCHAR(20) NOT NULL)")
		t.Cleanup(func() { exec("DROP TABLE stream_docs") })
		exec("INSERT INTO stream_docs VALUES ('a','user-1','one'),('b','user-2','two')")
		type owner struct{}
		type row = map[string]any
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		t.Cleanup(cancel)
		api, err := engine.New(ctx, db, d.dialect, engine.Config{
			Refresh:   10 * time.Millisecond,
			Resources: []engine.Resource{{Table: "stream_docs", PublicName: "docs", Fields: []string{"id", "owner_ref", "title"}}},
			Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
				return engine.Grant{Match: row{"owner_ref": ctx.Value(owner{}).(string)}}, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		// GraphQL allows one subscription root. Independent streams own their positions.
		if !strings.Contains(docs[282], "gj_alpha_cursor") || !strings.Contains(docs[282], "gj_beta_cursor") {
			t.Fatal("expected named root cursors")
		}
		if _, err := api.Subscribe(context.WithValue(ctx, owner{}, "user-1"), "subscription roots { alpha:docs {id cursor} beta:docs {id cursor} }", "", nil); err == nil || !strings.Contains(err.Error(), "subscription requires one root field") {
			t.Fatal("multiple subscription roots", err)
		}
		const tail = "subscription stream($pos:ID) { docs(follow:true,limit:1,after:$pos,orderBy:{id:asc}) { id title cursor } }"
		type reader struct {
			user, cursor   string
			snapshot, tail <-chan *gql.Result
		}
		readers := []reader{{user: "user-1"}, {user: "user-2"}}
		for i := range readers {
			r := &readers[i]
			subscribe := func(doc string) <-chan *gql.Result {
				c, stop := context.WithCancel(context.WithValue(ctx, owner{}, r.user))
				stream, err := api.Subscribe(c, doc, "", nil)
				if err != nil {
					stop()
					t.Fatal(err)
				}
				t.Cleanup(func() { stopStream(t, stop, stream) })
				return stream
			}
			r.snapshot = subscribe(strings.ReplaceAll(docs[178], "order_by", "orderBy"))
			r.tail = subscribe(tail)
		}
		for n := 1; n <= 2; n++ {
			if n == 2 {
				exec("INSERT INTO stream_docs VALUES ('c','user-1','three'),('d','user-2','four')")
			}
			for i := range readers {
				r := &readers[i]
				rows, err := db.QueryContext(ctx, "SELECT id,title FROM stream_docs WHERE owner_ref="+d.dialect.Bind(1)+" ORDER BY id", r.user)
				if err != nil {
					t.Fatal(err)
				}
				var want []row
				for rows.Next() {
					var id, title string
					if err := rows.Scan(&id, &title); err != nil {
						rows.Close()
						t.Fatal(err)
					}
					want = append(want, row{"id": id, "title": title})
				}
				rows.Close()
				if rows.Err() != nil || len(want) != n {
					t.Fatal(rows.Err(), want)
				}
				checkFrame(t, ctx, r.snapshot, row{"docs": want})
				// A new request with the previous position must match the running stream.
				const page = "query Page($pos:ID){docs(after:$pos,limit:1,orderBy:{id:asc}){id title cursor}}"
				var vars row
				if n > 1 {
					vars = row{"pos": r.cursor}
					other := context.WithValue(ctx, owner{}, readers[1-i].user)
					counter := &queryCounter{Runner: db}
					if result := api.ExecuteOn(other, counter, page, "", vars); len(result.Errors) == 0 || counter.statements != 0 {
						t.Fatal("cursor crossed identities", result, counter.statements)
					}
				}
				result := api.Execute(context.WithValue(ctx, owner{}, r.user), page, "", vars)
				if len(result.Errors) > 0 {
					t.Fatal(result.Errors)
				}
				items := result.Data.(row)["docs"].([]any)
				if len(items) != 1 {
					t.Fatal(items)
				}
				token, _ := items[0].(row)["cursor"].(string)
				if token == "" || token == r.cursor {
					t.Fatal("cursor did not advance")
				}
				r.cursor = token
				want[n-1]["cursor"] = token
				expected := row{"docs": want[n-1:]}
				if !reflect.DeepEqual(items[0], want[n-1]) {
					t.Fatal(items, expected)
				}
				checkFrame(t, ctx, r.tail, expected)
				if n > 1 {
					reconnect, stop := context.WithCancel(context.WithValue(ctx, owner{}, r.user))
					stream, err := api.Subscribe(reconnect, tail, "", vars)
					if err != nil {
						stop()
						t.Fatal(err)
					}
					checkFrame(t, ctx, stream, expected)
					stopStream(t, stop, stream)
				}
			}
		}
	})
}
