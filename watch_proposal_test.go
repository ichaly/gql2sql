package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/runs"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

// GraphJin serv/approvals_test.go:323. The worker may propose only for
// its actual leased event. Its original action must still be authorized.
func TestWatchProposal(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		type row = map[string]any
		ctx := context.WithValue(t.Context(), identity{}, "A")
		box := inboxFixture(t, db, d)
		runTables(t, db)
		store := runs.New(db, d, "tasks", "task_events")
		owner := func(ctx context.Context) (string, error) { return ctx.Value(identity{}).(string), nil }
		api := setup(t, db, d, &engine.Config{Policy: policy, Extensions: []engine.Extension{store.Events("events", owner), store.Review("review", "pending", "events", owner)}})
		exec(t, db, "UPDATE watch_rules SET action_hash='action',approved_hash='action',flow_hash='flow',approved_flow_hash='flow' WHERE id='orders'")
		pos, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		live := "action"
		resolve := func(_ context.Context, _ engine.Runner, user, id string) (string, error) {
			if user != "A" || id != "orders" {
				return "", watch.ErrStale
			}
			return live, nil
		}
		event := func(n int) watch.Delivery {
			t.Helper()
			var ok bool
			pos, ok, err = pos.Record(ctx, &gql.Result{Data: row{"orders": []any{row{"id": n}}}}, watch.Frame{})
			if err != nil || !ok {
				t.Fatal(err, ok)
			}
			item, retry, err := box.Take(ctx, time.Minute, resolve)
			if err != nil || retry != 0 || item.Revision != int64(n) {
				t.Fatal(err, retry, item)
			}
			return item
		}
		item := event(1)
		if _, err := store.Propose(ctx, "B", "write", "Close", "preview", time.Minute, item.BindOrigin); !errors.Is(err, watch.ErrStale) {
			t.Fatal(err)
		}
		if _, err := store.Propose(ctx, "A", "write", "Close", "rollback", time.Minute, item.BindOrigin); err == nil {
			t.Fatal("invalid preview persisted")
		}
		var state string
		if err := db.QueryRow("SELECT delivery_status FROM watch_events WHERE revision=1").Scan(&state); err != nil || state != "pending" {
			t.Fatal(err, state)
		}
		id, err := store.Propose(ctx, "A", "write", "Close", "preview", time.Minute, item.BindOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Propose(ctx, "A", "second", "Close", "preview", time.Minute, item.BindOrigin); !errors.Is(err, watch.ErrStale) {
			t.Fatal(err)
		}
		const list = `{pending{runId body source:origin{kind id eventId revision}}}`
		counter := &counting{Runner: db}
		got := success(t, api.ExecuteOn(ctx, counter, list, "", nil))["pending"]
		want := []any{row{"runId": id, "body": "preview", "source": row{"kind": "watch", "id": "orders", "eventId": item.ID, "revision": "1"}}}
		if !reflect.DeepEqual(got, want) || counter.queries.Load() != 1 {
			t.Fatal(got, counter.queries.Load())
		}
		if got := success(t, api.Execute(context.WithValue(ctx, identity{}, "B"), list, "", nil))["pending"]; !reflect.DeepEqual(got, []any{}) {
			t.Fatal(got)
		}
		if err := store.Decide(ctx, "A", id, 2, true); err != nil {
			t.Fatal(err)
		}
		calls := 0
		apply := func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
			calls++
			if p.Owner != "A" || p.Label != "Close" || p.Preview != "preview" || p.Origin == nil || p.Origin.EventID != item.ID {
				return "", watch.ErrStale
			}
			return "ok", nil
		}
		check := box.CheckOrigin(resolve)
		if err := store.Apply(ctx, id, nil, apply); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		live = "changed"
		if err := store.Apply(ctx, id, check, apply); !errors.Is(err, watch.ErrApproval) {
			t.Fatal(err)
		}
		live = "action"
		for _, change := range []string{"state='paused'", "approved_hash=NULL", "approved_flow_hash=NULL", "expires_at=1", "fence='changed'"} {
			exec(t, db, "UPDATE watch_rules SET "+change+" WHERE id='orders'")
			if err := store.Apply(ctx, id, check, apply); !errors.Is(err, watch.ErrStale) || calls != 0 {
				t.Fatal(change, err, calls)
			}
			exec(t, db, "UPDATE watch_rules SET state='active',approved_hash=action_hash,approved_flow_hash=flow_hash,expires_at=NULL,fence='v1' WHERE id='orders'")
		}
		var receipt string
		if err := db.QueryRow("SELECT receipt_json FROM watch_events WHERE revision=1 AND delivery_status='delivered' AND delivery_attempts=1 AND retry_at IS NULL").Scan(&receipt); err != nil {
			t.Fatal(err)
		}
		exec(t, db, `UPDATE watch_events SET receipt_json='{"runId":"different"}' WHERE revision=1`)
		if err := store.Apply(ctx, id, check, apply); !errors.Is(err, watch.ErrStale) || calls != 0 {
			t.Fatal(err, calls)
		}
		if _, err := db.Exec("UPDATE watch_events SET receipt_json="+d.Bind(1)+" WHERE revision=1", receipt); err != nil {
			t.Fatal(err)
		}
		if err := store.Apply(ctx, id, check, apply); err != nil || calls != 1 {
			t.Fatal(err, calls)
		}
		got = success(t, api.Execute(ctx, `query($id:ID!){events(runId:$id){kind body}}`, "", row{"id": id}))["events"]
		if !reflect.DeepEqual(got, []any{row{"kind": "run", "body": "Close"}, row{"kind": "asking", "body": "preview"}, row{"kind": "approved", "body": ""}, row{"kind": "result", "body": "ok"}}) {
			t.Fatal(got)
		}
		// A public label cannot inject an origin.
		plain, err := store.Propose(ctx, "A", "plain", `{"Label":"Close","Origin":{"Kind":"watch","ID":"orders","EventID":"fake","Revision":1}}`, "plain", time.Minute, nil)
		if err != nil {
			t.Fatal(err)
		}
		got = success(t, api.Execute(ctx, list, "", nil))["pending"]
		if !reflect.DeepEqual(got, []any{row{"runId": plain, "body": "plain", "source": nil}}) {
			t.Fatal(got)
		}
		if err := store.Decide(ctx, "A", plain, 2, true); err != nil {
			t.Fatal(err)
		}
		if err := store.Apply(ctx, plain, check, apply); !errors.Is(err, runs.ErrInactive) || calls != 1 {
			t.Fatal(err, calls)
		}
		late := event(2)
		exec(t, db, "UPDATE watch_rules SET fence='reapproved' WHERE id='orders'")
		if _, err := store.Propose(ctx, "A", "write", "Close", "preview", time.Minute, late.BindOrigin); !errors.Is(err, watch.ErrStale) {
			t.Fatal(err)
		}
	})
}
