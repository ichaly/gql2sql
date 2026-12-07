package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/go-sql-driver/mysql"
	gql "github.com/graphql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

type identity struct{}

func policy(ctx context.Context, a engine.Access) (string, error) {
	tenant, _ := ctx.Value(identity{}).(string)
	if tenant == "" {
		return "", errors.New("denied")
	}
	return tenant, nil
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
		dialect         catalog.Dialect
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
			exec(t, db, "CREATE TABLE products(id "+test.id+", tenant varchar(40) NOT NULL,name varchar(80) NOT NULL)")
			t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
			cfg := configured()
			var calls atomic.Int32
			cfg.Resources[0].Loaders = map[string]engine.Loader{"label": {Key: "name", Load: func(_ context.Context, keys []string) (map[string]string, error) {
				calls.Add(1)
				out := map[string]string{}
				for _, k := range keys {
					out[k] = "item " + k
				}
				return out, nil
			}}}
			e := setup(t, db, test.dialect, cfg)
			ctx := context.WithValue(t.Context(), identity{}, "A")
			b := context.WithValue(t.Context(), identity{}, "B")
			create := `mutation Add($name:String!){createProduct(input:{name:$name})}`
			for _, name := range []string{"one", "two"} {
				success(t, e.Execute(ctx, create, "Add", map[string]any{"name": name}))
			}
			success(t, e.Execute(b, create, "Add", map[string]any{"name": "hidden"}))
			listing := `query {listProduct{...Fields} countProduct} fragment Fields on Product{id name label}`
			r := success(t, e.Execute(ctx, listing, "", nil))
			rows := r["listProduct"].([]any)
			if len(rows) != 2 || r["countProduct"] != "2" || calls.Load() != 1 {
				t.Fatalf("result=%v batches=%d", r, calls.Load())
			}
			id := rows[0].(map[string]any)["id"]
			update := `mutation($id:ID!){updateProduct(id:$id,input:{name:"changed"})}`
			if success(t, e.Execute(b, update, "", map[string]any{"id": id}))["updateProduct"] != "0" {
				t.Fatal("cross-tenant write")
			}
			if success(t, e.Execute(ctx, update, "", map[string]any{"id": id}))["updateProduct"] != "1" {
				t.Fatal("update")
			}
			del := `mutation($id:ID!){deleteProduct(id:$id)}`
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			success(t, e.ExecuteOn(ctx, tx, del, "", map[string]any{"id": id}))
			if success(t, e.ExecuteOn(ctx, tx, "{countProduct}", "", nil))["countProduct"] != "1" {
				t.Fatal("read your writes")
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if success(t, e.Execute(ctx, "{countProduct}", "", nil))["countProduct"] != "2" {
				t.Fatal("rollback")
			}
			success(t, e.Execute(ctx, `{__schema{queryType{name} mutationType{name}}}`, "", nil))
			if len(e.Execute(t.Context(), listing, "", nil).Errors) == 0 {
				t.Fatal("missing identity allowed")
			}
			if len(e.Execute(ctx, "{listProduct{tenant}}", "", nil).Errors) == 0 {
				t.Fatal("hidden field exposed")
			}
		})
	}
}
func TestPolicyBeforeCache(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	c := configured()
	var deny atomic.Bool
	c.Policy = func(ctx context.Context, a engine.Access) (string, error) {
		if deny.Load() {
			return "", errors.New("revoked")
		}
		return policy(ctx, a)
	}
	c.Revision = func(context.Context, engine.Runner, string, string) (string, error) { return "fixture-1", nil }
	e := setup(t, db, sqlite.Dialect{}, c)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	q := "{listProduct{id}}"
	success(t, e.Execute(ctx, q, "", nil))
	deny.Store(true)
	if len(e.Execute(ctx, q, "", nil).Errors) == 0 {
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
func BenchmarkList(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	for i := range 50 {
		exec(b, db, fmt.Sprintf("INSERT INTO products VALUES (%d,'A','sample')", i+1))
	}
	e := setup(b, db, sqlite.Dialect{}, configured())
	ctx := context.WithValue(b.Context(), identity{}, "A")
	doc := "{listProduct(first:50){id name}}"
	success(b, e.Execute(ctx, doc, "", nil))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		success(b, e.Execute(ctx, doc, "", nil))
	}
}
