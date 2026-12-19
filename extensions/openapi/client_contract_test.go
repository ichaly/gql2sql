//go:build graphql_client

package openapi_test

import (
	"context"
	"database/sql"
	_ "embed"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
	"gitee.com/ichaly/gql2sql/tests/client"
)

//go:embed testdata/widgets.yaml
var widgetSpec []byte

func TestOpenAPIClient(t *testing.T) {
	withProjects(t, func(t *testing.T, db *sql.DB, d catalog.Dialect, project openapi.Source, id string, projects *atomic.Int32) {
		const json = "application/json"
		const path = "/widgets/a%2Fb"
		expected := []struct {
			method, path, media, body string
			status                    int
		}{
			{"GET", "/labels/a%2Fb?max_items=3", "", "", 200},
			{"GET", "/labels/a%2Fb?max_items=3", "", "", 200},
			{"GET", "/labels/a%2Fb?max_items=3", "", "", 200},
			{"GET", "/audit?actor_id=u-7", "", "", 200},
			{"GET", "/alerts", "", "", 200},
			{"GET", "/items", "", "", 200},
			{"GET", "/items", "", "", 200},
			{"GET", "/items", "", "", 200},
			{"GET", "/items", "", "", 200},
			{"GET", "/labels/a%2Fb?max_items=3", "", "", 200},
			{"GET", "/labels/a%2Fb?max_items=3", "", "", 200},
			{"POST", "/widgets?dry_run=false", json, `{"enabled":false,"extra_items":[{"note_text":null,"sort_key":0},{}],"name":"A"}`, 201},
			{"PUT", path, json, `{"name":"A"}`, 200},
			{"PATCH", path, "application/merge-patch+json", `{"name":"A"}`, 202},
			{"DELETE", path, "", "", 204},
		}
		var calls, completed atomic.Int32
		ids := make(chan string, len(expected))
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			i := int(calls.Add(1)) - 1
			if i >= len(expected) {
				t.Error("unexpected request", r.Method)
				http.Error(w, "unexpected", 500)
				return
			}
			want := expected[i]
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Method != want.method || r.URL.RequestURI() != want.path || r.Header.Get("Content-Type") != want.media || string(body) != want.body {
				t.Error(i, r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(body), err)
			}
			if r.Method != "GET" {
				ids <- r.Header.Get("X-Request-ID")
			}
			w.Header().Set("Content-Type", json)
			w.WriteHeader(want.status)
			switch r.URL.Path {
			case "/labels/a/b":
				io.WriteString(w, `[{"full_name":"B"},{"full_name":"A","display":false}]`)
			case "/audit":
				io.WriteString(w, `{"data":[{"id":"1","action":"edit"}]}`)
			case "/alerts":
				io.WriteString(w, `[{"id":"a","severity":"high","warning_count":5},{"id":"b","severity":"low","warning_count":8},{"id":"c","severity":"high","warning_count":7},{"id":"d","severity":"high","warning_count":4}]`)
			case "/items":
				io.WriteString(w, `[{"id":"b","rank":2,"title":null},{"id":"a","rank":1,"title":""},{"id":"c","rank":3,"title":"C"}]`)
			default:
				if want.status != 204 {
					io.WriteString(w, `{"id":"a/b","name":"A"}`)
				}
			}
		}))
		defer srv.Close()
		type actor struct{}
		read := openapi.Source{Document: []byte(spec), BaseURL: srv.URL, Transport: srv.Client().Transport,
			Queries: map[string]openapi.Query{"getLabels": {Name: "labels", CursorKey: "fullName", Counts: true, Fixed: map[string]any{"maxItems": 3}}},
			Authorize: func(ctx context.Context, _ string, _ map[string]any) (openapi.Authorization, error) {
				if ctx.Value(actor{}) == "blocked" {
					return openapi.Authorization{}, engine.ErrFieldDenied
				}
				return openapi.Authorization{Scope: "reader"}, nil
			}}
		guide := read
		guide.Document = []byte(guideSpec)
		guide.Queries = map[string]openapi.Query{
			"listAuditLogs": {Name: "auditLogs", Envelope: "data"},
			"alerts":        {Name: "alerts"},
			"items":         {Name: "gjManagedItem", CursorKey: "id", Counts: true},
		}
		write := read
		write.Document = widgetSpec
		write.Queries = nil
		write.Mutations = map[string]string{"createWidget": "createWidget", "replaceWidget": "replaceWidget", "patchWidget": "patchWidget", "deleteWidget": "deleteWidget"}
		write.OnComplete = func(_ context.Context, c openapi.Completion) {
			completed.Add(1)
			select {
			case id := <-ids:
				if !c.Success || id == "" || id != c.RequestID {
					t.Error("invalid completion", c.OperationID)
				}
			default:
				t.Error("unexpected completion", c.OperationID)
			}
		}
		cfg := engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id"}}}, Refresh: 25 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil }}
		mux := http.NewServeMux()
		for _, route := range []string{"/off", "/graphql", "/read"} {
			if route != "/off" {
				cfg.Extensions = []engine.Extension{read.Register, guide.Register, project.Register, write.Register}
			}
			cfg.ReadOnly = route == "/read"
			api, err := engine.New(t.Context(), db, d, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer api.Retire()
			mux.Handle(route, api)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			who := r.Header.Get("X-Tenant")
			ctx := context.WithValue(r.Context(), actor{}, who)
			if who == "held" {
				ctx = engine.WithWritesHeld(ctx)
			}
			mux.ServeHTTP(w, r.WithContext(ctx))
		})
		client.Run(t, handler, "openapi", id)
		if calls.Load() != int32(len(expected)) || completed.Load() != 4 || projects.Load() != 3 {
			t.Error(calls.Load(), completed.Load(), projects.Load())
		}
	})
}

const guideSpec = `openapi: 3.0.3
info: {title: Guide, version: "1"}
paths:
  /audit:
    get:
      operationId: listAuditLogs
      parameters: [{name: actor_id, in: query, required: true, schema: {type: string}}]
      responses:
        '200':
          description: Audit
          content:
            application/json:
              schema:
                type: object
                properties:
                  data:
                    type: array
                    items:
                      type: object
                      properties: {id: {type: string}, action: {type: string}}
  /alerts:
    get:
      operationId: alerts
      responses:
        '200':
          description: Alerts
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  properties: {id: {type: string}, severity: {type: string}, warning_count: {type: integer}}
  /items:
    get:
      operationId: items
      responses:
        '200':
          description: Items
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  required: [id, rank]
                  properties: {id: {type: string}, rank: {type: integer}, title: {type: string, nullable: true}}
`
