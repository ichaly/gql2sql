package gql2sql_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
)

func TestSQLiteRegex(t *testing.T) {
	db := database(t, extended.Driver, filepath.Join(t.TempDir(), "data.db"))
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text); INSERT INTO products VALUES (1,'A','Été'),(2,'A','green'),(3,'A',NULL),(4,'B','Été')")
	ctx := context.WithValue(t.Context(), identity{}, "A")
	e := setup(t, db, extended.Dialect{}, configured())
	const fields = `query Filter($type:String!){__type(name:$type){inputFields{name}}}`
	plain := setup(t, db, sqlite.Dialect{}, configured())
	withRegex := fmt.Sprint(success(t, e.Execute(ctx, fields, "", map[string]any{"type": "RegexTextComparison"})))
	withoutRegex := fmt.Sprint(success(t, plain.Execute(ctx, fields, "", map[string]any{"type": "TextComparison"})))
	if !strings.Contains(withoutRegex, "name:contains]") {
		t.Fatal(withoutRegex)
	}
	for _, op := range []string{"name:regex]", "name:iRegex]"} {
		if !strings.Contains(withRegex, op) || strings.Contains(withoutRegex, op) {
			t.Fatal(op)
		}
	}
	// Hold one connection so the query has to run on another.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var id int
	if err = conn.QueryRowContext(ctx, "SELECT id FROM products WHERE tenant='A' AND name='Été'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	counter := &counting{Runner: db}
	trace := &recordQuery{Runner: counter}
	const doc = `query($p:String!){products(where:{name:{iRegex:$p}}){id}}`
	const pattern = "^été$"
	got := success(t, e.ExecuteOn(ctx, trace, doc, "", map[string]any{"p": pattern}))
	if fmt.Sprint(got["products"]) != fmt.Sprintf("[map[id:%d]]", id) || counter.queries.Load() != 1 || strings.Contains(trace.query, pattern) || !slices.Contains(trace.args, any(pattern)) {
		t.Fatal(got, trace.query)
	}
	for query, want := range map[string]string{
		`{products(where:{name:{regex:"^été$"}}){id}}`:        "[]",
		`{products(where:{name:{not:{iRegex:"^été$"}}}){id}}`: "[map[id:2]]",
	} {
		if got := success(t, e.Execute(ctx, query, "", nil)); fmt.Sprint(got["products"]) != want {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{"[", strings.Repeat("a", 4097)} {
		if len(e.Execute(ctx, doc, "", map[string]any{"p": bad}).Errors) == 0 {
			t.Fatal("accepted invalid pattern")
		}
	}
}

func TestSQLiteFunctionIsolation(t *testing.T) {
	const functions = "SELECT count(*) FROM pragma_function_list WHERE name GLOB 'gql_*'"
	var n int
	if err := sqliteDB(t).QueryRow(functions).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	db := database(t, extended.Driver, ":memory:")
	db.SetMaxOpenConns(4)
	for range 4 {
		t.Run("worker", func(t *testing.T) {
			t.Parallel()
			conn, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			for i := range 16 {
				text := fmt.Sprint(i)
				var matches, inside bool
				err := conn.QueryRowContext(t.Context(), `SELECT gql_regexp(?,?),gql_polygon('Polygon','Covers',
      '{"type":"Polygon","coordinates":[[[0,0],[6,0],[6,6],[0,6],[0,0]]]}',?)`,
					"^"+text+"$", text, "POINT ("+text+" 2)").Scan(&matches, &inside)
				if err != nil || !matches || inside != (i <= 6) {
					t.Fatal(i, err, matches, inside)
				}
			}
		})
	}
}

func BenchmarkSQLiteRegex(b *testing.B) {
	benchmarkTextFilter(b, `iRegex:"^product 1000$"`)
}

func BenchmarkSQLiteLiteral(b *testing.B) {
	for _, op := range []string{"contains", "startsWith", "iContains", "iStartsWith", "iLike"} {
		b.Run(op, func(b *testing.B) {
			value := "Product 1000"
			if op == "iLike" {
				value += "%"
			}
			benchmarkTextFilter(b, op+`:"`+value+`"`)
		})
	}
}

func benchmarkTextFilter(b *testing.B, filter string) {
	db := database(b, extended.Driver, ":memory:")
	exec(b, db, `CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text);
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1000)
 INSERT INTO products SELECT i,'A','Product '||i FROM n`)
	e := setup(b, db, extended.Dialect{}, configured())
	ctx := context.WithValue(b.Context(), identity{}, "A")
	doc := `{products(where:{name:{` + filter + `}}){id}}`
	if got := success(b, e.Execute(ctx, doc, "", nil))["products"]; fmt.Sprint(got) != "[map[id:1000]]" {
		b.Fatal(got)
	}
	b.ReportAllocs()
	for b.Loop() {
		success(b, e.Execute(ctx, doc, "", nil))
	}
}
