package console

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

type measuredCatalog struct {
	sqlite.Dialect
	columnNames, relationNames, uniqueNames []string
	columns, relations, unique              int
}

func (my *measuredCatalog) Columns(ctx context.Context, db *sql.DB, names []string) (catalog.ColumnSets, error) {
	my.columnNames = names
	my.columns++
	return my.Dialect.Columns(ctx, db, names)
}
func (my *measuredCatalog) Relations(ctx context.Context, db *sql.DB, names []string) (catalog.RelationSets, error) {
	my.relationNames = names
	my.relations++
	return my.Dialect.Relations(ctx, db, names)
}
func (my *measuredCatalog) UniqueKeys(ctx context.Context, db *sql.DB, names []string) (catalog.KeySets, error) {
	my.uniqueNames = names
	my.unique++
	return my.Dialect.UniqueKeys(ctx, db, names)
}

func catalogFixture(t testing.TB) (*directory, *measuredCatalog) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	for i := range 100 {
		if _, err = db.Exec(fmt.Sprintf("CREATE TABLE sample%d(id INTEGER PRIMARY KEY,name TEXT UNIQUE)", i)); err != nil {
			t.Fatal(err)
		}
	}
	d := &measuredCatalog{}
	return &directory{db: db, dialect: d}, d
}

func TestCatalogProjection(t *testing.T) {
	s, d := catalogFixture(t)
	for _, tc := range []struct {
		field                      string
		columns, relations, unique int
	}{
		{"name", 0, 0, 0}, {"estimatedRows", 0, 0, 0}, {"lockedFields", 1, 0, 0}, {"columns", 1, 0, 0}, {"foreignKeys", 0, 1, 0}, {"uniqueKeys", 0, 0, 1},
	} {
		d.columns, d.relations, d.unique = 0, 0, 0
		names, err := s.catalogNames(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.tables(t.Context(), d, names, func(field string) bool { return field == tc.field })
		if err != nil || len(rows) != 100 || d.columns != tc.columns || d.relations != tc.relations || d.unique != tc.unique {
			t.Fatal(tc.field, err, len(rows), d.columns, d.relations, d.unique)
		}
		if tc.columns != 0 && !slices.Equal(d.columnNames, names) || tc.relations != 0 && !slices.Equal(d.relationNames, names) || tc.unique != 0 && !slices.Equal(d.uniqueNames, names) {
			t.Fatal(tc.field, "wrong catalog scope", d)
		}
		for i, row := range rows {
			if row.Name != names[i] || tc.field == "columns" && len(row.Columns) != 2 {
				t.Fatal(tc.field, row)
			}
		}
	}
}

func BenchmarkCatalogIndex(b *testing.B) {
	s, _ := catalogFixture(b)
	for _, mode := range []string{"full", "names"} {
		b.Run(mode, func(b *testing.B) {
			selectField := func(field string) bool { return mode == "full" || field == "name" }
			b.ReportAllocs()
			for b.Loop() {
				names, err := s.catalogNames(b.Context(), nil)
				if err != nil {
					b.Fatal(err)
				}
				rows, err := s.tables(b.Context(), s.dialect, names, selectField)
				if err != nil || len(rows) != 100 {
					b.Fatal(err, len(rows))
				}
			}
		})
	}
}

func TestCatalogPage(t *testing.T) {
	s, d := catalogFixture(t)
	names, err := s.catalogNames(t.Context(), map[string]any{"offset": 2, "limit": 2})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.tables(t.Context(), d, names, func(string) bool { return true })
	if err != nil || len(rows) != 2 || rows[0].Name != "sample10" || rows[1].Name != "sample11" || len(rows[0].Columns) != 2 || len(rows[1].Columns) != 2 || d.columns != 1 || d.relations != 1 || d.unique != 1 ||
		!slices.Equal(d.columnNames, names) || !slices.Equal(d.relationNames, names) || !slices.Equal(d.uniqueNames, names) {
		t.Fatal(err, rows, d)
	}
}

func TestCatalogSearch(t *testing.T) {
	s, d := catalogFixture(t)
	for _, table := range []string{"a_sample1", "sample1_archive"} {
		if _, err := s.db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		offset int
		name   string
		score  int
	}{{0, "sample1", 3}, {1, "sample10", 2}, {11, "sample1_archive", 2}, {12, "a_sample1", 1}} {
		names, err := s.catalogNames(t.Context(), map[string]any{"search": " Sample1 ", "limit": 1, "offset": tc.offset})
		if err != nil || len(names) != 1 || names[0] != tc.name || catalogSearch("sample1").score(tc.name) != tc.score {
			t.Fatal(tc, names, err)
		}
		if _, err = s.tables(t.Context(), d, names, func(string) bool { return true }); err != nil {
			t.Fatal(err)
		}
	}
	if d.columns != 4 || d.relations != 4 || d.unique != 4 {
		t.Fatal(d)
	}
}

func BenchmarkCatalogSearch(b *testing.B) {
	s, _ := catalogFixture(b)
	args := map[string]any{"search": "sample", "limit": 5}
	b.ReportAllocs()
	for b.Loop() {
		names, err := s.catalogNames(b.Context(), args)
		if err != nil || len(names) != 5 || names[0] != "sample0" {
			b.Fatal(err, names)
		}
	}
}

func BenchmarkCatalogQuery(b *testing.B) {
	s, d := catalogFixture(b)
	base := engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	w, err := Open(b.Context(), s.db, d, Options{Enabled: true, Module: "bench", Base: base, Identify: func(context.Context) (string, error) { return "admin", nil }})
	if err != nil {
		b.Fatal(err)
	}
	api := w.live.Load().engine
	defer api.Retire()
	for _, selection := range []string{"name", "name lockedFields", "name columns{name type}"} {
		b.Run(selection, func(b *testing.B) {
			query := `{engineCatalog(module:"bench"){` + selection + `}}`
			b.ReportAllocs()
			for b.Loop() {
				result := api.Execute(b.Context(), query, "", nil)
				if len(result.Errors) != 0 || len(result.Data.(map[string]any)["engineCatalog"].([]any)) != 100 {
					b.Fatal(result.Errors)
				}
			}
		})
	}
}
