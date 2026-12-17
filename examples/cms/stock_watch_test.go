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
	pos, err := w.Load(ctx, rule.Owner, rule.ID, rule.Fence)
	if err != nil {
		t.Fatal(err)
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
	if err := db.QueryRow("SELECT delivery_status,(SELECT count(*) FROM app_notifications WHERE recipient='editor' AND subject='"+subject+"') FROM app_stock_events WHERE owner_ref='editor' AND revision=2 AND retry_at IS NULL").Scan(&status, &n); err != nil || status != "failed" || n != 1 {
		t.Fatal(err, status, n)
	}
	call("editor", `mutation($id:ID!,$hash:String!){reviewStockFlow(keys:[$id],expectedFlowHash:$hash,decision:reject){id}}`, row{"id": id, "hash": w.flow}, true)
	if rules, err := w.Active(ctx, w.action, w.flow); err != nil || len(rules) != 0 {
		t.Fatal(err, rules)
	}
	if _, _, err := w.Take(ctx, time.Minute, w.resolve); err != sql.ErrNoRows {
		t.Fatal(err)
	}
}
