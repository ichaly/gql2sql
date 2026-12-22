package dbhooks_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/dbhooks"
	gormhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gorm"
	gqlhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gql2sql"
	gql "github.com/gql-go/graphql"
	gmysql "gorm.io/driver/mysql"
	gpostgres "gorm.io/driver/postgres"
	gsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	_ "modernc.org/sqlite"
)

type identity struct{}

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
func testDatabases(t *testing.T, run func(*testing.T, *sql.DB, catalog.Dialect)) {
	for _, tc := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{
		{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("requires disposable database")
			}
			if tc.env == "" {
				dsn = ":memory:"
			}
			db := database(t, tc.driver, dsn)
			if tc.env == "" {
				db.SetMaxOpenConns(1)
			}
			run(t, db, tc.dialect)
		})
	}
}

type counting struct {
	engine.Runner
	queries      atomic.Int32
	execs        atomic.Int32
	queryParams  atomic.Int32
	updateParams atomic.Int32
}

func (my *counting) QueryContext(ctx context.Context, sql string, args ...any) (*sql.Rows, error) {
	my.queries.Add(1)
	my.queryParams.Store(int32(len(args)))
	return my.Runner.QueryContext(ctx, sql, args...)
}
func (my *counting) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	my.execs.Add(1)
	if strings.HasPrefix(query, "UPDATE ") {
		my.updateParams.Store(int32(len(args)))
	}
	return my.Runner.ExecContext(ctx, query, args...)
}

type hookNote struct {
	ID        int
	Title     string
	Revision  int
	CreateAt  time.Time
	CreateBy  string
	UpdateAt  time.Time
	UpdateBy  string
	RemovedAt gorm.DeletedAt
}

func (my hookNote) TableName() string { return "hook_notes" }

type hookCache struct {
	entries sync.Map
	hits    atomic.Int64
}

func (my *hookCache) Get(_ context.Context, key string) (string, error) {
	if v, ok := my.entries.Load(key); ok {
		my.hits.Add(1)
		return v.(string), nil
	}
	return "", nil
}
func (my *hookCache) Set(_ context.Context, key, value string, _ time.Duration) error {
	my.entries.Store(key, value)
	return nil
}

type hookFixture struct {
	db    *sql.DB
	orm   *gorm.DB
	api   *engine.Engine
	table *dbhooks.Table
	cache *hookCache
}

func openORM(t testing.TB, db *sql.DB, d catalog.Dialect) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector = gsqlite.Dialector{Conn: db}
	switch d.(type) {
	case postgres.Dialect:
		driver = gpostgres.New(gpostgres.Config{Conn: db})
	case mysql.Dialect:
		driver = gmysql.New(gmysql.Config{Conn: db})
	}
	orm, err := gorm.Open(driver, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return orm
}

func newHookFixture(t testing.TB, db *sql.DB, d catalog.Dialect) hookFixture {
	t.Helper()
	orm := openORM(t, db, d)
	exec(t, db, "CREATE TABLE hook_notes(id INTEGER PRIMARY KEY,title VARCHAR(50) NOT NULL,revision INTEGER NOT NULL,create_at TIMESTAMP NOT NULL,create_by VARCHAR(32) NOT NULL,update_at TIMESTAMP NOT NULL,update_by VARCHAR(32) NOT NULL,removed_at TIMESTAMP NULL DEFAULT NULL)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE hook_notes") })
	exec(t, db, "CREATE TABLE hook_events(note_id INTEGER,verb VARCHAR(12),actor VARCHAR(32),revision INTEGER,PRIMARY KEY(note_id,revision))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE hook_events") })
	exec(t, db, "CREATE TABLE hook_links(id INTEGER PRIMARY KEY,note_id INTEGER)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE hook_links") })
	exec(t, db, "INSERT INTO hook_links VALUES(1,1)")
	actor := func(ctx context.Context) string { v, _ := ctx.Value(identity{}).(string); return v }
	table, err := dbhooks.New("hook_notes",
		dbhooks.Actor(actor), dbhooks.Version("revision"), dbhooks.SoftDelete("removed_at"), dbhooks.Invalidate(),
		dbhooks.AutoFill("create_at", dbhooks.Now), dbhooks.AutoFill("create_by", dbhooks.User),
		dbhooks.AutoFill("update_at", dbhooks.Now, "create", "update", "delete", "restore"),
		dbhooks.AutoFill("update_by", dbhooks.User, "create", "update", "delete", "restore"),
		dbhooks.After(func(ctx context.Context, tx dbhooks.Runner, event dbhooks.Event) error {
			if event.Table != "hook_notes" || event.At.Location() != time.UTC {
				return errors.New("bad event")
			}
			args := make([]any, 0, 4*len(event.IDs))
			for i, id := range event.IDs {
				args = append(args, id, event.Action, event.Actor, event.Version(i))
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO hook_events VALUES "+catalog.BindRows(d, len(event.IDs), 4, 0), args...); err != nil {
				return err
			}
			if event.Actor == "fail" {
				return errors.New("private audit failure")
			}
			return nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	if err := orm.Use(gormhooks.New(table)); err != nil {
		t.Fatal(err)
	}
	cache := new(hookCache)
	hooks := gqlhooks.New(table)
	cfg := &engine.Config{NumericScalars: true, Cache: cache, CacheNamespace: "hooks", Writes: hooks, Revision: hooks.Revision, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if actor(ctx) == "editor" && a.Action == "delete" {
			return engine.Grant{}, errors.New("no delete")
		}
		return engine.Grant{}, nil
	}, Resources: []engine.Resource{
		{Table: "hook_notes", Name: "Note", PublicName: "notes", Fields: []string{"id", "title", "revision", "create_by", "update_by"}, Writable: []string{"title"}, Operations: []string{"list", "get", "count", "create", "update", "delete"}},
		{Table: "hook_links", Name: "Link", PublicName: "links", Fields: []string{"id", "note_id"}, Joins: map[string]engine.Join{"note": {Column: "note_id", Table: "hook_notes"}}, Operations: []string{"list", "get"}},
	}}
	return hookFixture{db, orm, setup(t, db, d, cfg), table, cache}
}

func asActor(t testing.TB, name string) context.Context {
	return context.WithValue(t.Context(), identity{}, name)
}
func (my hookFixture) check(t *testing.T, actor, doc, want string) {
	t.Helper()
	res := my.api.Execute(asActor(t, actor), doc, "", nil)
	if want == "" {
		if len(res.Errors) == 0 || res.Data != nil || strings.Contains(fmt.Sprint(res.Errors), "private audit") {
			t.Fatal(doc, res)
		}
		return
	}
	got, err := json.Marshal(success(t, res))
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %s, want %s (%v)", doc, got, want, err)
	}
}

func (my hookFixture) physical(t *testing.T, id int, want string) {
	t.Helper()
	var title, creator, editor string
	var version, deleted int
	err := my.db.QueryRow(fmt.Sprintf("SELECT title,create_by,update_by,revision,CASE WHEN removed_at IS NULL THEN 0 ELSE 1 END FROM hook_notes WHERE id=%d AND create_at IS NOT NULL AND update_at>=create_at", id)).Scan(&title, &creator, &editor, &version, &deleted)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%s %s %s %d %d", title, creator, editor, version, deleted)
	rows, err := my.db.Query(fmt.Sprintf("SELECT verb,actor,revision FROM hook_events WHERE note_id=%d ORDER BY revision", id))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var verb, actor string
		if err := rows.Scan(&verb, &actor, &version); err != nil {
			t.Fatal(err)
		}
		got += fmt.Sprintf(" %s/%s/%d", verb, actor, version)
	}
	if rows.Err() != nil || got != want {
		t.Fatalf("got %q want %q (%v)", got, want, rows.Err())
	}
}

func TestDBHooks(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		const create = `mutation{notes(insert:{id:1,title:"alpha"}){title revision}}`
		const list = `{notes{title}}`
		const first = `{"notes":[{"title":"alpha"}]}`
		f.check(t, "", create, "")
		f.check(t, "a", create, `{"notes":[{"revision":1,"title":"alpha"}]}`)
		f.physical(t, 1, "alpha a a 1 0 create/a/1")
		f.check(t, "a", list, first)
		f.check(t, "a", list, first)
		if f.cache.hits.Load() != 1 {
			t.Fatal("expected real SQL-result cache hit", f.cache.hits.Load())
		}
		f.check(t, "a", `{links{note{title}}}`, `{"links":[{"note":{"title":"alpha"}}]}`)
		rev := f.table.Revision()
		const update = `mutation{notes(id:1,expectedVersion:1,update:{title:"new"}){revision}}`
		for _, doc := range []string{
			`mutation{notes(id:1,update:{title:"x"}){id}}`,
			`mutation{notes(id:1,expectedVersion:0,update:{title:"bad"}){id}}`,
			`mutation{notes(id:1,expectedVersion:2147483647,update:{title:"bad"}){id}}`,
			`mutation{notes(id:1,expectedVersion:1,update:{createBy:"x"}){id}}`,
			`mutation{notes(id:1,expectedVersion:1,delete:true){id}}`,
			`mutation{notes(id:1,expectedVersion:1,update:{revision:20}){id}}`,
			`mutation{notes(where:{id:{eq:1}},update:{title:"x"}){id}}`,
		} {
			f.check(t, "editor", doc, "")
		}
		f.check(t, "fail", update, "")
		row := hookNote{ID: 1, Revision: 1}
		if err := f.orm.WithContext(asActor(t, "fail")).Model(&row).Update("title", "x").Error; err == nil {
			t.Fatal("ignored audit failure")
		}
		if rev != f.table.Revision() {
			t.Fatal("failed write invalidated cache")
		}
		f.physical(t, 1, "alpha a a 1 0 create/a/1")
		b := f.orm.WithContext(asActor(t, "b"))
		if err := b.Model(&row).Update("title", "beta").Error; err != nil {
			t.Fatal(err)
		}
		if rev == f.table.Revision() {
			t.Fatal("missing invalidation")
		}
		f.check(t, "a", list, `{"notes":[{"title":"beta"}]}`)
		f.physical(t, 1, "beta a b 2 0 create/a/1 update/b/2")
		rev = f.table.Revision()
		f.check(t, "a", update, "")
		if err := b.Delete(&row).Error; !errors.Is(err, dbhooks.ErrConflict) {
			t.Fatal("stale delete", err)
		}
		if rev != f.table.Revision() {
			t.Fatal("conflict invalidated cache")
		}
		f.check(t, "c", `mutation{notes(id:1,expectedVersion:2,delete:true){title revision}}`, `{"notes":[{"revision":2,"title":"beta"}]}`)
		f.physical(t, 1, "beta a c 3 1 create/a/1 update/b/2 delete/c/3")
		for _, doc := range []string{list, `{notes(id:1){title}}`} {
			f.check(t, "a", doc, `{"notes":[]}`)
		}
		f.check(t, "a", `{notes{countRows}}`, `{"notes":[{"countRows":0}]}`)
		f.check(t, "a", `{links{note{title}}}`, `{"links":[{"note":null}]}`)
		var n int64
		if err := b.Model(&hookNote{}).Count(&n).Error; err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if err := b.Create(&hookNote{ID: 2, Title: "gorm", CreateBy: "forged", Revision: 9, RemovedAt: gorm.DeletedAt{Valid: true, Time: time.Now()}}).Error; err != nil {
			t.Fatal(err)
		}
		f.physical(t, 2, "gorm b b 1 0 create/b/1")
		f.check(t, "d", `mutation{notes(id:2,expectedVersion:1,update:{title:"gql"}){revision}}`, `{"notes":[{"revision":2}]}`)
		row = hookNote{ID: 2, Revision: 2}
		if err := b.Model(&row).Update("create_by", "x").Error; err == nil {
			t.Fatal("accepted managed column")
		}
		if err := b.Delete(&row).Error; err != nil {
			t.Fatal(err)
		}
		f.physical(t, 2, "gql b b 3 1 create/b/1 update/d/2 delete/b/3")
		f.check(t, "b", list, `{"notes":[]}`)
	})
}

func TestDBHooksTransaction(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		ctx := asActor(t, "owner")
		const update = `mutation{notes(id:1,expectedVersion:1,update:{title:"changed"}){revision}}`
		f.check(t, "owner", `mutation{notes(insert:[{id:1,title:"one"},{id:2,title:"two"}],returnRows:false){id}}`, `{"notes":[]}`)
		f.physical(t, 2, "two owner owner 1 0 create/owner/1")
		f.check(t, "owner", `mutation{a:notes(id:1,expectedVersion:1,update:{title:"pending"}){id} b:notes(id:2,expectedVersion:3,delete:true){id}}`, "")
		rev := f.table.Revision()
		if err := f.orm.WithContext(ctx).Session(&gorm.Session{SkipDefaultTransaction: true}).Delete(&hookNote{ID: 2, Revision: 1}).Error; err == nil {
			t.Fatal("accepted unmanaged write")
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		res := f.api.ExecuteOn(ctx, tx, update, "", nil)
		if err := tx.Rollback(); err != nil || len(res.Errors) == 0 {
			t.Fatal("accepted transaction without commit owner", res, err)
		}
		rollback := errors.New("rollback")
		var notifications int
		for _, want := range []error{rollback, nil} {
			err := gormhooks.Transaction(f.orm.WithContext(ctx), func(tx *gorm.DB) error {
				s := tx.Statement
				if err := dbhooks.AfterCommit(s.Context, func() {
					if f.table.Revision() == rev {
						t.Error("notification saw cached version")
					}
					notifications++
				}); err != nil {
					return err
				}
				result := f.api.ExecuteOn(s.Context, s.ConnPool, update, "", nil)
				if len(result.Errors) > 0 {
					return errors.New(result.Errors[0].Message)
				}
				if err := tx.Model(&hookNote{ID: 2, Revision: 1}).Update("title", "second").Error; err != nil {
					return err
				}
				if f.table.Revision() != rev {
					return errors.New("invalidated before outer commit")
				}
				var n int
				if err := s.ConnPool.QueryRowContext(s.Context, "SELECT COUNT(*) FROM hook_events WHERE revision=2").Scan(&n); err != nil || n != 2 {
					return fmt.Errorf("pending audits %d: %v", n, err)
				}
				return want
			})
			if err != want {
				t.Fatal(err)
			}
			if want != nil {
				if f.table.Revision() != rev {
					t.Fatal("invalidated on rollback")
				}
				f.physical(t, 1, "one owner owner 1 0 create/owner/1")
				f.physical(t, 2, "two owner owner 1 0 create/owner/1")
			}
		}
		if notifications != 1 || f.table.Revision() == rev {
			t.Fatal("missing invalidation or incorrect notifications", notifications)
		}
		f.physical(t, 1, "changed owner owner 2 0 create/owner/1 update/owner/2")
		f.physical(t, 2, "second owner owner 2 0 create/owner/1 update/owner/2")
	})
}

func TestDBHooksContention(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(sqlite.Dialect); ok {
			db = database(t, "sqlite", filepath.Join(t.TempDir(), "contention.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
		}
		f := newHookFixture(t, db, d)
		f.check(t, "a", `mutation{notes(insert:{id:1,title:"alpha"}){revision}}`, `{"notes":[{"revision":1}]}`)
		start := make(chan struct{})
		done := make(chan error, 2)
		ctx := asActor(t, "writer")
		go func() {
			<-start
			result := f.api.Execute(ctx, `mutation{notes(id:1,expectedVersion:1,update:{title:"won"}){id}}`, "", nil)
			if len(result.Errors) == 0 {
				done <- nil
				return
			}
			done <- errors.New(result.Errors[0].Message)
		}()
		go func() {
			<-start
			done <- f.orm.WithContext(ctx).Model(&hookNote{ID: 1, Revision: 1}).Update("title", "won").Error
		}()
		close(start)
		wins := 0
		for range 2 {
			err := <-done
			if err == nil {
				wins++
			} else if err.Error() != dbhooks.ErrConflict.Error() {
				t.Error(err)
			}
		}
		if wins != 1 {
			t.Fatal("winners", wins)
		}
		f.physical(t, 1, "won a writer 2 0 create/a/1 update/writer/2")
	})
}

// A conditional change with no returned rows needs one UPDATE and one audit
// INSERT, regardless of the adapter's handling of rows affected.
func TestDBHooksSQL(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		f.check(t, "owner", `mutation{notes(insert:{id:1,title:"test"}){id}}`, `{"notes":[{"id":1}]}`)
		ctx := asActor(t, "owner")
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		runner := &counting{Runner: tx}
		var owner dbhooks.Transaction
		ctx = owner.Bind(ctx, runner)
		for i, action := range []string{`update:{title:"second"}`, "delete:true"} {
			doc := fmt.Sprintf("mutation{notes(id:1,expectedVersion:%d,%s,returnRows:false){id}}", i+1, action)
			success(t, f.api.ExecuteOn(ctx, runner, doc, "", nil))
			if q, w := runner.queries.Swap(0), runner.execs.Swap(0); q != 0 || w != 2 {
				t.Fatalf("%s: %d reads, %d writes", doc, q, w)
			}
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		owner.Finish(false, nil)
		f.physical(t, 1, "test owner owner 1 0 create/owner/1")
	})
}

func TestDBHooksDiscovery(t *testing.T) {
	db := sqliteDB(t)
	d := sqlite.Dialect{}
	f := newHookFixture(t, db, d)
	cfg := engine.Config{
		Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		Writes: gqlhooks.New(f.table), Discovery: &engine.Discovery{Exclude: []string{"hook_events", "hook_links"}, Overrides: []engine.Resource{{Table: "hook_notes", PublicName: "notes"}}},
	}
	f.api = setup(t, db, d, &cfg)
	f.check(t, "a", `mutation{notes(insert:{id:1,title:"hello",createBy:"forged"}){id}}`, "")
	f.check(t, "a", `mutation{notes(insert:{id:1,title:"hello"}){createBy}}`, `{"notes":[{"createBy":"a"}]}`)
	cfg.Discovery.Overrides[0].Writable = []string{"title", "revision"}
	if _, err := engine.New(t.Context(), db, d, cfg); err == nil {
		t.Fatal("client-writable version accepted")
	}
	for _, tables := range [][]*dbhooks.Table{{f.table}, {f.table, f.table}} {
		revision := gqlhooks.New(tables...).Revision
		deps := []engine.Dependency{{Table: "hook_notes"}}
		if len(tables) == 1 {
			deps = append(deps, engine.Dependency{Table: "hook_links"})
		}
		if version, err := revision(t.Context(), db, deps...); err != nil || version != "" {
			t.Fatal("incomplete cache coverage", version, err)
		}
	}
}

// The same database can serve ordinary and guarded schemas independently.
// Notifications registered through the engine must join the adapter's owner.
func TestDBHooksOptional(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		cfg := engine.Config{
			Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Discovery: &engine.Discovery{Exclude: []string{"hook_events", "hook_links"}},
		}
		plain := setup(t, db, d, &cfg)
		schema, err := plain.Introspect(t.Context())
		if err != nil || strings.Contains(string(schema), `"expectedVersion"`) || !strings.Contains(string(schema), `"changes"`) {
			t.Fatal("unexpected default schema", err)
		}
		rev := f.table.Revision()
		var order []string
		cfg.Writes = gqlhooks.New(f.table)
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			return s.OnWrite("hook_notes", "Check commit ordering.", engine.WriteHooks{
				AfterInsert: func(ctx context.Context, r engine.Runner, ids []any) error {
					if !dbhooks.Managed(ctx, r) {
						return errors.New("missing transaction")
					}
					if err := engine.AfterCommit(ctx, func() {
						if rev == f.table.Revision() {
							t.Error("stale revision")
						}
						order = append(order, "engine")
					}); err != nil {
						return err
					}
					return dbhooks.AfterCommit(ctx, func() { order = append(order, "adapter") })
				},
			})
		}}
		f.api = setup(t, db, d, &cfg)
		const create = `mutation{hookNotes(insert:{id:1,title:"one"}){title}}`
		f.check(t, "fail", create, "")
		if rev != f.table.Revision() || len(order) != 0 {
			t.Fatal("notified on rollback", order)
		}
		f.check(t, "a", create, `{"hookNotes":[{"title":"one"}]}`)
		if fmt.Sprint(order) != "[engine adapter]" {
			t.Fatal(order)
		}
		f.physical(t, 1, "one a a 1 0 create/a/1")
		f.check(t, "a", `mutation{hookNotes(id:1,expectedVersion:1,delete:true){id}}`, `{"hookNotes":[{"id":"1"}]}`)
		f.check(t, "a", `{hookNotes(id:1){title}}`, `{"hookNotes":[]}`)
		f.api = plain
		f.check(t, "a", `{hookNotes(id:1){title}}`, `{"hookNotes":[{"title":"one"}]}`)
	})
}

// Compare the same conditional update and transactional audit on both adapters.
func BenchmarkDBHooks(b *testing.B) {
	for _, adapter := range []string{"GraphQL", "GORM"} {
		b.Run(adapter, func(b *testing.B) {
			db := database(b, "sqlite", ":memory:")
			db.SetMaxOpenConns(1)
			f := newHookFixture(b, db, sqlite.Dialect{})
			ctx := asActor(b, "writer")
			success(b, f.api.Execute(ctx, `mutation{notes(insert:{id:1,title:"first"}){id}}`, "", nil))
			const update = `mutation Update($version:Int!){notes(id:1,expectedVersion:$version,update:{title:"next"},returnRows:false){id}}`
			orm := f.orm.WithContext(ctx)
			vars := map[string]any{}
			b.ReportAllocs()
			version := 1
			for b.Loop() {
				if adapter == "GraphQL" {
					vars["version"] = version
					success(b, f.api.Execute(ctx, update, "Update", vars))
				} else if err := orm.Model(&hookNote{ID: 1, Revision: version}).Update("title", "next").Error; err != nil {
					b.Fatal(err)
				}
				version++
			}
			var row, audits int
			if err := db.QueryRow("SELECT revision,(SELECT COUNT(*) FROM hook_events) FROM hook_notes WHERE id=1").Scan(&row, &audits); err != nil || row != version || audits != version {
				b.Fatal(row, audits, version, err)
			}
		})
	}
}
