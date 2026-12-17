package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/change"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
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
	return &engine.Config{Policy: policy, Resources: []engine.Resource{{Name: "Product", Table: "products", Tenant: "tenant", Fields: []string{"id", "name"}, Writable: []string{"name"}, Delete: true}}}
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
	return database(t, "sqlite3", filepath.Join(t.TempDir(), "test.db")+"?_journal_mode=WAL&_busy_timeout=5000")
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
func TestDialects(t *testing.T) {
	for _, test := range []struct {
		driver, env, id string
		dialect         change.Source
	}{
		{"sqlite3", "", "integer primary key", sqlite.Dialect{}},
		{"pgx", "GQL2SQL_TEST_POSTGRES", "serial primary key", postgres.Dialect{}},
		{"mysql", "GQL2SQL_TEST_MYSQL", "integer primary key auto_increment", mysql.Dialect{}},
	} {
		t.Run(test.driver, func(t *testing.T) {
			var db *sql.DB
			if test.env == "" {
				db = sqliteDB(t)
			} else {
				dsn := os.Getenv(test.env)
				if dsn == "" {
					t.Skip("requires disposable database: " + test.env)
				}
				db = database(t, test.driver, dsn)
			}
			// Refuse to take over any existing fixture.
			exec(t, db, "CREATE TABLE brands(id integer primary key,tenant varchar(40) NOT NULL,name varchar(80) NOT NULL)")
			t.Cleanup(func() { exec(t, db, "DROP TABLE brands") })
			exec(t, db, "INSERT INTO brands VALUES(1,'A','visible'),(2,'B','private')")
			exec(t, db, "CREATE TABLE products(id "+test.id+", tenant varchar(40) NOT NULL,name varchar(80) NOT NULL,brand integer,quantity integer NOT NULL DEFAULT 0, FOREIGN KEY (brand) REFERENCES brands(id))")
			t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
			cfg := configured()
			cfg.Resources[0].Relations = map[string]string{"maker": "brand"}
			cfg.Resources[0].Fields = append(cfg.Resources[0].Fields, "quantity")
			cfg.Resources[0].Groups = []string{"name"}
			cfg.Resources[0].Sums = []string{"quantity"}
			cfg.Resources = append(cfg.Resources, engine.Resource{Name: "Brand", Table: "brands", Tenant: "tenant", Fields: []string{"id", "name"}})
			clock, err := change.New(test.dialect.(change.Source), cfg.Resources[0])
			if err != nil {
				t.Fatal(err)
			}
			migration, err := clock.Migration("Product")
			if err != nil {
				t.Fatal(err)
			}
			// Each run owns its clock; database tests may be repeated on the same disposable DB.
			t.Cleanup(func() {
				exec(t, db, "DROP TABLE "+strings.Fields(migration[0])[2])
				if test.driver == "pgx" {
					for _, ddl := range migration {
						if strings.HasPrefix(ddl, "CREATE FUNCTION ") {
							exec(t, db, "DROP FUNCTION "+strings.Fields(ddl)[2]+" CASCADE")
						}
					}
				}
			})
			for _, ddl := range migration {
				exec(t, db, ddl)
			}
			cfg.Revision = clock.Revision
			var calls atomic.Int32
			cfg.Resources[0].Loaders = map[string]engine.Loader{"label": {Key: "name", Load: func(_ context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
				calls.Add(1)
				out := map[string]any{}
				for _, k := range keys {
					out[k] = "item " + k
				}
				return out, nil
			}}}
			e := setup(t, db, test.dialect, cfg)
			ctx := context.WithValue(t.Context(), identity{}, "A")
			b := context.WithValue(t.Context(), identity{}, "B")
			create := `mutation Add($name:String!){products(insert:{name:$name}){__typename}}`
			for _, name := range []string{"one", "two"} {
				success(t, e.Execute(ctx, create, "Add", map[string]any{"name": name}))
			}
			success(t, e.Execute(b, create, "Add", map[string]any{"name": "hidden"}))
			peer := setup(t, db, test.dialect, cfg)
			foreign := "{products{maker{name}}}"
			first := success(t, peer.Execute(ctx, foreign, "", nil))
			if first["products"].([]any)[0].(map[string]any)["maker"] != nil {
				t.Fatal(first)
			}
			exec(t, db, "UPDATE products SET brand=1 WHERE name='one'")
			exec(t, db, "UPDATE products SET brand=2 WHERE name='two'")
			before, err := clock.Revision(ctx, db, "Product", "B")
			if err != nil {
				t.Fatal(err)
			}
			exec(t, db, "UPDATE products SET name='one' WHERE name='one' AND tenant='A'")
			after, err := clock.Revision(ctx, db, "Product", "B")
			if err != nil || before != after {
				t.Fatal("unrelated tenant clock changed", err)
			}
			changed := success(t, peer.Execute(ctx, foreign, "", nil))["products"].([]any)
			if changed[0].(map[string]any)["maker"].(map[string]any)["name"] != "visible" || changed[1].(map[string]any)["maker"] != nil {
				t.Fatal(changed)
			}

			batch := success(t, e.Execute(ctx, `{brands(where:{id:{in:["1","2","1"]}}){id name}}`, "", nil))["brands"].([]any)
			if len(batch) != 1 || batch[0].(map[string]any)["name"] != "visible" {
				t.Fatal(batch)
			}
			if empty := success(t, e.Execute(ctx, "{brands(where:{id:{in:[]}}){id}}", "", nil))["brands"].([]any); len(empty) != 0 {
				t.Fatal(empty)
			}

			stats := success(t, e.Execute(ctx, "{summary:products(distinct:[name]){name count:countRows sumQuantity}}", "", nil))
			if groups := stats["summary"].([]any); len(groups) != 2 || groups[0].(map[string]any)["sumQuantity"] != "0" {
				t.Fatal(stats)
			}
			listing := `query {products{...Fields} totals:products{countRows}} fragment Fields on Products{id name label}`
			r := success(t, e.Execute(ctx, listing, "", nil))
			rows := r["products"].([]any)
			if len(rows) != 2 || r["totals"].([]any)[0].(map[string]any)["countRows"] != "2" || calls.Load() != 1 {
				t.Fatalf("result=%v batches=%d", r, calls.Load())
			}
			id := rows[0].(map[string]any)["id"]
			update := `mutation($id:ID!){products(update:{name:"changed"},where:{id:{eq:$id}}){__typename}}`
			if rows := success(t, e.Execute(b, update, "", map[string]any{"id": id}))["products"].([]any); len(rows) != 0 {
				t.Fatal("cross-tenant write")
			}
			if rows := success(t, e.Execute(ctx, update, "", map[string]any{"id": id}))["products"].([]any); len(rows) != 1 {
				t.Fatal("update")
			}
			del := `mutation($id:ID!){products(delete:true,where:{id:{eq:$id}}){__typename}}`
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			success(t, e.ExecuteOn(ctx, tx, del, "", map[string]any{"id": id}))
			if success(t, e.ExecuteOn(ctx, tx, "{totals:products{countRows}}", "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "1" {
				t.Fatal("read your writes")
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if success(t, e.Execute(ctx, "{totals:products{countRows}}", "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "2" {
				t.Fatal("rollback")
			}
			success(t, e.Execute(ctx, `{__schema{queryType{name} mutationType{name}}}`, "", nil))
			if len(e.Execute(t.Context(), listing, "", nil).Errors) == 0 {
				t.Fatal("missing identity allowed")
			}
			if len(e.Execute(ctx, "{products{tenant}}", "", nil).Errors) == 0 {
				t.Fatal("hidden field exposed")
			}
		})
	}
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
	c.Revision = func(context.Context, engine.Runner, string, string) (string, error) { return "fixture-1", nil }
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
	page, queries := benchmarkRead(b, ctx, e, db, doc, "products")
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
