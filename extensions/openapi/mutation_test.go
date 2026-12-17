package openapi_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
)

const widgetSpec = `
openapi: 3.0.3
info: {title: Widgets, version: '1'}
paths:
  /widgets:
    post:
      operationId: createWidget
      parameters:
        - {name: dry_run, in: query, schema: {type: boolean}}
      requestBody: &input
        required: true
        content:
          application/json:
            schema: &body
              type: object
              required: [name]
              properties:
                name: {type: string, minLength: 1}
                id: {type: string, readOnly: true}
                enabled: {type: boolean}
                extra_items:
                  type: array
                  items:
                    type: object
                    properties:
                      note_text: {type: string, nullable: true}
                      sort_key: {type: integer, minimum: 0}
      responses:
        "201": &widget
          description: Widget
          content:
            application/json:
              schema:
                type: object
                required: [id, name]
                properties:
                  id: {type: string}
                  name: {type: string}
                  enabled: {type: boolean}
                  hidden: {type: string, writeOnly: true}
  /widgets/{id}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
    put:
      operationId: replaceWidget
      requestBody: *input
      responses: {"200": *widget}
    patch:
      operationId: patchWidget
      requestBody:
        required: true
        content:
          application/merge-patch+json:
            schema: *body
      responses: {"202": *widget}
    delete:
      operationId: deleteWidget
      responses: {"204": {description: Deleted}}
`

func TestOpenAPIWrites(t *testing.T) {
	checkWrites(t, []byte(widgetSpec), true)
}
func TestGraphJinOpenAPIWrites(t *testing.T) {
	root := os.Getenv("GRAPHJIN_UPSTREAM")
	if root == "" {
		t.Skip("set GRAPHJIN_UPSTREAM to the pinned checkout")
	}
	raw, err := os.ReadFile(filepath.Join(root, "core/openapi/testdata/generic_mutations.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	checkWrites(t, raw, false)
}

func checkWrites(t *testing.T, spec []byte, extended bool) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE labels(id INTEGER PRIMARY KEY,name TEXT);INSERT INTO labels VALUES(1,'before')"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	type observed struct{ method, path, media, body, id string }
	requests := make(chan observed, 12)
	const response = `{"id":"w-1","name":"canary","enabled":false}`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("X-Scope") != "writer" {
			t.Error("request mismatch", err)
		}
		requests <- observed{r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(body), r.Header.Get("X-Request-ID")}
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/widgets/failure" {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(map[string]int{"POST": 201, "PUT": 200, "PATCH": 202}[r.Method])
		if r.URL.Path == "/widgets/oversized" {
			// A valid response with whitespace beyond the read limit must fail.
			io.WriteString(w, response+strings.Repeat(" ", 4<<20))
			return
		}
		if r.URL.Path == "/widgets/malformed" {
			io.WriteString(w, `{"name":"missing-id"}`)
			return
		}
		io.WriteString(w, response)
	}))
	defer srv.Close()
	type writer struct{}
	ctx := context.WithValue(t.Context(), writer{}, true)
	var events []openapi.Completion
	src := openapi.Source{Document: spec, BaseURL: srv.URL, Transport: srv.Client().Transport,
		Mutations: map[string]string{"createWidget": "createWidget", "replaceWidget": "replaceWidget", "patchWidget": "patchWidget", "deleteWidget": "deleteWidget"},
		Revision:  func(context.Context, string, map[string]any) (string, string) { return "same", "1" },
		Authorize: func(ctx context.Context, id string, args map[string]any) (http.Header, error) {
			if ctx.Value(writer{}) == nil {
				return nil, errors.New("denied")
			}
			return http.Header{"X-Scope": {"writer"}}, nil
		}, OnComplete: func(_ context.Context, c openapi.Completion) { events = append(events, c) }}
	build := func(readonly bool) *engine.Engine {
		e, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{ReadOnly: readonly, Extensions: []engine.Extension{src.Register}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	visible := func(api *engine.Engine, names ...string) {
		t.Helper()
		raw, err := api.Introspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Schema struct {
				Types []struct {
					Name   string
					Fields []struct{ Name string }
				}
			} `json:"__schema"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, typ := range schema.Schema.Types {
			if typ.Name != "Mutation" && typ.Name != "Query" {
				continue
			}
			for _, f := range typ.Fields {
				if strings.HasSuffix(f.Name, "Widget") {
					got = append(got, typ.Name+"."+f.Name)
				}
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, names) {
			t.Fatalf("visible %v, want %v", got, names)
		}
	}
	e := build(false)
	visible(e, "Mutation.createWidget", "Mutation.deleteWidget", "Mutation.patchWidget", "Mutation.replaceWidget")
	reader := build(true)
	visible(reader)
	const create = `mutation Save($body:ExternalMutationCreateWidgetInput!){saved:createWidget(body:$body,dryRun:false){requestId operationId statusCode data{id name enabled}}}`
	vars := map[string]any{"body": map[string]any{"name": "canary", "enabled": false}}
	deny := func(api *engine.Engine, c context.Context, doc string, v map[string]any) {
		t.Helper()
		res := api.Execute(c, doc, "", v)
		if len(res.Errors) == 0 || calls.Load() != 0 || len(events) != 0 {
			t.Fatal(doc, res.Data, res.Errors, calls.Load())
		}
	}
	if held := e.Execute(engine.WithWritesHeld(ctx), create, "", vars); held.Data != nil || len(held.Errors) != 1 || held.Errors[0].Message != "mutation requires approval" || calls.Load() != 0 || len(events) != 0 {
		t.Fatal(held.Data, held.Errors, calls.Load(), events)
	}
	deny(e, t.Context(), create, vars)
	deny(reader, ctx, create, vars)
	deny(e, ctx, create, map[string]any{"body": "bad"})
	deny(e, ctx, create, map[string]any{"body": map[string]any{"enabled": true}})
	for _, q := range []string{
		`mutation{createWidget(body:{name:""}){statusCode}}`,
		`mutation{createWidget(body:{name:"canary",id:"client"}){statusCode}}`,
		`mutation{createWidget(body:{name:"a"}){data{hidden}}}`,
		`mutation{a:deleteWidget(id:"1"){statusCode} b:deleteWidget(id:"1"){statusCode}}`,
		`mutation{labels(id:1,update:{name:"changed"}){id} deleteWidget(id:"1"){statusCode}}`,
	} {
		deny(e, ctx, q, nil)
	}
	if extended {
		deny(e, ctx, `mutation{createWidget(body:{name:"ok",extraItems:[{sortKey:-1}]}){statusCode}}`, nil)
	}
	var name string
	if err := db.QueryRow("SELECT name FROM labels WHERE id=1").Scan(&name); err != nil || name != "before" {
		t.Fatal(name, err)
	}
	for _, tc := range []struct {
		doc                       string
		vars                      map[string]any
		method, path, media, body string
		status                    int
	}{
		{create, vars, "POST", "/widgets?dry_run=false", "application/json", `{"enabled":false,"name":"canary"}`, 201},
		{`mutation{saved:replaceWidget(id:"a/b",body:{name:"canary"}){requestId operationId statusCode data{id name enabled}}}`, nil, "PUT", "/widgets/a%2Fb", "application/json", `{"name":"canary"}`, 200},
		{`mutation{saved:patchWidget(id:"w-1",body:{name:"canary"}){requestId operationId statusCode data{id name enabled}}}`, nil, "PATCH", "/widgets/w-1", "application/merge-patch+json", `{"name":"canary"}`, 202},
		{`mutation{saved:deleteWidget(id:"w-1"){requestId operationId statusCode}}`, nil, "DELETE", "/widgets/w-1", "", "", 204},
	} {
		before := len(events)
		res := e.Execute(ctx, tc.doc, "", tc.vars)
		if len(res.Errors) != 0 || len(events) != before+1 || int(calls.Load()) != len(events) {
			t.Fatal(tc.doc, res.Errors, len(events))
		}
		event := events[before]
		got := <-requests
		if got.id == "" || got != (observed{tc.method, tc.path, tc.media, tc.body, event.RequestID}) {
			t.Fatal(got)
		}
		result := map[string]any{"requestId": got.id, "operationId": map[string]string{"POST": "createWidget", "PUT": "replaceWidget", "PATCH": "patchWidget", "DELETE": "deleteWidget"}[tc.method], "statusCode": tc.status}
		raw := ""
		if tc.status != 204 {
			raw = response
			result["data"] = json.RawMessage(`{"enabled":false,"id":"w-1","name":"canary"}`)
		}
		want, _ := json.Marshal(map[string]any{"saved": result})
		data, _ := json.Marshal(res.Data)
		if string(data) != string(want) || !event.Success || event.StatusCode != tc.status || event.OperationID != result["operationId"] || event.Method != tc.method || event.RequestBytes != len(got.body) || event.ResponseBytes != len(raw) || event.RequestSHA256 != sha256.Sum256([]byte(tc.body)) || event.ResponseSHA256 != sha256.Sum256([]byte(raw)) {
			t.Fatal(string(data), string(want), event)
		}
	}
	// A write never reuses the previous result, even with stable read revisions.
	beforeRepeat := len(events)
	if res := e.Execute(ctx, create, "", vars); len(res.Errors) != 0 || len(events) != beforeRepeat+1 || int(calls.Load()) != len(events) {
		t.Fatal(res.Errors, len(events), calls.Load())
	}
	if got := <-requests; got.id == events[0].RequestID || got.id != events[beforeRepeat].RequestID || got.body != `{"enabled":false,"name":"canary"}` {
		t.Fatal(got)
	}
	if extended {
		vars["body"] = map[string]any{"name": "canary", "extraItems": []any{map[string]any{"noteText": nil, "sortKey": 0}, map[string]any{}}}
		if res := e.Execute(ctx, create, "", vars); len(res.Errors) > 0 {
			t.Fatal(res.Errors)
		}
		if got := <-requests; got.body != `{"extra_items":[{"note_text":null,"sort_key":0},{}],"name":"canary"}` {
			t.Fatal(got)
		}
	}
	for _, id := range []string{"failure", "malformed", "oversized"} {
		before := len(events)
		res := e.Execute(ctx, `mutation{replaceWidget(id:"`+id+`",body:{name:"bad"}){statusCode}}`, "", nil)
		if len(res.Errors) != 1 || res.Errors[0].Message != "operation failed" || len(events) != before+1 || events[before].Success || int(calls.Load()) != len(events) {
			t.Fatal(res.Errors, events)
		}
		got := <-requests
		status, raw := 200, ""
		switch id {
		case "failure":
			status = 503
		case "malformed":
			raw = `{"name":"missing-id"}`
		}
		ev := events[before]
		if ev.RequestID == "" || ev.RequestID != got.id || ev.StatusCode != status || ev.ResponseBytes != len(raw) || ev.ResponseSHA256 != sha256.Sum256([]byte(raw)) {
			t.Fatal(got, ev)
		}
	}
	log, _ := json.Marshal(events)
	if strings.Contains(string(log), "canary") || strings.Contains(string(log), "writer") {
		t.Fatal("unexpected event contents")
	}
	// Host routing selects a schema before either introspection or execution.
	// Reload builds a new instance using the current registration snapshot.
	workspace, err := admin.OpenWorkspace(ctx, db, sqlite.Dialect{}, admin.Options{
		Module: "widgets", File: filepath.Join(t.TempDir(), "versions.json"),
		Identify: func(context.Context) (string, error) { return "", errors.New("no management access") },
		Base: engine.Config{Extensions: []engine.Extension{func(s *engine.Schema) error { return src.Register(s) }},
			Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }},
	})
	if err != nil {
		t.Fatal(err)
	}
	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(writer{}) != nil {
			workspace.ServeHTTP(w, r)
			return
		}
		reader.ServeHTTP(w, r)
	})
	request := func(c context.Context, doc, want string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"query": doc})
		req := httptest.NewRequestWithContext(c, http.MethodPost, "/graphql", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		route.ServeHTTP(out, req)
		var result struct {
			Data   json.RawMessage
			Errors []struct{ Message string }
		}
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || out.Code != 200 {
			t.Fatal(out.Code, err)
		}
		if want == "" {
			if len(result.Errors) != 1 || !strings.Contains(result.Errors[0].Message, "createWidget") || string(result.Data) != "null" {
				t.Fatal(doc, string(result.Data), result.Errors)
			}
		} else if len(result.Errors) != 0 || string(result.Data) != want {
			t.Fatal(doc, string(result.Data), result.Errors)
		}
	}
	const lookup = `{__type(name:"ExternalMutationCreateWidget"){name}}`
	const published = `{"__type":{"name":"ExternalMutationCreateWidget"}}`
	const removed = `{"__type":null}`
	const write = `mutation{createWidget(body:{name:"canary"}){statusCode}}`
	before := len(events)
	request(ctx, lookup, published)
	request(t.Context(), lookup, removed)
	src.Mutations["absent"] = "absent"
	if workspace.Reload(ctx, nil) == nil {
		t.Fatal("invalid reload accepted")
	}
	delete(src.Mutations, "absent")
	request(ctx, lookup, published)
	request(ctx, write, `{"createWidget":{"statusCode":201}}`)
	if len(events) != before+1 || int(calls.Load()) != before+1 || !events[before].Success {
		t.Fatal("expected one write")
	}
	if got := <-requests; got.id != events[before].RequestID || got.body != `{"name":"canary"}` {
		t.Fatal(got)
	}
	delete(src.Mutations, "createWidget")
	if err := workspace.Reload(ctx, nil); err != nil {
		t.Fatal(err)
	}
	before = len(events)
	request(ctx, lookup, removed)
	request(ctx, write, "")
	request(ctx, `{__type(name:"ExternalMutationReplaceWidget"){name}}`, `{"__type":{"name":"ExternalMutationReplaceWidget"}}`)
	limited := build(false)
	visible(limited, "Mutation.deleteWidget", "Mutation.patchWidget", "Mutation.replaceWidget")
	if res := limited.Execute(ctx, create, "", vars); len(res.Errors) == 0 || int(calls.Load()) != before || len(events) != before {
		t.Fatal(res.Errors)
	}
}
