package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	"gitee.com/ichaly/gql2sql/extensions/runs"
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
	store := runs.New(db, d, "__gql2sql_ai_runs", "__gql2sql_ai_events")
	owner := func(ctx context.Context) (string, error) {
		who, _ := ctx.Value(identity{}).(session)
		if !who.read || who.share != "" || who.id == "" {
			return "", unavailable
		}
		return who.id, nil
	}
	cfg.Extensions = append(cfg.Extensions, store.Events("watchRunEvents", owner), store.Review("decideWatch", "watchProposals", "watchRunEvents", owner))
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
	// GraphJin serv/approvals_test.go:323,579. Propose a fixed pause from
	// an actual event. Neither preview nor approval may pause the observer.
	if _, err := db.Exec("DELETE FROM app_restrictions WHERE id=928765"); err != nil {
		t.Fatal(err)
	}
	call("editor", flow, row{"id": id, "hash": w.flow, "decision": "approve"}, true)
	rules, err = w.Active(ctx, w.action, w.flow)
	if err != nil || len(rules) != 1 {
		t.Fatal(err, rules)
	}
	pos, err = w.Load(ctx, "editor", rules[0].ID, rules[0].Fence)
	if err != nil {
		t.Fatal(err)
	}
	user := session{id: "editor"}.context(ctx)
	result := api.Execute(user, stockSelection, "", nil)
	if _, ok, err := pos.Record(ctx, result, watch.Frame{}); err != nil || !ok {
		t.Fatal(err, ok, result.Errors)
	}
	item, _, err = w.Take(ctx, time.Minute, w.resolve)
	if err != nil || item.Revision != 4 {
		t.Fatal(err, item)
	}
	const pause = `mutation($id:ID!){pauseStockWatch(keys:[$id]){id state}}`
	const resume = `mutation($id:ID!){resumeStockWatch(keys:[$id]){id state}}`
	vars := row{"id": id}
	call("other", pause, vars, false)
	call("editor", resume, vars, false)
	expect := row{"pauseStockWatch": []any{row{"id": id, "state": "paused"}}}
	perform := func(tx *sql.Tx) error {
		res := api.ExecuteOn(user, tx, pause, "", vars)
		if len(res.Errors) > 0 || !reflect.DeepEqual(res.Data, expect) {
			return fmt.Errorf("pause: %v %v", res.Errors, res.Data)
		}
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = perform(tx)
	if end := tx.Rollback(); err != nil || end != nil {
		t.Fatal(err, end)
	}
	const pending = `{watchProposals{runId threadId body cursor origin{kind id eventId revision}}}`
	threads, err := store.Threads("__gql2sql_ai_threads", 3)
	if err != nil {
		t.Fatal(err)
	}
	first, err := threads.Start(ctx, "editor", "", "提醒状态", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer threads.Delete(ctx, "editor", first.ThreadID)
	if err := store.Work(ctx, first.RunID, time.Minute, func(context.Context, func(string) error) (string, error) { return "已启用", nil }); err != nil {
		t.Fatal(err)
	}
	run, err := threads.Propose(ctx, "editor", first.ThreadID, "pauseStockWatch", "paused", time.Minute, item.BindOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if got := call("other", pending, nil, true)["watchProposals"]; !reflect.DeepEqual(got, []any{}) {
		t.Fatal(got)
	}
	proposals := call("editor", pending, nil, true)["watchProposals"].([]any)
	if len(proposals) != 1 {
		t.Fatal(proposals)
	}
	q := proposals[0].(row)
	if q["runId"] != run || q["threadId"] != first.ThreadID || q["body"] != "paused" || !reflect.DeepEqual(q["origin"], row{"kind": "watch", "id": id, "eventId": item.ID, "revision": "4"}) {
		t.Fatal(q)
	}
	call("editor", `mutation($id:ID!,$cursor:String!){decideWatch(runId:$id,cursor:$cursor,allow:true){runId}}`, row{"id": run, "cursor": q["cursor"]}, true)
	check := func(state string) {
		t.Helper()
		var value string
		if err := db.QueryRow("SELECT state FROM app_stock_watches WHERE owner_ref='editor' AND revision=4 AND approved_hash=action_hash AND approved_flow_hash=flow_hash").Scan(&value); err != nil || value != state {
			t.Fatal(value, err)
		}
	}
	check("active")
	if err := threads.Continue(ctx, run, time.Minute, w.CheckOrigin(w.resolve), func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
		if p.Owner != "editor" || p.Label != "pauseStockWatch" || p.Origin.ID != id || p.Preview != "paused" {
			return "", unavailable
		}
		return "已批准并暂停一条补货提醒", perform(tx)
	}); err != nil {
		t.Fatal(err)
	}
	check("paused")
	// Rebuild after the transaction committed and before any model request.
	recovered, err := runs.New(db, d, "__gql2sql_ai_runs", "__gql2sql_ai_events").Threads("__gql2sql_ai_threads", 3)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := recovered.Followups(ctx, "", 10)
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			Messages []ai.Message
			Tools    json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Tools != nil || len(req.Messages) != 3 || req.Messages[0] != (ai.Message{Role: "user", Content: "提醒状态"}) || req.Messages[1] != (ai.Message{Role: "assistant", Content: "已启用"}) || req.Messages[2].Role != "user" {
			t.Error("unexpected history or tools")
			return
		}
		var input row
		if json.Unmarshal([]byte(req.Messages[2].Content), &input) != nil || !reflect.DeepEqual(input, row{"prompt": "已批准并暂停一条补货提醒", "context": row{"status": "executed", "watch": id, "event": item.ID}}) {
			t.Error(input)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"提醒已暂停。\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	generate := func(ctx context.Context, f runs.Followup) (string, error) {
		if f.Owner != "editor" || f.ProposalID != run || f.ThreadID != first.ThreadID || f.Origin == nil || *f.Origin != (runs.Origin{Kind: "watch", ID: item.WatchID, EventID: item.ID, Revision: 4}) {
			return "", unavailable
		}
		previous, err := recovered.Messages(ctx, db, f.Owner, f.ThreadID, 0, 20, true)
		if err != nil {
			return "", err
		}
		history := make([]ai.Message, len(previous))
		for i, m := range previous {
			history[i] = ai.Message{Role: m.Role, Content: m.Body}
		}
		req := ai.Request{Endpoint: srv.URL, Model: "test", Tokens: 256, Prompt: f.Summary, Transport: srv.Client().Transport, Context: func(ctx context.Context) (any, error) {
			res := api.Execute(session{id: f.Owner}.context(ctx), `{stockWatches{id state}}`, "", nil)
			if len(res.Errors) > 0 || !reflect.DeepEqual(res.Data, row{"stockWatches": []any{row{"id": id, "state": "paused"}}}) {
				return nil, unavailable
			}
			return row{"status": "executed", "watch": f.Origin.ID, "event": f.Origin.EventID}, nil
		}}
		task, err := req.Prepare(history)
		if err != nil {
			return "", err
		}
		answer, err := task.Run(ctx, func(string) error { return nil })
		return answer + "未提出其他变更。", err
	}
	notify := func(ctx context.Context, tx *sql.Tx, f runs.Followup, answer string) error {
		res := api.ExecuteOn(session{id: f.Owner}.context(ctx), tx, `mutation Notice($answer:String!,$request:ID!){sendNotification(requestId:$request,recipients:["editor"],subject:"审批跟进",message:$answer)}`, "", row{"request": f.RunID, "answer": answer})
		if len(res.Errors) != 0 || !reflect.DeepEqual(res.Data, row{"sendNotification": true}) {
			return fmt.Errorf("notice: %v", res.Errors)
		}
		return nil
	}
	defer db.Exec("DELETE FROM app_notifications WHERE recipient='editor' AND subject='审批跟进'")
	work, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := recovered.Follow(work, ids[0], time.Minute, generate, notify); err != nil {
		t.Fatal(err)
	}
	if err := threads.Follow(work, ids[0], time.Minute, generate, notify); !errors.Is(err, runs.ErrInactive) {
		t.Fatal(err)
	}
	const answer = "提醒已暂停。未提出其他变更。"
	messages, err := recovered.Messages(ctx, db, "editor", first.ThreadID, 0, 1, false)
	if err != nil || !reflect.DeepEqual(messages, []runs.Message{{Role: "user", Body: "已批准并暂停一条补货提醒", RunID: ids[0], Turn: 2, Status: "result"}, {Role: "assistant", Body: answer, RunID: ids[0], Turn: 2, Status: "result"}}) {
		t.Fatal(messages, err)
	}
	var message string
	if err := db.QueryRow("SELECT COUNT(*),MIN(message) FROM app_notifications WHERE tenant_id='A' AND recipient='editor' AND subject='审批跟进'").Scan(&n, &message); err != nil || n != 1 || message != answer || requests.Load() != 1 {
		t.Fatal(n, message, requests.Load(), err)
	}

	call("editor", pause, vars, false)
	call("other", resume, vars, false)
	if _, err := w.Load(ctx, "editor", item.WatchID, rules[0].Fence); err != watch.ErrStale {
		t.Fatal(err)
	}
	if got := call("editor", resume, vars, true); !reflect.DeepEqual(got, row{"resumeStockWatch": []any{row{"id": id, "state": "active"}}}) {
		t.Fatal(got)
	}
	check("active")
}
