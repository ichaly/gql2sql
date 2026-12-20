package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestMutationScope(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES(1,'A','original')")
		cfg := configured()
		var enters, exits int
		var fail string
		cfg.Authenticate = func(ctx context.Context, _ engine.Runner) (context.Context, error) {
			if fail == "auth" {
				return nil, nil
			}
			return context.WithValue(ctx, identity{}, "A"), nil
		}
		cfg.MutationScope = func(ctx context.Context, r engine.Runner) (func() error, error) {
			enters++
			if _, ok := r.(*sql.Tx); !ok || ctx.Value(identity{}) != "A" {
				t.Fatal("missing transaction or authenticated identity")
			}
			if fail == "enter" {
				return nil, errors.New("private detail")
			}
			return func() error {
				exits++
				if fail == "exit" {
					return errors.New("private detail")
				}
				return nil
			}, nil
		}
		api := setup(t, db, d, cfg)
		const doc = `mutation{a:products(id:1,update:{name:"first"}){id} b:products(id:1,update:{name:"second"}){id}}`
		ctx := t.Context()
		success(t, api.Execute(ctx, `{products{id}}`, "", nil))
		for _, step := range []string{"auth", "enter", "exit"} {
			fail = step
			res := api.Execute(ctx, doc, "", nil)
			if res.Data != nil || len(res.Errors) != 1 || step != "auth" && res.Errors[0].Message != "operation failed" {
				t.Fatal(step, res)
			}
			var name string
			if err := db.QueryRow("SELECT name FROM products WHERE id=1").Scan(&name); err != nil || name != "original" {
				t.Fatal(name, err)
			}
		}
		fail = ""
		success(t, api.Execute(ctx, doc, "", nil))
		if enters != 3 || exits != 2 {
			t.Fatal(enters, exits)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if res := api.ExecuteOn(ctx, tx, `mutation{products(id:1,update:{name:"bad"},delete:true){id}}`, "", nil); len(res.Errors) == 0 || enters != 4 || exits != 3 {
			t.Fatal(res, enters, exits)
		}
		var name string
		if err := tx.QueryRow("SELECT name FROM products WHERE id=1").Scan(&name); err != nil || name != "second" {
			t.Fatal(name, err)
		}
	})
}

func TestAfterCommit(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 10*time.Second)
		defer cancel()
		cfg := configured()
		var events []string
		var reports int
		cfg.OnError = func(_ context.Context, err error) {
			if err.Error() == "after commit callback panicked" {
				reports++
			}
		}
		var cleanupFailure bool
		cfg.MutationScope = func(context.Context, engine.Runner) (func() error, error) {
			return func() error {
				if cleanupFailure {
					return errors.New("cleanup")
				}
				return nil
			}, nil
		}
		action := engine.Action{Resource: "Product", Type: gql.Boolean, Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
			if err := engine.AfterCommit(ctx, func() { events = append(events, "first"); panic("private") }); err != nil {
				return nil, err
			}
			if _, err := r.ExecContext(ctx, "INSERT INTO products VALUES (1,'A','queued')"); err != nil {
				return nil, err
			}
			return true, engine.AfterCommit(ctx, func() {
				var name string
				if err := db.QueryRowContext(ctx, "SELECT name FROM products WHERE id=1").Scan(&name); err != nil {
					t.Error(err)
				}
				events = append(events, name)
			})
		}}
		cfg.Actions = map[string]engine.Action{"enqueue": action}
		cfg.Queries = map[string]engine.Action{"probe": action}
		api := setup(t, db, d, cfg)
		const doc = "mutation{enqueue}"
		if len(api.Execute(ctx, "{probe}", "", nil).Errors) == 0 {
			t.Fatal("accepted query notification")
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		denied := api.ExecuteOn(ctx, tx, doc, "", nil)
		tx.Rollback()
		if len(denied.Errors) == 0 {
			t.Fatal("accepted caller-owned transaction")
		}
		cleanupFailure = true
		if len(api.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal("ignored cleanup failure")
		}
		cleanupFailure = false
		if len(api.Execute(ctx, "mutation{a:enqueue b:enqueue}", "", nil).Errors) == 0 || len(events) != 0 || reports != 0 {
			t.Fatal("notified on rollback", events)
		}
		success(t, api.Execute(ctx, "mutation{enqueue products(id:1,update:{name:\"committed\"}){id}}", "", nil))
		if !slices.Equal(events, []string{"first", "committed"}) || reports != 1 {
			t.Fatal(events, reports)
		}
	})
}

func TestAfterCommitDeferredFailure(t *testing.T) {
	db := sqliteDB(t)
	db.SetMaxOpenConns(1)
	exec(t, db, "PRAGMA foreign_keys=ON")
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY, tenant TEXT, name TEXT)")
	exec(t, db, "CREATE TABLE changes(product_id INTEGER REFERENCES products(id) DEFERRABLE INITIALLY DEFERRED)")
	ctx := context.WithValue(t.Context(), identity{}, "A")
	cfg := configured()
	var registered, notified bool
	cfg.Actions = map[string]engine.Action{"record": {Resource: "Product", Type: gql.Boolean, Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		if _, err := r.ExecContext(ctx, "INSERT INTO changes VALUES(1)"); err != nil {
			return nil, err
		}
		err := engine.AfterCommit(ctx, func() { notified = true })
		registered = err == nil
		return true, err
	}}}
	api := setup(t, db, sqlite.Dialect{}, cfg)
	res := api.Execute(ctx, "mutation{record}", "", nil)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM changes").Scan(&n); err != nil || n != 0 || len(res.Errors) == 0 || !registered || notified {
		t.Fatal(err, n, res, registered, notified)
	}
}

func BenchmarkNotification(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	ctx := context.WithValue(b.Context(), identity{}, "A")
	for _, kind := range []string{"empty", "notify"} {
		b.Run(kind, func(b *testing.B) {
			cfg := configured()
			count := 0
			fn := func() { count++ }
			cfg.Actions = map[string]engine.Action{"signal": {Resource: "Product", Type: gql.Boolean, Run: func(ctx context.Context, _ engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
				if kind == "empty" {
					return true, nil
				}
				return true, engine.AfterCommit(ctx, fn)
			}}}
			api := setup(b, db, sqlite.Dialect{}, cfg)
			b.ReportAllocs()
			for b.Loop() {
				success(b, api.Execute(ctx, "mutation{signal}", "", nil))
			}
			if kind == "notify" && count != b.N {
				b.Fatal(count)
			}
		})
	}
}

// GraphJin serv/approvals_test.go:545. A delegated workflow inherits the
// restriction even when the same document is cached for direct execution.
func TestHeldWrites(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES(1,'A','open'),(2,'A','open')")
		cfg := configured()
		cfg.Policy = policy
		api := setup(t, db, d, cfg)
		const doc = `query Read($id:ID!){products(id:$id){name}} mutation Close($id:ID!){products(id:$id,update:{name:"closed"}){name}}`
		ctx := context.WithValue(t.Context(), identity{}, "A")
		held, cancel := context.WithCancel(engine.WithWritesHeld(ctx))
		defer cancel()
		type row = map[string]any
		check := func(result *gql.Result, name string) {
			t.Helper()
			if got := success(t, result); !reflect.DeepEqual(got, row{"products": []any{row{"name": name}}}) {
				t.Fatal(got)
			}
		}
		vars := row{"id": 1}
		check(api.Execute(held, doc, "Read", vars), "open")
		counter := &counting{Runner: db}
		for _, res := range []*gql.Result{api.Execute(held, doc, "Close", vars), api.ExecuteOn(held, counter, doc, "Close", vars)} {
			if res.Data != nil || len(res.Errors) != 1 || res.Errors[0].Message != "mutation requires approval" {
				t.Fatal(res)
			}
		}
		if counter.queries.Load() != 0 || counter.execs.Load() != 0 {
			t.Fatal("blocked operation reached SQL")
		}
		check(api.Execute(ctx, doc, "Close", row{"id": 2}), "closed")
		var a, b string
		if err := db.QueryRow("SELECT a.name,b.name FROM products a JOIN products b ON b.id=2 WHERE a.id=1").Scan(&a, &b); err != nil || a != "open" || b != "closed" {
			t.Fatal(a, b, err)
		}
	})
}

// The selector used to authorize a direct write is also its only SQL predicate.
func TestWritePredicate(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), name VARCHAR(32))")
		defer exec(t, db, "DROP TABLE folders")
		exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), folder_id INTEGER, title VARCHAR(32), score SMALLINT, FOREIGN KEY(folder_id) REFERENCES folders(id))")
		defer exec(t, db, "DROP TABLE entries")
		exec(t, db, "INSERT INTO folders VALUES(1,'A','selected'),(2,'B','selected'),(3,'A','other')")
		exec(t, db, "INSERT INTO entries VALUES(1,'A',1,'old',1),(2,'A',2,'old',1),(3,'B',1,'old',1),(4,'A',3,'old',1),(5,'A',1,'old',10)")
		var visits int
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName == "folders" {
				visits++
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const filter = `where:{folder:{name:{eq:"selected"}},score:{lt:5}},returnRows:false`
		run := func(change string) {
			t.Helper()
			visits = 0
			out := success(t, api.Execute(ctx, "mutation{entries("+filter+","+change+"){id}}", "", nil))
			if len(out["entries"].([]any)) != 0 || visits != 1 {
				t.Fatal(change, visits, out)
			}
		}
		const expected = "tenant_id='A' AND folder_id IN (SELECT id FROM folders WHERE tenant_id='A' AND name='selected') AND score<5"
		want := orderedKeys(t, db, "SELECT id FROM entries WHERE "+expected+" ORDER BY id")
		run(`update:{score:3,title:"new"}`)
		if got := orderedKeys(t, db, "SELECT id FROM entries WHERE title='new' AND score=3 ORDER BY id"); string(got) != string(want) || string(want) != `[{"id":"1"}]` {
			t.Fatal(string(got), string(want))
		}
		want = orderedKeys(t, db, "SELECT id FROM entries WHERE NOT ("+expected+") ORDER BY id")
		run("delete:true")
		if got := orderedKeys(t, db, "SELECT id FROM entries ORDER BY id"); string(got) != string(want) || string(want) != `[{"id":"2"},{"id":"3"},{"id":"4"},{"id":"5"}]` {
			t.Fatal(string(got), string(want))
		}
	})
}
