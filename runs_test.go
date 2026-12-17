package gql2sql_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

func runTables(t testing.TB, db *sql.DB) {
	exec(t, db, "CREATE TABLE tasks(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40) NOT NULL,active_key VARCHAR(40),lease_until BIGINT,state VARCHAR(16) NOT NULL,revision BIGINT NOT NULL,UNIQUE(owner_ref,active_key))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE tasks") })
	exec(t, db, "CREATE TABLE task_events(run_id VARCHAR(40) NOT NULL,revision BIGINT NOT NULL,kind VARCHAR(16) NOT NULL,body TEXT NOT NULL CHECK(body<>'rollback'),PRIMARY KEY(run_id,revision),FOREIGN KEY(run_id) REFERENCES tasks(id))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE task_events") })
}

// GraphJin serv/threads_test.go:141-272, adapted to the GraphQL list contract.
func TestDurableRuns(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 10*time.Second)
		defer cancel()
		a, b := runs.New(db, d, "tasks", "task_events"), runs.New(db, d, "tasks", "task_events")
		start := func(s *runs.Store) string {
			id, err := s.Start(ctx, "A", "slot", "ask", 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		check := func(id, state string, n int) {
			t.Helper()
			var got string
			var seq, total int
			var slot sql.NullString
			if err := db.QueryRow("SELECT state,revision,active_key,(SELECT COUNT(*) FROM task_events WHERE run_id=tasks.id) FROM tasks WHERE id="+d.Bind(1), id).Scan(&got, &seq, &slot, &total); err != nil || state != got || seq != n || total != n || slot.Valid != (state == "queued" || state == "running" || state == "stopping") {
				t.Fatal(err, got, seq, total, slot)
			}
		}
		if _, err := a.Start(ctx, "A", "slot", "rollback", time.Minute); err == nil {
			t.Fatal("missing rollback")
		}
		ids := make(chan string, 2)
		for _, s := range []*runs.Store{a, b} {
			go func() { id, _ := s.Start(ctx, "A", "slot", "ask", 5*time.Second); ids <- id }()
		}
		id, other := <-ids, <-ids
		if (id == "") == (other == "") {
			t.Fatal(id, other)
		}
		id += other
		check(id, "queued", 1)
		if err := b.Cancel(ctx, "B", id); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		if err := b.Cancel(ctx, "A", id); err != nil {
			t.Fatal(err)
		}
		check(id, "cancelled", 2)
		id = start(a)
		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- a.Work(ctx, id, 3*time.Second, func(work context.Context, emit func(string) error) (string, error) {
				close(ready)
				<-work.Done()
				return "private", work.Err()
			})
		}()
		select {
		case <-ready:
		case err := <-done:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if err := b.Work(ctx, id, time.Minute, func(context.Context, func(string) error) (string, error) {
			t.Fatal("duplicate execution")
			return "", nil
		}); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		if err := b.Cancel(ctx, "A", id); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		check(id, "cancelled", 2)
		expired := start(b)
		exec(t, db, "UPDATE tasks SET lease_until=1 WHERE active_key IS NOT NULL")
		for i, s := range []*runs.Store{a, b} {
			if n, err := s.Sweep(ctx); err != nil || n != 1-i {
				t.Fatal(n, err)
			}
		}
		check(expired, "failed", 2)
		ok := start(a)
		if err := b.Work(ctx, ok, time.Minute, func(_ context.Context, emit func(string) error) (string, error) {
			if err := emit("rollback"); err == nil {
				t.Fatal("missing rollback")
			}
			for range 2 {
				if err := emit("same"); err != nil {
					return "", err
				}
			}
			return "answer", nil
		}); err != nil {
			t.Fatal(err)
		}
		check(ok, "result", 4)
		type row = map[string]any
		owner := func(ctx context.Context) (string, error) { return ctx.Value(identity{}).(string), nil }
		key := make([]byte, 64)
		rand.Read(key)
		api := func(s *runs.Store) *engine.Engine {
			return setup(t, db, d, &engine.Config{Policy: policy, Refresh: 10 * time.Millisecond, CursorKey: key, Extensions: []engine.Extension{s.Events("taskEvents", owner)}})
		}
		first, second := api(a), api(b)
		const query = `query($id:ID!){taskEvents(runId:$id,limit:1){body kind cursor}}`
		counter := &counting{Runner: db}
		rows := success(t, first.ExecuteOn(ctx, counter, query, "", row{"id": ok}))["taskEvents"].([]any)
		if len(rows) != 1 || rows[0].(row)["body"] != "ask" || rows[0].(row)["kind"] != "run" || counter.queries.Load() != 1 {
			t.Fatal(rows, counter.queries.Load())
		}
		token := rows[0].(row)["cursor"]
		const sub = `subscription($id:ID!,$pos:String){taskEvents(runId:$id,after:$pos,follow:true,limit:1){body kind}}`
		stream, err := second.Subscribe(ctx, sub, "", row{"id": ok, "pos": token})
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			frame(t, stream, `{"taskEvents":[{"body":"same","kind":"action"}]}`)
		}
		frame(t, stream, `{"taskEvents":[{"body":"answer","kind":"result"}]}`)
		frame(t, stream, "")
		foreign := context.WithValue(ctx, identity{}, "B")
		if v := success(t, second.Execute(foreign, query, "", row{"id": ok}))["taskEvents"]; !reflect.DeepEqual(v, []any{}) {
			t.Fatal(v)
		}
		const replay = `query($id:ID!,$pos:String){taskEvents(runId:$id,after:$pos){kind body cursor}}`
		for _, test := range []struct {
			ctx context.Context
			id  string
		}{{foreign, ok}, {ctx, id}} {
			if len(second.ExecuteOn(test.ctx, counter, replay, "", row{"id": test.id, "pos": token}).Errors) != 1 || counter.queries.Load() != 1 {
				t.Fatal("out-of-scope cursor")
			}
		}
		idle := start(a)
		previous := success(t, first.Execute(ctx, query, "", row{"id": idle}))["taskEvents"].([]any)[0].(row)["cursor"]
		waiting, err := second.Subscribe(ctx, sub, "", row{"id": idle, "pos": previous})
		if err != nil {
			t.Fatal(err)
		}
		frame(t, waiting, `{"taskEvents":[]}`)
		if err := a.Cancel(ctx, "A", idle); err != nil {
			t.Fatal(err)
		}
		frame(t, waiting, `{"taskEvents":[{"body":"","kind":"cancelled"}]}`)
		frame(t, waiting, "")
		for k, state := range map[string]string{id: "cancelled", expired: "failed"} {
			events := success(t, first.Execute(ctx, replay, "", row{"id": k}))["taskEvents"].([]any)
			if len(events) != 2 || events[1].(row)["kind"] != state || events[1].(row)["body"] != "" {
				t.Fatal(events)
			}
			stream, err := second.Subscribe(ctx, sub, "", row{"id": k, "pos": events[1].(row)["cursor"]})
			if err != nil {
				t.Fatal(err)
			}
			frame(t, stream, `{"taskEvents":[]}`)
			frame(t, stream, "")
		}
	})
}

func BenchmarkDurablePage(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		runTables(b, db)
		exec(b, db, "INSERT INTO tasks VALUES('job','A',NULL,NULL,'result',10000)")
		data := make([]string, 10000)
		for i := range data {
			data[i] = fmt.Sprintf("('job',%d,'action','body%d')", i+1, i+1)
		}
		data[9999] = "('job',10000,'result','body10000')"
		exec(b, db, "INSERT INTO task_events VALUES "+strings.Join(data, ","))
		var c *engine.Cursor
		store := runs.New(db, d, "tasks", "task_events")
		reg := func(s *engine.Schema) error {
			var err error
			c, err = s.Cursors("events")([]string{"A", "job"})
			return err
		}
		api := setup(b, db, d, &engine.Config{Policy: policy, Extensions: []engine.Extension{reg, store.Events("events", func(context.Context) (string, error) { return "A", nil })}})
		for _, pos := range []int{0, 9950, 10000} {
			b.Run(fmt.Sprint(pos), func(b *testing.B) {
				var vars map[string]any
				if pos > 0 {
					token, err := c.Encode([]any{fmt.Sprint(pos)})
					if err != nil {
						b.Fatal(err)
					}
					vars = map[string]any{"pos": token}
				}
				const query = `query($pos:String){events(runId:"job",limit:50,after:$pos){kind body}}`
				rows := success(b, api.Execute(b.Context(), query, "", vars))["events"].([]any)
				if len(rows) != min(50, 10000-pos) {
					b.Fatal(len(rows))
				}
				for i, v := range rows {
					if v.(map[string]any)["body"] != fmt.Sprintf("body%d", pos+i+1) {
						b.Fatal(i, v)
					}
				}
				count := &counting{Runner: db}
				b.ReportAllocs()
				for b.Loop() {
					success(b, api.ExecuteOn(b.Context(), count, query, "", vars))
				}
				b.ReportMetric(float64(count.queries.Load())/float64(b.N), "SQL/op")
			})
		}
	})
}

func TestRunReview(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		a, b := runs.New(db, d, "tasks", "task_events"), runs.New(db, d, "tasks", "task_events")
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		for _, stop := range []bool{false, true} {
			id, err := a.Start(ctx, "A", "slot", "prompt", time.Second*3)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				done <- a.Work(ctx, id, 3*time.Second, func(ctx context.Context, emit func(string) error) (string, error) {
					for _, want := range []bool{true, false} {
						ok, err := a.Ask(ctx, id, "confirm")
						if err != nil {
							return "", err
						}
						if ok != want {
							return "", errors.New("incorrect decision")
						}
					}
					return "yes/no", nil
				})
			}()
			for _, n := range []int64{2, 4} {
				for {
					var rev int64
					if err := db.QueryRowContext(ctx, "SELECT revision FROM tasks WHERE id="+d.Bind(1), id).Scan(&rev); err != nil {
						t.Fatal(err)
					}
					if rev == n {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if stop {
					if err := b.Cancel(ctx, "A", id); err != nil {
						t.Fatal(err)
					}
					if err := b.Decide(ctx, "A", id, n, true); !errors.Is(err, runs.ErrInactive) {
						t.Fatal(err)
					}
					break
				}
				if err := b.Decide(ctx, "B", id, n, true); !errors.Is(err, runs.ErrInactive) {
					t.Fatal(err)
				}
				if err := b.Decide(ctx, "A", id, n-2, true); !errors.Is(err, runs.ErrInactive) {
					t.Fatal(err)
				}
				if err := b.Decide(ctx, "A", id, n, n == 2); err != nil {
					t.Fatal(err)
				}
				if err := a.Decide(ctx, "A", id, n, true); !errors.Is(err, runs.ErrInactive) {
					t.Fatal(err)
				}
			}
			if err := <-done; (err != nil) != stop {
				t.Fatal(stop, err)
			}
			rows, err := db.QueryContext(ctx, "SELECT kind,body FROM task_events WHERE run_id="+d.Bind(1)+" ORDER BY revision", id)
			if err != nil {
				t.Fatal(err)
			}
			var got [][2]string
			for rows.Next() {
				var v [2]string
				if err := rows.Scan(&v[0], &v[1]); err != nil {
					t.Fatal(err)
				}
				got = append(got, v)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			want := [][2]string{{"run", "prompt"}, {"asking", "confirm"}, {"approved", ""}, {"asking", "confirm"}, {"denied", ""}, {"result", "yes/no"}}
			if stop {
				want = append(want[:2], [2]string{"cancelled", ""})
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatal(got, want)
			}
		}
	})
}

func TestPendingReviews(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		store := runs.New(db, d, "tasks", "task_events")
		owner := func(ctx context.Context) (string, error) { return ctx.Value(identity{}).(string), nil }
		api := setup(t, db, d, &engine.Config{Policy: policy, Extensions: []engine.Extension{store.Events("events", owner), store.Review("review", "pending", "events", owner)}})
		exec(t, db, `INSERT INTO tasks VALUES
 ('r3','A','g3',4000000000000,'asking',2),
 ('r2','A','g2',0,'asking',2),
 ('r1','A','g1',4000000000000,'asking',2),
 ('r4','A','g4',4000000000000,'approved',2),
 ('r5','B','g1',4000000000000,'asking',2)`)
		exec(t, db, "INSERT INTO task_events SELECT id,1,'run','prompt' FROM tasks")
		exec(t, db, "INSERT INTO task_events SELECT id,2,state,active_key FROM tasks")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		type row = map[string]any
		counter := &counting{Runner: db}
		check := func(vars row, want []any) {
			t.Helper()
			n := counter.queries.Load()
			got := success(t, api.ExecuteOn(ctx, counter, `query Page($n:Int=10,$id:ID){pending(limit:$n,after:$id){runId body}}`, "", vars))["pending"]
			if !reflect.DeepEqual(got, want) || counter.queries.Load() != n+1 {
				t.Fatal(got, counter.queries.Load())
			}
		}
		want := []any{row{"runId": "r1", "body": "g1"}, row{"runId": "r3", "body": "g3"}}
		check(nil, want)
		check(row{"n": 1}, want[:1])
		check(row{"id": "r1"}, want[1:])
		check(row{"id": "r3"}, []any{})
		if len(api.Execute(ctx, `{pending(limit:0){body}}`, "", nil).Errors) == 0 {
			t.Fatal("invalid limit")
		}
	})
}

func TestReviewTransaction(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		ctx := t.Context()
		store := runs.New(db, d, "tasks", "task_events")
		abort := errors.New("abort review")
		store.OnReview = func(ctx context.Context, tx *sql.Tx, id string) error {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM task_events WHERE kind='asking' AND run_id="+d.Bind(1), id).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("questions: %d", n)
			}
			return abort
		}
		if id, err := store.Propose(ctx, "owner", "one", "save", "preview", time.Minute, nil); id != "" || !errors.Is(err, abort) {
			t.Fatal(id, err)
		}
		id, err := store.Start(ctx, "owner", "one", "save", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Work(ctx, id, time.Minute, func(ctx context.Context, _ func(string) error) (string, error) {
			if ok, err := store.Ask(ctx, id, "question"); ok || !errors.Is(err, abort) {
				return "", fmt.Errorf("question: %t %v", ok, err)
			}
			return "ok", nil
		}); err != nil {
			t.Fatal(err)
		}
		var tasks, events, questions int
		if err := db.QueryRow("SELECT (SELECT count(*) FROM tasks),count(*),count(CASE WHEN kind='asking' THEN 1 END) FROM task_events").Scan(&tasks, &events, &questions); err != nil || tasks != 1 || events != 2 || questions != 0 {
			t.Fatal(tasks, events, questions, err)
		}
	})
}
