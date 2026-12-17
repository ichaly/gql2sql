package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

// GraphJin serv/threads_test.go:46-117,141-171,226-276.
func TestThreads(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		threadTables(t, db, d)
		ctx := t.Context()
		store := runs.New(db, d, "jobs", "job_events")
		threads, err := store.Threads("threads", 3)
		if err != nil {
			t.Fatal(err)
		}
		start := func(id, prompt string) runs.Turn {
			turn, err := threads.Start(ctx, "A", id, prompt, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			return turn
		}
		finish := func(turn runs.Turn, answer string) {
			if err := store.Work(ctx, turn.RunID, time.Minute, func(_ context.Context, emit func(string) error) (string, error) { return answer, emit("action") }); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := threads.Start(ctx, "A", "", "rollback", time.Minute); err == nil {
			t.Fatal("accepted bad event")
		}
		first := start("", "first")
		id := first.ThreadID
		if err := threads.Delete(ctx, "A", id); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		if _, err := threads.Start(ctx, "A", id, "busy", time.Minute); err == nil {
			t.Fatal("busy thread")
		}
		if _, err := threads.Start(ctx, "B", id, "foreign", time.Minute); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		finish(first, "one")
		second := start(id, "second")
		want := []runs.Message{{RunID: first.RunID, Turn: 1, Role: "user", Body: "first", Status: "result"}, {RunID: first.RunID, Turn: 1, Role: "assistant", Body: "one", Status: "result"}}
		check := func(owner string, before, limit int, completed bool, want []runs.Message) {
			t.Helper()
			counter := &counting{Runner: db}
			got, err := threads.Messages(ctx, counter, owner, id, before, limit, completed)
			if err != nil || !reflect.DeepEqual(got, want) || counter.queries.Load() != 1 {
				t.Fatal(err, got, want, counter.queries.Load())
			}
		}
		check("A", 0, 2, true, want)
		check("A", 0, 1, false, []runs.Message{{RunID: second.RunID, Turn: 2, Role: "user", Body: "second", Status: "queued"}})
		check("B", 0, 2, false, []runs.Message{})
		if list, err := threads.List(ctx, db, "A"); err != nil || !reflect.DeepEqual(list, []runs.Thread{{ID: id, Turns: 2, Title: "first", ActiveRunID: second.RunID}}) {
			t.Fatal(list, err)
		}
		finish(second, "two")
		check("A", 2, 1, false, want)
		want = append(want, runs.Message{RunID: second.RunID, Turn: 2, Role: "user", Body: "second", Status: "result"}, runs.Message{RunID: second.RunID, Turn: 2, Role: "assistant", Body: "two", Status: "result"})
		check("A", 0, 2, false, want)
		third := start(id, "third")
		if err := store.Cancel(ctx, "A", third.RunID); err != nil {
			t.Fatal(err)
		}
		check("A", 0, 2, true, want)
		if err := threads.Delete(ctx, "B", id); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		if err := threads.Delete(ctx, "A", id); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"threads", "jobs", "job_events"} {
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
				t.Fatal(table, n, err)
			}
		}
		start("", strings.Repeat("汉", 101))
		if got, err := threads.List(ctx, db, "A"); err != nil || len(got) != 1 || got[0].Title != strings.Repeat("汉", 100) {
			t.Fatal(got, err)
		}
		start("", "new")
		results := make(chan error, 2)
		for range 2 {
			go func() { _, err := threads.Start(ctx, "A", "", "race", time.Minute); results <- err }()
		}
		a, b := <-results, <-results
		if !(a == nil && errors.Is(b, runs.ErrLimit) || b == nil && errors.Is(a, runs.ErrLimit)) {
			t.Fatal(a, b)
		}
		if list, err := threads.List(ctx, db, "A"); err != nil || len(list) != 3 {
			t.Fatal(err, list)
		}
	})
}

func threadTables(t *testing.T, db *sql.DB, d catalog.Dialect) {
	t.Helper()
	if _, ok := d.(sqlite.Dialect); ok {
		exec(t, db, "PRAGMA foreign_keys=ON")
	}
	exec(t, db, "CREATE TABLE threads(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40) NOT NULL,slot INTEGER NOT NULL,title VARCHAR(100) NOT NULL,turn_no INT NOT NULL,CONSTRAINT threads_slot UNIQUE(owner_ref,slot))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE threads") })
	exec(t, db, "CREATE TABLE jobs(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40) NOT NULL,active_key VARCHAR(40),lease_until BIGINT,state VARCHAR(16) NOT NULL,revision BIGINT NOT NULL,thread_id VARCHAR(40),turn_no INT,UNIQUE(owner_ref,active_key),UNIQUE(thread_id,turn_no),FOREIGN KEY(thread_id) REFERENCES threads(id) ON DELETE CASCADE)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE jobs") })
	exec(t, db, "CREATE TABLE job_events(run_id VARCHAR(40) NOT NULL,revision BIGINT NOT NULL,kind VARCHAR(16) NOT NULL,body TEXT NOT NULL CHECK(body<>'rollback'),PRIMARY KEY(run_id,revision),FOREIGN KEY(run_id) REFERENCES jobs(id) ON DELETE CASCADE)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE job_events") })
}
