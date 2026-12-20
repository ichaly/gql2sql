package gql2sql_test

import (
	"bytes"
	"context"
	"database/sql"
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
)

// Hold the only connection: any database access during restoration must fail.
func restoredEngine(t *testing.T, db *sql.DB, d catalog.Dialect, c engine.Config, live *engine.Engine, views ...string) *engine.Engine {
	t.Helper()
	version := catalog.Version{Source: "test", Revision: "001"}
	raw, err := version.Capture(t.Context(), db, d, views...)
	if err != nil {
		t.Fatal(err)
	}
	old := db.Stats().MaxOpenConnections
	db.SetMaxOpenConns(1)
	defer db.SetMaxOpenConns(old)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := db.Stats().WaitCount
	c.Catalog, err = version.Restore(db, d, raw)
	if err != nil {
		t.Fatal(err)
	}
	clear(raw)
	e, err := engine.New(ctx, db, d, c)
	if err != nil {
		t.Fatal(err)
	}
	a, err := live.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Introspect(ctx)
	if err != nil || !bytes.Equal(a, b) || db.Stats().WaitCount != waits {
		t.Fatal("restored introspection changed or accessed the pool", err)
	}
	return e
}

func TestCatalogSnapshot(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE books(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10) NOT NULL,title VARCHAR(80),secret VARCHAR(80))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE books") })
		exec(t, db, "CREATE VIEW titles AS SELECT id,tenant_id,title FROM books")
		t.Cleanup(func() { exec(t, db, "DROP VIEW titles") })
		switch d.(type) {
		case postgres.Dialect:
			exec(t, db, "COMMENT ON COLUMN books.title IS 'Display name'")
		case mysql.Dialect:
			exec(t, db, "ALTER TABLE books MODIFY title VARCHAR(80) COMMENT 'Display name'")
		}
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Exclude: []string{"books.secret"}, Overrides: []engine.Resource{{Table: "titles", Fields: []string{"id", "title"}, View: &engine.View{Key: "id"}}}}}
		live := setup(t, db, d, &cfg)
		e := restoredEngine(t, db, d, cfg, live, "titles")
		exec(t, db, "INSERT INTO books VALUES(1,'A','local','private'),(2,'B','foreign','hidden')")
		for _, tenant := range []string{"A", "B"} {
			ctx := context.WithValue(t.Context(), identity{}, tenant)
			counter := &counting{Runner: db}
			data := success(t, e.ExecuteOn(ctx, counter, "{books{title} titles{title}}", "", nil))
			var want string
			if err := db.QueryRow("SELECT title FROM books WHERE tenant_id="+d.Bind(1), tenant).Scan(&want); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"books", "titles"} {
				rows := data[key].([]any)
				if len(rows) != 1 || rows[0].(map[string]any)["title"] != want {
					t.Fatal(data)
				}
			}
			if len(e.ExecuteOn(ctx, counter, "{books{secret}}", "", nil).Errors) == 0 || counter.queries.Load() != 1 {
				t.Fatal("read outside configured scope")
			}
		}
	})
}

func TestCatalogBinding(t *testing.T) {
	db := sqliteDB(t)
	d := sqlite.Dialect{}
	exec(t, db, "CREATE TABLE notes(id INTEGER PRIMARY KEY,body TEXT)")
	v := catalog.Version{Source: "notes", Revision: "1"}
	raw, err := v.Capture(t.Context(), db, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []catalog.Version{{Source: "other", Revision: "1"}, {Source: "notes", Revision: "2"}, {}} {
		if _, err := version.Restore(db, d, raw); err == nil {
			t.Fatal("accepted wrong version")
		}
	}
	if _, err = v.Restore(db, postgres.Dialect{}, raw); err == nil {
		t.Fatal("accepted wrong dialect")
	}
	snap, err := v.Restore(db, d, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = snap.Reader(sqliteDB(t), d); err == nil {
		t.Fatal("wrong pool")
	}
	reader, err := snap.Reader(db, d)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := catalog.TableColumns(t.Context(), db, reader, "notes")
	if err != nil {
		t.Fatal(err)
	}
	cols[0].Name = "changed"
	cols, err = catalog.TableColumns(t.Context(), db, reader, "notes")
	if err != nil || cols[0].Name != "id" {
		t.Fatal("shared mutable column", err)
	}
	raw[len(raw)-1] ^= 1
	for _, invalid := range [][]byte{raw, raw[:4]} {
		if _, err = v.Restore(db, d, invalid); err == nil {
			t.Fatal("damaged catalog")
		}
	}
	cfg := engine.Config{Catalog: snap, Policy: func(context.Context, engine.Access) (engine.Grant, error) {
		return engine.Grant{}, errors.New("denied")
	}}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = engine.New(cancelled, db, d, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	api := setup(t, db, d, &cfg)
	if len(api.Execute(t.Context(), "{notes{id}}", "", nil).Errors) == 0 {
		t.Fatal("policy bypass")
	}
	exec(t, db, "CREATE TABLE newer(id INTEGER PRIMARY KEY)")
	cfg.Resources = []engine.Resource{{Table: "newer", Fields: []string{"id"}}}
	if _, err = engine.New(t.Context(), db, d, cfg); err == nil {
		t.Fatal("unexpected live fallback")
	}
}

func BenchmarkCatalog(b *testing.B) {
	db, d := sqliteDB(b), sqlite.Dialect{}
	for i := range 12 {
		exec(b, db, fmt.Sprintf("CREATE TABLE item_%d(id INTEGER PRIMARY KEY, label TEXT UNIQUE, parent_id INTEGER REFERENCES item_%d(id))", i, i))
	}
	v := catalog.Version{Source: "bench", Revision: "1"}
	raw, err := v.Capture(b.Context(), db, d)
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"live", "restore"} {
		b.Run(mode, func(b *testing.B) {
			cfg := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
			b.ReportAllocs()
			for b.Loop() {
				if mode == "restore" {
					snap, err := v.Restore(db, d, raw)
					if err != nil {
						b.Fatal(err)
					}
					cfg.Catalog = snap
				}
				if _, err := engine.New(b.Context(), db, d, cfg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

type batchDialect struct {
	sqlite.Dialect
	columns, relations, batches [][]string
}

func (my *batchDialect) Columns(ctx context.Context, db *sql.DB, tables []string) (catalog.ColumnSets, error) {
	my.columns = append(my.columns, slices.Clone(tables))
	return my.Dialect.Columns(ctx, db, tables)
}

func (my *batchDialect) Relations(ctx context.Context, db *sql.DB, tables []string) (catalog.RelationSets, error) {
	my.relations = append(my.relations, slices.Clone(tables))
	return my.Dialect.Relations(ctx, db, tables)
}

func (my *batchDialect) UniqueKeys(ctx context.Context, db *sql.DB, tables []string) (catalog.KeySets, error) {
	my.batches = append(my.batches, tables)
	return my.Dialect.UniqueKeys(ctx, db, tables)
}

func TestCatalogBatch(t *testing.T) {
	db := sqliteDB(t)
	d := &batchDialect{}
	for _, q := range []string{
		"CREATE TABLE people(id INTEGER PRIMARY KEY,email TEXT UNIQUE)",
		"CREATE TABLE labels(id INTEGER PRIMARY KEY,title TEXT UNIQUE)",
		"CREATE TABLE assignments(tenant_id TEXT NOT NULL,person_id INTEGER NOT NULL REFERENCES people(id),label_id INTEGER NOT NULL REFERENCES labels(id),PRIMARY KEY(tenant_id,person_id,label_id))",
		"CREATE TABLE ignored(id INTEGER PRIMARY KEY,secret TEXT UNIQUE)",
		"INSERT INTO people VALUES(1,'p')", "INSERT INTO labels VALUES(2,'l')", "INSERT INTO assignments VALUES('A',1,2)",
	} {
		exec(t, db, q)
	}
	cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Exclude: []string{"ignored"}}}
	ctx := context.WithValue(t.Context(), identity{}, "A")
	live := setup(t, db, d, &cfg)
	restored := restoredEngine(t, db, d, cfg, live)
	for _, e := range []*engine.Engine{live, restored} {
		got := success(t, e.Execute(ctx, `{people{labels{id}}}`, "", nil))
		if fmt.Sprint(got["people"]) != "[map[labels:[map[id:2]]]]" {
			t.Fatal(got)
		}
	}
	cfg.ReadOnly = true
	setup(t, db, d, &cfg)
	for _, calls := range [][][]string{d.columns, d.relations} {
		if len(calls) != 3 {
			t.Fatal("expected one call per live build or capture", calls)
		}
		for i, want := range []string{"[assignments labels people]", "[assignments ignored labels people]", "[assignments labels people]"} {
			if fmt.Sprint(calls[i]) != want {
				t.Fatal(i, calls)
			}
		}
	}
	if len(d.batches) != 3 {
		t.Fatal("expected one key query per live build or capture", d.batches)
	}
	for i, want := range []string{"[assignments labels people]", "[assignments ignored labels people]", "[assignments]"} {
		slices.Sort(d.batches[i])
		if fmt.Sprint(d.batches[i]) != want {
			t.Fatal(i, d.batches[i])
		}
	}
}

func TestCatalogForeignKeys(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		names := []string{"right_links", "left_links"}
		exec(t, db, "CREATE TABLE targets(a INTEGER NOT NULL,b INTEGER NOT NULL,PRIMARY KEY(b,a))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE targets") })
		for i, name := range names {
			exec(t, db, fmt.Sprintf("CREATE TABLE %s (id INTEGER PRIMARY KEY,x%d INTEGER,y%d INTEGER, FOREIGN KEY(y%d,x%d) REFERENCES targets(b,a))", name, i, i, i, i))
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+name) })
		}
		v := catalog.Version{Source: "links", Revision: "1"}
		raw, err := v.Capture(ctx, db, d)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := v.Restore(db, d, raw)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := snap.Reader(db, d)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []catalog.ColumnReader{d, reader, reader} {
			keys, err := catalog.ForeignKeysFor(ctx, db, r, names)
			if err != nil || len(keys) != len(names) {
				t.Fatal(err, keys)
			}
			for i, name := range names {
				k := keys[name]
				want := []catalog.Relation{{Column: fmt.Sprintf("y%d", i), Table: "targets", Target: "b"}, {Column: fmt.Sprintf("x%d", i), Table: "targets", Target: "a"}}
				if len(k.Single) != 0 || len(k.Composite) != 1 || !slices.Equal(k.Composite[0], want) {
					t.Fatal(name, k, want)
				}
				k.Composite[0][0].Target = "changed"
			}
		}
	})
}

func TestCatalogKeySets(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []string{"first_keys", "second_keys"} {
			exec(t, db, "CREATE TABLE "+table+"(a INTEGER NOT NULL,b INTEGER NOT NULL,c INTEGER,PRIMARY KEY(b,a), UNIQUE(c))")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table) })
		}
		reader := d.(catalog.UniqueKeys)
		ctx := t.Context()
		names := []string{"second_keys", "first_keys"}
		keys, err := reader.UniqueKeys(ctx, db, names)
		if err != nil || len(keys) != 2 {
			t.Fatal(err, keys)
		}
		for _, name := range names {
			group := keys[name]
			if len(group) != 2 || !slices.ContainsFunc(group, func(k catalog.UniqueKey) bool { return k.Name != "" && slices.Equal(k.Columns, []string{"b", "a"}) }) || !slices.ContainsFunc(group, func(k catalog.UniqueKey) bool { return k.Name != "" && slices.Equal(k.Columns, []string{"c"}) }) {
				t.Fatal(name, group)
			}
		}
		only, err := reader.UniqueKeys(ctx, db, names[:1])
		if err != nil || len(only) != 1 || len(only[names[0]]) != 2 {
			t.Fatal(only, err)
		}
	})
}

// Reuse the physical catalog to isolate schema construction from database I/O.
func BenchmarkSchema(b *testing.B) {
	for _, shape := range []struct{ tables, columns int }{{1, 12}, {20, 12}, {1, 120}} {
		b.Run(fmt.Sprintf("%dx%d", shape.tables, shape.columns), func(b *testing.B) {
			db, d := sqliteDB(b), sqlite.Dialect{}
			for i := range shape.tables {
				var ddl strings.Builder
				fmt.Fprintf(&ddl, "CREATE TABLE item_%d(id INTEGER PRIMARY KEY", i)
				for j := 1; j < shape.columns; j++ {
					fmt.Fprintf(&ddl, ",qty_%d INTEGER", j)
				}
				exec(b, db, ddl.String()+")")
			}
			version := catalog.Version{Source: "bench", Revision: "1"}
			raw, err := version.Capture(b.Context(), db, d)
			if err != nil {
				b.Fatal(err)
			}
			snapshot, err := version.Restore(db, d, raw)
			if err != nil {
				b.Fatal(err)
			}
			cfg := engine.Config{Catalog: snapshot, Policy: policy}
			b.ReportAllocs()
			for b.Loop() {
				app, err := engine.New(b.Context(), db, d, cfg)
				if err != nil {
					b.Fatal(err)
				}
				app.Retire()
			}
		})
	}
}
