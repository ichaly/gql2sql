package catalog_test

import (
	"slices"
	"testing"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestBindRows(t *testing.T) {
	for _, tt := range []struct {
		dialect catalog.Dialect
		want    string
	}{
		{postgres.Dialect{}, "($3,$4,$5),($6,$7,$8)"},
		{sqlite.Dialect{}, "(?,?,?),(?,?,?)"},
		{mysql.Dialect{}, "(?,?,?),(?,?,?)"},
	} {
		if got := catalog.BindRows(tt.dialect, 2, 3, 2); got != tt.want {
			t.Errorf("%T: %s", tt.dialect, got)
		}
		if catalog.BindRows(tt.dialect, 0, 3, 0) != "" || catalog.BindRows(tt.dialect, 1, 0, 0) != "" {
			t.Fatal("unexpected empty tuple")
		}
	}
}

func TestCaseAssignment(t *testing.T) {
	for _, d := range []catalog.Dialect{postgres.Dialect{}, sqlite.Dialect{}, mysql.Dialect{}} {
		q, b := d.Quote, d.Bind
		got := catalog.CaseAssignment(d, "id", "order", 2, func(i int) (string, string) {
			return b(2*i + 1), "abs(" + b(2*i+2) + ")"
		})
		want := q("order") + "=CASE " + q("id") + " WHEN " + b(1) + " THEN abs(" + b(2) + ") WHEN " + b(3) + " THEN abs(" + b(4) + ") ELSE " + q("order") + " END"
		if got != want {
			t.Errorf("%T: %s", d, got)
		}
	}
}

func TestBindAssignment(t *testing.T) {
	for _, d := range []catalog.Dialect{postgres.Dialect{}, sqlite.Dialect{}, mysql.Dialect{}} {
		args := []any{"tenant"}
		bind := func(values ...any) string {
			return catalog.BindAssignment(d, "key", "order", len(values), &args, func(i int) (any, any) { return i + 1, values[i] })
		}
		q, b := d.Quote, d.Bind
		if bind() != "" || bind(nil, nil) != q("order")+"="+b(2) || len(args) != 2 || args[1] != nil {
			t.Fatal(args)
		}
		got := bind("a", "b")
		want := q("order") + "=CASE " + q("key") + " WHEN " + b(3) + " THEN " + b(4) + " WHEN " + b(5) + " THEN " + b(6) + " ELSE " + q("order") + " END"
		if got != want || !slices.Equal(args, []any{"tenant", nil, 1, "a", 2, "b"}) {
			t.Fatal(got, want, args)
		}
	}
}
