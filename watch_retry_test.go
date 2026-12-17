package gql2sql_test

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

// GraphJin serv/watch_first_wave_test.go:15-96.
func TestWatchRetry(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := t.Context()
		exec(t, db, "UPDATE watch_rules SET state='paused' WHERE id='other'")
		p, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		result := &gql.Result{Data: map[string]any{"orders": []any{}}}
		p, ok, err := p.Record(ctx, result, watch.Frame{Cursor: "start"})
		if err != nil || !ok {
			t.Fatal(err, ok)
		}
		check := func(limit, n int, delay time.Duration) {
			t.Helper()
			terminal, err := p.Fail(ctx, limit)
			if err != nil || terminal != (delay == 0) {
				t.Fatal(err, terminal)
			}
			if _, err := p.Fail(ctx, limit); err != watch.ErrStale {
				t.Fatal(err)
			}
			if _, _, err := p.Record(ctx, &gql.Result{Data: map[string]any{"orders": []any{1}}}, watch.Frame{Cursor: "next"}); err != watch.ErrStale {
				t.Fatal(err)
			}
			var fence, status string
			var retry sql.NullInt64
			var updated int64
			var failures int
			if err := db.QueryRow("SELECT fence,state,failure_count,updated_at,retry_at FROM watch_rules WHERE id='orders' AND last_error='subscription failed' AND revision=1 AND cursor_value='start'").Scan(&fence, &status, &failures, &updated, &retry); err != nil || failures != n || retry.Valid == terminal || terminal && status != "error" || !terminal && (status != "active" || retry.Int64-updated != delay.Milliseconds()) {
				t.Fatal(err, status, failures, retry, updated)
			}
			if n == 1 {
				var e error
				box, e = watch.NewInbox(db, d, "watch_rules", "watch_events", 128)
				if e != nil {
					t.Fatal(e)
				}
			}
			if _, err := box.Load(ctx, "A", "orders", fence); err != watch.ErrStale {
				t.Fatal(err)
			}
			if rules, err := box.Active(ctx, "", ""); err != nil || len(rules) != 0 {
				t.Fatal(err, rules)
			}
			if terminal {
				return
			}
			exec(t, db, "UPDATE watch_rules SET retry_at=1 WHERE id='orders'")
			rules, err := box.Active(ctx, "", "")
			if err != nil || len(rules) != 1 || rules[0] != (watch.Assignment{Owner: "A", ID: "orders", Fence: fence}) {
				t.Fatal(err, rules)
			}
			p, err = box.Load(ctx, "A", "orders", fence)
			if err != nil {
				t.Fatal(err)
			}
		}
		for i, secs := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256, 300, 300} {
			check(20, i+1, time.Duration(secs)*time.Second)
		}
		old := p
		p, ok, err = p.Record(ctx, result, watch.Frame{Cursor: "start"})
		if err != nil || ok {
			t.Fatal(err, ok)
		}
		if _, _, err := old.Record(ctx, &gql.Result{Data: map[string]any{"orders": []any{2}}}, watch.Frame{Cursor: "changed"}); err != watch.ErrStale {
			t.Fatal(err)
		}
		if _, err := old.Fail(ctx, 20); err != watch.ErrStale {
			t.Fatal(err)
		}
		var count int
		if err := db.QueryRow("SELECT (SELECT count(*) FROM watch_events) FROM watch_rules WHERE id='orders' AND failure_count=0 AND last_error IS NULL AND retry_at IS NULL AND revision=1").Scan(&count); err != nil || count != 1 {
			t.Fatal(err, count)
		}
		for i, secs := range []int{1, 2, 4, 8, 0} {
			check(0, i+1, time.Duration(secs)*time.Second)
		}
		api := setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{{Name: "WatchRule", Table: "watch_rules", Tenant: "owner_ref", Fields: []string{"id", "state", "failure_count", "retry_at"}, Operations: []string{"get", "list"}}}, Actions: map[string]engine.Action{"restartWatch": box.Restart("WatchRule")}})
		const restart = `mutation {restartWatch(keys:["orders"]){id state failureCount retryAt}}`
		ctx = context.WithValue(ctx, identity{}, "A")
		for _, tc := range []struct {
			ctx      context.Context
			doc, msg string
		}{
			{context.WithValue(ctx, identity{}, "B"), restart, "action targets unavailable"},
			{ctx, `mutation{a:restartWatch(keys:["orders"]){id} b:restartWatch(keys:["orders"]){id}}`, "operation failed"},
		} {
			if r := api.Execute(tc.ctx, tc.doc, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != tc.msg {
				t.Fatal(r.Errors)
			}
			if err := db.QueryRow("SELECT failure_count FROM watch_rules WHERE id='orders' AND state='error' AND retry_at IS NULL").Scan(&count); err != nil || count != 5 {
				t.Fatal(err, count)
			}
		}
		got := success(t, api.Execute(ctx, restart, "", nil))
		if !reflect.DeepEqual(got["restartWatch"], []any{map[string]any{"id": "orders", "state": "active", "failureCount": 0, "retryAt": nil}}) {
			t.Fatal(got)
		}
		rules, err := box.Active(ctx, "", "")
		if err != nil || len(rules) != 1 {
			t.Fatal(err, rules)
		}
		p, err = box.Load(ctx, "A", "orders", rules[0].Fence)
		if err != nil || p.Cursor() != "start" {
			t.Fatal(err, p.Cursor())
		}
		check(2, 1, time.Second)
		check(2, 2, 0)
	})
}
