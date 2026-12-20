package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"gitee.com/ichaly/gql2sql/dialect/postgres"
)

func TestPollBindings(t *testing.T) {
	d, bind := postgres.Dialect{}.BatchBindings()
	expr := `'literal $1', "$9", $$text $10$$, ` + d.Bind(2) + "," + d.Bind(12) + "," + d.Bind(2)
	if got := bind(expr, 7); got != `'literal $1', "$9", $$text $10$$, $9,$19,$9` {
		t.Fatal(got)
	}
	if got := bind(expr, 0); got != `'literal $1', "$9", $$text $10$$, $2,$12,$2` {
		t.Fatal(got)
	}
}

func TestPollErrorIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		e := &Engine{db: db, lifetime: t.Context(), refresh: 50 * time.Millisecond, polls: &pollQueue{}}
		const expr = `(SELECT CASE WHEN ?=1 THEN abs(-9223372036854775808) ELSE 'ok' END)`
		type result struct {
			raw []string
			err error
		}
		start := func(ctx context.Context, id int) <-chan result {
			out := make(chan result, 1)
			go func() {
				raw, err := e.polls.read(ctx, e, expr, []any{id}, func(text string, _ int) string { return text })
				out <- result{raw, err}
			}()
			return out
		}
		failed, other := start(t.Context(), 1), start(t.Context(), 2)
		synctest.Wait()
		e.polls.mu.Lock()
		group := e.polls.pending[expr]
		e.polls.mu.Unlock()
		if group == nil || len(group.args) != 2 {
			t.Fatal("expected one batch")
		}
		if r := <-failed; r.err == nil {
			t.Fatal(r)
		}
		if r := <-other; r.err != nil || len(r.raw) != 1 || r.raw[0] != "ok" {
			t.Fatal(r)
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := start(ctx, 1)
		synctest.Wait()
		cancel()
		if r := <-canceled; !errors.Is(r.err, context.Canceled) {
			t.Fatal(r)
		}
		if r := <-start(t.Context(), 2); r.err != nil || len(r.raw) != 1 || r.raw[0] != "ok" {
			t.Fatal(r)
		}
		synctest.Wait()
		e.polls.mu.Lock()
		defer e.polls.mu.Unlock()
		if len(e.polls.pending) != 0 || db.Stats().InUse != 0 {
			t.Fatal("leaked batch")
		}
	})
}
