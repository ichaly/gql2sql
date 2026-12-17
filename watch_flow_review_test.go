package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

// GraphJin serv/watch_review_test.go:16-378. Keep list cardinality, decision
// independence, preview reuse and the transaction boundary observable.
func TestWatchFlowReview(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		type row = map[string]any
		exec(t, db, "UPDATE watch_rules SET flow_hash='flow1',action_hash='send1'")
		live := "flow1"
		resolve := func(context.Context, engine.Runner, string, string) (string, error) { return live, nil }
		action := func(context.Context, engine.Runner, string, string) (string, error) { return "send1", nil }
		calls := 0
		flow := watch.FlowPreview{Resolve: resolve, Sample: gql.NewInputObject(gql.InputObjectConfig{Name: "TemperatureSample", Fields: gql.InputObjectConfigFieldMap{"reading": {Type: gql.NewNonNull(gql.String)}}}),
			Run: func(ctx context.Context, owner, id, hash string, sample row) (string, error) {
				calls++
				if owner != "A" || id != "orders" || hash != live {
					t.Fatal(owner, id, hash)
				}
				if sample["reading"] == "fail" {
					return "", errors.New("private failure")
				}
				return sample["reading"].(string), nil
			}}
		api := setup(t, db, d, &engine.Config{Resources: []engine.Resource{{Name: "WatchRule", Table: "watch_rules", Tenant: "owner_ref", Fields: []string{"id", "flow_hash", "approved_flow_hash", "rejected_flow_hash", "flow_preview", "action_hash", "approved_hash", "rejected_hash"}, Operations: []string{"list", "get"}}}, Actions: map[string]engine.Action{"reviewFlow": box.ReviewFlow("WatchRule", flow), "reviewAction": box.ReviewAction("WatchRule", action)}, Policy: policy})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation Review($id:ID!,$decision:WatchFlowDecision!,$hash:String!,$samples:[TemperatureSample!],$limit:Int){reviewFlow(keys:[$id],decision:$decision,expectedFlowHash:$hash,samples:$samples,eventLimit:$limit){id approvedFlowHash rejectedFlowHash approvedHash flowPreview}}`
		vars := func(decision string, samples ...string) row {
			v := row{"id": "orders", "hash": live, "decision": decision}
			if len(samples) > 0 {
				list := make([]any, len(samples))
				for i, s := range samples {
					list[i] = row{"reading": s}
				}
				v["samples"] = list
			}
			return v
		}
		fail := func(v row, msg string) {
			t.Helper()
			if r := api.Execute(ctx, doc, "", v); len(r.Errors) != 1 || r.Errors[0].Message != msg {
				t.Fatal(v, r.Errors)
			}
		}
		const bad = "operation failed"
		fail(vars("approve"), bad)
		fail(row{"id": "other", "hash": live, "decision": "preview"}, "action targets unavailable")
		fail(vars("reject", "notify"), bad)
		fail(vars("preview", make([]string, 21)...), bad)
		fail(row{"id": "orders", "hash": live, "decision": "approve", "limit": 21}, bad)
		live = "drift"
		fail(row{"id": "orders", "hash": "flow1", "decision": "approve", "samples": []any{row{"reading": "notify"}}}, bad)
		live = "flow1"
		if calls != 0 {
			t.Fatal(calls)
		}
		check := func(v row, yes, no, send any, wantCalls int) string {
			t.Helper()
			data := success(t, api.Execute(ctx, doc, "", v))
			var a, b, c sql.NullString
			var preview string
			var n int
			err := db.QueryRow("SELECT approved_flow_hash,rejected_flow_hash,approved_hash,flow_preview,(SELECT count(*) FROM watch_rules WHERE owner_ref='B' AND (flow_preview IS NOT NULL OR approved_flow_hash IS NOT NULL OR rejected_flow_hash IS NOT NULL)) FROM watch_rules WHERE id='orders'").Scan(&a, &b, &c, &preview, &n)
			av, _ := a.Value()
			bv, _ := b.Value()
			cv, _ := c.Value()
			if err != nil || n != 0 || av != yes || bv != no || cv != send || calls != wantCalls || !reflect.DeepEqual(data["reviewFlow"], []any{row{"id": "orders", "approvedFlowHash": yes, "rejectedFlowHash": no, "approvedHash": send, "flowPreview": preview}}) {
				t.Fatal(err, n, av, bv, cv, calls, data)
			}
			return preview
		}
		verify := func(raw, status string, count, notify, digest, discard int) {
			t.Helper()
			var got row
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			if got["previewedAt"].(float64) <= 0 {
				t.Fatal(raw)
			}
			delete(got, "previewedAt")
			if !reflect.DeepEqual(got, row{"flowHash": live, "status": status, "sampleCount": float64(count), "notifyCount": float64(notify), "digestCount": float64(digest), "discardCount": float64(discard)}) {
				t.Fatal(raw)
			}
		}
		blocked := func(fence string) {
			t.Helper()
			if _, err := box.Load(ctx, "A", "orders", fence); err != watch.ErrStale {
				t.Fatal(err)
			}
		}
		verify(check(vars("approve", "fail"), nil, nil, nil, 1), "failed", 1, 0, 0, 0)
		fail(vars("approve"), bad)
		saved := check(vars("preview", "digest", "notify", "discard"), nil, nil, nil, 4)
		verify(saved, "ok", 3, 1, 1, 1)
		if check(vars("approve"), live, nil, nil, 4) != saved {
			t.Fatal("changed preview")
		}
		checkWatchGuide(t, api, "ReviewFlow", saved)
		blocked("v1")
		const rollback = `mutation{a:reviewFlow(keys:["orders"],decision:reject,expectedFlowHash:"flow1"){id} b:reviewFlow(keys:["orders"],decision:approve,expectedFlowHash:"stale"){id}}`
		if r := api.Execute(ctx, rollback, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != bad {
			t.Fatal(r.Errors)
		}
		var kept string
		if err := db.QueryRow("SELECT approved_flow_hash FROM watch_rules WHERE id='orders' AND fence='v1' AND rejected_flow_hash IS NULL").Scan(&kept); err != nil || kept != live {
			t.Fatal(kept, err)
		}
		const approve = `mutation{reviewAction(keys:["orders"],expectedActionHash:"send1",decision:approve){id approvedHash approvedFlowHash}}`
		success(t, api.Execute(ctx, approve, "", nil))
		p, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"digest", "notify"} {
			var ok bool
			p, ok, err = p.Record(ctx, &gql.Result{Data: row{"reading": s}}, watch.Frame{})
			if err != nil || !ok {
				t.Fatal(err, ok)
			}
		}
		item, _, err := box.Take(ctx, time.Minute, action)
		if err != nil {
			t.Fatal(err)
		}
		check(vars("reject"), nil, live, "send1", 4)
		var fence string
		if err := db.QueryRow("SELECT fence FROM watch_rules WHERE id='orders'").Scan(&fence); err != nil || fence == "v1" {
			t.Fatal(err, fence)
		}
		blocked(fence)
		if err := item.Complete(ctx, db, true, 1, row{"sent": true}); err != watch.ErrStale {
			t.Fatal(err)
		}
		if q, _, err := box.Take(ctx, time.Minute, action); err != watch.ErrApproval || q.Data != nil {
			t.Fatal(err, q.ID)
		}
		v := vars("approve")
		v["limit"] = 1
		verify(check(v, live, nil, "send1", 5), "ok", 1, 1, 0, 0)
		blocked("v1")
		if _, err := box.Load(ctx, "A", "orders", fence); err != nil {
			t.Fatal(err)
		}
		live = "flow2"
		exec(t, db, "UPDATE watch_rules SET flow_hash='flow2',action_hash='send2',fence='v3' WHERE id='orders'")
		blocked("v3")
		fail(row{"id": "orders", "hash": "flow1", "decision": "reject"}, bad)
		verify(check(vars("approve"), live, nil, "send1", 7), "ok", 2, 1, 1, 0)
		blocked("v3")
		exec(t, db, "UPDATE watch_rules SET action_hash='',approved_hash=NULL,flow_hash='flow3',fence='v4' WHERE id='orders'")
		live = "flow3"
		blocked("v4")
		verify(check(vars("approve", "notify"), live, nil, nil, 8), "ok", 1, 1, 0, 0)
		if _, err := box.Load(ctx, "A", "orders", "v4"); err != nil {
			t.Fatal(err)
		}
	})
}

// GraphJin serv/watch_review_test.go:379-488.
func TestWatchRevise(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := t.Context()
		exec(t, db, "UPDATE watch_rules SET flow_hash='flow1',action_hash='send1',approved_flow_hash='flow1',approved_hash='send1',flow_preview='evidence' WHERE id='orders'")
		old := watch.ReviewVersion{Fence: "v1", ActionHash: "send1", FlowHash: "flow1"}
		check := func(v watch.ReviewVersion, action, flow, preview string) {
			t.Helper()
			var actual watch.ReviewVersion
			var a, f, p string
			err := db.QueryRow("SELECT fence,action_hash,flow_hash,coalesce(approved_hash,''),coalesce(approved_flow_hash,''),coalesce(flow_preview,'') FROM watch_rules WHERE id='orders' AND owner_ref='A'").Scan(&actual.Fence, &actual.ActionHash, &actual.FlowHash, &a, &f, &p)
			if err != nil || actual != v || a != action || f != flow || p != preview {
				t.Fatal(err, actual, a, f, p)
			}
		}
		revise := func(v watch.ReviewVersion, owner, action, flow string, want error, rollback bool) watch.ReviewVersion {
			t.Helper()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			next, err := box.Revise(ctx, tx, owner, "orders", v, action, flow)
			if err != want || err == nil && (next == "" || next == v.Fence) || err != nil && next != "" {
				t.Fatal(next, err)
			}
			if !rollback && err == nil {
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			return watch.ReviewVersion{Fence: next, ActionHash: action, FlowHash: flow}
		}
		revise(old, "B", "send2", "flow2", watch.ErrStale, false)
		revise(old, "A", "send1", "flow2", watch.ErrStale, false)
		revise(old, "A", "send2", "flow2", nil, true)
		check(old, "send1", "flow1", "evidence")
		same := revise(old, "A", "send1", "flow1", nil, false)
		check(same, "send1", "flow1", "evidence")
		revise(old, "A", "send2", "flow2", watch.ErrStale, false)
		changed := revise(same, "A", "send2", "flow1", nil, false)
		check(changed, "", "flow1", "evidence")
		if _, err := box.Load(ctx, "A", "orders", changed.Fence); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_rules SET approved_hash='send2' WHERE id='orders'")
		both := revise(changed, "A", "send3", "flow2", nil, false)
		check(both, "", "", "")
		if _, err := box.Load(ctx, "A", "orders", both.Fence); err != watch.ErrStale {
			t.Fatal(err)
		}
	})
}

// GraphJin serv/watch_review_test.go:571-632 and watch_delivery.go:885-887.
func TestWatchFlowOutcome(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := t.Context()
		exec(t, db, "UPDATE watch_rules SET flow_hash='ok',approved_flow_hash='ok',action_hash='send',approved_hash='send' WHERE id='orders'")
		p, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		result := &gql.Result{Data: map[string]any{"items": []any{}}}
		for _, invalid := range []watch.Frame{{Outcome: watch.FlowFailed, Window: time.Minute}, {Outcome: watch.Suppressed, Window: time.Minute}, {Outcome: 99}} {
			if _, inserted, err := p.Record(ctx, result, invalid); err == nil || inserted {
				t.Fatal(err, inserted)
			}
		}
		for i, tc := range []struct {
			outcome watch.FlowOutcome
			status  string
			seen    bool
		}{{watch.FlowFailed, "flow_failed", false}, {watch.Suppressed, "suppressed", true}} {
			result.Data = map[string]any{"n": i}
			var inserted bool
			p, inserted, err = p.Record(ctx, result, watch.Frame{Outcome: tc.outcome})
			if err != nil || !inserted {
				t.Fatal(err, inserted)
			}
			if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
				t.Fatal(err)
			}
			var status string
			var seen bool
			if err := db.QueryRow("SELECT delivery_status,seen FROM watch_events WHERE revision="+d.Bind(1)+" AND watch_id='orders' AND owner_ref='A' AND receipt_json IS NULL AND retry_at IS NULL AND digest_at IS NULL AND delivery_attempts=0", i+1).Scan(&status, &seen); err != nil || status != tc.status || seen != tc.seen {
				t.Fatal(err, status, seen)
			}
		}
	})
}
