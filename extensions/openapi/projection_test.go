package openapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func withProjects(t *testing.T, run func(*testing.T, *sql.DB, catalog.Dialect, openapi.Source, string, *atomic.Int32)) {
	t.Helper()
	const doc = `
openapi: 3.0.3
info: {title: Projects, version: '1'}
paths:
  /projects/{id}:
    get:
      operationId: project
      parameters:
        - {name: id, in: path, required: true, schema: {type: integer}}
      responses:
        '200':
          description: Project
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: string}
                  warningCount: {type: integer}
                  owner:
                    type: object
                    required: [user_name]
                    properties:
                      user_name: {type: string, nullable: true}
                      private_note: {type: string, writeOnly: true}
                      badges: {type: array, items: {type: string}}
                  members:
                    type: array
                    items:
                      type: object
                      properties:
                        user_name: {type: string}
                        active: {type: boolean}
  /version:
    get:
      operationId: version
      responses:
        '200':
          description: Version
          content:
            text/html; charset=UTF-8:
              schema: {type: string}
`
	for _, tc := range []struct {
		driver, dsn string
		dialect     catalog.Dialect
	}{
		{"sqlite3", ":memory:", sqlite.Dialect{}},
		{"pgx", os.Getenv("GQL2SQL_TEST_POSTGRES"), postgres.Dialect{}},
		{"mysql", os.Getenv("GQL2SQL_TEST_MYSQL"), mysql.Dialect{}},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			if tc.dsn == "" {
				t.Skip("requires disposable database")
			}
			db, err := sql.Open(tc.driver, tc.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err = db.Exec("CREATE TABLE users(id INTEGER PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE users")
			if _, err = db.Exec("INSERT INTO users VALUES(2),(1)"); err != nil {
				t.Fatal(err)
			}
			var id string
			if err = db.QueryRow("SELECT id FROM users ORDER BY id LIMIT 1").Scan(&id); err != nil || id != "1" {
				t.Fatal(id, err)
			}
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch r.URL.Path {
				case "/projects/" + id:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"id":"project","warningCount":2,"owner":{"user_name":"Ana","badges":["author","editor"]},"members":[{"user_name":"Bo","active":false},{"user_name":"Ana"}]}`)
				case "/version":
					w.Header().Set("Content-Type", "text/html; charset=UTF-8")
					fmt.Fprint(w, "Magento/2.4 (Community)")
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			source := openapi.Source{Document: []byte(doc), BaseURL: srv.URL, Transport: srv.Client().Transport,
				Queries:   map[string]openapi.Query{"project": {Name: "live", Join: &openapi.Join{Table: "users", Column: "id", Param: "id"}}, "version": {Name: "magentoVersion"}},
				Authorize: func(context.Context, string, map[string]any) (http.Header, error) { return nil, nil },
				Revision:  func(context.Context, string, map[string]any) (string, string) { return "public", "1" },
			}
			run(t, db, tc.dialect, source, id, &calls)
		})
	}
}

// GraphJin TestOpenAPIRowJoinWhereNullsNonMatchingObject and
// Example_queryWithOpenAPITextResponse, in one request with a matching alias.
func TestObjectProjection(t *testing.T) {
	withProjects(t, func(t *testing.T, db *sql.DB, d catalog.Dialect, source openapi.Source, id string, calls *atomic.Int32) {
		api, err := engine.New(t.Context(), db, d, engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id"}}}, Extensions: []engine.Extension{source.Register}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		for _, selection := range []string{`live{owner{privateNote}}`, `live(where:{owner:{eq:"Ana"}}){id}`, `live{members{user_name}}`} {
			r := api.Execute(t.Context(), "{users{"+selection+"}}", "", nil)
			if len(r.Errors) == 0 || calls.Load() != 0 {
				t.Fatal(r, calls.Load())
			}
		}
		const query = `query($min:Int!){users(limit:1,orderBy:{id:asc}){id live(where:{warningCount:{gt:$min}}){id warningCount} full:live{id warningCount owner{label:userName badges} members{userName active}}} magentoVersion{value}}`
		const project = `{"id":"project","warningCount":2}`
		const detailed = `{"id":"project","members":[{"active":false,"userName":"Bo"},{"active":null,"userName":"Ana"}],"owner":{"badges":["author","editor"],"label":"Ana"},"warningCount":2}`
		for _, tc := range []struct {
			min  int
			want string
		}{{999, "null"}, {1, project}, {2, "null"}} {
			r := api.Execute(t.Context(), query, "", map[string]any{"min": tc.min})
			got, _ := json.Marshal(r.Data)
			want := fmt.Sprintf(`{"magentoVersion":{"value":"Magento/2.4 (Community)"},"users":[{"full":%s,"id":%q,"live":%s}]}`, detailed, id, tc.want)
			if len(r.Errors) != 0 || string(got) != want || calls.Load() != 2 {
				t.Fatal(r.Errors, string(got), calls.Load())
			}
		}
	})
}

// GraphJin core/openapi/text_response_test.go. Only the host-selected GET
// is exposed. A failed response must not populate the revision cache.
func TestTextProjection(t *testing.T) {
	const spec = `openapi: 3.0.3
info: {title: Notes, version: '1'}
paths:
  /notes/{id}:
    get:
      operationId: note
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        '200':
          description: Note
          content:
            %s
`
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE tickets(id INTEGER PRIMARY KEY); INSERT INTO tickets VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	const text = "  <p>中文 &amp; é</p>\n "
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		kind := r.Header.Get("Accept")
		w.Header().Set("Content-Type", kind+"; charset=UTF-8")
		switch r.URL.Path {
		case "/notes/json":
			if kind != "application/json" {
				t.Errorf("Accept %q", kind)
			}
			fmt.Fprint(w, `"json"`)
		case "/notes/html", "/notes/plain":
			if kind != "text/"+strings.TrimPrefix(r.URL.Path, "/notes/") {
				t.Errorf("Accept %q", kind)
			}
			fmt.Fprint(w, text)
		case "/notes/empty":
		case "/notes/invalid":
			w.Write([]byte{0xff})
		case "/notes/charset":
			w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
			fmt.Fprint(w, "invalid")
		case "/notes/mismatch":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, text)
		case "/notes/missing":
			w.Header()["Content-Type"] = nil
			fmt.Fprint(w, text)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	build := func(content string) (*engine.Engine, error) {
		src := openapi.Source{BaseURL: srv.URL, Document: []byte(fmt.Sprintf(spec, content)), Transport: srv.Client().Transport,
			Queries:   map[string]openapi.Query{"note": {Name: "note"}},
			Authorize: func(context.Context, string, map[string]any) (http.Header, error) { return nil, nil },
			Revision:  func(context.Context, string, map[string]any) (string, string) { return "notes", "v1" }}
		return engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{src.Register}})
	}
	const plain = "text/plain: {schema: {type: string}}"
	for _, media := range []string{
		"text/plain: {schema: {type: object}}",
		"text/plain: {schema: {type: string, format: binary}}",
		"text/csv: {schema: {type: string}}",
		"text/html; charset=latin1: {schema: {type: string}}",
		plain + "\n            text/plain; charset=utf-8: {schema: {type: string}}",
	} {
		if _, err := build(media); err == nil {
			t.Errorf("published %s", media)
		}
	}
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	const q = `query($id:String!){tickets{id} body:note(id:$id){value}}`
	for _, tc := range []struct{ media, key, want string }{
		{plain + "\n            text/html: {schema: {type: string}}", "plain", text},
		{"text/html; charset=utf-8: {schema: {type: string}}", "html", text},
		{plain + "\n            application/json: {schema: {type: string}}", "json", "json"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			api, err := build(tc.media)
			if err != nil {
				t.Fatal(err)
			}
			before := calls.Load()
			intro := api.Execute(t.Context(), `{__type(name:"ApiNote"){fields{name type{kind ofType{kind name}}}}}`, "", nil)
			data, _ := json.Marshal(intro.Data)
			if len(intro.Errors) != 0 || string(data) != `{"__type":{"fields":[{"name":"value","type":{"kind":"NON_NULL","ofType":{"kind":"SCALAR","name":"String"}}}]}}` {
				t.Fatal(string(data), intro.Errors)
			}
			value, _ := json.Marshal(tc.want)
			for range 2 {
				r := api.Execute(t.Context(), q, "", map[string]any{"id": tc.key})
				got, _ := json.Marshal(r.Data)
				if len(r.Errors) != 0 || string(got) != `{"body":{"value":`+string(value)+`},"tickets":[{"id":"1"}]}` || calls.Load() != before+1 {
					t.Fatal(string(got), r.Errors, calls.Load()-before)
				}
			}
			if tc.key != "plain" {
				return
			}
			for _, key := range []string{"empty", "invalid", "charset", "mismatch", "missing"} {
				for range 2 {
					before := calls.Load()
					r := api.Execute(t.Context(), q, "", map[string]any{"id": key})
					got, _ := json.Marshal(r.Data)
					if string(got) != `{"body":null,"tickets":[{"id":"1"}]}` || len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || len(r.Errors[0].Path) != 1 || r.Errors[0].Path[0] != "body" || calls.Load() != before+1 {
						t.Errorf("%s: %s %v calls %d", key, got, r.Errors, calls.Load()-before)
					}
				}
			}
		})
	}
}
