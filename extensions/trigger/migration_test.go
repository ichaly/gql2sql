package trigger_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/extensions/trigger"
)

type probe struct {
	engine.Runner
	n int
}

func (my *probe) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	my.n++
	return my.Runner.QueryContext(ctx, q, args...)
}

func TestMigration(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE makers(id integer primary key, title varchar(20) NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE makers") })
		exec(t, db, "CREATE TABLE goods(id integer primary key,owner varchar(20) NOT NULL,maker integer, FOREIGN KEY(maker) REFERENCES makers(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE goods") })
		makers := engine.Resource{Table: "makers", Fields: []string{"id", "title"}}
		goods := engine.Resource{Table: "goods", Tenant: "owner", Fields: []string{"id"}, Relations: map[string]string{"brand": "maker"}}
		res := []engine.Resource{goods, makers}
		if _, err := trigger.Open(ctx, db, d, res...); err == nil {
			t.Fatal("Open installed triggers")
		}
		if err := trigger.Migrate(ctx, db, d, goods); err == nil || !strings.Contains(err.Error(), "goods -> makers") {
			t.Fatal("accepted missing dependency", err)
		}
		aborted, cancel := context.WithCancel(ctx)
		cancel()
		if err := trigger.Migrate(aborted, db, d, res...); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		one := install(t, db, d, makers)
		exec(t, db, "INSERT INTO makers VALUES(1,'first')")
		a, b := engine.Dependency{Table: "goods", Tenant: "a"}, engine.Dependency{Table: "makers"}
		version := func(read engine.Revision, deps ...engine.Dependency) string {
			t.Helper()
			p := &probe{Runner: db}
			v, err := read(ctx, p, deps...)
			if err != nil || p.n != 1 || len(v) != 64 {
				t.Fatalf("%d queries, token %q: %v", p.n, v, err)
			}
			return v
		}
		first := version(one, b)
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				if err := trigger.Migrate(ctx, db, d, res...); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if version(one, b) != first {
			t.Fatal("migration reset another resource")
		}
		read, err := trigger.Open(ctx, db, d, res...)
		if err != nil {
			t.Fatal(err)
		}
		for _, dep := range []engine.Dependency{{Table: "unknown"}, {Table: "goods"}, {Table: "makers", Tenant: "a"}} {
			if v, err := read(ctx, db, dep); v != "" || err == nil {
				t.Fatalf("accepted %v", dep)
			}
		}
		exec(t, db, "INSERT INTO goods VALUES(1,'a',1)")
		exec(t, db, "UPDATE goods SET maker=1 WHERE id=1")
		checkVersion := func(scope string, want int) {
			t.Helper()
			var n int
			if err := db.QueryRow("SELECT version FROM __gql2sql_revisions WHERE scope="+d.Bind(1), scope).Scan(&n); err != nil || n != want {
				t.Fatal(scope, n, want, err)
			}
		}
		checkVersion("a", 2)
		prev := version(read, a, b)
		if version(read, b, a, a) != prev {
			t.Fatal("order or duplicate changed token")
		}
		if err := trigger.Migrate(ctx, db, d, makers); err != nil || version(read, a, b) != prev {
			t.Fatal("removed tracking", err)
		}
		cfg := engine.Config{Policy: policy, Revision: read, Resources: res}
		api := setup(t, db, d, &cfg)
		query := func(want string) {
			t.Helper()
			got := success(t, api.Execute(context.WithValue(ctx, identity{}, "a"), "{goods{brand{title}}}", "", nil))
			if got["goods"].([]any)[0].(map[string]any)["brand"].(map[string]any)["title"] != want {
				t.Fatal(got, want)
			}
		}
		query("first")
		exec(t, db, "UPDATE makers SET title='second'")
		if version(read, a, b) == prev {
			t.Fatal("missed related write")
		}
		query("second")
		exec(t, db, "UPDATE goods SET owner='b'")
		checkVersion("a", 3)
		checkVersion("b", 1)
		list := "SELECT name FROM sqlite_schema WHERE type='trigger' AND tbl_name='makers' AND name LIKE '%UPDATE'"
		suffix := ""
		switch d.(type) {
		case postgres.Dialect:
			list = "SELECT tgname FROM pg_trigger WHERE tgrelid='makers'::regclass AND NOT tgisinternal"
			suffix = " ON makers"
			prior := version(read, a)
			exec(t, db, "TRUNCATE goods")
			if version(read, a) == prior {
				t.Fatal("truncate did not invalidate tenant")
			}
		case mysql.Dialect:
			list = "SELECT trigger_name FROM information_schema.triggers WHERE trigger_schema=DATABASE() AND event_object_table='makers' AND event_manipulation='UPDATE'"
		}
		var name string
		if err := db.QueryRow(list).Scan(&name); err != nil {
			t.Fatal(err)
		}
		prev = version(read, b)
		if !strings.HasPrefix(name, "__gql2sql_revisions_") {
			t.Fatal("unreserved trigger name", name)
		}
		exec(t, db, "DROP TRIGGER "+d.Quote(name)+suffix)
		if _, err := trigger.Open(ctx, db, d, res...); err == nil {
			t.Fatal("accepted missing trigger")
		}
		exec(t, db, "UPDATE makers SET title='repair'")
		if err := trigger.Migrate(ctx, db, d, res...); err != nil || prev == version(read, b) {
			t.Fatal("repair reused token", err)
		}
		exec(t, db, "DELETE FROM __gql2sql_revisions WHERE scope=''")
		if token, err := read(ctx, db, a, b); err == nil || token != "" {
			t.Fatal("accepted incomplete migration")
		}
		if err := trigger.Migrate(ctx, db, d, res...); err != nil {
			t.Fatal(err)
		}
		cfg.Resources = []engine.Resource{{Table: "__gql2sql_revisions", Fields: []string{"scope"}}}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("exposed version table")
		}
		cfg.Resources = nil
		auto := setup(t, db, d, &cfg)
		if slices.ContainsFunc(auto.PublicResources(), func(r engine.PublicResource) bool { return r.Table == "__gql2sql_revisions" }) {
			t.Fatal("discovered internal table")
		}
	})
}

func TestPostgresSchemas(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(postgres.Dialect); !ok {
			t.Skip("PostgreSQL schemas")
		}
		ctx := t.Context()
		source := engine.Resource{Table: "entries"}
		var versions []string
		for i, ns := range []string{"log_a", "log_b"} {
			exec(t, db, "CREATE SCHEMA "+ns)
			t.Cleanup(func() { exec(t, db, "DROP SCHEMA "+ns+" CASCADE") })
			exec(t, db, "CREATE TABLE "+ns+".entries(id integer primary key)")
			bound, err := postgres.WithSchemas(ctx, db, ns)
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				t.Cleanup(func() { exec(t, db, "DROP TABLE __gql2sql_revisions") })
			}
			if err := trigger.Migrate(ctx, db, bound, source); err != nil {
				t.Fatal(err)
			}
			read, err := trigger.Open(ctx, db, bound, source)
			if err != nil {
				t.Fatal(err)
			}
			dep := engine.Dependency{Table: "entries"}
			v, err := read(ctx, db, dep)
			if err != nil || slices.Contains(versions, v) {
				t.Fatal("colliding schemas", err)
			}
			versions = append(versions, v)
			exec(t, db, fmt.Sprintf("INSERT INTO %s.entries VALUES(1),(2)", ns))
			var count int
			if err := db.QueryRow("SELECT version FROM __gql2sql_revisions WHERE resource=$1", bound.QuoteTable("entries")).Scan(&count); err != nil || count != 1 {
				t.Fatal("statement trigger", err, count)
			}
		}
	})
}

// A hidden junction is part of the migration even though it has no GraphQL root.
func TestDependencyGraph(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		for _, table := range []struct{ name, ddl string }{
			{"members", "id INTEGER PRIMARY KEY"},
			{"badges", "id INTEGER PRIMARY KEY"},
			{"member_badges", "member_id INTEGER NOT NULL,badge_id INTEGER NOT NULL,PRIMARY KEY(member_id,badge_id),FOREIGN KEY(member_id) REFERENCES members(id),FOREIGN KEY(badge_id) REFERENCES badges(id)"},
			{"unrelated", "id INTEGER PRIMARY KEY"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"("+table.ddl+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
		}
		exec(t, db, "INSERT INTO members VALUES(1)")
		exec(t, db, "INSERT INTO badges VALUES(2)")
		var resources []engine.Resource
		cfg := engine.Config{CacheTables: []string{"members"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			var err error
			resources, err = s.Dependencies(cfg.CacheTables...)
			return err
		}}
		setup(t, db, d, &cfg)
		if len(resources) != 3 || resources[0].Table != "badges" || resources[1].Table != "member_badges" || resources[2].Table != "members" {
			t.Fatal(resources)
		}
		read := install(t, db, d, resources...)
		cfg.Extensions = nil
		var calls int
		cfg.Revision = func(ctx context.Context, r engine.Runner, deps ...engine.Dependency) (string, error) {
			calls++
			if len(deps) != 3 {
				t.Fatalf("missing query dependencies %v", deps)
			}
			return read(ctx, r, deps...)
		}
		api := setup(t, db, d, &cfg)
		success(t, api.Execute(ctx, "{badges{id}}", "", nil))
		if calls != 0 {
			t.Fatal("dependency-only root probed versions")
		}
		const query = "{members{badges{id}}}"
		check := func(want int) {
			t.Helper()
			result := success(t, api.Execute(ctx, query, "", nil))
			rows := result["members"].([]any)[0].(map[string]any)["badges"].([]any)
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM member_badges WHERE member_id=1").Scan(&n); err != nil || len(rows) != want || n != want || n == 1 && rows[0].(map[string]any)["id"] != "2" {
				t.Fatal(rows, n, err)
			}
		}
		check(0)
		check(0)
		exec(t, db, "INSERT INTO member_badges VALUES(1,2)")
		check(1)
		exec(t, db, "DELETE FROM member_badges")
		check(0)
		if calls != 4 {
			t.Fatal(calls)
		}
	})
}

func TestManualClock(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE manual_notes(id INTEGER PRIMARY KEY, org VARCHAR(30))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE manual_notes") })
		resource := engine.Resource{Table: "manual_notes", Tenant: "org"}
		clock, err := trigger.Manual(ctx, db, d, resource)
		if err != nil {
			t.Fatal(err)
		}
		if err := clock.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		peer, err := trigger.Manual(ctx, db, d, resource)
		if err != nil {
			t.Fatal(err)
		}
		read := func() string {
			t.Helper()
			p := &probe{Runner: db}
			token, err := peer.Revision(ctx, p, engine.Dependency{Table: resource.Table, Tenant: "a"})
			if err != nil || token == "" || p.n != 1 {
				t.Fatal(err, token, p.n)
			}
			return token
		}
		first := read()
		exec(t, db, "INSERT INTO manual_notes VALUES(1,'a')")
		if err := clock.Migrate(ctx); err != nil || read() != first {
			t.Fatal("unexpected trigger or version reset", err)
		}
		for _, commit := range []bool{false, true} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := clock.Advance(ctx, tx, resource.Table); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			if commit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil || (read() != first) != commit {
				t.Fatal("incorrect commit visibility", err)
			}
		}
		if err := clock.Advance(ctx, db, "other"); err == nil {
			t.Fatal("accepted unknown table")
		}
		if _, err := trigger.Open(ctx, db, d, resource); err == nil {
			t.Fatal("manual clock registered as database trigger")
		}
	})
}
