package admin

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// GraphJin serv/control_plane_graphql_test.go:2332. Only structured
// outcomes are observable, even when a candidate contains private names.
func checkConfigEvents(t *testing.T, source *Workspace) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	opts := source.options
	opts.Base.Refresh = 10 * time.Millisecond
	var denied atomic.Bool
	opts.Identify = func(context.Context) (string, error) {
		if denied.Load() {
			return "", nil
		}
		return "private_operator", nil
	}
	w, err := OpenWorkspace(ctx, source.store.db, source.store.d, opts)
	if err != nil {
		t.Fatal(err)
	}
	const selection = `{engineConfigEvents(module:"shop",first:2){operation revision changeCount errorCount}}`
	stream, err := w.live.Load().engine.Subscribe(ctx, "subscription"+selection, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	frame := func(want string) {
		t.Helper()
		select {
		case r := <-stream:
			if r == nil || len(r.Errors) != 0 {
				t.Fatal(r)
			}
			data, err := json.Marshal(r.Data)
			if err != nil || string(data) != `{"engineConfigEvents":`+want+`}` {
				t.Fatal(string(data), err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	frame("[]")
	if _, errs := query(t, w, `{previewEngineConfig(input:{module:"shop",document:{exclude:["private_table"]}}){added}}`); len(errs) != 1 {
		t.Fatal(errs)
	}
	const failure = `{"changeCount":0,"errorCount":1,"operation":"previewEngineConfig","revision":null}`
	frame("[" + failure + "]")
	mustQuery(t, w, `{previewEngineConfig(input:{module:"shop",document:{readOnly:true,exclude:["console_probes.secret"]}}){added}}`)
	const preview = `{"changeCount":2,"errorCount":0,"operation":"previewEngineConfig","revision":null}`
	frame("[" + preview + "," + failure + "]")
	got := mustQuery(t, w, selection)
	if raw, _ := json.Marshal(got); string(raw) != `{"engineConfigEvents":[`+preview+","+failure+`]}` {
		t.Fatal(string(raw))
	}
	if rows := mustQuery(t, source, selection)["engineConfigEvents"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	for _, q := range []string{`{engineConfigEvents(module:"shop",first:101){operation}}`, `{engineConfigEvents(module:"other"){operation}}`, `{engineConfigEvents(module:"shop"){document actor message}}`} {
		if _, errs := query(t, w, q); len(errs) == 0 {
			t.Fatal(q)
		}
	}
	denied.Store(true)
	if _, errs := query(t, w, selection); len(errs) != 1 || errs[0]["message"] != "configuration access denied" {
		t.Fatal(errs)
	}
	select {
	case r := <-stream:
		if r == nil || len(r.Errors) != 1 || r.Errors[0].Message != "configuration access denied" {
			t.Fatal(r)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestEventRetention(t *testing.T) {
	var events configEvents
	for i := range 125 {
		events.add(configEvent{ChangeCount: i})
	}
	rows := events.latest(100)
	if len(rows) != 100 {
		t.Fatal(len(rows))
	}
	for i, row := range rows {
		if row.ChangeCount != 124-i {
			t.Fatal(row)
		}
	}
}
