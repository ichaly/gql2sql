package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

type identity struct{}

func policy(ctx context.Context, a engine.Access) (engine.Grant, error) {
	tenant, _ := ctx.Value(identity{}).(string)
	if tenant == "" {
		return engine.Grant{}, errors.New("denied")
	}
	return engine.Grant{Tenant: tenant}, nil
}
func configured() *engine.Config {
	return &engine.Config{Policy: policy, Resources: []engine.Resource{{Name: "Product", Table: "products", Tenant: "tenant", Fields: []string{"id", "name"}, Writable: []string{"name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}}}}
}
func database(t testing.TB, driver, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
func sqliteDB(t testing.TB) *sql.DB {
	return database(t, "sqlite", filepath.Join(t.TempDir(), "test.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
}
func exec(t testing.TB, db *sql.DB, s string) {
	t.Helper()
	if _, err := db.Exec(s); err != nil {
		t.Fatal(err)
	}
}
func success(t testing.TB, r *gql.Result) map[string]any {
	t.Helper()
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	return r.Data.(map[string]any)
}
func setup(t testing.TB, db *sql.DB, d catalog.Dialect, c *engine.Config) *engine.Engine {
	t.Helper()
	e, err := engine.New(context.Background(), db, d, *c)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func TestPolicyBeforeCache(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	exec(t, db, "INSERT INTO products VALUES(1,'A','visible')")
	c := configured()
	var deny atomic.Bool
	c.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if deny.Load() {
			return engine.Grant{}, errors.New("revoked")
		}
		return policy(ctx, a)
	}
	c.Revision = func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return "fixture-1", nil }
	e := setup(t, db, sqlite.Dialect{}, c)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	q := "{products{id}}"
	success(t, e.Execute(ctx, q, "", nil))
	// Reuse the cached projection with a different response alias.
	var reports []engine.PageInfo
	ctx = engine.WithQueryObserver(ctx, engine.QueryObserver{Page: func(p engine.PageInfo) { reports = append(reports, p) }})
	cached := e.Execute(ctx, "query @columns{items:products{key:id}}", "", nil)
	success(t, cached)
	if cols := cached.Extensions["columns"].([]engine.ResultColumn); len(cols) != 1 || cols[0].Path != "items.key" || cols[0].Role != "key" {
		t.Fatal(cols)
	}
	if len(reports) != 1 || reports[0].Path != "items" || reports[0].Rows != 1 {
		t.Fatal(reports)
	}
	success(t, e.Execute(ctx, `mutation{products(id:1,update:{name:"updated"}){id}}`, "", nil))
	if len(reports) != 1 {
		t.Fatal("mutation published a page")
	}
	deny.Store(true)
	if len(e.Execute(ctx, q, "", nil).Errors) == 0 || len(reports) != 1 {
		t.Fatal("revocation ignored")
	}
}
func TestMetadataErrors(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	for _, fields := range [][]string{{"tenant"}, {"id", "bogus"}, {"name", "name"}} {
		c := configured()
		c.Resources[0].Fields = fields
		if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, *c); err == nil {
			t.Fatal(fields)
		}
	}
}

const listPage = "{products(limit:50){id name}}"

func BenchmarkList(b *testing.B) {
	benchmarkProducts(b, configured(), listPage)
}

func BenchmarkListOrder(b *testing.B) {
	benchmarkProducts(b, configured(), "{products(limit:50,orderBy:{idList:[3,2,1,5]}){id name}}")
}

func BenchmarkCursorPage(b *testing.B) {
	benchmarkProducts(b, configured(), "{products(limit:50,orderBy:{name:asc}){id name cursor}}")
}

func BenchmarkCrossFieldSearch(b *testing.B) {
	cfg := configured()
	cfg.Resources[0].Search = engine.Search{CrossField: true, Columns: []string{"id", "name"}}
	benchmarkProducts(b, cfg, `{products(limit:50,search:"sample"){id name}}`)
}

func benchmarkProducts(b *testing.B, cfg *engine.Config, doc string) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	for i := range 50 {
		exec(b, db, fmt.Sprintf("INSERT INTO products VALUES (%d,'A','sample')", i+1))
	}
	e := setup(b, db, sqlite.Dialect{}, cfg)
	ctx := context.WithValue(b.Context(), identity{}, "A")
	page, queries := benchmarkRead(b, ctx, e, db, doc, "products", nil)
	if doc == listPage {
		checkProductPage(b, db, page, "SELECT id,name FROM products WHERE tenant='A' ORDER BY id LIMIT 50")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		success(b, e.Execute(ctx, doc, "", nil))
	}
	b.ReportMetric(float64(queries), "SQL/op")
}

func BenchmarkColumnListOrder(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant TEXT,name TEXT)")
	exec(b, db, "WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<10000) INSERT INTO products SELECT i,'A',printf('state%d',i%250) FROM seq")
	api := setup(b, db, sqlite.Dialect{}, configured())
	ctx := context.WithValue(b.Context(), identity{}, "A")
	const doc = "query($values:[String!]!){products(limit:20,orderBy:{nameList:$values}){id name}}"
	for _, n := range []int{2, 50, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			list := make([]any, n)
			for i := range list {
				list[i] = fmt.Sprintf("state%d", i)
			}
			vars := map[string]any{"values": list}
			counter := &counting{Runner: db}
			success(b, api.ExecuteOn(ctx, counter, doc, "", vars))
			counter.queries.Store(0)
			b.ReportAllocs()
			for b.Loop() {
				success(b, api.ExecuteOn(ctx, counter, doc, "", vars))
			}
			b.ReportMetric(float64(counter.queries.Load())/float64(b.N), "SQL/op")
		})
	}
}
