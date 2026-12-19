package cache_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/cache"
	"github.com/dgraph-io/ristretto/v2"
	"github.com/eko/gocache/lib/v4/store"
	redisstore "github.com/eko/gocache/store/redis/v4"
	memstore "github.com/eko/gocache/store/ristretto/v4"
	_ "github.com/mattn/go-sqlite3"
	"github.com/redis/go-redis/v9"
)

func check(t *testing.T, c engine.Cache) {
	t.Helper()
	ctx := t.Context()
	key := "gql2sql:test:" + rand.Text()
	const data = "[[1]]\x00[[2]]"
	read := func(want string) {
		t.Helper()
		if got, err := c.Get(ctx, key); err != nil || got != want {
			t.Fatalf("got %q, want %q: %v", got, want, err)
		}
	}
	read("")
	if err := c.Set(ctx, key, data, 250*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	read(data)
	time.Sleep(300 * time.Millisecond)
	read("")
}

func memory(t testing.TB) engine.Cache {
	client, err := ristretto.NewCache(&ristretto.Config[string, string]{NumCounters: 1e4, MaxCost: 32 << 20, BufferItems: 64})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return cache.New(memstore.NewRistretto[string, string](client, store.WithSynchronousSet()))
}

func TestMemory(t *testing.T) {
	check(t, memory(t))
}

func TestRedis(t *testing.T) {
	addr := os.Getenv("GQL2SQL_TEST_REDIS")
	if addr == "" {
		t.Skip("disposable Redis required")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1})
	c := cache.New(redisstore.NewRedis(client))
	check(t, c)
	testInstances(t, addr)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(t.Context(), "offline"); err == nil {
		t.Fatal("connection error treated as miss")
	}
	if err := c.Set(t.Context(), "offline", "data", time.Second); err == nil {
		t.Fatal("write failure ignored")
	}
}

func testInstances(t *testing.T, addr string) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO items VALUES(1,'before')"); err != nil {
		t.Fatal(err)
	}
	namespace := rand.Text()
	version := "1"
	newInstance := func() *engine.Engine {
		client := redis.NewClient(&redis.Options{Addr: addr})
		t.Cleanup(func() { client.Close() })
		api, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{
			Cache: cache.New(redisstore.NewRedis(client)), CacheNamespace: namespace,
			Policy:   func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Revision: func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return version, nil },
			OnError:  func(_ context.Context, e error) { t.Error(e) },
		})
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	a, b := newInstance(), newInstance()
	read := func(api *engine.Engine, want string) {
		t.Helper()
		result := api.Execute(ctx, "{items{name}}", "", nil)
		raw, err := json.Marshal(result.Data)
		if err != nil || len(result.Errors) != 0 || string(raw) != `{"items":[{"name":"`+want+`"}]}` {
			t.Fatal(string(raw), err, result.Errors)
		}
	}
	read(a, "before")
	if _, err = db.Exec("UPDATE items SET name='after'"); err != nil {
		t.Fatal(err)
	}
	// Hold the fixture token constant to prove a hit across separate clients.
	read(b, "before")
	version = "2"
	read(b, "after")
	read(a, "after")
}

// Use the same schema and authorization for all stores. The reference query
// bypasses GraphQL, and each benchmark gets its own namespace.
func BenchmarkDistinct(b *testing.B) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE products(id INTEGER PRIMARY KEY,name TEXT NOT NULL);
 WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<10000)
 INSERT INTO products SELECT i,printf('state%d',i%250) FROM seq`); err != nil {
		b.Fatal(err)
	}
	var count int
	if err = db.QueryRow("SELECT COUNT(DISTINCT name) FROM products").Scan(&count); err != nil || count != 250 {
		b.Fatal(err, count)
	}
	run := func(name string, backend engine.Cache, ttl time.Duration) {
		b.Run(name, func(b *testing.B) {
			cfg := engine.Config{
				Cache: backend, CacheNamespace: rand.Text(),
				Resources: []engine.Resource{{Table: "products", Fields: []string{"id", "name"}, Groups: []string{"name"}, CacheTTL: ttl}},
				Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
				OnError:   func(_ context.Context, err error) { b.Error(err) },
			}
			ctx := b.Context()
			api, err := engine.New(ctx, db, sqlite.Dialect{}, cfg)
			if err != nil {
				b.Fatal(err)
			}
			const q = "{products{countDistinctName}}"
			r := api.Execute(ctx, q, "", nil)
			if raw, err := json.Marshal(r.Data); err != nil || len(r.Errors) > 0 || string(raw) != `{"products":[{"countDistinctName":"250"}]}` {
				b.Fatal(err, string(raw), r.Errors)
			}
			b.ReportAllocs()
			for b.Loop() {
				if r := api.Execute(ctx, q, "", nil); len(r.Errors) > 0 {
					b.Fatal(r.Errors)
				}
			}
		})
	}
	run("direct", nil, 0)
	run("local", nil, time.Hour)
	run("ristretto", memory(b), time.Hour)
	if addr := os.Getenv("GQL2SQL_TEST_REDIS"); addr != "" {
		client := redis.NewClient(&redis.Options{Addr: addr})
		defer client.Close()
		run("redis", cache.New(redisstore.NewRedis(client)), time.Hour)
	}
}
