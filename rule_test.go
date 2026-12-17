package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

// GraphJin serv/approvals_test.go:430,524. The update invalidates its own
// filter. Count the actual mutation result and compare independent SQL.
func TestBoundedWrite(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(8),name VARCHAR(20))")
		exec(t, db, "CREATE TABLE notices(id VARCHAR(40) PRIMARY KEY)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE notices"); exec(t, db, "DROP TABLE products") })
		exec(t, db, "INSERT INTO products VALUES (1,'A','open'),(2,'A','open'),(3,'B','open')")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		cfg := configured()
		cfg.Policy = policy
		api := setup(t, db, d, cfg)
		store := runs.New(db, d, "tasks", "task_events")
		type row = map[string]any
		limit := 1
		rule := runs.Rule{Action: "update", Resource: "products", MaxRows: 1, Write: func(ctx context.Context, tx *sql.Tx) ([]any, error) {
			result := api.ExecuteOn(ctx, tx, `mutation Close($max:ID!){products(where:{id:{lte:$max},name:{eq:"open"}},update:{name:"closed"}){id name}}`, "", row{"max": limit})
			if len(result.Errors) > 0 {
				return nil, result.Errors[0]
			}
			return result.Data.(row)["products"].([]any), nil
		}}
		fail := errors.New("notice failed")
		rule.Notify = func(ctx context.Context, tx *sql.Tx, c runs.Change) error {
			if c.Rows != 1 || c.DecidedBy != "autonomy:update:products" {
				return runs.ErrInactive
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO notices VALUES("+d.Bind(1)+")", c.RunID); err != nil {
				return err
			}
			return fail
		}
		check := func(writes, notices, runs int) {
			t.Helper()
			var a, b, c, foreign int
			if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM products WHERE name='closed' AND tenant='A'),(SELECT COUNT(*) FROM notices),(SELECT COUNT(*) FROM tasks),(SELECT COUNT(*) FROM products WHERE tenant='B' AND name='open')").Scan(&a, &b, &c, &foreign); err != nil || a != writes || b != notices || c != runs || foreign != 1 {
				t.Fatal(a, b, c, foreign, err)
			}
		}
		submit := func() (runs.Change, error) { return store.Submit(ctx, "A", "close", time.Minute, rule) }
		if _, err := submit(); !errors.Is(err, fail) {
			t.Fatal(err)
		}
		check(0, 0, 0)
		fail = nil
		auto, err := submit()
		if err != nil || auto.RunID == "" || auto.Rows != 1 {
			t.Fatal(auto, err)
		}
		check(1, 1, 1)
		record := func(c runs.Change, state, kind string, want []any) {
			t.Helper()
			var label, body string
			if err := db.QueryRow("SELECT a.body,b.body FROM tasks t JOIN task_events a ON t.id=a.run_id AND a.revision=1 AND a.kind='run' JOIN task_events b ON t.id=b.run_id AND b.revision=2 WHERE t.id="+d.Bind(1)+" AND t.owner_ref='A' AND t.state="+d.Bind(2)+" AND b.kind="+d.Bind(3), c.RunID, state, kind).Scan(&label, &body); err != nil {
				t.Fatal(err)
			}
			var got runs.Change
			var rows []any
			c.RunID = ""
			if json.Unmarshal([]byte(label), &got) != nil || got != c || json.Unmarshal([]byte(body), &rows) != nil || !reflect.DeepEqual(rows, want) {
				t.Fatal(label, body)
			}
		}
		want := []any{row{"id": "1", "name": "closed"}}
		record(auto, "result", "result", want)
		exec(t, db, "UPDATE products SET name='open'")
		limit = 3
		held, err := submit()
		if err != nil || held.Rows != 2 || held.DecidedBy != "" {
			t.Fatal(held, err)
		}
		check(0, 1, 2)
		record(held, "held", "asking", append(want, row{"id": "2", "name": "closed"}))
		if err := store.Decide(ctx, "A", held.RunID, 2, true); err != nil {
			t.Fatal(err)
		}
		if err := store.Apply(ctx, held.RunID, nil, func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
			rows, err := rule.Write(ctx, tx)
			if err != nil {
				return "", err
			}
			data, err := json.Marshal(rows)
			if err != nil || string(data) != p.Preview {
				return "", runs.ErrInactive
			}
			return p.Preview, nil
		}); err != nil {
			t.Fatal(err)
		}
		check(2, 1, 2)
		if _, err := submit(); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE products SET name='open'")
		rule.MaxRows = 0
		limit = 1
		manual, err := submit()
		if err != nil || manual.Rows != 1 || manual.DecidedBy != "" {
			t.Fatal(manual, err)
		}
		record(manual, "held", "asking", want)
		rule.MaxRows = 1
		if _, err := submit(); err == nil {
			t.Fatal("occupied slot")
		}
		check(0, 1, 3)
	})
}
