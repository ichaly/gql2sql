package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/gateway"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (my roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return my(r) }

func TestServiceFailure(t *testing.T) {
	f := setup(t, true)
	transport := f.config.Transport
	started := make(chan struct{})
	f.config.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.Context().Value(subject{}) {
		case "offline":
			return nil, errors.New("CRM unavailable")
		case "cancel":
			close(started)
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(3 * time.Second):
				return nil, errors.New("lost cancellation")
			}
		}
		return transport.RoundTrip(r)
	})
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	const doc = `{orders{customer{name}}}`
	for _, q := range []string{doc, `{orders{id} customers{name}}`} {
		got := request(t, h, "offline", q, nil)
		if !strings.Contains(got, `"code":"SERVICE_UNAVAILABLE"`) || !strings.Contains(got, `"message":"downstream service unavailable"`) || strings.Contains(got, "https://") || strings.Contains(got, "Alice") || !strings.Contains(got, `"orders":`) {
			t.Fatal(got)
		}
	}
	if _, err := f.db["Order"].Exec("INSERT INTO orders VALUES(5,NULL,'a')"); err != nil {
		t.Fatal(err)
	}
	got := request(t, h, "offline", `{items:orders(orderBy:{id:asc}){id buyer:customer{name} other:customer(where:{name:{eq:"Alice"}}){id}}}`, nil)
	var response struct {
		Data   struct{ Items []map[string]any }
		Errors []struct {
			Path       []any
			Extensions map[string]any
		}
	}
	if json.Unmarshal([]byte(got), &response) != nil || len(response.Data.Items) != 4 || len(response.Errors) != 6 {
		t.Fatal(got)
	}
	paths := map[string]bool{}
	for _, e := range response.Errors {
		if e.Extensions["code"] != "SERVICE_UNAVAILABLE" {
			t.Fatal(got)
		}
		paths[fmt.Sprint(e.Path)] = true
	}
	for i, row := range response.Data.Items {
		if len(row) != 3 || row["id"] != []string{"1", "2", "3", "5"}[i] {
			t.Fatal(got)
		}
		for _, alias := range []string{"buyer", "other"} {
			if row[alias] != nil || paths[fmt.Sprintf("[items %d %s]", i, alias)] != (i < 3) {
				t.Fatal(got)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan string, 1)
	go func() {
		done <- request(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(context.WithValue(ctx, subject{}, "cancel")))
		}), "cancel", doc, nil)
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("target request did not start")
	}
	select {
	case got := <-done:
		if !strings.Contains(got, `"code":"REQUEST_CANCELED"`) || strings.Contains(got, "https://") {
			t.Fatal(got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request not canceled")
	}
	if got := request(t, h, "staff", doc, nil); strings.Contains(got, "errors") || strings.Count(got, "Alice") != 2 {
		t.Fatal(got)
	}
}

func TestNestedServiceFailure(t *testing.T) {
	f := setup(t, true)
	f.config.Services[0] = gateway.Service{Name: "orders", URL: f.remoteOrders}
	transport := f.config.Transport
	f.config.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Context().Value(subject{}) == "staff" && r.URL.String() == f.remoteOrders && f.httpCalls.Load() > 0 {
			return nil, errors.New("purchase unavailable")
		}
		return transport.RoundTrip(r)
	})
	// The non-null list bubbles up to buyer. Both original paths must
	// identify the failing field even when buyers share a single object.
	for _, suffix := range []string{"", "[]"} {
		f.httpCalls.Store(0)
		f.config.Relations["crm.Customers.purchase"] = "orders.Orders.id" + suffix
		h, err := gateway.Compose(t.Context(), f.config)
		if err != nil {
			t.Fatal(err)
		}
		got := request(t, h, "staff", `{sales:orders(orderBy:{id:asc}){id buyer:customer{name prior:purchase{id}}}}`, nil)
		if strings.Count(got, `"code":"SERVICE_UNAVAILABLE"`) != 2 || strings.Contains(got, "joinKey") {
			t.Fatal(got)
		}
		if suffix == "" {
			if strings.Count(got, `"prior":null`) != 2 || strings.Count(got, `"name":"Alice"`) != 2 {
				t.Fatal(got)
			}
		} else if !strings.Contains(got, `"sales":[{"buyer":null,"id":"1"},{"buyer":null,"id":"2"},{"buyer":null,"id":"3"}]`) {
			t.Fatal(got)
		}
		for i := range 2 {
			if !strings.Contains(got, fmt.Sprintf(`"path":["sales",%d,"buyer","prior"]`, i)) {
				t.Fatal(got)
			}
		}
	}
}

func TestDownstreamTimeout(t *testing.T) {
	f := setup(t, true)
	f.config.Relations["crm.Customers.purchase"] = "orders.Orders.id"
	tr := f.config.Transport.(*http.Transport)
	tr.ResponseHeaderTimeout = 250 * time.Millisecond
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), subject{}, "slow")))
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 3 * time.Second
	for _, tc := range []struct{ query, data, path string }{
		{`query($skip:Boolean! = true){healthy:orders(id:1){id} slow:customers{name} hidden:customers @skip(if:$skip){id}}`, `{"healthy":[{"id":"1"}],"slow":null}`, `["slow"]`},
		{`{healthy:orders(id:1){id} slow:customers{purchase{id}}}`, `{"healthy":[{"id":"1"}],"slow":null}`, `["slow"]`},
		{`{healthy:orders(id:1){id slow:customer{name}}}`, `{"healthy":[{"id":"1","slow":null}]}`, `["healthy",0,"slow"]`},
	} {
		body, _ := json.Marshal(map[string]string{"query": tc.query})
		resp, err := client.Post(server.URL, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Data   json.RawMessage
			Errors []struct {
				Message    string
				Path       json.RawMessage
				Extensions map[string]any
			}
		}
		err = json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || string(got.Data) != tc.data || len(got.Errors) != 1 || string(got.Errors[0].Path) != tc.path || got.Errors[0].Extensions["code"] != "SERVICE_TIMEOUT" || got.Errors[0].Message != "downstream service timed out" {
			b, _ := json.Marshal(got)
			t.Errorf("%s %s %v", resp.Status, b, err)
		}
	}
}
