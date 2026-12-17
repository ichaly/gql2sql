package main

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

func TestStockWatch(t *testing.T) {
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	cfg := config(d, security{}, nil)
	cfg.Refresh = 50 * time.Millisecond
	notices := make(mailWake, 1)
	w, err := registerStockWatch(&cfg, db, d, notices)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	call := func(owner, q string, v row, ok bool) row {
		t.Helper()
		r := api.Execute(session{id: owner}.context(ctx), q, "", v)
		if ok != (len(r.Errors) == 0) {
			t.Fatal(q, r.Errors)
		}
		if !ok {
			return nil
		}
		return r.Data.(row)
	}
	const create = `mutation{createStockWatch}`
	const list = `{stockWatches{id actionHash flowHash approvedHash approvedFlowHash}}`
	const action = `mutation($id:ID!,$hash:String!){reviewStockAction(keys:[$id],expectedActionHash:$hash,decision:approve){id approvedHash}}`
	const flow = `mutation($id:ID!,$hash:String!,$decision:WatchFlowDecision!){reviewStockFlow(keys:[$id],expectedFlowHash:$hash,decision:$decision,samples:[{count:1}]){id approvedFlowHash}}`
	call("", create, nil, false)
	id := call("editor", create, nil, true)["createStockWatch"]
	defer db.Exec("DELETE FROM app_stock_watches WHERE owner_ref='editor'")
	call("editor", create, nil, false)
	for _, other := range []string{"publisher", "other"} {
		if v := call(other, list, nil, true); !reflect.DeepEqual(v["stockWatches"], []any{}) {
			t.Fatal(v)
		}
		call(other, action, row{"id": id, "hash": w.action}, false)
	}
	if v := call("editor", list, nil, true); !reflect.DeepEqual(v["stockWatches"], []any{row{"id": id, "actionHash": w.action, "flowHash": w.flow, "approvedHash": nil, "approvedFlowHash": nil}}) {
		t.Fatal(v)
	}
	call("editor", action, row{"id": id, "hash": w.action}, true)
	call("editor", flow, row{"id": id, "hash": w.flow, "decision": "preview"}, true)
	if rules, err := w.Active(ctx, w.action, w.flow); err != nil || len(rules) != 0 {
		t.Fatal(err, rules)
	}
	call("editor", flow, row{"id": id, "hash": w.flow, "decision": "approve"}, true)
	const subject = "请查看补货清单"
	defer db.Exec("DELETE FROM app_notifications WHERE recipient='editor' AND subject='" + subject + "'")
	worker, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); w.run(worker, api) }()
	defer func() { cancel(); <-done }()
	select {
	case <-notices:
	case <-time.After(6 * time.Second):
		t.Fatal("no stock notice")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM app_notifications WHERE tenant_id='A' AND recipient='editor' AND subject='" + subject + "'").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM app_products WHERE tenant_id='A' AND stock<20").Scan(&count); err != nil || count < 1 {
		t.Fatal(err, count)
	}
	var status, raw string
	if err := db.QueryRow("SELECT delivery_status,data_json FROM app_stock_events WHERE owner_ref='editor' AND revision=1 AND delivery_attempts=1 AND retry_at IS NULL").Scan(&status, &raw); err != nil || status != "delivered" || raw != fmt.Sprintf(`{"lowStock":[{"countRows":"%d"}]}`, count) {
		t.Fatal(err, status, raw)
	}
	if v := call("editor", "{stockEvents{deliveryStatus}}", nil, true); !reflect.DeepEqual(v["stockEvents"], []any{row{"deliveryStatus": "delivered"}}) {
		t.Fatal(v)
	}
	cancel()
	<-done
	rules, err := w.Active(ctx, w.action, w.flow)
	if err != nil || len(rules) != 1 {
		t.Fatal(err, rules)
	}
	rule := rules[0]
	start := time.Now().Add(-25 * time.Hour)
	if _, err := db.Exec("UPDATE app_stock_watches SET last_data_at="+d.Bind(1)+" WHERE owner_ref='editor'", start.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	pos, err := w.Load(ctx, rule.Owner, rule.ID, rule.Fence)
	if err != nil {
		t.Fatal(err)
	}
	if due := pos.NextAbsence(start, stockAbsence); due.UnixMilli() != start.Add(24*time.Hour).UnixMilli() {
		t.Fatal(due)
	}
	pos, sent, err := pos.CheckAbsence(ctx, start, time.Now(), stockAbsence)
	if err != nil || !sent {
		t.Fatal(err, sent)
	}
	reminder, retry, err := w.Take(ctx, time.Minute, w.resolve)
	if err != nil || retry != 0 || reminder.Revision != 2 {
		t.Fatal(err, retry, reminder)
	}
	if err := w.deliver(ctx, api, reminder); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT count(*) FROM app_notifications WHERE tenant_id='A' AND recipient='editor' AND subject='" + subject + "'").Scan(&n); err != nil || n != 2 {
		t.Fatal(err, n)
	}
	if _, ok, err := pos.Record(ctx, &gql.Result{Data: row{"lowStock": []any{row{"countRows": fmt.Sprint(count + 1)}}}}, watch.Frame{}); err != nil || !ok {
		t.Fatal(err, ok)
	}
	item, _, err := w.Take(ctx, time.Minute, w.resolve)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO app_restrictions(id,tenant_id,role,collection,operation,field_name) VALUES(928765,'A','editor','products','access','stock')"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_restrictions WHERE id=928765")
	if err := w.deliver(ctx, api, item); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT delivery_status,(SELECT count(*) FROM app_notifications WHERE recipient='editor' AND subject='"+subject+"') FROM app_stock_events WHERE owner_ref='editor' AND revision=3 AND retry_at IS NULL").Scan(&status, &n); err != nil || status != "failed" || n != 2 {
		t.Fatal(err, status, n)
	}
	plan, err := api.PrepareSubscription(ctx, stockDoc, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		rules, err := w.Active(ctx, w.action, w.flow)
		if err != nil || len(rules) != 1 {
			t.Fatal(err, rules)
		}
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		err = w.observe(attempt, plan, rules[0], nil)
		stop()
		if err != unavailable {
			t.Fatal(err)
		}
		var retry sql.NullInt64
		if err := db.QueryRow("SELECT state,failure_count,retry_at FROM app_stock_watches WHERE owner_ref='editor' AND revision=3").Scan(&status, &n, &retry); err != nil || n != i || i < 5 && (status != "active" || !retry.Valid) || i == 5 && (status != "error" || retry.Valid) {
			t.Fatal(err, status, n, retry)
		}
		if i < 5 {
			if _, err := db.Exec("UPDATE app_stock_watches SET retry_at=1 WHERE owner_ref='editor'"); err != nil {
				t.Fatal(err)
			}
		}
	}
	const restart = `mutation RestartStock($id:ID!){restartStockWatch(keys:[$id]){id state failureCount retryAt approvedHash approvedFlowHash}}`
	call("publisher", restart, row{"id": id}, false)
	v := call("editor", restart, row{"id": id}, true)
	if !reflect.DeepEqual(v["restartStockWatch"], []any{row{"id": id, "state": "active", "failureCount": 0, "retryAt": nil, "approvedHash": w.action, "approvedFlowHash": w.flow}}) {
		t.Fatal(v)
	}
	call("editor", `mutation($id:ID!,$hash:String!){reviewStockFlow(keys:[$id],expectedFlowHash:$hash,decision:reject){id}}`, row{"id": id, "hash": w.flow}, true)
	if rules, err := w.Active(ctx, w.action, w.flow); err != nil || len(rules) != 0 {
		t.Fatal(err, rules)
	}
	if _, _, err := w.Take(ctx, time.Minute, w.resolve); err != sql.ErrNoRows {
		t.Fatal(err)
	}
	preview, err := w.Preview(ctx, "editor", watch.CleanupPolicy{MaxEventsPerWatch: 1})
	if err != nil {
		t.Fatal(err)
	}
	selected := preview.Candidates()
	if len(selected.TrimHistory) != 2 {
		t.Fatal(selected)
	}
	if err := preview.Apply(ctx, "editor", selected); err != nil {
		t.Fatal(err)
	}
	const history = `{stockEvents{revision deliveryStatus}}`
	if got := call("editor", history, nil, true); !reflect.DeepEqual(got, row{"stockEvents": []any{row{"revision": "3", "deliveryStatus": "failed"}}}) {
		t.Fatal(got)
	}
	if got := call("publisher", history, nil, true); !reflect.DeepEqual(got, row{"stockEvents": []any{}}) {
		t.Fatal(got)
	}
	if err := db.QueryRow("SELECT count(*) FROM app_notifications WHERE recipient='editor' AND subject='" + subject + "'").Scan(&n); err != nil || n != 2 {
		t.Fatal(err, n)
	}
}
