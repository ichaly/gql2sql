package dbhooks_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/dbhooks"
	gormhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gorm"
	gqlhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gql2sql"
)

func TestVersionedChanges(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		f.check(t, "a", `mutation{notes(insert:[{id:1,title:"one"},{id:2,title:"two"}],returnRows:false){id}}`, `{"notes":[]}`)
		f.check(t, "a", `mutation{notes(id:1,expectedVersion:1,update:{title:"first"}){revision}}`, `{"notes":[{"revision":2}]}`)
		rev := f.table.Revision()
		const changes = `mutation{notes(changes:[{id:2,expectedVersion:1,patch:{title:"b"}},{id:1,expectedVersion:2,patch:{title:"a"}}],orderBy:{id:asc}){id title revision}}`
		for _, doc := range []string{
			strings.Replace(changes, "expectedVersion:2", "expectedVersion:1", 1),
			strings.Replace(changes, "id:1", "id:2", 1),
			strings.Replace(changes, "expectedVersion:2", "expectedVersion:0", 1),
			strings.Replace(changes, "changes:", "expectedVersion:2,changes:", 1),
		} {
			f.check(t, "b", doc, "")
		}
		f.check(t, "fail", changes, "")
		if rev != f.table.Revision() {
			t.Fatal("failed batch changed cache")
		}
		f.physical(t, 1, "first a a 2 0 create/a/1 update/a/2")
		f.physical(t, 2, "two a a 1 0 create/a/1")
		f.check(t, "b", changes, `{"notes":[{"id":1,"revision":3,"title":"a"},{"id":2,"revision":2,"title":"b"}]}`)
		f.physical(t, 1, "a a b 3 0 create/a/1 update/a/2 update/b/3")
		f.physical(t, 2, "b a b 2 0 create/a/1 update/b/2")
		if rev == f.table.Revision() {
			t.Fatal("batch did not invalidate")
		}
	})
}

func (my hookFixture) maintenance(t *testing.T, d catalog.Dialect) *engine.Engine {
	t.Helper()
	cfg := engine.Config{NumericScalars: true, Writes: gqlhooks.New(my.table), Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if a.Action == "restore" || a.Action == "purge" {
			if ctx.Value(identity{}) == "denied" {
				return engine.Grant{}, errors.New("not allowed")
			}
			if ctx.Value(identity{}) == "restricted" {
				return engine.Grant{Match: map[string]any{"id": 999}}, nil
			}
		}
		return engine.Grant{}, nil
	}, Resources: []engine.Resource{{Table: "hook_notes", Name: "Note", PublicName: "notes", Fields: []string{"id", "revision", "title"}, Writable: []string{"title"}, Operations: []string{"get", "list", "delete", "restore", "purge"}}}}
	return setup(t, my.db, d, &cfg)
}

func TestDeletedMaintenance(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		f.check(t, "a", `mutation{notes(insert:[{id:1,title:"one"},{id:2,title:"two"}],returnRows:false){id}}`, `{"notes":[]}`)
		const restore = `mutation{notes(id:1,restore:true,expectedVersion:2){title revision}}`
		const purge = `mutation{notes(id:2,purge:true,expectedVersion:4){title}}`
		f.check(t, "a", restore, "")
		f.check(t, "a", purge, "")
		f.api = f.maintenance(t, d)
		b := f.orm.WithContext(asActor(t, "b"))
		if err := gormhooks.Purge(b, &hookNote{ID: 1, Revision: 1}); !errors.Is(err, dbhooks.ErrConflict) {
			t.Fatal("active purge", err)
		}
		f.check(t, "a", `mutation{notes(id:2,purge:true,expectedVersion:1){id}}`, "")
		for i := 1; i <= 2; i++ {
			if err := b.Delete(&hookNote{ID: i, Revision: 1}).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, actor := range []string{"denied", "restricted", "fail"} {
			f.check(t, actor, restore, "")
		}
		if err := gormhooks.Restore(b.Where("id = ?", 99), &hookNote{ID: 2, Revision: 2}); !errors.Is(err, dbhooks.ErrConflict) {
			t.Fatal("ignored scope", err)
		}
		if err := gormhooks.Restore(b, &hookNote{ID: 2, Revision: 1}); !errors.Is(err, dbhooks.ErrConflict) {
			t.Fatal("stale restore", err)
		}
		f.physical(t, 1, "one a b 2 1 create/a/1 delete/b/2")
		f.physical(t, 2, "two a b 2 1 create/a/1 delete/b/2")
		f.check(t, "a", restore, `{"notes":[{"revision":3,"title":"one"}]}`)
		if err := gormhooks.Restore(b, &hookNote{ID: 2, Revision: 2}); err != nil {
			t.Fatal(err)
		}
		f.physical(t, 1, "one a a 3 0 create/a/1 delete/b/2 restore/a/3")
		f.physical(t, 2, "two a b 3 0 create/a/1 delete/b/2 restore/b/3")
		f.check(t, "a", `mutation{a:notes(id:1,expectedVersion:3,delete:true){id} b:notes(id:2,expectedVersion:3,delete:true){id}}`, `{"a":[{"id":1}],"b":[{"id":2}]}`)
		for _, actor := range []string{"denied", "restricted", "fail"} {
			f.check(t, actor, purge, "")
		}
		if err := gormhooks.Purge(b, &hookNote{ID: 1, Revision: 4}); err != nil {
			t.Fatal(err)
		}
		f.check(t, "a", purge, `{"notes":[]}`)
		var count, audits int
		if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM hook_notes),(SELECT COUNT(*) FROM hook_events WHERE verb='purge' AND revision=5)").Scan(&count, &audits); err != nil || count != 0 || audits != 2 {
			t.Fatal(err, count, audits)
		}
	})
}

type article struct {
	ID      int
	Title   string
	Stamp   string
	Created time.Time
}

func (my article) TableName() string { return "hook_articles" }

func TestIndependentRules(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE hook_articles(id INTEGER PRIMARY KEY,title VARCHAR(60) NOT NULL,stamp VARCHAR(50) NOT NULL,created TIMESTAMP NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE hook_articles") })
		var history []string
		reads := 0
		table, err := dbhooks.New("hook_articles", dbhooks.AutoFill("created", dbhooks.Now),
			dbhooks.AutoFill("stamp", func(ctx context.Context, e dbhooks.Event) (any, error) { return "on-" + e.Action, nil }, "create", "update"),
			dbhooks.Before(func(ctx context.Context, tx dbhooks.Runner, e dbhooks.Event) error {
				if ctx.Value(identity{}) == "deny" {
					return errors.New("custom before failed")
				}
				history = append(history, "before "+e.Action)
				return nil
			}),
			dbhooks.Snapshots(func(ctx context.Context, r dbhooks.Runner, ids []any) ([]map[string]any, error) {
				reads++
				rows, err := r.QueryContext(ctx, "SELECT title,stamp FROM hook_articles WHERE id="+d.Bind(1), ids[0])
				if err != nil {
					return nil, err
				}
				defer rows.Close()
				var title, stamp string
				if !rows.Next() {
					return nil, sql.ErrNoRows
				}
				if err := rows.Scan(&title, &stamp); err != nil {
					return nil, err
				}
				return []map[string]any{{"title": title, "stamp": stamp}}, nil
			}),
			dbhooks.After(func(ctx context.Context, tx dbhooks.Runner, e dbhooks.Event) error {
				if ctx.Value(identity{}) == "fail" {
					return errors.New("custom after failed")
				}
				if e.Version(0) != 0 || e.Actor != "" {
					return errors.New("unexpected version or actor")
				}
				history = append(history, fmt.Sprint(e.Action, " ", e.Fields(0)))
				return dbhooks.AfterCommit(ctx, func() { history = append(history, "commit") })
			}))
		if err != nil {
			t.Fatal(err)
		}
		hooks := gqlhooks.New(table)
		cfg := engine.Config{Writes: hooks, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Resources: []engine.Resource{{Table: "hook_articles", Name: "Article", PublicName: "articles", Fields: []string{"id", "title", "stamp"}, Writable: []string{"title"}, Operations: []string{"get", "list", "create", "update", "delete"}}}}
		f := hookFixture{db: db, api: setup(t, db, d, &cfg), orm: openORM(t, db, d)}
		if err := f.orm.Use(gormhooks.New(table)); err != nil {
			t.Fatal(err)
		}
		s, err := f.api.Introspect(t.Context())
		if err != nil || strings.Contains(string(s), `"expectedVersion"`) {
			t.Fatal("unexpected version argument", err)
		}
		f.check(t, "deny", `mutation{articles(insert:{id:1,title:"one"}){id}}`, "")
		f.check(t, "", `mutation{articles(insert:{id:1,title:"one"}){stamp}}`, `{"articles":[{"stamp":"on-create"}]}`)
		if err := f.orm.WithContext(asActor(t, "fail")).Model(&article{ID: 1}).Update("title", "lost").Error; err == nil {
			t.Fatal("ignored hook failure")
		}
		f.check(t, "", `{articles{title}}`, `{"articles":[{"title":"one"}]}`)
		if err := f.orm.Model(&article{ID: 1}).Update("title", "gorm").Error; err != nil {
			t.Fatal(err)
		}
		f.check(t, "", `mutation{articles(id:1,update:{title:"two"}){stamp}}`, `{"articles":[{"stamp":"on-update"}]}`)
		f.check(t, "", `mutation{articles(id:1,delete:true){title}}`, `{"articles":[{"title":"two"}]}`)
		if fmt.Sprint(history) != "[before create create [stamp title] commit before update before update update [stamp title] commit before update update [title] commit before delete delete [stamp title] commit]" || reads != 8 {
			t.Fatal(history, reads)
		}
		if token, err := hooks.Revision(t.Context(), db, engine.Dependency{Table: "hook_articles"}); err != nil || token != "" {
			t.Fatal(token, err)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM hook_articles").Scan(&n); err != nil || n != 0 {
			t.Fatal(err, n)
		}
	})
}

func TestAutoFillOnly(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE hook_articles(id INTEGER PRIMARY KEY,title VARCHAR(60) NOT NULL,stamp VARCHAR(50),created TIMESTAMP NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE hook_articles") })
		table, err := dbhooks.New("hook_articles", dbhooks.AutoFill("created", dbhooks.Now))
		if err != nil {
			t.Fatal(err)
		}
		cfg := engine.Config{Writes: gqlhooks.New(table), Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "hook_articles", PublicName: "articles"}}}}
		f := hookFixture{db: db, api: setup(t, db, d, &cfg), orm: openORM(t, db, d)}
		if err := f.orm.Use(gormhooks.New(table)); err != nil {
			t.Fatal(err)
		}
		f.check(t, "", `mutation{articles(insert:{id:1,title:"gql"}){title}}`, `{"articles":[{"title":"gql"}]}`)
		f.check(t, "", `mutation{articles(id:1,update:{created:"2023-01-01"}){title}}`, "")
		if err := f.orm.Create(&article{ID: 2, Title: "gorm"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.orm.Model(&article{ID: 2}).Update("title", "gorm").Error; err != nil {
			t.Fatal(err)
		}
		if err := gormhooks.Purge(f.orm, &article{ID: 2}); err == nil {
			t.Fatal("purge without soft delete")
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM hook_articles WHERE created IS NOT NULL AND ((id=1 AND title='gql' AND stamp IS NULL) OR (id=2 AND title='gorm' AND stamp=''))").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}

func TestVersionBatchSQL(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		var list, changes []string
		for i := 1; i <= 200; i++ {
			list = append(list, fmt.Sprintf(`{id:%d,title:"old"}`, i))
			changes = append(changes, fmt.Sprintf(`{id:%d,expectedVersion:1,patch:{title:"new"}}`, i))
		}
		f.check(t, "a", "mutation{notes(insert:["+strings.Join(list, ",")+"],returnRows:false){id}}", `{"notes":[]}`)
		ctx := asActor(t, "b")
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		r := &counting{Runner: tx}
		var owner dbhooks.Transaction
		ctx = owner.Bind(ctx, r)
		success(t, f.api.ExecuteOn(ctx, r, "mutation{notes(changes:["+strings.Join(changes, ",")+"],returnRows:false){id}}", "", nil))
		if r.queries.Load() != 1 || r.execs.Load() != 2 {
			t.Fatal("unexpected batch SQL", r.queries.Load(), r.execs.Load())
		}
		var n, audits int
		if err := tx.QueryRow("SELECT (SELECT COUNT(*) FROM hook_notes WHERE title='new' AND revision=2 AND update_by='b'),(SELECT COUNT(*) FROM hook_events WHERE verb='update' AND revision=2)").Scan(&n, &audits); err != nil || n != 200 || audits != 200 {
			t.Fatal(n, audits, err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		owner.Finish(false, nil)
		f.physical(t, 200, "old a a 1 0 create/a/1")
	})
}
