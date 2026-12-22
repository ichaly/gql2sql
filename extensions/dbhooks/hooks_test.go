package dbhooks_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"gitee.com/ichaly/gql2sql/extensions/dbhooks"
)

// A losing nested insert rolls back to a savepoint while the outer operation
// may still commit. Both callback and invalidation lists must be restored.
func TestSavepoint(t *testing.T) {
	tx := new(sql.Tx)
	var owner dbhooks.Transaction
	ctx := owner.Bind(t.Context(), tx)
	var order []string
	notify := func(name string) {
		t.Helper()
		if err := dbhooks.AfterCommit(ctx, func() { order = append(order, name) }); err != nil {
			t.Fatal(err)
		}
	}
	makeTable := func(name string) *dbhooks.Table {
		table, err := dbhooks.New(name, dbhooks.Version("v"), dbhooks.Invalidate())
		if err != nil {
			t.Fatal(err)
		}
		return table
	}
	stage := func(table *dbhooks.Table) {
		t.Helper()
		w, err := table.Prepare(ctx, tx, "update", []any{1}, []int{1})
		if err != nil || len(w.Values) != 1 || w.Values["v"] != 2 {
			t.Fatal(w.Values, err)
		}
		if err := w.Apply(ctx, tx, []any{1}); err != nil {
			t.Fatal(err)
		}
	}
	kept, lost := makeTable("kept"), makeTable("lost")
	before := lost.Revision()
	notify("first")
	stage(kept)
	rollback := owner.Savepoint()
	notify("lost")
	stage(lost)
	rollback()
	stage(kept)
	notify("last")
	if dbhooks.AfterCommit(dbhooks.For(ctx, new(sql.Tx)), func() {}) == nil {
		t.Fatal("accepted unrelated transaction")
	}
	owner.Finish(true, nil)
	if !strings.HasSuffix(kept.Revision(), ".1") || lost.Revision() != before || !slices.Equal(order, []string{"first", "last"}) {
		t.Fatal(kept.Revision(), lost.Revision(), order)
	}
	if dbhooks.AfterCommit(ctx, func() {}) == nil {
		t.Fatal("accepted registration after commit")
	}
}

// Every nonempty subset works without an actor, extra columns or another rule.
func TestRuleCombinations(t *testing.T) {
	for mask := 1; mask < 32; mask++ {
		calls := 0
		var opts []dbhooks.Option
		for i, opt := range []dbhooks.Option{
			dbhooks.AutoFill("created", dbhooks.Now), dbhooks.Version("v"), dbhooks.SoftDelete("removed"),
			dbhooks.After(func(context.Context, dbhooks.Runner, dbhooks.Event) error { calls++; return nil }), dbhooks.Invalidate(),
		} {
			if mask&(1<<i) != 0 {
				opts = append(opts, opt)
			}
		}
		table, err := dbhooks.New("notes", opts...)
		if err != nil {
			t.Fatal(mask, err)
		}
		var owner dbhooks.Transaction
		tx := new(sql.Tx)
		ctx := owner.Bind(t.Context(), tx)
		before := table.Revision()
		ids := []any{1}
		w, err := table.Prepare(ctx, tx, "create", nil, nil)
		if err != nil {
			t.Fatal(mask, err)
		}
		_, stamp := w.Values["created"]
		_, version := w.Values["v"]
		_, deletion := w.Values["removed"]
		if stamp != (mask&1 != 0) || version != (mask&2 != 0) || deletion != (mask&4 != 0) {
			t.Fatal(mask, w.Values)
		}
		if err = w.Apply(ctx, tx, ids); err != nil {
			t.Fatal(mask, err)
		}
		var expected []int
		if version {
			expected = []int{1}
		}
		w, err = table.Prepare(ctx, tx, "delete", ids, expected)
		if err != nil || (w.Values != nil) != deletion {
			t.Fatal(mask, w.Values, err)
		}
		if err = w.Apply(ctx, tx, ids); err != nil {
			t.Fatal(mask, err)
		}
		owner.Finish(true, nil)
		if calls != 2*((mask>>3)&1) || (table.Revision() != before) != (mask&16 != 0) {
			t.Fatal(mask, calls, table.Revision())
		}
	}
}

func TestRuleConflicts(t *testing.T) {
	for _, opts := range [][]dbhooks.Option{
		{}, {nil}, {dbhooks.SoftDelete("")}, {dbhooks.Version("a"), dbhooks.Version("b")},
		{dbhooks.SoftDelete("a"), dbhooks.SoftDelete("b")}, {dbhooks.Version("v"), dbhooks.SoftDelete("v")},
		{dbhooks.AutoFill("stamp", nil)}, {dbhooks.AutoFill("stamp", dbhooks.Now, "read")},
		{dbhooks.Invalidate(), dbhooks.Invalidate()}, {dbhooks.Before(nil)}, {dbhooks.After(nil)},
		{dbhooks.Snapshots(nil)}, {dbhooks.Actor(nil)},
	} {
		if _, err := dbhooks.New("notes", opts...); err == nil {
			t.Fatal("invalid rules accepted")
		}
	}
}
