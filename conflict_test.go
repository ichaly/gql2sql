package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestConflictGet(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(sqlite.Dialect); ok {
			db = sqliteDB(t)
		}
		exec(t, db, "CREATE TABLE categories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(32))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE categories") })
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,name VARCHAR(32) NOT NULL UNIQUE,category_id INTEGER,FOREIGN KEY(category_id) REFERENCES categories(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		type deny struct{}
		cfg := engine.Config{Discovery: &engine.Discovery{}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == ctx.Value(deny{}) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		e := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		insert := `mutation Add($name:String!){products(insert:{id:1,name:$name},onConflict:get){id name}}`
		// All transactions start with the same missing key. Only the winner's payload may survive.
		const clients = 8
		start := make(chan struct{})
		var wg sync.WaitGroup
		answers := make([]string, clients)
		for i := range clients {
			wg.Go(func() {
				<-start
				res := e.Execute(ctx, insert, "", map[string]any{"name": fmt.Sprintf("choice-%d", i)})
				if len(res.Errors) > 0 {
					t.Error(res.Errors)
					return
				}
				data, _ := json.Marshal(res.Data)
				answers[i] = string(data)
			})
		}
		close(start)
		wg.Wait()
		var name string
		if err := db.QueryRow("SELECT name FROM products WHERE id=1").Scan(&name); err != nil {
			t.Fatal(err)
		}
		for _, answer := range answers {
			if !strings.HasPrefix(name, "choice-") || answer != fmt.Sprintf(`{"products":[{"id":"1","name":"%s"}]}`, name) {
				t.Fatal(answer, name)
			}
		}
		for _, op := range []string{"create", "list"} {
			if res := e.Execute(context.WithValue(ctx, deny{}, op), insert, "", map[string]any{"name": "forbidden"}); len(res.Errors) == 0 {
				t.Fatal(op, res.Data)
			}
		}
		foreign := success(t, e.Execute(context.WithValue(ctx, identity{}, "B"), insert, "", map[string]any{"name": "other"}))
		if len(foreign["products"].([]any)) != 0 {
			t.Fatal("foreign record returned")
		}
		for _, args := range []string{`insert:{id:2,name:"` + name + `"}`, `id:1,update:{name:"forbidden"}`, `upsert:{id:1,name:"forbidden"}`, `insert:{name:"missing"}`, `insert:[{id:1,name:"x"},{id:2,name:"y"}]`} {
			if result := e.Execute(ctx, "mutation{products("+args+",onConflict:get){id}}", "", nil); len(result.Errors) == 0 {
				t.Fatal(args, result.Data)
			}
		}
		for _, id := range []int{1, 2} {
			doc := fmt.Sprintf(`mutation{products(insert:{id:%d,name:"nested",category:{insert:{id:7,name:"new"}}},onConflict:get){id}}`, id)
			success(t, e.Execute(ctx, doc, "", nil))
			var count int
			if err := db.QueryRow("SELECT count(*) FROM categories").Scan(&count); err != nil || count != id-1 {
				t.Fatal(err, count)
			}
		}
		if _, ok := d.(postgres.Dialect); ok {
			t.Run("statement snapshot", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				var pid int
				if err = tx.QueryRowContext(ctx, "INSERT INTO products(id,tenant_id,name) VALUES(9,'A','winner') RETURNING pg_backend_pid()").Scan(&pid); err != nil {
					t.Fatal(err)
				}
				done := make(chan *gql.Result, 1)
				go func() {
					done <- e.Execute(ctx, `mutation{products(insert:{id:9,name:"late"},onConflict:get){name}}`, "", nil)
				}()
				// Commit only after the loser's INSERT has taken its snapshot and is waiting on our transaction.
				for {
					var blocked bool
					if err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked); err != nil {
						t.Fatal(err)
					}
					if blocked {
						break
					}
					select {
					case result := <-done:
						t.Fatalf("insert did not wait: %v", result.Errors)
					case <-time.After(5 * time.Millisecond):
					}
				}
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
				data := success(t, <-done)
				if got, _ := json.Marshal(data); string(got) != `{"products":[{"name":"winner"}]}` {
					t.Fatal(string(got))
				}
			})
		}
		var final string
		if err := db.QueryRow("SELECT name FROM products WHERE id=1").Scan(&final); err != nil || name != final {
			t.Fatal(err, final)
		}
	})
}
