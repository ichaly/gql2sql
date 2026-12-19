package gql2sql_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestCacheTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := database(t, "sqlite3", ":memory:")
		db.SetMaxOpenConns(1)
		d := sqlite.Dialect{}
		exec(t, db, "CREATE TABLE brands(id INTEGER PRIMARY KEY, name TEXT);CREATE TABLE products(id INTEGER PRIMARY KEY,brand_id INTEGER REFERENCES brands(id),name TEXT); INSERT INTO brands VALUES (1,'before'); INSERT INTO products VALUES(1,1,'one')")
		type actor struct{}
		c := engine.Config{Refresh: 10 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(actor{}) == "denied" {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			if ctx.Value(actor{}) == "restricted" {
				return engine.Grant{Match: map[string]any{"id": 1}}, nil
			}
			return engine.Grant{}, nil
		}, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "products", CacheTTL: 5 * time.Second}, {Table: "brands", CacheTTL: 2 * time.Second}}}}
		ctx := t.Context()
		const nested = "{products{name brand{name}}}"
		const list = "{products{name}}"
		api := setup(t, db, d, &c)
		check := func(doc, want string) {
			t.Helper()
			got, err := json.Marshal(success(t, api.Execute(ctx, doc, "", nil)))
			if err != nil || string(got) != want {
				t.Fatalf("query %s got %s, want %s", doc, got, want)
			}
		}
		const first = `{"products":[{"brand":{"name":"before"},"name":"one"}]}`
		check(nested, first)
		check(list, `{"products":[{"name":"one"}]}`)
		exec(t, db, "UPDATE brands SET name='after';UPDATE products SET name='two'")
		time.Sleep(time.Second)
		check(nested, first)
		check("{products(id:1){name}}", `{"products":[{"name":"two"}]}`)
		if r := api.Execute(context.WithValue(ctx, actor{}, "denied"), nested, "", nil); len(r.Errors) == 0 || r.Data != nil {
			t.Fatal(r)
		}
		time.Sleep(time.Second)
		check(nested, `{"products":[{"brand":{"name":"after"},"name":"two"}]}`)
		check(list, `{"products":[{"name":"one"}]}`)
		time.Sleep(3 * time.Second)
		check(list, `{"products":[{"name":"two"}]}`)
		ctx = context.WithValue(t.Context(), actor{}, "restricted")
		check(list, `{"products":[{"name":"two"}]}`)
		exec(t, db, "UPDATE products SET name='three'")
		check(list, `{"products":[{"name":"three"}]}`)
		ctx = t.Context()
		// A subscription must not inherit the cached snapshot even with identical SQL.
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := api.Subscribe(live, "subscription"+list, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"products":[{"name":"three"}]}`)
		check(list, `{"products":[{"name":"two"}]}`)
		cancel()
		frame(t, stream, "")
		c.Discovery.Overrides[1].CacheTTL = 0
		api = setup(t, db, d, &c)
		check(nested, `{"products":[{"brand":{"name":"after"},"name":"three"}]}`)
		exec(t, db, "UPDATE brands SET name='fresh'")
		check(nested, `{"products":[{"brand":{"name":"fresh"},"name":"three"}]}`)
		c.CacheTables = []string{"missing"}
		if _, err := engine.New(ctx, db, d, c); err == nil {
			t.Fatal("accepted unknown cache root")
		}
		c.CacheTables = nil
		c.Discovery.Overrides[0].CacheTTL = -1
		if _, err := engine.New(ctx, db, d, c); err == nil {
			t.Fatal("negative TTL accepted")
		}
	})
}

func TestRevisionBatch(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE brands(id INTEGER PRIMARY KEY,name TEXT); CREATE TABLE products(id INTEGER PRIMARY KEY,name TEXT,brand_id INTEGER REFERENCES brands(id));INSERT INTO brands VALUES(1,'a');INSERT INTO products VALUES(1,'x',1)")
	version := "1"
	var failure error
	var calls, reports int
	c := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, OnError: func(context.Context, error) { reports++ }, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "products", CacheTTL: time.Hour}, {Table: "brands", CacheTTL: time.Hour}}},
		Revision: func(_ context.Context, _ engine.Runner, deps ...engine.Dependency) (string, error) {
			calls++
			for _, table := range []string{"products", "brands"} {
				if !slices.Contains(deps, engine.Dependency{Table: table}) {
					t.Fatalf("missing %s in %v", table, deps)
				}
			}
			if len(deps) != 2 {
				t.Fatalf("duplicate dependencies: %v", deps)
			}
			return version, failure
		}}
	api := setup(t, db, sqlite.Dialect{}, &c)
	const doc = "{products(id:1){brand{name}} brands{name}}"
	check := func(query, want string, expected int) {
		t.Helper()
		got, err := json.Marshal(success(t, api.Execute(t.Context(), query, "", nil)))
		if err != nil || string(got) != want || calls != expected {
			t.Fatalf("%s: got %s (%d calls), want %s (%d calls)", query, got, calls, want, expected)
		}
	}
	check("{products(id:1){name}}", `{"products":[{"name":"x"}]}`, 0)
	check("{products(id:2){name}}", `{"products":[]}`, 0)
	const a = `{"brands":[{"name":"a"}],"products":[{"brand":{"name":"a"}}]}`
	const b = `{"brands":[{"name":"b"}],"products":[{"brand":{"name":"b"}}]}`
	check(doc, a, 1)
	check(doc, a, 2)
	exec(t, db, "UPDATE brands SET name='b'")
	// Simulate an unchanged host token, then an unavailable one.
	check(doc, a, 3)
	failure = errors.New("offline")
	check(doc, b, 4)
	if reports != 1 {
		t.Fatal(reports)
	}
	failure = nil
	version = ""
	check(doc, b, 5)
	version = "2"
	check(doc, b, 6)
	check(`{products(where:{brand:{name:{eq:"b"}}}){name}}`, `{"products":[{"name":"x"}]}`, 7)
	check(`{products(id:1){brand{name}}}`, `{"products":[{"brand":{"name":"b"}}]}`, 8)
}

type sharedResults struct {
	data           map[string]string
	getErr, setErr error
	ttl            time.Duration
	gets, sets     int
}

func (my *sharedResults) Get(_ context.Context, key string) (string, error) {
	my.gets++
	return my.data[key], my.getErr
}
func (my *sharedResults) Set(_ context.Context, key, v string, ttl time.Duration) error {
	my.sets++
	my.ttl = ttl
	if my.setErr == nil {
		my.data[key] = v
	}
	return my.setErr
}
func TestSharedResults(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO items VALUES(1,'one')")
	s := &sharedResults{data: map[string]string{}}
	reports := 0
	c := engine.Config{Cache: s, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, OnError: func(context.Context, error) { reports++ },
		Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "items", CacheTTL: time.Minute}}}}
	d := sqlite.Dialect{}
	if _, err := engine.New(t.Context(), db, d, c); err == nil {
		t.Fatal("missing namespace accepted")
	}
	c.CacheNamespace = "env1"
	c.CacheBytes = 10
	if _, err := engine.New(t.Context(), db, d, c); err == nil {
		t.Fatal("local limits on shared cache accepted")
	}
	c.CacheBytes = 0
	a, b := setup(t, db, d, &c), setup(t, db, d, &c)
	check := func(api *engine.Engine, want string, gets, sets, failures int) {
		t.Helper()
		r := success(t, api.Execute(t.Context(), "{items{name} other:items{id}}", "", nil))
		data, err := json.Marshal(r)
		if err != nil || string(data) != `{"items":[{"name":"`+want+`"}],"other":[{"id":"1"}]}` {
			t.Fatalf("got %s, want %s (%v)", data, want, err)
		}
		if s.gets != gets || s.sets != sets || reports != failures {
			t.Fatalf("counts get=%d set=%d reports=%d", s.gets, s.sets, reports)
		}
	}
	check(a, "one", 1, 1, 0)
	if s.ttl <= 0 || s.ttl > time.Minute {
		t.Fatal(s.ttl)
	}
	exec(t, db, "UPDATE items SET name='two'")
	check(b, "one", 2, 1, 0)
	c.CacheNamespace = "env2"
	check(setup(t, db, d, &c), "two", 3, 2, 0)
	s.getErr = errors.New("read offline")
	check(b, "two", 4, 2, 1)
	s.getErr = nil
	for key := range s.data {
		s.data[key] = "malformed"
	}
	check(b, "two", 5, 2, 2)
	clear(s.data)
	s.setErr = errors.New("write offline")
	check(b, "two", 6, 3, 3)
	s.setErr = nil
	c.Revision = func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return "stable", nil }
	c.Discovery.Overrides[0].CacheTTL = 0
	check(setup(t, db, d, &c), "two", 7, 4, 3)
	if s.ttl <= 59*time.Minute || s.ttl > time.Hour {
		t.Fatal(s.ttl)
	}
	c.CacheTables = []string{}
	check(setup(t, db, d, &c), "two", 7, 4, 3)
}

func TestCacheTableAllowlist(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO items VALUES(1,'one'); CREATE TABLE labels(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO labels VALUES (1,'old')")
	store := &sharedResults{data: map[string]string{}}
	cfg := engine.Config{Cache: store, CacheNamespace: "app", CacheTables: []string{"items"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "items", CacheTTL: time.Minute}, {Table: "labels", CacheTTL: time.Minute}}}}
	api := setup(t, db, sqlite.Dialect{}, &cfg)
	check := func(doc, want string) {
		t.Helper()
		data, err := json.Marshal(success(t, api.Execute(t.Context(), doc, "", nil)))
		if err != nil || string(data) != want {
			t.Fatalf("%s got %s (%v), want %s", doc, data, err, want)
		}
	}
	const items = "{items{name}}"
	const original = `{"items":[{"name":"one"}]}`
	check(items, original)
	check("{labels{name}}", `{"labels":[{"name":"old"}]}`)
	exec(t, db, "UPDATE items SET name='two'; UPDATE labels SET name='new'")
	check(items, original)
	check("{labels{name}}", `{"labels":[{"name":"new"}]}`)
	check("{items{name} labels{name}}", `{"items":[{"name":"two"}],"labels":[{"name":"new"}]}`)
	if store.gets != 2 || store.sets != 1 {
		t.Fatalf("cache get=%d set=%d", store.gets, store.sets)
	}
}
