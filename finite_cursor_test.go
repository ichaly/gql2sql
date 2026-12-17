package gql2sql_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

// A finite source has a durable end, unlike an idle append-only table.
func TestFiniteCursor(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE data_rows(id INTEGER PRIMARY KEY)")
	var calls, allowed atomic.Int32
	allowed.Store(4)
	events := []any{"run", "action", "action", "result"}
	read := func(p gql.ResolveParams, _ engine.Runner) (engine.CursorPage, error) {
		n := calls.Add(1)
		if p.Args["after"] == "stuck" {
			return engine.CursorPage{Rows: events[:1], Cursor: "stuck"}, nil
		}
		if n > allowed.Load() {
			return engine.CursorPage{}, errors.New("denied")
		}
		start := 0
		if after, ok := p.Args["after"].(string); ok {
			var err error
			start, err = strconv.Atoi(after)
			if err != nil || start < 0 || start > len(events) {
				return engine.CursorPage{}, errors.New("bad position")
			}
		}
		end := min(start+p.Args["limit"].(int), len(events))
		return engine.CursorPage{Rows: events[start:end], Cursor: strconv.Itoa(end), Done: end == len(events)}, nil
	}
	register := func(s *engine.Schema) error {
		return s.CursorQuery("events", gql.Field{Type: gql.NewList(gql.String), Args: gql.FieldConfigArgument{
			"after": {Type: gql.String}, "limit": {Type: gql.Int, DefaultValue: 1},
		}}, read)
	}
	e := setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: policy, Refresh: 10 * time.Millisecond, Extensions: []engine.Extension{register}})
	srv := httptest.NewServer(e)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{"query":"subscription{events(follow:true)}"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	var want strings.Builder
	for _, v := range events {
		want.WriteString("event: next\ndata: {\"data\":{\"events\":[\"" + v.(string) + "\"]}}\n\n")
	}
	want.WriteString("event: complete\ndata: {}\n\n")
	if err != nil || resp.StatusCode != 200 || string(raw) != want.String() || calls.Load() != 4 {
		t.Fatal(err, calls.Load(), string(raw))
	}
	allowed.Store(6)
	stream, err := e.Subscribe(ctx, `subscription{events(follow:true,after:"4")}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	frame(t, stream, `{"events":[]}`)
	frame(t, stream, "")
	stream, err = e.Subscribe(ctx, `subscription{events(follow:true,limit:2)}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	frame(t, stream, `{"events":["run","action"]}`)
	r := <-stream
	if r == nil || len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || calls.Load() != 7 {
		t.Fatal(r, calls.Load())
	}
	frame(t, stream, "")

	stream, err = e.Subscribe(ctx, `subscription{events(follow:true,after:"stuck")}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r = <-stream
	if r == nil || len(r.Errors) != 1 || r.Errors[0].Message != "cursor did not advance" || calls.Load() != 8 {
		t.Fatal(r, calls.Load())
	}
	frame(t, stream, "")
}
