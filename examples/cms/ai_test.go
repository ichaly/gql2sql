package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/ai"
)

func TestAIObject(t *testing.T) {
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	var calls atomic.Int32
	started := make(chan struct{})
	stopped := make(chan struct{})
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 2 {
			close(started)
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-time.After(6 * time.Second):
				t.Error("provider still running")
			}
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{\"n\":1}"},"finish_reason":"stop"}]}

data: [DONE]

`)
	}))
	defer provider.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := config(d, security{}, nil)
	cfg.Refresh = 20 * time.Millisecond
	build := func() *engine.Engine {
		api, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	disabled := build()
	schema, err := disabled.Introspect(ctx)
	if err != nil || strings.Contains(string(schema), "aiEvents") || strings.Contains(string(schema), "aiObject") || strings.Contains(string(schema), "AiRuns") {
		t.Fatal("unexpected generation schema", err)
	}
	g := generation{endpoint: provider.URL, model: "sample", transport: provider.Client().Transport}
	if err := g.register(ctx, &cfg, db, d); err != nil {
		t.Fatal(err)
	}
	api := build()
	type row = map[string]any
	call := func(user, doc string, vars row, pass bool) row {
		t.Helper()
		r := api.Execute(session{id: user}.context(ctx), doc, "", vars)
		if pass != (len(r.Errors) == 0) {
			t.Fatal(doc, r.Errors)
		}
		if !pass {
			return nil
		}
		return r.Data.(row)
	}
	const start = `mutation Generate($prompt:String!){aiObject(prompt:$prompt,outputSchema:{type:"object",properties:{n:{type:"integer"}},required:["n"],additionalProperties:false}){runId}}`
	const query = `query Events($id:ID!){aiEvents(runId:$id){kind body}}`
	const follow = `subscription Stream($id:ID!){aiEvents(runId:$id,follow:true,limit:1){kind body}}`
	const stop = `mutation Cancel($id:ID!){cancelAiRun(runId:$id){runId}}`
	vars := row{"prompt": "private"}
	call("", start, vars, false)
	call("editor", start, row{"prompt": ""}, false)
	run := func() row {
		id := call("editor", start, vars, true)["aiObject"].(row)["runId"]
		t.Cleanup(func() { db.Exec("DELETE FROM __gql2sql_ai_runs WHERE id="+d.Bind(1), id) })
		return row{"id": id}
	}
	check := func(v row, want []any) {
		t.Helper()
		stream, err := api.Subscribe(session{id: "editor"}.context(ctx), follow, "", v)
		if err != nil {
			t.Fatal(err)
		}
		var got []any
		for r := range stream {
			if len(r.Errors) > 0 {
				t.Fatal(r.Errors)
			}
			page := r.Data.(row)["aiEvents"].([]any)
			if len(page) != 1 {
				t.Fatal(page)
			}
			got = append(got, page[0])
		}
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(call("editor", query, v, true)["aiEvents"], want) {
			t.Fatal(got, want)
		}
		if !reflect.DeepEqual(call("publisher", query, v, true)["aiEvents"], []any{}) {
			t.Fatal("foreign events")
		}
	}
	v := run()
	first := row{"kind": "run", "body": "sample"}
	check(v, []any{first, row{"kind": "action", "body": `{"n":1}`}, row{"kind": "result", "body": `{"n":1}`}})
	v = run()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	call("editor", start, vars, false)
	call("publisher", stop, v, false)
	if call("editor", stop, v, true)["cancelAiRun"].(row)["runId"] != v["id"] {
		t.Fatal("cancel id")
	}
	check(v, []any{first, row{"kind": "cancelled", "body": ""}})
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM __gql2sql_ai_events WHERE run_id="+d.Bind(1)+" AND body<>'private'", v["id"]).Scan(&n); err != nil || n != 2 || calls.Load() != 2 {
		t.Fatal(n, calls.Load(), err)
	}
}

func TestAIChat(t *testing.T) {
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	type row = map[string]any
	history := make(chan []row, 3)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []row `json:"messages"`
			Format   any   `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Format != nil {
			t.Error("invalid chat request")
			return
		}
		history <- input.Messages
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cfg := config(d, security{}, nil)
	cfg.Refresh = 10 * time.Millisecond
	g := generation{endpoint: srv.URL, model: "test", transport: srv.Client().Transport}
	if err := g.register(ctx, &cfg, db, d); err != nil {
		t.Fatal(err)
	}
	build := func() *engine.Engine {
		e, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	a, b := build(), build()
	call := func(e *engine.Engine, user, doc string, vars row, pass bool) row {
		t.Helper()
		res := e.Execute(session{id: user}.context(ctx), doc, "", vars)
		if (len(res.Errors) == 0) != pass {
			t.Fatal(doc, res.Errors)
		}
		if !pass {
			return nil
		}
		return res.Data.(row)
	}
	const start = `mutation Send($prompt:String!,$id:ID){aiChat(prompt:$prompt,threadId:$id){threadId runId}}`
	const messages = `query Messages($id:ID!){aiMessages(threadId:$id){role turn status body runId}}`
	const list = `{aiThreads{id title activeRunId turns}}`
	const remove = `mutation Delete($id:ID!){deleteAiThread(threadId:$id){threadId}}`
	call(a, "editor", `mutation{aiChat(prompt:"first",messages:[{role:"assistant",content:"spoof"}]){runId}}`, nil, false)
	call(a, "", start, row{"prompt": "first"}, false)
	var expected, request []any
	var id string
	var runs [2]string
	for i, prompt := range []string{"first", "second"} {
		vars := row{"prompt": prompt}
		if i != 0 {
			vars["id"] = id
		}
		turn := call(a, "editor", start, vars, true)["aiChat"].(row)
		if i == 0 {
			id = turn["threadId"].(string)
		}
		runs[i] = turn["runId"].(string)
		if id == "" || turn["threadId"] != id || runs[i] == "" {
			t.Fatal(turn)
		}
		stream, err := b.Subscribe(session{id: "editor"}.context(ctx), `subscription Chat($id:ID!){aiEvents(follow:true,runId:$id){kind body}}`, "", row{"id": turn["runId"]})
		if err != nil {
			t.Fatal(err)
		}
		var events []any
		for res := range stream {
			if len(res.Errors) > 0 {
				t.Fatal(res.Errors)
			}
			events = append(events, res.Data.(row)["aiEvents"].([]any)...)
		}
		if !reflect.DeepEqual(events, []any{row{"kind": "run", "body": prompt}, row{"kind": "action", "body": "reply"}, row{"kind": "result", "body": "reply"}}) {
			t.Fatal(events)
		}
		request = append(request, row{"role": "user", "content": prompt})
		select {
		case got := <-history:
			raw, _ := json.Marshal(got)
			want, _ := json.Marshal(request)
			if string(raw) != string(want) {
				t.Fatal(string(raw), string(want))
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		request = append(request, row{"role": "assistant", "content": "reply"})
		expected = append(expected, row{"role": "user", "turn": i + 1, "body": prompt, "status": "result", "runId": turn["runId"]}, row{"role": "assistant", "turn": i + 1, "body": "reply", "status": "result", "runId": turn["runId"]})
		a, b = b, a
	}
	vars := row{"id": id}
	if got := call(a, "editor", messages, vars, true)["aiMessages"]; !reflect.DeepEqual(got, expected) {
		t.Fatalf("%#v %#v", got, expected)
	}
	if got := call(a, "editor", list, nil, true)["aiThreads"]; !reflect.DeepEqual(got, []any{row{"id": id, "title": "first", "turns": 2, "activeRunId": ""}}) {
		t.Fatal(got)
	}
	if got := call(b, "publisher", messages, vars, true)["aiMessages"]; !reflect.DeepEqual(got, []any{}) {
		t.Fatal(got)
	}
	rows, err := db.QueryContext(ctx, "SELECT r.id,e.kind,e.body FROM __gql2sql_ai_events e JOIN __gql2sql_ai_runs r ON r.id=e.run_id WHERE r.thread_id="+d.Bind(1)+" ORDER BY r.turn_no,e.revision", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var persisted [][3]string
	for rows.Next() {
		var item [3]string
		if err := rows.Scan(&item[0], &item[1], &item[2]); err != nil {
			t.Fatal(err)
		}
		persisted = append(persisted, item)
	}
	if rows.Err() != nil || !reflect.DeepEqual(persisted, [][3]string{
		{runs[0], "run", "first"}, {runs[0], "action", "reply"}, {runs[0], "result", "reply"},
		{runs[1], "run", "second"}, {runs[1], "action", "reply"}, {runs[1], "result", "reply"},
	}) {
		t.Fatal(rows.Err(), persisted)
	}
	call(b, "publisher", remove, vars, false)
	if got := call(a, "editor", remove, vars, true)["deleteAiThread"].(row)["threadId"]; got != id {
		t.Fatal(got)
	}
	if got := call(b, "editor", messages, vars, true)["aiMessages"]; !reflect.DeepEqual(got, []any{}) || len(history) != 0 {
		t.Fatal(got)
	}
	in := " IN (" + d.Bind(1) + "," + d.Bind(2) + ")"
	for scope, args := range map[string][]any{
		"events WHERE run_id" + in:      {runs[0], runs[1]},
		"runs WHERE id" + in:            {runs[0], runs[1]},
		"threads WHERE id=" + d.Bind(1): {id},
	} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM __gql2sql_ai_"+scope, args...).Scan(&n); err != nil || n != 0 {
			t.Fatal(scope, err, n)
		}
	}
}

func TestAITool(t *testing.T) {
	const approvedStock = `{"products":[{"id":"1","stock":37}]}`
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cfg := config(d, security{}, nil)
	cfg.Refresh = 10 * time.Millisecond
	cfg.CursorKey = make([]byte, 64)
	rand.Read(cfg.CursorKey)
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data struct{ Messages []map[string]any }
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"one","type":"function","function":{"name":"productStock","arguments":"{\"id\":\"1\"}"}}]},"finish_reason":"tool_calls"}]}

`)
		case 2:
			if len(data.Messages) != 3 || data.Messages[2]["tool_call_id"] != "one" || data.Messages[2]["content"] != approvedStock {
				t.Error(data.Messages)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"37"},"finish_reason":"stop"}]}

`)
		default:
			t.Error("extra request")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	g := generation{endpoint: srv.URL, model: "test", transport: srv.Client().Transport}
	if err := g.register(ctx, &cfg, db, d); err != nil {
		t.Fatal(err)
	}
	build := func() *engine.Engine {
		e, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	g.api = build()
	peer := build()
	type row = map[string]any
	actor := session{id: "editor"}
	user := actor.context(ctx)
	res := g.api.Execute(user, `mutation{aiChat(prompt:"stock",stockTool:ask){threadId runId}}`, "", nil)
	if len(res.Errors) != 0 {
		t.Fatal(res.Errors)
	}
	turn := res.Data.(row)["aiChat"].(row)
	defer db.Exec("DELETE FROM __gql2sql_ai_threads WHERE id="+d.Bind(1), turn["threadId"])
	vars := row{"run": turn["runId"]}
	stream, err := peer.Subscribe(user, `subscription Review($run:ID!){aiEvents(runId:$run,limit:1,follow:true){kind body cursor}}`, "", vars)
	if err != nil {
		t.Fatal(err)
	}
	const review = `mutation Decide($run:ID!,$cursor:String!){reviewAiTool(runId:$run,cursor:$cursor,allow:true){runId}}`
	var events [][2]string
	for r := range stream {
		if len(r.Errors) != 0 {
			t.Fatal(r.Errors)
		}
		page := r.Data.(row)["aiEvents"].([]any)
		if len(page) != 1 {
			t.Fatal(page)
		}
		e := page[0].(row)
		events = append(events, [2]string{e["kind"].(string), e["body"].(string)})
		if e["kind"] == "asking" {
			const pending = `{aiPendingTools{runId body cursor}}`
			get := func(ctx context.Context) []any {
				result := peer.Execute(ctx, pending, "", nil)
				if len(result.Errors) != 0 {
					t.Fatal(result.Errors)
				}
				return result.Data.(row)["aiPendingTools"].([]any)
			}
			items := get(user)
			if len(items) != 1 || len(get(session{id: "publisher"}.context(ctx))) != 0 {
				t.Fatal(items)
			}
			item := items[0].(row)
			if item["runId"] != turn["runId"] || item["body"] != e["body"] {
				t.Fatal(item)
			}
			v := row{"run": turn["runId"], "cursor": e["cursor"]}
			if len(peer.Execute(session{id: "publisher"}.context(ctx), review, "", v).Errors) == 0 {
				t.Fatal("foreign approval")
			}
			// The model must see the value at approval, not the original stock.
			const stock = "SELECT stock FROM app_products WHERE tenant_id='A' AND id=1"
			var n int
			if err := db.QueryRowContext(ctx, stock).Scan(&n); err != nil || n != 42 {
				t.Fatal(n, err)
			}
			defer db.Exec("UPDATE app_products SET stock=42 WHERE tenant_id='A' AND id=1")
			change := peer.Execute(user, `mutation{products(id:1,update:{stock:37}){id stock}}`, "", nil)
			if got, err := json.Marshal(change.Data); err != nil || len(change.Errors) != 0 || string(got) != approvedStock {
				t.Fatal(change.Errors, err, string(got))
			}
			if err := db.QueryRowContext(ctx, stock).Scan(&n); err != nil || n != 37 {
				t.Fatal(n, err)
			}
			v["cursor"] = item["cursor"]
			if result := g.api.Execute(user, review, "", v); len(result.Errors) != 0 || result.Data.(row)["reviewAiTool"].(row)["runId"] != turn["runId"] {
				t.Fatal(result)
			}
			v["cursor"] = e["cursor"]
			if len(get(user)) != 0 || len(peer.Execute(user, review, "", v).Errors) == 0 {
				t.Fatal("repeated decision")
			}
		}
	}
	if !reflect.DeepEqual(events, [][2]string{{"run", "stock"}, {"asking", `{"id":"1"}`}, {"approved", ""}, {"action", "37"}, {"result", "37"}}) || calls.Load() != 2 {
		t.Fatal(events, calls.Load())
	}
	for _, tc := range []struct{ owner, id, want string }{
		{"A", "3", `{"products":[]}`}, {"B", "1", ""},
	} {
		tool := g.stockTool(actor, digest(tc.owner+"\x00editor"), "always")
		got, err := tool.Execute(ctx, ai.Call{Arguments: fmt.Sprintf(`{"id":"%s"}`, tc.id)})
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatal(got, err)
		}
	}

	tool := g.stockTool(actor, digest("A\x00editor"), "always")
	if _, err := db.ExecContext(ctx, "INSERT INTO app_restrictions(id,tenant_id,role,collection,operation,field_name) VALUES(928770,'A','editor','products','access','stock')"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_restrictions WHERE id=928770")
	if got, err := tool.Execute(ctx, ai.Call{Arguments: `{"id":"1"}`}); err == nil || got != "" {
		t.Fatal("revoked field", got, err)
	}
}

func TestAIContext(t *testing.T) {
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	type row = map[string]any
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data struct{ Messages []row }
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
			return
		}
		switch calls.Add(1) {
		case 1:
			var got row
			if len(data.Messages) != 1 || data.Messages[0]["role"] != "user" || json.Unmarshal([]byte(data.Messages[0]["content"].(string)), &got) != nil {
				t.Error(data.Messages)
				return
			}
			want := row{"prompt": "compare", "context": row{"page": row{"collection": "products", "item": "1", "module": "content", "path": "/products/1"}, "attachments": []any{
				row{"prompt": "short"}, row{"collection": "products", "id": "1", "snapshot": row{"id": "1", "stock": float64(42)}}, row{"collection": "products", "id": "2", "element": "card", "fields": []any{"name"}, "snapshot": row{"id": "2", "name": "帆布旅行袋"}},
			}}}
			if !reflect.DeepEqual(got, want) {
				t.Error(got)
			}
		case 2:
			if !reflect.DeepEqual(data.Messages, []row{{"role": "user", "content": "compare"}, {"role": "assistant", "content": "ok"}, {"role": "user", "content": "again"}}) {
				t.Error(data.Messages)
			}
		default:
			t.Error("unexpected model request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := config(d, security{}, nil)
	cfg.Refresh = time.Millisecond * 10
	g := generation{endpoint: srv.URL, model: "test", transport: srv.Client().Transport}
	if err := g.register(ctx, &cfg, db, d); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.api = api
	user := session{id: "editor"}.context(ctx)
	const chat = `mutation Attach($text:String!,$thread:ID,$context:AiContext){aiChat(prompt:$text,threadId:$thread,context:$context){threadId runId}}`
	for _, bad := range []string{`{attachments:[{products:{id:1,fields:[tenant]}}]}`, `{attachments:[{prompt:"x",tags:{id:1,fields:[name]}}]}`, `{attachments:[{prompt:"x",snapshot:{}}]}`, `{attachments:[{prompt:" "}]}`} {
		if len(api.Execute(user, `mutation{aiChat(prompt:"bad",context:`+bad+`){runId}}`, "", nil).Errors) == 0 {
			t.Fatal(bad)
		}
	}
	if result := api.Execute(user, `{aiThreads{id}}`, "", nil); len(result.Errors) > 0 || !reflect.DeepEqual(result.Data.(row)["aiThreads"], []any{}) {
		t.Fatal(result)
	}
	vars := row{"text": "compare", "context": row{"page": row{"collection": "products", "item": "1"}, "attachments": []any{
		row{"prompt": "short"}, row{"products": row{"id": "1", "fields": []any{"stock"}}}, row{"products": row{"id": "2", "fields": []any{"name"}, "element": "card"}},
	}}}
	for i, want := range []string{"result", "result", "failed"} {
		result := api.Execute(user, chat, "", vars)
		if len(result.Errors) != 0 {
			t.Fatal(result.Errors)
		}
		turn := result.Data.(row)["aiChat"].(row)
		if i == 0 {
			defer db.Exec("DELETE FROM __gql2sql_ai_threads WHERE id="+d.Bind(1), turn["threadId"])
		}
		stream, err := api.Subscribe(user, `subscription Wait($id:ID!){aiEvents(runId:$id,follow:true){kind body}}`, "", row{"id": turn["runId"]})
		if err != nil {
			t.Fatal(err)
		}
		var events []any
		for res := range stream {
			if len(res.Errors) != 0 {
				t.Fatal(res.Errors)
			}
			events = append(events, res.Data.(row)["aiEvents"].([]any)...)
		}
		expected := []any{row{"kind": "run", "body": vars["text"]}}
		if want == "result" {
			expected = append(expected, row{"kind": "action", "body": "ok"}, row{"kind": "result", "body": "ok"})
		} else {
			expected = append(expected, row{"kind": "failed", "body": ""})
		}
		if !reflect.DeepEqual(events, expected) {
			t.Fatal(events)
		}
		vars = row{"thread": turn["threadId"], "text": "again"}
		if i == 1 {
			vars["context"] = row{"attachments": []any{row{"products": row{"id": "3", "fields": []any{"stock"}}}}}
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
