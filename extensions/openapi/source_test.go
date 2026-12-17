package openapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
	_ "github.com/mattn/go-sqlite3"
)

const spec = `
openapi: 3.0.3
info: {title: Catalog, version: '1'}
paths:
  /labels/{key}:
    parameters:
      - {name: key, in: path, required: true, schema: {type: string}}
    get:
      operationId: getLabels
      parameters:
        - {name: max_items, in: query, schema: {type: integer, minimum: 1}}
      responses:
        '200':
          description: Labels
          content:
            application/json:
              schema:
                type: array
                items: {$ref: '#/components/schemas/Label'}
components:
  schemas:
    Label:
      type: object
      required: [full_name]
      properties:
        full_name: {type: string}
        display: {type: boolean}
        ignored: {type: string, writeOnly: true}
`

func TestSource(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE products(id INTEGER PRIMARY KEY);INSERT INTO products VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/labels/list":
			if r.URL.RawQuery != "" {
				http.Error(w, "unexpected query", 400)
				return
			}
			fmt.Fprint(w, `[{"full_name":"B","display":true},{"full_name":"A","display":true},{"full_name":"C"},{"full_name":"D","display":false}]`)
		case "/v1/labels/slow":
			<-r.Context().Done()
		case "/v1/labels/bad":
			fmt.Fprint(w, `[{"display":false}]`)
		case "/v1/labels/a/b":
			if r.URL.EscapedPath() != "/v1/labels/a%2Fb" || r.URL.Query().Get("max_items") != "1" || r.Header.Get("X-Catalog") != "A" {
				http.Error(w, "invalid arguments", 400)
				return
			}
			fmt.Fprint(w, `[{"full_name":"First","display":true}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	src := openapi.Source{BaseURL: srv.URL + "/v1", Document: []byte(spec), Transport: srv.Client().Transport, Timeout: 250 * time.Millisecond,
		Queries: map[string]openapi.Query{"getLabels": {Name: "labels"}},
		Authorize: func(_ context.Context, op string, args map[string]any) (http.Header, error) {
			if op != "getLabels" || args["key"] == "denied" {
				return nil, errors.New("unavailable")
			}
			return http.Header{"X-Catalog": {"A"}}, nil
		}}
	build := func(source openapi.Source) (*engine.Engine, error) {
		return engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{source.Register}})
	}
	api, err := build(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`{labels{display}}`, `{labels(key:"denied"){display}}`, `{labels(key:"a",maxItems:0){display}}`, `{labels(key:"a"){ignored}}`, `{labels(key:"a"){full_name}}`} {
		if r := api.Execute(t.Context(), q, "", nil); len(r.Errors) == 0 || calls.Load() != 0 {
			t.Fatal(q, r)
		}
	}
	r := api.Execute(t.Context(), `query($n:Int!){products{id} names:labels(key:"a/b",maxItems:$n){title:fullName display}}`, "", map[string]any{"n": 1})
	data, _ := json.Marshal(r.Data)
	if len(r.Errors) != 0 || string(data) != `{"names":[{"display":true,"title":"First"}],"products":[{"id":"1"}]}` || calls.Load() != 1 {
		t.Fatal(string(data), r.Errors, calls.Load())
	}
	for _, arg := range []string{"limit:-1", "offset:-1", "orderBy:{display:asc,fullName:desc}", "where:{ignored:{eq:\"x\"}}", "where:{display:{gt:true}}"} {
		q := `{labels(key:"list",` + arg + `){fullName}}`
		if r := api.Execute(t.Context(), q, "", nil); len(r.Errors) == 0 || calls.Load() != 1 {
			t.Fatal(q, r, calls.Load())
		}
	}
	for args, want := range map[string]string{
		`where:{display:{isNull:false},fullName:{neq:"B",lte:"D"}}`:                      "AD",
		`where:{display:{neq:true}}`:                                                     "D",
		`where:{fullName:{gt:"A",lte:"C"}}`:                                              "BC",
		"where:{display:{isNull:true}}":                                                  "C",
		"where:{display:{eq:false}}":                                                     "D",
		"orderBy:{display:desc}":                                                         "BADC",
		"orderBy:[{display:desc},{fullName:asc}]":                                        "ABDC",
		"where:{fullName:{gte:\"B\",lt:\"D\"}},orderBy:{fullName:desc},offset:1,limit:1": "B",
		"offset:5": "", "limit:0": "", "where:{display:{eq:true}},offset:3": "",
	} {
		q := `{labels(key:"list",` + args + `){fullName}}`
		r := api.Execute(t.Context(), q, "", nil)
		raw, _ := json.Marshal(r.Data)
		var got struct{ Labels []struct{ FullName string } }
		if err := json.Unmarshal(raw, &got); err != nil || got.Labels == nil || len(r.Errors) > 0 {
			t.Fatal(q, string(raw), err, r.Errors)
		}
		var names string
		for _, v := range got.Labels {
			names += v.FullName
		}
		if names != want {
			t.Fatal(q, names, want)
		}
	}
	front := httptest.NewServer(api)
	defer front.Close()
	client := front.Client()
	client.Timeout = 3 * time.Second
	for _, id := range []string{"bad", "slow", "missing"} {
		body := fmt.Sprintf(`{"query":"query($key:String!){products{id} broken:labels(key:$key){display}}","variables":{"key":"%s"}}`, id)
		resp, err := client.Post(front.URL, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Data   json.RawMessage
			Errors []struct {
				Message string
				Path    []any
			}
		}
		err = json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		message := "operation failed"
		if id == "slow" {
			message = "operation timed out"
		}
		if err != nil || resp.StatusCode != 200 || len(got.Errors) != 1 || string(got.Data) != `{"broken":null,"products":[{"id":"1"}]}` || fmt.Sprint(got.Errors[0].Path) != "[broken]" || got.Errors[0].Message != message {
			t.Fatal(id, err, resp.Status, string(got.Data), got.Errors)
		}
	}
	for _, edit := range []func(*openapi.Source){
		func(s *openapi.Source) {
			s.Document = []byte(spec + "        parent: {$ref: '#/components/schemas/Label'}\n")
		},
		func(s *openapi.Source) {
			s.Document = []byte(spec + "        owner: {type: object, properties: {hidden: {type: string, writeOnly: true}}}\n")
		},
		func(s *openapi.Source) { s.Authorize = nil },
		func(s *openapi.Source) { s.Queries = map[string]openapi.Query{"unknown": {Name: "unknown"}} },
		func(s *openapi.Source) {
			s.Document = []byte(strings.Replace(spec, "display: {type: boolean}", "fullName: {type: string}", 1))
		},
	} {
		invalid := src
		edit(&invalid)
		if _, err := build(invalid); err == nil {
			t.Fatal("invalid source accepted")
		}
	}
	t.Run("host lookup", func(t *testing.T) {
		var get openapi.Lookup
		source := src
		source.Queries = map[string]openapi.Query{"getLabels": {Name: "labels", Bind: func(f openapi.Lookup) { get = f }}, "missing": {Name: "missing"}}
		if _, err := build(source); err == nil || get != nil {
			t.Fatal("published a partial source")
		}
		delete(source.Queries, "missing")
		cached := source
		cached.Revision = func(context.Context, string, map[string]any) (string, string) { return "scope", "1" }
		if _, err := build(cached); err == nil || get != nil {
			t.Fatal("published a cached lookup")
		}
		if _, err := build(source); err != nil || get == nil {
			t.Fatal("lookup registration", err)
		}
		start := calls.Load()
		for _, args := range []map[string]any{nil, {"key": "denied"}, {"key": "a/b", "max_items": 1}, {"key": "a/b", "maxItems": 0}} {
			if _, err := get(t.Context(), args); err == nil || calls.Load() != start {
				t.Fatal("invalid lookup", args, err)
			}
		}
		value, err := get(t.Context(), map[string]any{"key": "a/b", "maxItems": 1})
		raw, marshalErr := json.Marshal(value)
		if err != nil || marshalErr != nil || calls.Load() != start+1 || string(raw) != `[{"display":true,"full_name":"First"}]` {
			t.Fatal(string(raw), err, marshalErr)
		}
		if _, err = get(t.Context(), map[string]any{"key": "bad"}); err == nil || calls.Load() != start+2 {
			t.Fatal("invalid upstream response", err)
		}
	})

	t.Run("fixed query parameters", func(t *testing.T) {
		var get openapi.Lookup
		source := src
		fixed := map[string]any{"maxItems": 1}
		q := openapi.Query{Name: "labels", Bind: func(f openapi.Lookup) { get = f }, Fixed: fixed}
		source.Queries = map[string]openapi.Query{"getLabels": q}
		source.Authorize = func(ctx context.Context, op string, args map[string]any) (http.Header, error) {
			if args["maxItems"] != 1 {
				t.Fatal("missing fixed value")
			}
			return src.Authorize(ctx, op, args)
		}
		api, err := build(source)
		if err != nil {
			t.Fatal(err)
		}
		fixed["maxItems"] = 2
		start := calls.Load()
		if res := api.Execute(t.Context(), `{labels(key:"a/b",maxItems:1){fullName}}`, "", nil); len(res.Errors) != 1 || calls.Load() != start {
			t.Fatal(res)
		}
		if _, err := get(t.Context(), map[string]any{"key": "a/b", "maxItems": 2}); err == nil || calls.Load() != start {
			t.Fatal("override", err)
		}
		res := api.Execute(t.Context(), `{labels(key:"a/b"){fullName}}`, "", nil)
		raw, _ := json.Marshal(res.Data)
		if len(res.Errors) != 0 || calls.Load() != start+1 || string(raw) != `{"labels":[{"fullName":"First"}]}` {
			t.Fatal(res)
		}
		for _, invalid := range []map[string]any{{"key": "a"}, {"maxItems": 0}, {"maxItems": nil}, {"unknown": true}} {
			q.Fixed = invalid
			source.Queries["getLabels"] = q
			if _, err := build(source); err == nil {
				t.Fatal("accepted", invalid)
			}
		}
	})

}

type deny string

func joinFixture(t testing.TB, cached bool) (func(string, string, string) (*engine.Engine, error), *atomic.Int32) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE products(id INTEGER PRIMARY KEY, private_key INTEGER);INSERT INTO products VALUES(1,7),(2,7),(3,NULL),(4,8)"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Product") != r.URL.Path || r.URL.RawQuery != "" {
			http.Error(w, "bad key", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"full_name":"B","display":true},{"full_name":"A","display":false}]`)
	}))
	t.Cleanup(srv.Close)
	doc := strings.Replace(spec, "required: true, schema: {type: string}", "required: true, schema: {type: integer}", 1)
	doc = strings.Replace(doc, "      parameters:\n        - {name: max_items, in: query, schema: {type: integer, minimum: 1}}\n", "", 1)
	source := openapi.Source{Document: []byte(doc), BaseURL: srv.URL, Transport: srv.Client().Transport,
		Authorize: func(ctx context.Context, op string, args map[string]any) (http.Header, error) {
			key, ok := args["key"].(int)
			if op != "getLabels" || !ok || len(args) != 1 || ctx.Value(deny("api")) != nil {
				return nil, errors.New("denied")
			}
			return http.Header{"X-Product": {fmt.Sprintf("/labels/%d", key)}}, nil
		}}
	if cached {
		source.Revision = func(context.Context, string, map[string]any) (string, string) { return "shop", "1" }
	}
	build := func(name, column, param string) (*engine.Engine, error) {
		source.Queries = map[string]openapi.Query{"getLabels": {Name: name, Join: &openapi.Join{Table: "products", Column: column, Param: param}}}
		return engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{{Table: "products", Fields: []string{"id"}}}, Extensions: []engine.Extension{source.Register}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if slices.Contains(a.Reads, "labels") && (!slices.Contains(a.Reads, "private_key") || ctx.Value(deny("sql")) != nil) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		}})
	}
	return build, &calls
}

const joinQuery = `{products(orderBy:{id:asc}){id a:labels(orderBy:{fullName:asc},limit:1){fullName} b:labels(where:{display:{eq:true}}){fullName} labels{fullName}}}`

func TestJoin(t *testing.T) {
	build, calls := joinFixture(t, false)
	for _, bad := range [][3]string{{"id", "private_key", "key"}, {"labels", "missing", "key"}, {"labels", "private_key", "missing"}} {
		if _, err := build(bad[0], bad[1], bad[2]); err == nil {
			t.Fatal(bad)
		}
	}
	api, err := build("labels", "private_key", "key")
	if err != nil {
		t.Fatal(err)
	}
	meta := api.Execute(t.Context(), `{__type(name:"Products"){fields{name description args{name}}}}`, "", nil)
	metadata, _ := json.Marshal(meta.Data)
	if len(meta.Errors) > 0 || strings.Contains(string(metadata), "private_key") || !strings.Contains(string(metadata), `"name":"labels"`) {
		t.Fatal(meta.Errors, string(metadata))
	}
	for _, kind := range []deny{"sql", "api"} {
		if r := api.Execute(context.WithValue(t.Context(), kind, true), joinQuery, "", nil); len(r.Errors) == 0 || calls.Load() != 0 {
			t.Fatal(kind, r.Errors, calls.Load())
		}
	}
	for _, bad := range []string{`{products{privateKey}}`, `{products{labels(key:3){fullName}}}`, `{labels{fullName}}`} {
		if r := api.Execute(t.Context(), bad, "", nil); len(r.Errors) == 0 || calls.Load() != 0 {
			t.Fatal(bad, r.Errors, calls.Load())
		}
	}
	r := api.Execute(t.Context(), joinQuery, "", nil)
	raw, _ := json.Marshal(r.Data)
	const row = `{"a":[{"fullName":"A"}],"b":[{"fullName":"B"}],"id":"%d","labels":[{"fullName":"B"},{"fullName":"A"}]}`
	want := fmt.Sprintf(`{"products":[`+row+`,`+row+`,{"a":null,"b":null,"id":"3","labels":null},`+row+`]}`, 1, 2, 4)
	if len(r.Errors) > 0 || string(raw) != want || calls.Load() != 2 {
		t.Fatal(r.Errors, string(raw), calls.Load())
	}
}

func BenchmarkJoin(b *testing.B) {
	for _, mode := range []string{"off", "warm"} {
		build, calls := joinFixture(b, mode == "warm")
		api, err := build("labels", "private_key", "key")
		if err != nil {
			b.Fatal(err)
		}
		for name, doc := range map[string]string{"single": `{products(orderBy:{id:asc}){id labels{fullName}}}`, "aliases": joinQuery} {
			b.Run(mode+"/"+name, func(b *testing.B) {
				want := 2
				if mode == "warm" {
					if r := api.Execute(b.Context(), doc, "", nil); len(r.Errors) != 0 {
						b.Fatal(r.Errors)
					}
					want = 0
				}
				calls.Store(0)
				b.ReportAllocs()
				for b.Loop() {
					if r := api.Execute(b.Context(), doc, "", nil); len(r.Errors) != 0 {
						b.Fatal(r.Errors)
					}
				}
				if int(calls.Load()) != want*b.N {
					b.Fatal(calls.Load(), b.N)
				}
				b.ReportMetric(float64(calls.Load())/float64(b.N), "HTTP/op")
			})
		}
	}
}
