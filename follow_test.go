package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

// GraphJin serv/approvals_test.go:224,360. Commit the approved change and
// next turn together. Only the response worker may need a second attempt.
func TestFollowDecision(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		threadTables(t, db, d)
		exec(t, db, "CREATE TABLE effects(kind VARCHAR(40))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE effects") })
		ctx := t.Context()
		open := func() (*runs.Store, *runs.Threads) {
			store := runs.New(db, d, "jobs", "job_events")
			threads, err := store.Threads("threads", 3)
			if err != nil {
				t.Fatal(err)
			}
			return store, threads
		}
		store, threads := open()
		start := func(owner string) string {
			turn, err := threads.Start(ctx, owner, "", "status", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Work(ctx, turn.RunID, time.Minute, func(context.Context, func(string) error) (string, error) { return "open", nil }); err != nil {
				t.Fatal(err)
			}
			return turn.ThreadID
		}
		id, other := start("A"), start("B")
		owner := func(context.Context) (string, error) { return "A", nil }
		api := setup(t, db, d, &engine.Config{Policy: policy, Extensions: []engine.Extension{store.Events("events", owner), store.Review("review", "pending", "events", owner)}})
		proposal := func(allow bool) string {
			run, err := threads.Propose(ctx, "A", id, "close", "preview", time.Minute, nil)
			if err != nil {
				t.Fatal(err)
			}
			counter := &counting{Runner: db}
			got := success(t, api.ExecuteOn(ctx, counter, "{pending{runId threadId origin{id}}}", "", nil))["pending"]
			if !reflect.DeepEqual(got, []any{map[string]any{"runId": run, "threadId": id, "origin": nil}}) || counter.queries.Load() != 1 {
				t.Fatal(got, counter.queries.Load())
			}
			if err := store.Decide(ctx, "A", run, 2, allow); err != nil {
				t.Fatal(err)
			}
			return run
		}
		count := func(writes, notices int) {
			t.Helper()
			var a, b int
			if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM effects WHERE kind='write'),(SELECT COUNT(*) FROM effects WHERE kind='notice')").Scan(&a, &b); err != nil || a != writes || b != notices {
				t.Fatal(a, b, err)
			}
		}
		apply := func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
			if p.Owner != "A" || p.Label != "close" || p.Preview != "preview" {
				return "", runs.ErrInactive
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO effects VALUES('write')")
			return "approved: closed one order", err
		}
		if err := threads.Continue(ctx, proposal(false), time.Minute, nil, apply); err != nil {
			t.Fatal(err)
		}
		if _, err := threads.Propose(ctx, "A", other, "close", "preview", time.Minute, nil); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		second := start("A")
		parent := proposal(true)
		store, threads = open()
		if err := threads.Delete(ctx, "A", id); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		if _, err := threads.Start(ctx, "A", id, "busy", time.Minute); err == nil {
			t.Fatal("busy thread accepted")
		}
		if rows, err := threads.Messages(ctx, db, "A", id, 0, 10, false); err != nil || len(rows) != 2 || rows[1].Body != "open" {
			t.Fatal(rows, err)
		}
		if list, err := threads.List(ctx, db, "A"); err != nil || len(list) != 2 || list[0].ActiveRunID != parent || list[1].ID != second || list[1].ActiveRunID != "" {
			t.Fatal(list, err)
		}
		if err := store.Apply(ctx, parent, nil, apply); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		count(0, 0)
		if err := threads.Continue(ctx, parent, time.Minute, nil, apply); err != nil {
			t.Fatal(err)
		}
		if err := threads.Continue(ctx, parent, time.Minute, nil, apply); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		count(1, 0)
		store, threads = open()
		ids, err := threads.Followups(ctx, "", 10)
		if err != nil || len(ids) != 1 {
			t.Fatal(ids, err)
		}
		job := ids[0]
		if next, err := threads.Followups(ctx, job, 1); err != nil || len(next) != 0 {
			t.Fatal(next, err)
		}
		if err := store.Work(ctx, job, time.Minute, func(context.Context, func(string) error) (string, error) { return "wrong", nil }); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		var calls atomic.Int32
		generate := func(ctx context.Context, f runs.Followup) (string, error) {
			calls.Add(1)
			if f.Owner != "A" || f.ThreadID != id || f.ProposalID != parent || f.RunID != job || f.Origin != nil || f.Summary != "approved: closed one order" {
				return "", runs.ErrInactive
			}
			return "closed", nil
		}
		notify := func(ctx context.Context, tx *sql.Tx, f runs.Followup, body string) error {
			if f.Owner != "A" || body != "closed" {
				return runs.ErrInactive
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO effects VALUES('notice')")
			return err
		}
		lost := errors.New("notice interrupted")
		err = threads.Follow(ctx, job, time.Minute, generate, func(ctx context.Context, tx *sql.Tx, f runs.Followup, body string) error {
			if err := notify(ctx, tx, f, body); err != nil {
				return err
			}
			return lost
		})
		if !errors.Is(err, lost) {
			t.Fatal(err)
		}
		count(1, 0)
		if retry, err := threads.Followups(ctx, "", 10); err != nil || !reflect.DeepEqual(retry, ids) {
			t.Fatal(err, retry)
		}
		results := make(chan error, 2)
		for range 2 {
			_, worker := open()
			go func() { results <- worker.Follow(ctx, job, time.Minute, generate, notify) }()
		}
		a, b := <-results, <-results
		if !(a == nil && errors.Is(b, runs.ErrInactive) || b == nil && errors.Is(a, runs.ErrInactive)) || calls.Load() != 2 {
			t.Fatal(a, b, calls.Load())
		}
		count(1, 1)
		messages, err := threads.Messages(ctx, db, "A", id, 0, 1, true)
		want := []runs.Message{{RunID: job, Turn: 2, Role: "user", Status: "result", Body: "approved: closed one order"}, {RunID: job, Turn: 2, Role: "assistant", Status: "result", Body: "closed"}}
		if err != nil || !reflect.DeepEqual(messages, want) {
			t.Fatal(messages, err)
		}
		if err := threads.Follow(ctx, job, time.Minute, generate, notify); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		if err := threads.Continue(ctx, proposal(true), time.Minute, nil, apply); err != nil {
			t.Fatal(err)
		}
		ids, err = threads.Followups(ctx, "", 10)
		if err != nil || len(ids) != 1 {
			t.Fatal(ids, err)
		}
		if err := threads.Follow(ctx, ids[0], time.Minute, func(ctx context.Context, f runs.Followup) (string, error) {
			return "closed", store.Cancel(ctx, "A", f.RunID)
		}, notify); err != nil {
			t.Fatal(err)
		}
		count(2, 1)
		var state, answer string
		if err := db.QueryRow("SELECT state,body FROM jobs j JOIN job_events e ON j.id=e.run_id AND j.revision=e.revision WHERE j.id="+d.Bind(1)+" AND active_key IS NULL", ids[0]).Scan(&state, &answer); err != nil || state != "cancelled" || answer != "" {
			t.Fatal(state, answer, err)
		}
		held, err := threads.Propose(ctx, "A", id, "close", "preview", time.Minute, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Cancel(ctx, "A", held); err != nil {
			t.Fatal(err)
		}
		if err := threads.Delete(ctx, "A", id); err != nil {
			t.Fatal(err)
		}
		count(2, 1)
	})
}
