package openapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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

// GraphJin TestOpenAPIRowJoinWhereNullsNonMatchingObject and
// Example_queryWithOpenAPITextResponse, in one request with a matching alias.
func TestObjectProjection(t *testing.T) {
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
                    properties:
                      user_name: {type: string}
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
            text/html:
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
			api, err := engine.New(t.Context(), db, tc.dialect, engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id"}}}, Extensions: []engine.Extension{source.Register}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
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
}
