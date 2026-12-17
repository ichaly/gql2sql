package watch_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/watch"
)

// GraphJin serv/watch_flow_test.go:36-174.
func TestTriageContract(t *testing.T) {
	var calls atomic.Int32
	reply := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			return
		}
		select {
		case data := <-reply:
			fmt.Fprint(w, data)
		default:
			t.Error("unexpected dispatch")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	transport := server.Client().Transport
	cfg := watch.TriageConfig{Endpoint: server.URL, Model: "sample", Instruction: "Check changes", Window: time.Minute}
	allow := func(ctx context.Context) error { return ctx.Err() }
	newFlow := func(c watch.TriageConfig) *watch.Triage {
		t.Helper()
		f, err := watch.NewTriage(c, transport, allow)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	for _, bad := range []string{"", "http://example.invalid", "https://example.invalid?from=host", "https://example.invalid/#section"} {
		c := cfg
		c.Endpoint = bad
		if _, err := watch.NewTriage(c, transport, allow); err == nil {
			t.Fatal(bad)
		}
	}
	f := newFlow(cfg)
	if len(f.Hash()) != 64 || f.Hash() != newFlow(cfg).Hash() {
		t.Fatal("unstable review")
	}
	for _, change := range []func(*watch.TriageConfig){
		func(c *watch.TriageConfig) { c.Instruction += "!" },
		func(c *watch.TriageConfig) { c.Window *= 2 },
		func(c *watch.TriageConfig) { c.Model += "2" },
		func(c *watch.TriageConfig) { c.ServiceTier = "standard" },
		func(c *watch.TriageConfig) { c.Endpoint += "/v2" },
	} {
		c := cfg
		change(&c)
		if f.Hash() == newFlow(c).Hash() {
			t.Fatal(c)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sample := map[string]any{"count": 1}
	check := func(f *watch.Triage, hash string) {
		t.Helper()
		frame, err := f.Run(ctx, hash, sample)
		if err == nil || frame != (watch.Frame{Outcome: watch.FlowFailed}) || frame.Verdict() != "" {
			t.Fatal(frame, err)
		}
	}
	check(f, "old")
	if failed, err := f.Run(context.Background(), f.Hash(), sample); err == nil || failed.Outcome != watch.FlowFailed {
		t.Fatal(failed, err)
	}
	redirect := cfg
	redirect.Endpoint += "/redirect"
	flow := newFlow(redirect)
	check(flow, flow.Hash())
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	const valid = `{"verdict":"notify","severity":"warn","summary":"ok"}`
	const format = `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`
	for _, bad := range []string{
		`{}`, strings.Replace(valid, "notify", "unknown", 1), strings.Replace(valid, "warn", "warning", 1),
		strings.Replace(valid, "ok", strings.Repeat("界", 281), 1),
		strings.Replace(valid, `"warn"`, `"warn","severity":"info"`, 1),
		strings.Replace(valid, `"ok"`, `"ok","extra":true`, 1), valid + valid,
	} {
		reply <- fmt.Sprintf(format, bad)
		check(f, f.Hash())
	}
	good := fmt.Sprintf(format, valid)
	for _, bad := range []string{good + strings.Repeat(" ", 65536), good + good, strings.Replace(good, "stop", "length", 1), strings.Replace(good, `"message":{`, `"message":{"refusal":"no",`, 1)} {
		reply <- bad
		check(f, f.Hash())
	}
	for _, v := range []string{"notify", "digest", "discard"} {
		reply <- fmt.Sprintf(format, strings.Replace(valid, "notify", v, 1))
		frame, err := f.Run(ctx, f.Hash(), sample)
		if err != nil || frame.Verdict() != v || v == "digest" && frame.Window != time.Minute || v == "discard" && frame != (watch.Frame{Outcome: watch.Suppressed}) {
			t.Fatal(frame, err)
		}
	}
}

type blockedTransport struct{ calls atomic.Int32 }

func (my *blockedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	my.calls.Add(1)
	return nil, io.ErrUnexpectedEOF
}

func TestTriageCancel(t *testing.T) {
	transport := new(blockedTransport)
	wait := make(chan struct{})
	flow, err := watch.NewTriage(watch.TriageConfig{Endpoint: "https://example.invalid", Model: "test", Window: time.Minute, Instruction: "review"}, transport, func(ctx context.Context) error {
		close(wait)
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := flow.Run(ctx, flow.Hash(), map[string]any{}); done <- err }()
	select {
	case <-wait:
		cancel()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; !errors.Is(err, context.Canceled) || transport.calls.Load() != 0 {
		t.Fatal(err, transport.calls.Load())
	}
}
