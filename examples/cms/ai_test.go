package main

import (
	"context"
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
