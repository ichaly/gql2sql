package gql2sql_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

// GraphJin serv/approvals_test.go:62-223,477-520. Only the host supplies the
// transaction-safe operation. No submitted decision can change its input.
func TestApprovedMutation(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES (1,'A','open'),(2,'B','open')")
		cfg := configured()
		var revoked, delegated atomic.Bool
		a, b := runs.New(db, d, "tasks", "task_events"), runs.New(db, d, "tasks", "task_events")
		cfg.CursorKey = make([]byte, 64)
		rand.Read(cfg.CursorKey)
		owner := func(ctx context.Context) (string, error) { return ctx.Value(identity{}).(string), nil }
		cfg.Extensions = []engine.Extension{b.Events("events", owner), b.Review("decide", "pending", "events", owner)}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if revoked.Load() {
				return engine.Grant{}, errors.New("revoked")
			}
			if delegated.Load() {
				if ctx.Value(identity{}) != "worker" {
					return engine.Grant{}, errors.New("expected delegated identity")
				}
				return engine.Grant{Tenant: "A"}, nil
			}
			return policy(ctx, a)
		}
		api := setup(t, db, d, cfg)
		const doc = `mutation Close($id:ID!){products(where:{id:{eq:$id},name:{eq:"open"}},expectedCount:1,update:{name:"closed"}){id name}}`
		const preview = `{"products":[{"id":"1","name":"closed"}]}`
		for _, mode := range []string{"foreign", "reject", "expire", "revoke", "drift", "approve", "delegate"} {
			t.Run(mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 5*time.Second)
				defer cancel()
				revoked.Store(false)
				delegated.Store(mode == "delegate")
				actor := ctx
				label := "close"
				if delegated.Load() {
					actor = context.WithValue(ctx, identity{}, "worker")
					label = `{"runAs":"worker","delegatedBy":"A","operation":"Close"}`
				}
				exec(t, db, "UPDATE products SET name='open' WHERE id=1")
				id, err := a.Start(ctx, "A", "close", label, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				vars := map[string]any{"id": "1"}
				if mode == "foreign" {
					vars["id"] = "2"
				}
				done := make(chan error, 1)
				go func() {
					done <- a.Work(actor, id, time.Minute, func(work context.Context, emit func(string) error) (string, error) {
						tx, err := db.BeginTx(work, nil)
						if err != nil {
							return "", err
						}
						result := api.ExecuteOn(work, tx, doc, "Close", vars)
						if err := tx.Rollback(); err != nil {
							return "", err
						}
						if len(result.Errors) != 0 {
							return "", result.Errors[0]
						}
						raw, err := json.Marshal(result.Data)
						if err != nil {
							return "", err
						}
						ok, err := a.Ask(work, id, string(raw))
						if err != nil {
							return "", err
						}
						if !ok {
							return "rejected", nil
						}
						actual := api.Execute(work, doc, "Close", vars)
						if len(actual.Errors) != 0 {
							return "", actual.Errors[0]
						}
						out, err := json.Marshal(actual.Data)
						return string(out), err
					})
				}()
				check := func(want string) {
					t.Helper()
					var name, other string
					if err := db.QueryRowContext(ctx, "SELECT name,(SELECT name FROM products WHERE id=2) FROM products WHERE id=1").Scan(&name, &other); err != nil || name != want || other != "open" {
						t.Fatal(err, name, other)
					}
				}
				state, body, name, seq := "failed", "", "open", 4
				if mode == "foreign" {
					seq = 2
				} else {
					var proposal string
					for {
						err := db.QueryRowContext(ctx, "SELECT body FROM task_events WHERE run_id="+d.Bind(1)+" AND revision=2 AND kind='asking'", id).Scan(&proposal)
						if err == nil {
							break
						}
						if !errors.Is(err, sql.ErrNoRows) {
							t.Fatal(err)
						}
						select {
						case err := <-done:
							t.Fatal("missing preview", err)
						case <-time.After(10 * time.Millisecond):
						}
					}
					if proposal != preview {
						t.Fatal(proposal)
					}
					check("open")
					switch mode {
					case "reject":
						state, body = "result", "rejected"
					case "expire":
						if _, err := db.ExecContext(ctx, "UPDATE tasks SET lease_until=0 WHERE id="+d.Bind(1), id); err != nil {
							t.Fatal(err)
						}
						if n, err := b.Sweep(ctx); err != nil || n != 1 {
							t.Fatal(n, err)
						}
						seq = 3
					case "revoke":
						revoked.Store(true)
					case "drift":
						exec(t, db, "UPDATE products SET name='changed' WHERE id=1")
						name = "changed"
					case "approve", "delegate":
						state, body, name = "result", preview, "closed"
					}
					if mode == "delegate" {
						const list = `{pending{runId body cursor}}`
						const decide = `mutation Decide($id:ID!,$cursor:String!){decide(runId:$id,cursor:$cursor,allow:true){runId}}`
						pending := func(who context.Context) []any {
							return success(t, api.Execute(who, list, "", nil))["pending"].([]any)
						}
						rows := pending(ctx)
						if len(rows) != 1 || len(pending(actor)) != 0 {
							t.Fatal(rows)
						}
						item := rows[0].(map[string]any)
						if item["runId"] != id || item["body"] != preview || item["cursor"] == "" {
							t.Fatal(item)
						}
						var ownerID, origin string
						if err := db.QueryRowContext(ctx, "SELECT r.owner_ref,e.body FROM tasks r JOIN task_events e ON e.run_id=r.id AND e.revision=1 WHERE r.id="+d.Bind(1), id).Scan(&ownerID, &origin); err != nil || ownerID != "A" || origin != label {
							t.Fatal(err, ownerID, origin)
						}
						input := map[string]any{"id": id, "cursor": item["cursor"]}
						// The same authorized identities may read through a read-only
						// worker, but cannot write or decide even with a valid cursor.
						read := *cfg
						read.ReadOnly = true
						worker := setup(t, db, d, &read)
						data := success(t, worker.Execute(actor, `{products(id:1){id name} other:products(id:2){id name} __schema{mutationType{name}}}`, "", nil))
						raw, err := json.Marshal(data)
						if err != nil || string(raw) != `{"__schema":{"mutationType":null},"other":[],"products":[{"id":"1","name":"open"}]}` {
							t.Fatal(err, string(raw))
						}
						if len(worker.Execute(actor, doc, "Close", vars).Errors) == 0 || len(worker.Execute(ctx, decide, "", input).Errors) == 0 {
							t.Fatal("read-only worker accepted a write")
						}
						check("open")
						if len(api.Execute(actor, decide, "", input).Errors) == 0 {
							t.Fatal("worker approved its own proposal")
						}
						check("open")
						if result := success(t, api.Execute(ctx, decide, "", input))["decide"].(map[string]any); result["runId"] != id || len(pending(ctx)) != 0 {
							t.Fatal(result)
						}
					} else if err := b.Decide(ctx, "A", id, 2, mode != "reject"); (err != nil) != (mode == "expire") {
						t.Fatal(err)
					}
					if err := a.Decide(ctx, "A", id, 2, true); !errors.Is(err, runs.ErrInactive) {
						t.Fatal(err)
					}
				}
				if err := <-done; (err != nil) != (state == "failed") {
					t.Fatal(err)
				}
				check(name)
				var got, text string
				var revision int
				if err := db.QueryRowContext(ctx, "SELECT e.kind,e.body,e.revision FROM task_events e JOIN tasks t ON t.id=e.run_id AND t.revision=e.revision WHERE t.active_key IS NULL AND t.id="+d.Bind(1), id).Scan(&got, &text, &revision); err != nil || got != state || text != body || revision != seq {
					t.Fatal(err, got, text, revision)
				}
			})
		}
	})
}

// A held write needs no live goroutine. Each phase can use a fresh store.
func TestResumeProposal(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES (1,'A','open'),(2,'B','other')")
		store := func() *runs.Store { return runs.New(db, d, "tasks", "task_events") }
		owner := func(ctx context.Context) (string, error) { return ctx.Value(identity{}).(string), nil }
		cfg := configured()
		cfg.CursorKey = make([]byte, 64)
		rand.Read(cfg.CursorKey)
		cfg.Extensions = []engine.Extension{store().Events("events", owner), store().Review("decide", "pending", "events", owner)}
		api := setup(t, db, d, cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const preview = `{"products":[{"id":"1","name":"closed"}]}`
		const doc = `mutation {products(where:{id:{eq:1},name:{eq:"open"}},update:{name:"closed"},expectedCount:1){id name}}`
		propose := func(slot string) string {
			t.Helper()
			id, err := store().Propose(ctx, "A", slot, "Close", preview, time.Minute, nil)
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		check := func(id, state, name string, rev int) {
			t.Helper()
			var status, actual, other string
			var n, seq int
			var slot sql.NullString
			err := db.QueryRowContext(ctx, "SELECT state,revision,active_key,(SELECT COUNT(*) FROM task_events WHERE run_id=r.id),(SELECT name FROM products WHERE id=1),(SELECT name FROM products WHERE id=2) FROM tasks r WHERE id="+d.Bind(1), id).Scan(&status, &seq, &slot, &n, &actual, &other)
			if err != nil || status != state || seq != rev || n != rev || actual != name || other != "other" || slot.Valid != (state == "held" || state == "ready" || state == "refused") {
				t.Fatal(err, status, seq, n, slot, actual, other)
			}
		}
		ready := func(after string) string {
			t.Helper()
			ids, err := store().Ready(ctx, after, 1)
			if err != nil || len(ids) > 1 {
				t.Fatal(ids, err)
			}
			if len(ids) == 0 {
				return ""
			}
			return ids[0]
		}
		if _, err := store().Propose(ctx, "A", "one", "Close", "rollback", time.Minute, nil); err == nil {
			t.Fatal("invalid event committed")
		}
		id := propose("one")
		check(id, "held", "open", 2)
		if ready("") != "" {
			t.Fatal("unreviewed task available")
		}
		rows := success(t, api.Execute(ctx, `{pending{runId body cursor}}`, "", nil))["pending"].([]any)
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		item := rows[0].(map[string]any)
		if item["runId"] != id || item["body"] != preview {
			t.Fatal(item)
		}
		const decide = `mutation($id:ID!,$cursor:String!){decide(runId:$id,cursor:$cursor,allow:true){runId}}`
		vars := map[string]any{"id": id, "cursor": item["cursor"]}
		if len(api.Execute(context.WithValue(ctx, identity{}, "B"), decide, "", vars).Errors) == 0 {
			t.Fatal("foreign approval")
		}
		success(t, api.Execute(ctx, decide, "", vars))
		if len(api.Execute(ctx, decide, "", vars).Errors) == 0 {
			t.Fatal("duplicate approval")
		}
		check(id, "ready", "open", 3)
		reject := propose("two")
		if err := store().Decide(ctx, "A", reject, 2, false); err != nil {
			t.Fatal(err)
		}
		check(reject, "refused", "open", 3)
		// Compare against the database collation, including the exclusive boundary.
		var first, last string
		var count int
		if err := db.QueryRowContext(ctx, "SELECT MIN(id),MAX(id),COUNT(*) FROM tasks").Scan(&first, &last, &count); err != nil || count != 2 {
			t.Fatal(err, count)
		}
		if ready("") != first || ready(first) != last || ready(last) != "" {
			t.Fatal(first, last)
		}
		var calls atomic.Int32
		apply := func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
			if p.Owner != "A" || p.Label != "Close" || p.Preview != preview {
				return "", errors.New("unexpected proposal")
			}
			n := calls.Add(1)
			result := api.ExecuteOn(ctx, tx, doc, "", nil)
			if len(result.Errors) != 0 {
				return "", result.Errors[0]
			}
			raw, err := json.Marshal(result.Data)
			if err != nil || string(raw) != preview {
				return "", errors.New("unexpected write")
			}
			if n == 1 {
				return "rollback", nil // rejected by the event table
			}
			return string(raw), nil
		}
		if err := store().Apply(ctx, reject, nil, apply); err != nil || calls.Load() != 0 {
			t.Fatal(err, calls.Load())
		}
		check(reject, "result", "open", 4)
		if err := store().Apply(ctx, id, nil, apply); err == nil || calls.Load() != 1 || ready("") != id {
			t.Fatal(err, calls.Load())
		}
		check(id, "ready", "open", 3)
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- store().Apply(ctx, id, nil, apply) }()
		}
		a, b := <-results, <-results
		if !(a == nil && errors.Is(b, runs.ErrInactive) || b == nil && errors.Is(a, runs.ErrInactive)) || calls.Load() != 2 || ready("") != "" {
			t.Fatal(a, b, calls.Load())
		}
		check(id, "result", "closed", 4)
		for _, r := range []string{id, reject} {
			decision, body := "approved", preview
			if r == reject {
				decision, body = "denied", ""
			}
			events := success(t, api.Execute(ctx, `query($id:ID!){events(runId:$id){kind body}}`, "", map[string]any{"id": r}))["events"]
			got, err := json.Marshal(events)
			want, _ := json.Marshal([]map[string]string{{"kind": "run", "body": "Close"}, {"kind": "asking", "body": preview}, {"kind": decision, "body": ""}, {"kind": "result", "body": body}})
			if err != nil || string(got) != string(want) {
				t.Fatal(err, string(got))
			}
		}
		cancelled := propose("one")
		if err := store().Cancel(ctx, "A", cancelled); err != nil {
			t.Fatal(err)
		}
		check(cancelled, "cancelled", "closed", 3)
		expired := propose("one")
		if err := store().Decide(ctx, "A", expired, 2, true); err != nil {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE tasks SET lease_until=0 WHERE state='ready'")
		if ready("") != "" || !errors.Is(store().Apply(ctx, expired, nil, apply), runs.ErrInactive) || calls.Load() != 2 {
			t.Fatal("expired write")
		}
		if n, err := store().Sweep(ctx); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		check(expired, "failed", "closed", 4)
	})
}

func BenchmarkPropose(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		runTables(b, db)
		store := runs.New(db, d, "tasks", "task_events")
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			if _, err := store.Propose(ctx, "A", rand.Text(), "Close", `{"id":"1","name":"closed"}`, time.Minute, nil); err != nil {
				b.Fatal(err)
			}
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM task_events").Scan(&n); err != nil || n != 2*b.N {
			b.Fatal(err, n)
		}
	})
}
