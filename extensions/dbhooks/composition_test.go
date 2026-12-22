package dbhooks_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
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
			strings.NewReplacer("expectedVersion:2", "expectedVersion:1", "expectedVersion:1", "expectedVersion:2").Replace(changes),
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

func batchDocuments(mixed bool) (insert, update string) {
	var list, changes []string
	for i := 1; i <= 200; i++ {
		list = append(list, fmt.Sprintf(`{id:%d,title:"old"}`, i))
		v := 1
		if mixed && i%2 == 0 {
			v = 2
		}
		changes = append(changes, fmt.Sprintf(`{id:%d,expectedVersion:%d,patch:{title:"new"}}`, i, v))
	}
	return "mutation{notes(insert:[" + strings.Join(list, ",") + "],returnRows:false){id}}", "mutation{notes(changes:[" + strings.Join(changes, ",") + "],returnRows:false){id}}"
}

func TestVersionBatchSQL(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		insert, update := batchDocuments(false)
		f.check(t, "a", insert, `{"notes":[]}`)
		ctx := asActor(t, "b")
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		r := &counting{Runner: tx}
		var owner dbhooks.Transaction
		ctx = owner.Bind(ctx, r)
		success(t, f.api.ExecuteOn(ctx, r, update, "", nil))
		if r.queries.Load() != 1 || r.execs.Load() != 2 {
			t.Fatal("unexpected batch SQL", r.queries.Load(), r.execs.Load())
		}
		// A patch pair and target key per row, two fills and one shared version.
		if q, w := r.queryParams.Load(), r.updateParams.Load(); q != 201 || w != 200*3+3 {
			t.Fatal("unexpected lock or UPDATE bindings", q, w)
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

// A discard-only insert needs generated keys only for work that consumes them.
func TestGeneratedBatchKeys(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := "INTEGER PRIMARY KEY"
		switch d.(type) {
		case postgres.Dialect:
			key = "SERIAL PRIMARY KEY"
		case mysql.Dialect:
			key = "INTEGER PRIMARY KEY AUTO_INCREMENT"
		}
		exec(t, db, "CREATE TABLE hook_articles(id "+key+",title VARCHAR(60) NOT NULL,created TIMESTAMP NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE hook_articles") })
		var rows []string
		for i := range 200 {
			rows = append(rows, fmt.Sprintf(`{title:"item%d"}`, i))
		}
		doc := "mutation{articles(insert:[" + strings.Join(rows, ",") + "],returnRows:false){id}}"
		for _, audit := range []bool{false, true} {
			opts := []dbhooks.Option{dbhooks.AutoFill("created", dbhooks.Now)}
			var keys []any
			if audit {
				opts = append(opts, dbhooks.After(func(_ context.Context, _ dbhooks.Runner, e dbhooks.Event) error {
					keys = slices.Clone(e.IDs)
					return nil
				}))
			}
			table, err := dbhooks.New("hook_articles", opts...)
			if err != nil {
				t.Fatal(err)
			}
			api := setup(t, db, d, &engine.Config{Writes: gqlhooks.New(table), Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "hook_articles", PublicName: "articles"}}}})
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			r := &counting{Runner: tx}
			var owner dbhooks.Transaction
			ctx := owner.Bind(t.Context(), r)
			data := success(t, api.ExecuteOn(ctx, r, doc, "", nil))
			if got, _ := json.Marshal(data); string(got) != `{"articles":[]}` {
				t.Fatal(string(got))
			}
			if !audit && (r.queries.Load() != 0 || r.execs.Load() != 1) {
				t.Fatal("unnecessary key reads or split batch", r.queries.Load(), r.execs.Load())
			}
			var n, titles, stamps int
			if err := tx.QueryRow("SELECT COUNT(*),COUNT(DISTINCT title),COUNT(DISTINCT created) FROM hook_articles").Scan(&n, &titles, &stamps); err != nil || n != 200 || titles != 200 || stamps != 1 {
				t.Fatal(n, titles, stamps, err)
			}
			if audit {
				if len(keys) != 200 {
					t.Fatal("missing keys", len(keys))
				}
				if err := tx.QueryRow("SELECT COUNT(*) FROM hook_articles WHERE id IN "+catalog.BindRows(d, 1, len(keys), 0), keys...).Scan(&n); err != nil || n != 200 {
					t.Fatal("wrong generated keys", n, err)
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			owner.Finish(false, nil)
			if err := db.QueryRow("SELECT COUNT(*) FROM hook_articles").Scan(&n); err != nil || n != 0 {
				t.Fatal(err, n)
			}
		}
	})
}

func BenchmarkVersionBatch(b *testing.B) {
	for _, mixed := range []bool{false, true} {
		b.Run(fmt.Sprintf("mixed=%t", mixed), func(b *testing.B) {
			db := database(b, "sqlite", ":memory:")
			db.SetMaxOpenConns(1)
			f := newHookFixture(b, db, sqlite.Dialect{})
			ctx := asActor(b, "writer")
			insert, update := batchDocuments(mixed)
			success(b, f.api.Execute(ctx, insert, "", nil))
			expected := "1"
			if mixed {
				exec(b, db, "UPDATE hook_notes SET revision=2 WHERE id%2=0")
				expected = "2-id%2"
			}
			for b.Loop() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				var owner dbhooks.Transaction
				success(b, f.api.ExecuteOn(owner.Bind(ctx, tx), tx, update, "", nil))
				if err := tx.Rollback(); err != nil {
					b.Fatal(err)
				}
				owner.Finish(false, nil)
			}
			var n, events int
			if err := db.QueryRow("SELECT COUNT(*),(SELECT COUNT(*) FROM hook_events) FROM hook_notes WHERE revision="+expected+" AND title='old'").Scan(&n, &events); err != nil || n != 200 || events != 200 {
				b.Fatal(err, n, events)
			}
		})
	}
}

// A non-unit step must preserve the plugin's requested version for each key.
type customVersions struct{ gqlhooks.Plugin }

func (my customVersions) Guards() (map[string]engine.WriteGuard, error) {
	return map[string]engine.WriteGuard{"hook_custom": {
		Version: "revision", Managed: []string{"revision"},
		Prepare: func(_ context.Context, _ engine.Runner, _ string, _ []any, expected []int) (engine.WriteEffect, error) {
			if len(expected) != 2 {
				return engine.WriteEffect{}, errors.New("need two versions")
			}
			return engine.WriteEffect{Versions: []int{expected[0] + 1, expected[1] + 5}}, nil
		},
	}}, nil
}

func TestCustomVersions(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE hook_custom(id INTEGER PRIMARY KEY,title VARCHAR(60) NOT NULL,revision INTEGER NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE hook_custom") })
		exec(t, db, "INSERT INTO hook_custom VALUES (1,'first',7),(2,'second',3)")
		cfg := engine.Config{Writes: customVersions{}, NumericScalars: true,
			Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "hook_custom", PublicName: "records"}}},
		}
		f := hookFixture{api: setup(t, db, d, &cfg)}
		const doc = `mutation{records(changes:[{id:2,expectedVersion:3,patch:{title:"b"}},{id:1,expectedVersion:7,patch:{title:"a"}}],orderBy:{id:asc}){title revision}}`
		f.check(t, "", doc, `{"records":[{"revision":12,"title":"a"},{"revision":4,"title":"b"}]}`)
		f.check(t, "", doc, "")
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM hook_custom WHERE (id=1 AND revision=12 AND title='a') OR (id=2 AND revision=4 AND title='b')").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}

// A hook can change a locked row in the same transaction. The UPDATE must
// still compare every old version and roll the entire batch back.
func TestVersionRecheck(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE hook_recheck(id INTEGER PRIMARY KEY,title VARCHAR(60) NOT NULL,revision INTEGER NOT NULL,org VARCHAR(12) NOT NULL,removed TIMESTAMP NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE hook_recheck") })
		exec(t, db, "INSERT INTO hook_recheck VALUES (1,'first',1,'a',NULL),(2,'second',1,'a',NULL),(3,'other',1,'b',NULL),(4,'gone',1,'a',CURRENT_TIMESTAMP)")
		var changed, applied bool
		table, err := dbhooks.New("hook_recheck", dbhooks.Version("revision"), dbhooks.SoftDelete("removed"), dbhooks.Invalidate(),
			dbhooks.Before(func(ctx context.Context, r dbhooks.Runner, _ dbhooks.Event) error {
				_, err := r.ExecContext(ctx, "UPDATE hook_recheck SET revision=revision+1 WHERE id=1")
				changed = err == nil
				return err
			}),
			dbhooks.After(func(context.Context, dbhooks.Runner, dbhooks.Event) error { applied = true; return nil }))
		if err != nil {
			t.Fatal(err)
		}
		cfg := engine.Config{Writes: gqlhooks.New(table),
			Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "a"}, nil },
			Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "hook_recheck", Tenant: "org", PublicName: "records"}}},
		}
		f := hookFixture{api: setup(t, db, d, &cfg)}
		rev := table.Revision()
		const doc = `mutation{records(changes:[{id:%d,expectedVersion:%d,patch:{title:"b"}},{id:1,expectedVersion:1,patch:{title:"a"}}]){id}}`
		for _, id := range []int{3, 4} {
			f.check(t, "", fmt.Sprintf(doc, id, 1), "")
			if changed || applied || rev != table.Revision() {
				t.Fatal("out-of-scope batch reached hooks", id)
			}
		}
		for _, version := range []int{1, 2} {
			if version == 2 {
				exec(t, db, "UPDATE hook_recheck SET revision=2 WHERE id=2")
			}
			changed = false
			f.check(t, "", fmt.Sprintf(doc, 2, version), "")
			if !changed || applied || rev != table.Revision() {
				t.Fatal("incorrect hook lifecycle", changed, applied)
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM hook_recheck WHERE (id=1 AND revision=1 AND title='first') OR (id=2 AND revision="+d.Bind(1)+" AND title='second') OR (id=3 AND revision=1 AND title='other') OR (id=4 AND revision=1 AND title='gone' AND removed IS NOT NULL)", version).Scan(&n); err != nil || n != 4 {
				t.Fatal(n, err)
			}
		}
	})
}
