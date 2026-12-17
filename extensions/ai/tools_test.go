package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/ai"
)

const input = `{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`

type obj = map[string]any

func delta(w http.ResponseWriter, finish string, parts ...obj) {
	d := obj{}
	if len(parts) > 0 {
		d["tool_calls"] = parts
	} else {
		d["content"] = "answer"
	}
	b, _ := json.Marshal(obj{"choices": []obj{{"delta": d, "finish_reason": finish}}})
	fmt.Fprintf(w, "data: %s\n\n", b)
}
func part(i int, id, name, args string) obj {
	return obj{"index": i, "id": id, "type": "function", "function": obj{"name": name, "arguments": args}}
}
func toolRequest(t *testing.T, serve http.HandlerFunc) ai.Request {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		serve(w, r)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return ai.Request{Endpoint: srv.URL, Model: "test", Prompt: "hello", Tokens: 256, Transport: srv.Client().Transport}
}
func TestToolCalls(t *testing.T) {
	var requests atomic.Int32
	req := toolRequest(t, func(w http.ResponseWriter, r *http.Request) {
		var data struct{ Tools, Messages []obj }
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
			return
		}
		if len(data.Tools) != 2 {
			t.Error(data.Tools)
			return
		}
		for i, name := range []string{"check", "read"} {
			var spec obj
			json.Unmarshal([]byte(input), &spec)
			spec["additionalProperties"] = false
			if !reflect.DeepEqual(data.Tools[i], obj{"type": "function", "function": obj{"name": name, "description": name, "parameters": spec}}) {
				t.Error(data.Tools)
			}
		}
		prompt := obj{"role": "user", "content": "hello"}
		switch requests.Add(1) {
		case 1:
			if !reflect.DeepEqual(data.Messages, []obj{prompt}) {
				t.Error(data.Messages)
			}
			delta(w, "", part(0, "a", "check", `{"n":`), part(1, "b", "read", `{"n":2}`), part(2, "c", "check", `{"n":3}`))
			delta(w, "tool_calls", obj{"index": 0, "function": obj{"arguments": "1}"}})
		case 2:
			calls := []any{part(0, "a", "check", `{"n":1}`), part(1, "b", "read", `{"n":2}`), part(2, "c", "check", `{"n":3}`)}
			for _, c := range calls {
				delete(c.(obj), "index")
			}
			want := []obj{prompt, {"role": "assistant", "content": "", "tool_calls": calls}}
			for i, output := range []string{"ok-a", "ok-b", "Tool call denied."} {
				want = append(want, obj{"role": "tool", "tool_call_id": string("abc"[i]), "content": output})
			}
			if !reflect.DeepEqual(data.Messages, want) {
				t.Error(data.Messages)
			}
			delta(w, "stop")
		default:
			t.Error("extra request")
		}
	})
	var trace []string
	req.Approve = func(ctx context.Context, c ai.Call) (bool, error) {
		trace = append(trace, "ask "+c.ID+c.Arguments)
		return c.ID == "a", nil
	}
	for _, name := range []string{"check", "read", "off"} {
		req.Tools = append(req.Tools, ai.Tool{Name: name, Description: name, InputSchema: input, Approval: map[string]string{"read": "always", "off": "disabled"}[name], Execute: func(ctx context.Context, c ai.Call) (string, error) {
			trace = append(trace, name+" "+c.ID+c.Arguments)
			return "ok-" + c.ID, nil
		}})
	}
	task, err := req.Prepare(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var stream string
	got, err := task.Run(ctx, func(s string) error { stream += s; return nil })
	if err != nil || got != "answer" || stream != got || requests.Load() != 2 || !reflect.DeepEqual(trace, []string{`ask a{"n":1}`, `check a{"n":1}`, `read b{"n":2}`, `ask c{"n":3}`}) {
		t.Fatal(err, trace, got, stream)
	}
}
func TestRejectToolBatch(t *testing.T) {
	const args = `{"n":1}`
	for _, tc := range []struct {
		name    string
		invalid obj
	}{
		{"unknown", part(1, "b", "other", args)}, {"disabled", part(1, "b", "off", args)}, {"duplicate", part(1, "a", "test", args)}, {"gap", part(2, "b", "test", args)}, {"replace", part(0, "b", "test", args)}, {"missing index", obj{"function": obj{"arguments": " "}}}, {"extra", part(1, "b", "test", `{"n":1,"extra":true}`)}, {"type", part(1, "b", "test", `{"n":false}`)}, {"duplicate key", part(1, "b", "test", `{"n":1,"n":2}`)}, {"large", part(1, "b", "test", args+strings.Repeat(" ", 60<<10))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := toolRequest(t, func(w http.ResponseWriter, r *http.Request) {
				delta(w, "tool_calls", part(0, "a", "test", args), tc.invalid)
			})
			req.Tools = []ai.Tool{{Name: "test", Description: "test", InputSchema: input, Approval: "always", Execute: func(context.Context, ai.Call) (string, error) { t.Fatal("executed partial batch"); return "", nil }}, {Name: "off", Approval: "disabled"}}
			task, err := req.Prepare(nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if got, err := task.Run(ctx, func(string) error { return nil }); got != "" || err == nil {
				t.Fatal(got, err)
			}
		})
	}
}

func TestToolLimits(t *testing.T) {
	for _, mode := range []string{"ask", "always", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			var steps atomic.Int32
			req := toolRequest(t, func(w http.ResponseWriter, r *http.Request) {
				i := steps.Add(1)
				delta(w, "tool_calls", part(0, fmt.Sprint(i), "check", `{"n":1}`))
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			executed := 0
			req.Tools = []ai.Tool{{Name: "check", Description: "check", InputSchema: input, Approval: mode, Execute: func(context.Context, ai.Call) (string, error) { executed++; return "ok", nil }}}
			if mode == "ask" {
				if _, err := req.Prepare(nil); err == nil {
					t.Fatal("missing approval handler")
				}
				req.Approve = func(context.Context, ai.Call) (bool, error) { cancel(); return true, nil }
			}
			task, err := req.Prepare(nil)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := task.Run(ctx, func(string) error { return nil }); got != "" || err == nil {
				t.Fatal(got, err)
			}
			want := 0
			if mode == "always" {
				want = 9
			}
			if executed != want || int(steps.Load()) != want+1 {
				t.Fatal(executed, steps.Load())
			}
		})
	}
}

func TestEmptyCompletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := new(ai.Completion).Run(ctx, func(string) error { return nil }); err == nil {
		t.Fatal("empty completion accepted")
	}
}

func TestContextPerStep(t *testing.T) {
	for _, mode := range []string{"refresh", "revoked", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			req := toolRequest(t, func(w http.ResponseWriter, r *http.Request) {
				var data struct{ Messages []obj }
				if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
					t.Error(err)
					return
				}
				step := calls.Add(1)
				if len(data.Messages) != int(step)*2+1 || data.Messages[0]["content"] != "prior" || data.Messages[1]["content"] != "reply" || data.Messages[2]["role"] != "user" || data.Messages[2]["content"] != fmt.Sprintf(`{"prompt":"hello","context":{"revision":%d}}`, step) {
					t.Error(data.Messages)
				}
				if step == 1 {
					delta(w, "tool_calls", part(0, "a", "lookup", `{"n":1}`))
				} else {
					delta(w, "stop")
				}
			})
			req.Tools = []ai.Tool{{Name: "lookup", Description: "lookup", InputSchema: input, Approval: "always", Execute: func(context.Context, ai.Call) (string, error) { return "ok", nil }}}
			reads := 0
			req.Context = func(context.Context) (any, error) {
				reads++
				if mode == "oversize" {
					return strings.Repeat("x", 60<<10), nil
				}
				if mode == "revoked" && reads == 2 {
					return nil, fmt.Errorf("revoked")
				}
				return obj{"revision": reads}, nil
			}
			task, err := req.Prepare([]ai.Message{{Role: "user", Content: "prior"}, {Role: "assistant", Content: "reply"}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			got, err := task.Run(ctx, func(string) error { return nil })
			if (err == nil) != (mode == "refresh") || got != map[string]string{"refresh": "answer"}[mode] || calls.Load() != map[string]int32{"refresh": 2, "revoked": 1}[mode] {
				t.Fatal(got, err, calls.Load())
			}
		})
	}
}
