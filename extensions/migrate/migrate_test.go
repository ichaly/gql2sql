package migrate_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	"gitee.com/ichaly/gql2sql/extensions/migrate"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

type database struct {
	driver, dsn, dialect, name string
	d                          catalog.Dialect
}

func databases() []database {
	return []database{
		{"sqlite3", ":memory:?_foreign_keys=on", "sqlite", "main", sqlite.Dialect{}},
		{"pgx", os.Getenv("GQL2SQL_TEST_POSTGRES"), "postgres", "public", postgres.Dialect{}},
		{"mysql", os.Getenv("GQL2SQL_TEST_MYSQL"), "mysql", "engine", mysql.Dialect{}},
	}
}
func (my database) open(t *testing.T) (*sql.DB, func(string)) {
	t.Helper()
	if my.dsn == "" {
		t.Skip("disposable database required")
	}
	db, err := sql.Open(my.driver, my.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}
	return db, exec
}
func TestMigrate(t *testing.T) {
	for _, c := range databases() {
		t.Run(c.dialect, func(t *testing.T) {
			db, exec := c.open(t)
			exec("CREATE TABLE untouched(id INTEGER PRIMARY KEY)")
			defer exec("DROP TABLE untouched")
			exec("INSERT INTO untouched VALUES(7)")
			exec("CREATE TABLE authors(id INTEGER PRIMARY KEY, name VARCHAR(40) NOT NULL)")
			defer exec("DROP TABLE authors")
			exec("INSERT INTO authors VALUES(1,'Ada')")
			ctx := t.Context()
			type opKey struct{}
			cfg := migrate.Config{DB: db, Dialect: c.dialect, Schema: c.name, Tables: []string{"authors", "books"}, Authorize: func(ctx context.Context, op, version string) error {
				if ctx.Value(opKey{}) == op {
					return errors.New("denied")
				}
				return nil
			}, Report: func(ctx context.Context, err error) { t.Log(err) }}
			build := func(ro bool) *engine.Engine {
				t.Helper()
				m, err := migrate.Sources{"store": cfg}.Management()
				if err != nil {
					t.Fatal(err)
				}
				e, err := engine.New(ctx, db, c.d, engine.Config{ReadOnly: ro, Management: m, Resources: []engine.Resource{{Table: "untouched", Fields: []string{"id"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			api := build(false)
			type row = map[string]any
			request := func(doc string, vars row) row {
				t.Helper()
				r := api.Execute(ctx, doc, "", vars)
				if len(r.Errors) != 0 {
					t.Fatal(doc, r.Errors)
				}
				b, _ := json.Marshal(r.Data)
				var out row
				if err := json.Unmarshal(b, &out); err != nil {
					t.Fatal(err)
				}
				return out["result"].(row)
			}
			const snapshot = `{result:schemaSnapshot(source:store){source vendor hash document}}`
			const diff = `{result:schemaDiff(source:store,version:"v2"){hash statements transactional dropsData}}`
			const apply = `mutation($hash:String!){result:schemaApply(source:store,version:"v2",hash:$hash){hash statements transactional dropsData}}`
			if r := api.Execute(context.WithValue(ctx, opKey{}, "schemaSnapshot"), snapshot, "", nil); len(r.Errors) != 1 {
				t.Fatal(r)
			}
			before := request(snapshot, nil)
			if before["source"] != "store" || before["vendor"] != c.dialect {
				t.Fatal(before)
			}
			if schema, err := api.Introspect(ctx); err != nil || !strings.Contains(string(schema), `"name":"schemaApply"`) {
				t.Fatal("missing schemaApply", err)
			}
			exec("ALTER TABLE authors ADD COLUMN rating INTEGER NOT NULL DEFAULT 9")
			exec("CREATE TABLE books(id INTEGER PRIMARY KEY, author_id INTEGER NOT NULL, title VARCHAR(40) NOT NULL, CONSTRAINT books_author FOREIGN KEY(author_id) REFERENCES authors(id) ON DELETE CASCADE)")
			defer db.Exec("DROP TABLE IF EXISTS books")
			exec("CREATE UNIQUE INDEX books_title ON books(title)")
			var fulltext string
			switch c.dialect {
			case "postgres":
				exec("CREATE INDEX books_search ON books USING gin(to_tsvector('simple',title))")
				fulltext = "SELECT id FROM books WHERE to_tsvector('simple',title) @@ to_tsquery('simple','rainforest')"
			case "mysql":
				exec("CREATE FULLTEXT INDEX books_search ON books(title)")
				fulltext = "SELECT id FROM books WHERE MATCH(title) AGAINST ('rainforest' IN BOOLEAN MODE)"
			}
			target := request(snapshot, nil)
			doc := target["document"].(string)
			if strings.Contains(doc, "untouched") || !strings.Contains(doc, "books_title") || before["hash"] == target["hash"] {
				t.Fatal(doc)
			}
			exec("CREATE UNIQUE INDEX authors_names ON authors(name)")
			withIndex := request(snapshot, nil)["document"].(string)
			exec("DROP TABLE books")
			if c.dialect == "mysql" {
				exec("DROP INDEX authors_names ON authors")
			} else {
				exec("DROP INDEX authors_names")
			}
			exec("ALTER TABLE authors DROP COLUMN rating")
			cfg.Versions = map[string]migrate.Version{"v2": {Document: doc}, "outside": {Document: strings.ReplaceAll(doc, "authors", "untouched")}}

			api = build(false)
			if r := api.Execute(ctx, strings.Replace(diff, "v2", "outside", 1), "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "schema operation failed" {
				t.Fatal(r)
			}
			plan := request(diff, nil)
			if plan["dropsData"] != false || len(plan["statements"].([]any)) < 2 || plan["transactional"] != (c.dialect != "mysql") {
				t.Fatal(plan)
			}
			if fulltext != "" {
				ddl := strings.ToLower(fmt.Sprint(plan["statements"]))
				if !strings.Contains(ddl, "books_search") || c.dialect == "postgres" && (!strings.Contains(ddl, "gin") || !strings.Contains(ddl, "to_tsvector")) || c.dialect == "mysql" && !strings.Contains(ddl, "fulltext") {
					t.Fatal(ddl)
				}
			}
			vars := row{"hash": plan["hash"]}
			for _, bad := range []string{apply, strings.Replace(apply, "result:", "other:schemaApply(source:store,version:\"v2\",hash:$hash){hash} result:", 1)} {
				who := ctx
				if bad == apply {
					who = context.WithValue(ctx, opKey{}, "schemaApply")
				}
				if r := api.Execute(who, bad, "", vars); len(r.Errors) == 0 {
					t.Fatal(r)
				}
			}
			if r := build(true).Execute(ctx, apply, "", vars); len(r.Errors) != 1 || r.Errors[0].Message != "Schema is not configured for mutations" {
				t.Fatal(r.Errors)
			}
			if got := request(snapshot, nil); got["hash"] != before["hash"] {
				t.Fatal(got, before)
			}
			exec("ALTER TABLE untouched ADD COLUMN other_note INTEGER")
			if r := api.Execute(ctx, apply, "", vars); len(r.Errors) != 1 || r.Errors[0].Message != "schema preview changed" {
				t.Fatal(r.Errors)
			}
			if got := request(snapshot, nil); got["hash"] != before["hash"] {
				t.Fatal(got)
			}
			exec("ALTER TABLE untouched DROP COLUMN other_note")
			exec("ALTER TABLE authors ADD COLUMN note INTEGER")
			if r := api.Execute(ctx, apply, "", vars); len(r.Errors) != 1 || r.Errors[0].Message != "schema preview changed" {
				t.Fatal(r.Errors)
			}
			exec("ALTER TABLE authors DROP COLUMN note")
			if c.dialect != "mysql" {
				cfg.Versions["v2"] = migrate.Version{Document: withIndex}
				api = build(false)
				exec("INSERT INTO authors VALUES(2,'Ada')")
				bad := request(diff, nil)
				if r := api.Execute(ctx, apply, "", row{"hash": bad["hash"]}); len(r.Errors) != 1 || r.Errors[0].Message != "schema operation failed" {
					t.Fatal(r)
				}
				if got := request(snapshot, nil); got["hash"] != before["hash"] {
					t.Fatal("partial DDL", got)
				}
				exec("DELETE FROM authors WHERE id=2")
				cfg.Versions["v2"] = migrate.Version{Document: doc}
				api = build(false)
			}
			if got := request(apply, vars); got["hash"] != plan["hash"] {
				t.Fatal(got)
			}
			p := request(diff, nil)
			if len(p["statements"].([]any)) != 0 {
				t.Fatal(p)
			}
			if r := api.Execute(ctx, apply, "", vars); len(r.Errors) != 1 || r.Errors[0].Message != "schema preview changed" {
				t.Fatal(r.Errors)
			}
			if got := request(apply, row{"hash": p["hash"]}); len(got["statements"].([]any)) != 0 {
				t.Fatal(got)
			}
			var name string
			var rating, id int
			if err := db.QueryRow("SELECT name,rating,untouched.id FROM authors CROSS JOIN untouched WHERE authors.id=1").Scan(&name, &rating, &id); err != nil || name != "Ada" || rating != 9 || id != 7 {
				t.Fatal(err, name, rating, id)
			}
			if got := request(snapshot, nil); got["hash"] != target["hash"] {
				t.Fatal("target mismatch", got, target)
			}
			exec("INSERT INTO books VALUES(1,1,'Rainforest')")
			if fulltext != "" {
				var book int
				if err := db.QueryRow(fulltext).Scan(&book); err != nil || book != 1 {
					t.Fatal(err, book)
				}
			}
			for _, stmt := range []string{
				"INSERT INTO books VALUES(2,1,'Rainforest')",
				"INSERT INTO books VALUES(3,42,'Missing')",
				"INSERT INTO books VALUES(4,1,NULL)",
				"UPDATE authors SET rating=NULL WHERE id=1",
			} {
				if _, err := db.Exec(stmt); err == nil {
					t.Fatal(stmt)
				}
			}
			// Check actual cascade and rollback, including rejected writes above.
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec("DELETE FROM authors WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			var remaining int
			if err := tx.QueryRow("SELECT count(*) FROM books").Scan(&remaining); err != nil || remaining != 0 {
				t.Fatal(err, remaining)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			var title string
			if err := db.QueryRow("SELECT count(*),min(b.title),min(a.rating) FROM books b LEFT JOIN authors a ON b.author_id=a.id").Scan(&remaining, &title, &rating); err != nil || remaining != 1 || title != "Rainforest" || rating != 9 {
				t.Fatal(err, remaining, title, rating)
			}
			if c.dialect == "sqlite" {
				// The SQLite planner rebuilds the parent for a default change.
				// An in-transaction PRAGMA would silently cascade-delete the book.
				cfg.Versions["v2"] = migrate.Version{Document: strings.Replace(doc, "default = 9", "default = 11", 1)}
				if cfg.Versions["v2"].Document == doc {
					t.Fatal(doc)
				}
				api = build(false)
				preview := request(diff, nil)
				request(apply, row{"hash": preview["hash"]})
				exec("INSERT INTO authors(id,name) VALUES(2,'Bob')")
				var n, defaultValue, enabled int
				if err := db.QueryRow("SELECT (SELECT count(*) FROM books),rating,(SELECT foreign_keys FROM pragma_foreign_keys) FROM authors WHERE id=2").Scan(&n, &defaultValue, &enabled); err != nil || n != 1 || defaultValue != 11 || enabled != 1 {
					t.Fatal(err, n, defaultValue, enabled)
				}
			}
			cfg.Versions["v2"] = migrate.Version{Document: before["document"].(string), AllowDrop: true}
			api = build(false)
			drop := request(diff, nil)
			if drop["dropsData"] != true || len(drop["statements"].([]any)) < 2 {
				t.Fatal(drop)
			}
			cfg.Versions["v2"] = migrate.Version{Document: before["document"].(string)}
			api = build(false)
			for _, op := range []string{diff, apply} {
				if r := api.Execute(ctx, op, "", row{"hash": drop["hash"]}); len(r.Errors) != 1 || r.Errors[0].Message != "version does not permit dropping tables or columns" {
					t.Fatal(op, r.Errors)
				}
			}
			cfg.Versions["v2"] = migrate.Version{Document: before["document"].(string), AllowDrop: true}
			api = build(false)
			request(apply, row{"hash": drop["hash"]})
			if got := request(snapshot, nil); got["hash"] != before["hash"] {
				t.Fatal("restore mismatch", got, before)
			}
			if _, err := db.Exec("SELECT title FROM books"); err == nil {
				t.Fatal("books still exists")
			}
			if err := db.QueryRow("SELECT name FROM authors WHERE id=1").Scan(&name); err != nil || name != "Ada" {
				t.Fatal(err, name)
			}
			// GraphJin schema_diff_test.go: MultipleTypes and DialectSpecific.
			// Register a snapshot from independent DDL and recreate both tables
			// together. Check generated keys and FK semantics on the real database.
			cfg.Tables = []string{"chapters", "volumes"}
			identity, ref := "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER"
			switch c.dialect {
			case "postgres":
				identity, ref = "BIGSERIAL PRIMARY KEY", "BIGINT"
			case "mysql":
				identity, ref = "BIGINT PRIMARY KEY AUTO_INCREMENT", "BIGINT"
			}
			exec("CREATE TABLE volumes(id " + identity + ", name TEXT NOT NULL)")
			defer db.Exec("DROP TABLE IF EXISTS volumes")
			exec("CREATE TABLE chapters(id " + identity + ", ref_id " + ref + ", amount INTEGER, CONSTRAINT volume_fk FOREIGN KEY(ref_id) REFERENCES volumes(id))")
			defer db.Exec("DROP TABLE IF EXISTS chapters")
			api = build(false)
			pair := request(snapshot, nil)
			exec("DROP TABLE chapters")
			exec("DROP TABLE volumes")
			cfg.Versions["v2"] = migrate.Version{Document: pair["document"].(string)}
			api = build(false)
			plan = request(diff, nil)
			if plan["dropsData"] != false || len(plan["statements"].([]any)) < 2 {
				t.Fatal(plan)
			}
			ddl := strings.ToUpper(fmt.Sprint(plan["statements"]))
			quote, generated := "`ID`", "AUTOINCREMENT"
			switch c.dialect {
			case "postgres":
				quote, generated = `"ID"`, "BIGSERIAL"
			case "mysql":
				generated = "AUTO_INCREMENT"
			}
			if strings.Count(ddl, "CREATE TABLE") != 2 || !strings.Contains(ddl, quote) || strings.Count(ddl, generated) != 2 {
				t.Fatal(ddl)
			}
			request(apply, row{"hash": plan["hash"]})
			if got := request(snapshot, nil); got["hash"] != pair["hash"] {
				t.Fatal("pair mismatch", got, pair)
			}
			if c.dialect == "mysql" {
				var engines int
				if err := db.QueryRow("SELECT count(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name IN ('chapters','volumes') AND engine='InnoDB'").Scan(&engines); err != nil || engines != 2 {
					t.Fatal(err, engines)
				}
			}
			exec("INSERT INTO volumes(name) VALUES('A'),('B')")
			exec("INSERT INTO chapters(ref_id,amount) VALUES(2,42),(NULL,NULL)")
			if _, err := db.Exec("INSERT INTO chapters(ref_id) VALUES(3)"); err == nil {
				t.Fatal("orphan chapter accepted")
			}
			var count int
			if err := db.QueryRow("SELECT count(*) FROM chapters c LEFT JOIN volumes v ON c.ref_id=v.id WHERE (c.id=1 AND c.amount=42 AND v.name='B') OR (c.id=2 AND c.ref_id IS NULL AND c.amount IS NULL)").Scan(&count); err != nil || count != 2 {
				t.Fatal(err, count)
			}
			if next := request(diff, nil); len(next["statements"].([]any)) != 0 {
				t.Fatal("non-idempotent migration", next)
			}
			t.Run("singleton", func(t *testing.T) {
				exec("CREATE TABLE preferences(id " + identity + ",tenant_id VARCHAR(12) NOT NULL,title VARCHAR(32) NOT NULL)")
				defer exec("DROP TABLE preferences")
				exec("INSERT INTO preferences(tenant_id,title) VALUES('A','first'),('B','other')")
				cfg.Tables = []string{"preferences"}
				api = build(false)
				many := request(snapshot, nil)
				exec("CREATE UNIQUE INDEX one_per_tenant ON preferences(tenant_id)")
				one := request(snapshot, nil)
				convert := func(target row, conflict bool) {
					t.Helper()
					cfg.Versions = map[string]migrate.Version{"v2": {Document: target["document"].(string)}}
					api = build(false)
					preview := request(diff, nil)
					if preview["dropsData"] != false || len(preview["statements"].([]any)) != 1 {
						t.Fatal(preview)
					}
					args := row{"hash": preview["hash"]}
					if conflict {
						if res := api.Execute(ctx, apply, "", args); len(res.Errors) != 1 || res.Errors[0].Message != "schema operation failed" {
							t.Fatal(res.Errors)
						}
						if got := request(snapshot, nil); got["hash"] != many["hash"] {
							t.Fatal(got)
						}
						return
					}
					request(apply, args)
					if got := request(snapshot, nil); got["hash"] != target["hash"] {
						t.Fatal(got)
					}
				}
				check := func(single bool, want string) {
					t.Helper()
					catalogue, err := engine.New(ctx, db, c.d, engine.Config{
						Resources:  []engine.Resource{{Table: "preferences", Fields: []string{"id", "title"}, Tenant: "tenant_id", Operations: []string{"list"}}},
						Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"preferences": {Singleton: single, Display: "title"}}, nil)},
						Policy:     func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil },
					})
					if err != nil {
						t.Fatal(err)
					}
					r := catalogue.Execute(ctx, "{cms{singleton} preferences(orderBy:{id:asc}){title}}", "", nil)
					if got, _ := json.Marshal(r.Data); len(r.Errors) != 0 || string(got) != fmt.Sprintf(`{"cms":[{"singleton":%t}],"preferences":%s}`, single, want) {
						t.Fatal(string(got), r.Errors)
					}
				}
				const first = `[{"title":"first"}]`
				check(true, first)
				convert(many, false)
				exec("INSERT INTO preferences(tenant_id,title) VALUES('A','second')")
				convert(one, true)
				check(false, `[{"title":"first"},{"title":"second"}]`)
				// Resolve the duplicate explicitly in the fixture. Migration must never pick a winner.
				exec("DELETE FROM preferences WHERE tenant_id='A' AND title='second'")
				convert(one, false)
				check(true, first)
				if _, err := db.Exec("INSERT INTO preferences(tenant_id,title) VALUES('A','duplicate')"); err == nil {
					t.Fatal("duplicate accepted")
				}
				var n int
				if err := db.QueryRow("SELECT count(*) FROM preferences WHERE (tenant_id='A' AND title='first') OR (tenant_id='B' AND title='other')").Scan(&n); err != nil || n != 2 {
					t.Fatal(err, n)
				}
			})

		})
	}
}
