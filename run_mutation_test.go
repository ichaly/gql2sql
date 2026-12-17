package gql2sql_test

import (
	"context"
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

// GraphJin serv/approvals_test.go:62-223. Only the host supplies the
// transaction-safe operation. No submitted decision can change its input.
func TestApprovedMutation(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES (1,'A','open'),(2,'B','open')")
		cfg := configured()
		var revoked atomic.Bool
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if revoked.Load() {
				return engine.Grant{}, errors.New("revoked")
			}
			return policy(ctx, a)
		}
		api := setup(t, db, d, cfg)
		a, b := runs.New(db, d, "tasks", "task_events"), runs.New(db, d, "tasks", "task_events")
		const doc = `mutation Close($id:ID!){products(where:{id:{eq:$id},name:{eq:"open"}},expectedCount:1,update:{name:"closed"}){id name}}`
		const preview = `{"products":[{"id":"1","name":"closed"}]}`
		for _, mode := range []string{"foreign", "reject", "expire", "revoke", "drift", "approve"} {
			t.Run(mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 5*time.Second)
				defer cancel()
				revoked.Store(false)
				exec(t, db, "UPDATE products SET name='open' WHERE id=1")
				id, err := a.Start(ctx, "A", "close", "close", time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				vars := map[string]any{"id": "1"}
				if mode == "foreign" {
					vars["id"] = "2"
				}
				done := make(chan error, 1)
				go func() {
					done <- a.Work(ctx, id, time.Minute, func(work context.Context, emit func(string) error) (string, error) {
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
					case "approve":
						state, body, name = "result", preview, "closed"
					}
					if err := b.Decide(ctx, "A", id, 2, mode != "reject"); (err != nil) != (mode == "expire") {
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
