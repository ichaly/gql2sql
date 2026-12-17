package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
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
		answers := conflictWriters(t, ctx, e, insert)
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
		for _, args := range []string{`insert:{id:2,name:"` + name + `"}`, `id:1,update:{name:"forbidden"}`, `upsert:{id:1,name:"forbidden"}`, `insert:[{id:1,name:"x"},{id:2,name:"y"}]`} {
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
			checkConflictWait(t, ctx, db, e, "INSERT INTO products(id,tenant_id,name) VALUES(9,'A','winner')", `mutation{products(insert:{id:9,name:"late"},onConflict:get){name}}`, `{"products":[{"name":"winner"}]}`)
		}
		var final string
		if err := db.QueryRow("SELECT name FROM products WHERE id=1").Scan(&final); err != nil || name != final {
			t.Fatal(err, final)
		}
	})
}

func TestUniqueConflictGet(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(sqlite.Dialect); ok {
			db = sqliteDB(t)
		}
		exec(t, db, "CREATE TABLE contacts(id "+generatedKeyType(d)+",tenant_id VARCHAR(8) NOT NULL,email VARCHAR(128) UNIQUE,region VARCHAR(10),local_no VARCHAR(20),name VARCHAR(60) NOT NULL,UNIQUE(region,local_no))")
		defer exec(t, db, "DROP TABLE contacts")
		if _, ok := d.(mysql.Dialect); ok {
			exec(t, db, "CREATE UNIQUE INDEX name_prefix ON contacts(name(16))")
			exec(t, db, "ALTER TABLE contacts RENAME INDEX email TO contact_address")
		}
		type denyFilter struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(denyFilter{}) == true && slices.Contains(a.Filters, "email") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		live := setup(t, db, d, &cfg)
		e := restoredEngine(t, db, d, cfg, live)
		const doc = `mutation Add($name:String!){contacts(insert:{email:"group@example.invalid",name:$name},onConflict:get){id name}}`
		const both = `mutation{contacts(insert:{email:"second@example.invalid",region:"US",localNo:"123",name:"ambiguous"},onConflict:get){id}}`
		const missing = `mutation{contacts(insert:{email:null,name:"missing"},onConflict:get){id}}`
		for _, bad := range []string{missing, both} {
			c := &counting{Runner: db}
			if len(e.ExecuteOn(ctx, c, bad, "", nil).Errors) == 0 || c.queries.Load()+c.execs.Load() != 0 {
				t.Fatal("invalid target executed SQL")
			}
		}
		schema, err := e.Introspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var writes int32
		if _, ok := d.(mysql.Dialect); ok {
			writes = 1
			// A prefix is neither a complete lookup key nor a duplicate of the email index.
			if strings.Contains(string(schema), "contact_address") || strings.Contains(string(schema), "非空唯一键：email、localNo + region、name") {
				t.Fatal("prefix exposed")
			}
			c := &counting{Runner: db}
			if r := e.ExecuteOn(ctx, c, `mutation{contacts(insert:{name:"prefix"},onConflict:get){id}}`, "", nil); len(r.Errors) != 1 || c.queries.Load()+c.execs.Load() != 0 {
				t.Fatal(r.Errors)
			}
			exec(t, db, "INSERT INTO contacts(tenant_id,email,name) VALUES('A','prefix@example.invalid','0123456789abcdef1')")
			if r := e.Execute(ctx, doc, "", map[string]any{"name": "0123456789abcdef2"}); len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || r.Data != nil {
				t.Fatal("unrelated duplicate", r.Errors, r.Data)
			}

		}
		if !strings.Contains(string(schema), "localNo + region") {
			t.Fatal("missing unique target in introspection")
		}
		if _, ok := d.(postgres.Dialect); ok {
			checkConflictWait(t, ctx, db, e, "INSERT INTO contacts(tenant_id,email,name) VALUES('A','wait@example.invalid','winner')", `mutation{contacts(insert:{email:"wait@example.invalid",name:"late"},onConflict:get){name}}`, `{"contacts":[{"name":"winner"}]}`)
		}
		denied := func() {
			t.Helper()
			if len(e.Execute(context.WithValue(ctx, denyFilter{}, true), doc, "", map[string]any{"name": "forbidden"}).Errors) == 0 {
				t.Fatal("unique filter bypass")
			}
		}
		denied()
		answers := conflictWriters(t, ctx, e, doc)
		denied()
		var id int
		var name string
		if err := db.QueryRow("SELECT id,name FROM contacts WHERE email='group@example.invalid'").Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		for _, answer := range answers {
			if !strings.HasPrefix(name, "choice-") || answer != fmt.Sprintf(`{"contacts":[{"id":"%d","name":"%s"}]}`, id, name) {
				t.Fatal("different winner", answer, name)
			}
		}
		if rows := success(t, e.Execute(context.WithValue(ctx, identity{}, "B"), doc, "", map[string]any{"name": "other"}))["contacts"].([]any); len(rows) != 0 {
			t.Fatal("cross-tenant unique match")
		}
		const pair = `mutation Add($name:String!){contacts(insert:{region:"US",localNo:"123",name:$name},onConflict:get){name}}`
		for _, name := range []string{"original", "ignored"} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			c := &counting{Runner: tx}
			result := e.ExecuteOn(ctx, c, pair, "", map[string]any{"name": name})
			if len(result.Errors) != 0 {
				tx.Rollback()
				t.Fatal(result.Errors)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(result.Data)
			if string(data) != `{"contacts":[{"name":"original"}]}` || c.queries.Load() != 2-writes || c.execs.Load() != writes {
				t.Fatal(string(data), c.queries.Load(), c.execs.Load())
			}
		}
	})
}

func checkConflictWait(t *testing.T, ctx context.Context, db *sql.DB, e *engine.Engine, insert, doc, want string) {
	t.Run("statement snapshot", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var pid int
		if err = tx.QueryRowContext(ctx, insert+" RETURNING pg_backend_pid()").Scan(&pid); err != nil {
			t.Fatal(err)
		}
		done := make(chan *gql.Result, 1)
		go func() {
			done <- e.Execute(ctx, doc, "", nil)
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
		if got, _ := json.Marshal(data); string(got) != want {
			t.Fatal(string(got))
		}
	})
}

func conflictWriters(t *testing.T, ctx context.Context, e *engine.Engine, doc string) []string {
	const clients = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	answers := make([]string, clients)
	for i := range clients {
		wg.Go(func() {
			<-start
			res := e.Execute(ctx, doc, "", map[string]any{"name": fmt.Sprintf("choice-%d", i)})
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
	return answers
}

func TestPresetConflictGet(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE registrations(id "+generatedKeyType(d)+",region VARCHAR(8) NOT NULL,code VARCHAR(10) NOT NULL,name VARCHAR(32),UNIQUE(region,code))")
		defer exec(t, db, "DROP TABLE registrations")
		type tenant struct{}
		type restricted struct{}
		cfg := engine.Config{Resources: []engine.Resource{{Table: "registrations", Fields: []string{"id", "region", "code", "name"}, Writable: []string{"code", "name"}, Presets: []string{"region"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "create" {
				return engine.Grant{Match: map[string]any{"region": ctx.Value(tenant{})}}, nil
			}
			if ctx.Value(restricted{}) != nil && slices.Contains(a.Filters, "region") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{}, nil
		}}
		api := setup(t, db, d, &cfg)
		schema, err := api.Introspect(t.Context())
		if err != nil || !strings.Contains(string(schema), "code + region（服务端）") {
			t.Fatal("missing preset key", err)
		}
		const doc = `mutation Add($name:String!){registrations(insert:{code:"42",name:$name},onConflict:get){region code name}}`
		c := &counting{Runner: db}
		for i, region := range []string{"A", "B", "A", "B"} {
			ctx := context.WithValue(t.Context(), tenant{}, region)
			name := region
			if i >= 2 {
				name = "changed"
			}
			before := c.queries.Load() + c.execs.Load()
			result := success(t, api.ExecuteOn(ctx, c, doc, "", map[string]any{"name": name}))
			got, _ := json.Marshal(result)
			if string(got) != fmt.Sprintf(`{"registrations":[{"code":"42","name":"%s","region":"%s"}]}`, region, region) || c.queries.Load()+c.execs.Load() != before+2 {
				t.Fatal(string(got), before, c.queries.Load(), c.execs.Load())
			}
		}
		ctx := context.WithValue(context.WithValue(t.Context(), tenant{}, "C"), restricted{}, true)
		r := api.Execute(ctx, doc, "", map[string]any{"name": "hidden"})
		if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "access denied" {
			t.Fatal(r.Data, r.Errors)
		}
		var count, correct int
		if err := db.QueryRow("SELECT COUNT(*),SUM(CASE WHEN region=name AND code='42' THEN 1 ELSE 0 END) FROM registrations").Scan(&count, &correct); err != nil || count != 2 || correct != 2 {
			t.Fatal(count, correct, err)
		}
	})
}
