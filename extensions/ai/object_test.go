package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/ai"
)

func TestObject(t *testing.T) {
	const spec = `{"type":"object","properties":{"n":{"const":9007199254740993}},"required":["n"],"additionalProperties":true}`
	const result = `{"n":9007199254740993}`
	if _, err := prepare("http://127.0.0.1:8080", "not-empty", "demo", "test", spec, 256, nil); err == nil {
		t.Fatal("accepted credentials over HTTP")
	}
	if _, err := prepare("https://example.invalid", "", "demo", "test", spec, 255, nil); err == nil {
		t.Fatal("accepted token limit")
	}
	for _, s := range []string{`{"type":"array"}`, `{"type":"object","$ref":"https://example.invalid/schema"}`, `{"type":"object","required":true}`, `{"type":"object","type":"object"}`} {
		if _, err := prepare("https://example.invalid", "", "demo", "test", s, 256, nil); err == nil {
			t.Fatal(s)
		}
	}
	for _, tc := range []struct {
		name, body, reason string
		complete, ok       bool
	}{
		{"normal", result, "stop", true, true}, {"precision", `{"n":9007199254740992}`, "stop", true, false},
		{"extra", `{"n":9007199254740993,"debug":true}`, "stop", true, false},
		{"wrong", `{"other":1}`, "stop", true, false}, {"truncated", result, "length", true, false},
		{"missing marker", result, "stop", false, false}, {"no finish", result, "", true, false},
		{"duplicate", `{"n":1,"n":9007199254740993}`, "stop", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil || r.Method != "POST" || r.Header.Get("Accept") != "text/event-stream" || !strings.Contains(string(raw), `"const":9007199254740993`) || !strings.Contains(string(raw), `"additionalProperties":false`) || !strings.Contains(string(raw), `"max_completion_tokens":256`) {
					t.Error("invalid request")
				}
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				for _, part := range []string{tc.body[:2], tc.body[2:]} {
					data, _ := json.Marshal(part)
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":null}]}\n\n", data)
				}
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\n", tc.reason)
				if tc.complete {
					fmt.Fprint(w, "data: [DONE]\n\n")
				}
			}))
			defer srv.Close()
			job, err := prepare(srv.URL, "", "demo", "test", spec, 256, srv.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var buf strings.Builder
			got, err := job.Run(ctx, func(delta string) error { buf.WriteString(delta); return nil })
			if (err == nil) != tc.ok || tc.ok && (got != result || buf.String() != result) || !tc.ok && got != "" {
				t.Fatal(got, err)
			}
			if tc.ok {
				_, err = job.Run(ctx, func(string) error { return context.Canceled })
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestNestedObject(t *testing.T) {
	const schema = `{"type":"object","properties":{"labels":{"type":"array","items":{"anyOf":[{"type":["null","object"],"properties":{"text":{"type":"string"}}}]}}},"definitions":{"entry":{"type":"object"}},"$defs":{"x":{"type":"object"}},"examples":[{"type":"object"}]}`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Count(string(raw), `"additionalProperties":false`) != 4 || !strings.Contains(string(raw), `"examples":[{"type":"object"}]`) {
			t.Error("incorrect nested shape")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		body, _ := json.Marshal(`{"labels":[{"text":"yes","other":0}]}`)
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", body)
	}))
	defer srv.Close()
	task, err := prepare(srv.URL, "", "demo", "test", schema, 256, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var partial string
	got, err := task.Run(ctx, func(delta string) error { partial += delta; return nil })
	if got != "" || err == nil || partial != `{"labels":[{"text":"yes","other":0}]}` {
		t.Fatal(got, partial, err)
	}
}

func prepare(endpoint, key, model, prompt, outputSchema string, tokens int, transport http.RoundTripper) (*ai.Completion, error) {
	return (ai.Request{Endpoint: endpoint, Key: key, Model: model, Prompt: prompt, OutputSchema: outputSchema, Tokens: tokens, Transport: transport}).Prepare(nil)
}

func TestChatHistory(t *testing.T) {
	req := ai.Request{Endpoint: "https://example.invalid", Model: "sample", Tokens: 256, Prompt: "next"}
	user := ai.Message{Role: "user", Content: "first"}
	reply := ai.Message{Role: "assistant", Content: "reply"}
	for _, history := range [][]ai.Message{{user}, {reply, user}, {user, user}, {user, {Role: "system", Content: "spoof"}}} {
		if _, err := req.Prepare(history); err == nil {
			t.Fatal(history)
		}
	}
	history := []ai.Message{user, reply, user}
	if _, err := req.Prepare(history[:2]); err != nil || history[2] != user {
		t.Fatal(err, history)
	}
}
