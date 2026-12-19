package graphjintest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Exercise the host loader contract against the upstream HTTP response
// shapes and register the spec-driven operations from the pinned documents.
func checkRemoteJoin(t *testing.T, db *sql.DB, d catalog.Dialect, inv inventory) {
	roots := 0
	_, local := d.(sqlite.Dialect)
	timed := false
	for _, s := range inv.samples {
		switch s.function {
		case "TestOpenAPITimeoutReturnsHTTPPartialDataAndError":
			if local {
				timed = true
				t.Run(s.function, func(t *testing.T) { checkOpenAPI(t, db, d, s) })
			}
		case "Example_queryWithOpenAPIJoin", "TestOpenAPIRowJoinWhereNullsNonMatchingObject", "TestOpenAPIWhereOrderAndPagingAreApplied", "Example_queryWithOpenAPITopLevel", "Example_queryWithOpenAPITopLevelAliases", "Example_queryMixedRootDBPlusOpenAPI", "Example_queryWithOpenAPITextResponse":
			roots++
			t.Run(s.function, func(t *testing.T) { checkOpenAPI(t, db, d, s) })
		}
	}
	if local && !timed {
		t.Fatal("missing upstream HTTP timeout case")
	}
	if roots != 7 {
		t.Fatalf("expected seven OpenAPI operations, got %d", roots)
	}
	for _, name := range []string{"Example_queryWithRemoteAPIJoin", "Example_queryWithRemoteAPIJoinAliases"} {
		t.Run(name, func(t *testing.T) {
			i := slices.IndexFunc(inv.samples, func(s sample) bool { return s.function == name })
			if i < 0 || len(inv.samples[i].want) == 0 {
				t.Fatal("missing remote example", name)
			}
			source := inv.samples[i]
			field := "payments"
			fields := gql.Fields{"desc": {Type: gql.String}}
			typ := gql.NewList(gql.NewObject(gql.ObjectConfig{Name: "Payment", Fields: fields}))
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				id := r.URL.Path[len("/payments/"):]
				w.Header().Set("Content-Type", "application/json")
				data := []map[string]string{{"desc": "Payment 1 for " + id}}
				if name == "Example_queryWithRemoteAPIJoin" {
					data = append(data, map[string]string{"desc": "Payment 2 for " + id})
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer srv.Close()
			loads := 0
			loader := engine.Loader{Key: "stripe_id", Type: typ, Load: func(ctx context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
				loads++
				values := make(map[string]any, len(keys))
				for _, key := range keys {
					req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/payments/"+url.PathEscape(key), nil)
					if err != nil {
						return nil, err
					}
					resp, err := srv.Client().Do(req)
					if err != nil {
						return nil, err
					}
					var body struct{ Data any }
					err = json.NewDecoder(resp.Body).Decode(&body)
					resp.Body.Close()
					if err != nil {
						return nil, err
					}
					values[key] = body.Data
				}
				return values, nil
			}}
			cfg := engine.Config{DefaultLimit: 2, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				if slices.Contains(a.Reads, field) && !slices.Contains(a.Reads, "stripe_id") {
					return engine.Grant{}, fmt.Errorf("missing private key")
				}
				return engine.Grant{}, nil
			}, Resources: []engine.Resource{{Table: "users", Fields: []string{"id", "email"}, Loaders: map[string]engine.Loader{field: loader}}}}
			api, err := engine.New(t.Context(), db, d, cfg)
			if err != nil {
				t.Fatal(err)
			}
			schema, err := discover(t.Context(), api)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := schema.translate(source.query, source.vars, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), c, doc, "", source.vars)
			data, err := json.Marshal(r.Data)
			n := int32(2)
			if name == "Example_queryWithRemoteAPIJoinAliases" {
				n = 1
			}
			if v := result(data, err, source.want); len(r.Errors) != 0 || c.statements != 1 || loads != 1 || calls.Load() != n || v.status != "matched" {
				t.Fatal(doc, r.Errors, c.statements, loads, calls.Load(), v, string(data))
			}
		})
	}
}

// Read the actual spec literal as well as the operation and its expected
// output from the pinned example. Only the test server address changes.
func checkOpenAPI(t *testing.T, db *sql.DB, d catalog.Dialect, s sample) {
	payment := s.function == "Example_queryWithOpenAPIJoin"
	live := s.function == "TestOpenAPIRowJoinWhereNullsNonMatchingObject"
	timeout := s.function == "TestOpenAPITimeoutReturnsHTTPPartialDataAndError"
	alerts := s.function == "TestOpenAPIWhereOrderAndPagingAreApplied"
	var fixture string
	text := s.function == "Example_queryWithOpenAPITextResponse"
	mixed := s.function == "Example_queryMixedRootDBPlusOpenAPI"
	src, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), s.path))
	if err != nil {
		t.Fatal(err)
	}
	_, fn, _ := strings.Cut(string(src), "func "+s.function+"(")
	if alerts {
		literal := func(marker string) string {
			_, rest, ok := strings.Cut(fn, marker+"`")
			v, _, end := strings.Cut(rest, "`")
			if !ok || !end || !json.Valid([]byte(v)) {
				t.Fatalf("missing JSON after %s", marker)
			}
			return v
		}
		fixture = literal("io.WriteString(w, ")
		s.want = json.RawMessage(literal("string(res.Data), "))
		if err := json.Unmarshal([]byte(literal("vars := json.RawMessage(")), &s.vars); err != nil {
			t.Fatal(err)
		}
	}
	var first int
	if live {
		if err := db.QueryRowContext(t.Context(), "SELECT id FROM users ORDER BY id LIMIT 1").Scan(&first); err != nil {
			t.Fatal(err)
		}
		s.want = json.RawMessage(fmt.Sprintf(`{"users":[{"id":%d,"live":null}]}`, first))
	}
	if timeout || alerts || live {
		fn = string(src)
	}
	_, spec, found := strings.Cut(fn, "openapi: ")
	if !found || !timeout && len(s.want) == 0 {
		t.Fatal("missing spec or expected response")
	}
	spec, _, _ = strings.Cut(spec, "`")
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Test-Source") != "audit" {
			http.Error(w, "missing source", 403)
			return
		}
		if live || payment {
			w.Header().Set("Content-Type", "application/json")
			if live && r.URL.Path == fmt.Sprintf("/projects/%d", first) {
				fmt.Fprint(w, `{"id":"project","warningCount":2}`)
			} else if payment && strings.HasPrefix(r.URL.Path, "/payments/") {
				fmt.Fprintf(w, `{"data":{"desc":"Payment for %s","amount":100}}`, strings.TrimPrefix(r.URL.Path, "/payments/"))
			} else {
				http.NotFound(w, r)
			}
			return
		}
		if alerts || timeout {
			if r.URL.Path != "/alerts" || r.URL.RawQuery != "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if timeout {
				<-r.Context().Done()
				return
			}
			fmt.Fprint(w, fixture)
			return
		}
		if text {
			if r.URL.Path != "/magento_version" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=UTF-8")
			fmt.Fprint(w, "Magento/2.4 (Community)")
			return
		}
		actor := r.URL.Query().Get("actorId")
		if r.URL.Path != "/audit-logs" || actor == "" {
			http.NotFound(w, r)
			return
		}
		rows := []map[string]string{{"id": "e1", "action": "login by " + actor}}
		if mixed {
			rows = []map[string]string{{"id": "a1", "action": "action by " + actor}}
		} else if s.function == "Example_queryWithOpenAPITopLevel" {
			rows = append(rows, map[string]string{"id": "e2", "action": "export by " + actor})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"data": rows})
	}))
	defer srv.Close()
	spec = strings.ReplaceAll("openapi: "+spec, "%s", srv.URL)
	id, q := "listAuditLogs", openapi.Query{Name: "auditLogs", Envelope: "data"}
	if alerts || timeout {
		id, q = "listAlerts", openapi.Query{Name: "alerts"}
	}
	if text {
		id, q = "magentoGetVersion", openapi.Query{Name: strcase.ToCamel("magento_operator_v2_magento_get_version")}
	}
	if payment {
		id, q = "getPaymentById", openapi.Query{Name: "payment", Envelope: "data", Join: &openapi.Join{Table: "users", Column: "stripe_id", Param: "paymentId"}}
	}
	if live {
		id, q = "getProject", openapi.Query{Name: "live", Join: &openapi.Join{Table: "users", Column: "id", Param: "id"}}
	}
	source := openapi.Source{Document: []byte(spec), BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{id: q}, Authorize: func(context.Context, string, map[string]any) (openapi.Authorization, error) {
		return openapi.Authorization{Headers: http.Header{"X-Test-Source": {"audit"}}}, nil
	}}
	if timeout {
		source.Timeout = 40 * time.Millisecond
		db, err = sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err = db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT); INSERT INTO users VALUES (1, 'healthy@example.com')"); err != nil {
			t.Fatal(err)
		}
	}
	cfg := engine.Config{DefaultLimit: 2, NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Resources: []engine.Resource{{Table: "users", Fields: []string{"id", "email"}}}, Extensions: []engine.Extension{source.Register}}
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), api)
	if err != nil {
		t.Fatal(err)
	}
	if q.Join != nil {
		users, _ := findField(schema["Query"].Fields, "users")
		fields := schema[users.Type.base()].Fields
		edge, ok := findField(fields, q.Name)
		_, top := findField(schema["Query"].Fields, q.Name)
		_, private := findField(fields, "stripeId")
		leaves := schema[edge.Type.base()].Fields
		if !ok || top || private || len(edge.Args) != 1 || edge.Args[0].Name != "where" || len(leaves) != 2 {
			t.Fatal("invalid API join", edge, leaves)
		}
		if payment {
			amount, _ := findField(leaves, "amount")
			desc, _ := findField(leaves, "desc")
			if amount.Type.base() != "Int" || desc.Type.base() != "String" {
				t.Fatal(leaves)
			}
		}
	}
	doc, err := schema.translate(s.query, s.vars, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if timeout {
		front := httptest.NewUnstartedServer(api)
		front.Config.WriteTimeout = 100 * time.Millisecond
		front.Start()
		defer front.Close()
		client := front.Client()
		client.Timeout = time.Second
		body, _ := json.Marshal(map[string]string{"query": doc})
		resp, err := client.Post(front.URL+"/api/v1/graphql", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Data struct {
				Users  []struct{ Email string }
				Alerts json.RawMessage
			}
			Errors []struct {
				Message string
				Path    []string
			}
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != 200 || calls.Load() != 1 || len(result.Data.Users) != 1 || result.Data.Users[0].Email != "healthy@example.com" || string(result.Data.Alerts) != "null" || len(result.Errors) != 1 || !strings.Contains(result.Errors[0].Message, "timed out") || !slices.Equal(result.Errors[0].Path, []string{"alerts"}) {
			t.Fatal(doc, err, resp.Status, calls.Load(), result)
		}
		return
	}
	c := &queryCounter{Runner: db}
	r := api.ExecuteOn(t.Context(), c, doc, "", s.vars)
	data, err := json.Marshal(r.Data)
	requests := int32(1)
	if payment {
		requests = 2
	}
	statements := 0
	if mixed || payment || live {
		statements = 1
	}
	if v := result(data, err, s.want); len(r.Errors) != 0 || c.statements != statements || calls.Load() != requests || v.status != "matched" {
		t.Fatal(doc, r.Errors, c.statements, calls.Load(), v, string(data))
	}
	if live {
		calls.Store(0)
		c.statements = 0
		r = api.ExecuteOn(t.Context(), c, `query($min:Int!){users(limit:1,orderBy:{id:asc}){id hit:live(where:{warningCount:{gte:$min}}){warningCount} miss:live(where:{warningCount:{lt:$min}}){id}}}`, "", map[string]any{"min": 2})
		data, err = json.Marshal(r.Data)
		want := fmt.Sprintf(`{"users":[{"hit":{"warningCount":2},"id":%d,"miss":null}]}`, first)
		if err != nil || len(r.Errors) != 0 || c.statements != 1 || calls.Load() != 1 || string(data) != want {
			t.Fatal(err, r.Errors, c.statements, calls.Load(), string(data))
		}
	}

}

func TestCompilerRemoteRoots(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/qcode/remote_toplevel_test.go", 7, checkRemoteRoots)
}

func checkRemoteRoots(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	const spec = `
openapi: 3.0.3
info: {title: Audit, version: '1'}
paths:
  /logs:
    get:
      operationId: logs
      parameters:
        - {name: actor_id, in: query, required: true, schema: {type: string}}
        - {name: page, in: query, schema: {type: integer}}
        - {name: verbose, in: query, schema: {type: boolean}}
      responses:
        '200':
          description: Logs
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  properties: {id: {type: string}, action: {type: string}}
  /policies:
    get:
      operationId: policies
      responses:
        '200':
          description: Policies
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  properties: {key: {type: string}, url: {type: string}}
`
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.RequestURI() {
		case "/logs?actor_id=u-7":
			fmt.Fprint(w, `[{"id":"7","action":"read"}]`)
		case "/logs?actor_id=u-7&page=3&verbose=true":
			fmt.Fprint(w, `[{"id":"37","action":"write"}]`)
		case "/policies":
			fmt.Fprint(w, `[{"key":"daily","url":"/day"}]`)
		default:
			t.Errorf("unexpected request %s", r.URL.RequestURI())
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	src := openapi.Source{Document: []byte(spec), BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{"logs": {Name: "auditLogs"}, "policies": {Name: "policies", CursorKey: "key"}}, Authorize: func(context.Context, string, map[string]any) (openapi.Authorization, error) {
		return openapi.Authorization{Scope: "reader"}, nil
	}}
	if _, err := db.Exec("CREATE TABLE remote_users(id INTEGER PRIMARY KEY,email VARCHAR(80))"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec("DROP TABLE remote_users"); err != nil {
			t.Error(err)
		}
	}()
	api, err := engine.New(t.Context(), db, d.dialect, engine.Config{Resources: []engine.Resource{{Table: "remote_users", PublicName: "users", Fields: []string{"id", "email"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{src.Register}})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), api)
	if err != nil {
		t.Fatal(err)
	}
	audit, ok := findField(schema["Query"].Fields, "auditLogs")
	if !ok || audit.Type.base() != "ApiAuditLogs" {
		t.Fatal(audit)
	}
	for name, typ := range map[string]string{"actorId": "String", "page": "Int", "verbose": "Boolean"} {
		arg, ok := findField(audit.Args, name)
		if !ok || arg.Type.base() != typ {
			t.Fatal(name, arg)
		}
	}
	field, ok := findField(schema["ApiPolicies"].Fields, "cursor")
	if !ok || field.Type.base() != "String" || field.Type.Kind != "NON_NULL" {
		t.Fatal(field)
	}
	policies, _ := findField(schema["Query"].Fields, "policies")
	for _, k := range []string{"before", "after"} {
		arg, ok := findField(policies.Args, k)
		if !ok || arg.Type.base() != "String" {
			t.Fatal(k, arg)
		}
		if _, ok := findField(audit.Args, k); ok {
			t.Fatal(k)
		}
	}
	if _, ok := findField(schema["ApiAuditLogs"].Fields, "cursor"); ok {
		t.Fatal("cursor without a declared key")
	}
	public := strings.NewReplacer("audit_logs", "auditLogs", "made_up_field", "madeUpField")
	for line, msg := range map[int]string{
		79: `Unknown argument "actorId" on field "users" of type "Query".`,
		95: `Cannot query field "madeUpField" on type "ApiAuditLogs".`,

		142: `Cannot query field "policies_cursor" on type "ApiPolicies".`,
	} {
		if got := rejectDocument(t, db, api, public.Replace(docs[line])); got != msg || calls.Load() != 0 {
			t.Fatal(line, got, calls.Load())
		}
	}
	checkFieldHint(t, db, api, docs[132], "severity", "ApiPolicies", "", map[string]any{"availableFields": []string{"cursor", "key", "url"}, "remaining": 0})
	if calls.Load() != 0 {
		t.Fatal("invalid selection contacted the remote API")
	}
	for line, want := range map[int]string{
		49: `{"auditLogs":[{"id":"7","action":"read"}]}`,

		146: `{"policies":[{"file":"daily","url":"/day"}]}`,
		157: `{"auditLogs":[{"id":"37"}]}`,
	} {
		c := &queryCounter{Runner: db}
		calls.Store(0)
		doc := public.Replace(docs[line])
		r := api.ExecuteOn(t.Context(), c, doc, "", nil)
		got, err := json.Marshal(r.Data)
		if len(r.Errors) > 0 || c.statements != 0 || calls.Load() != 1 || result(got, err, []byte(want)).status != "matched" {
			t.Fatal(line, r.Errors, c.statements, calls.Load(), string(got))
		}
	}

	// Keep the upstream selection intact except for the project's per-row cursor name.
	c := &queryCounter{Runner: db}
	calls.Store(0)
	doc := strings.Replace(docs[142], "policies_cursor", "cursor", 1)
	r := api.ExecuteOn(t.Context(), c, doc, "", nil)
	if len(r.Errors) != 0 || calls.Load() != 1 || c.statements != 0 {
		t.Fatal(r.Errors, calls.Load(), c.statements)
	}
	rows := r.Data.(map[string]any)["policies"].([]any)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	row := rows[0].(map[string]any)
	token, ok := row["cursor"].(string)
	if !ok || token == "" || len(row) != 3 || row["key"] != "daily" || row["__typename"] != "ApiPolicies" {
		t.Fatal(row)
	}
	for _, direction := range []string{"after", "before"} {
		calls.Store(0)
		r = api.ExecuteOn(t.Context(), c, "query($pos:String!){policies("+direction+":$pos){key cursor}}", "", map[string]any{"pos": token})
		data, err := json.Marshal(r.Data)
		if len(r.Errors) != 0 || err != nil || string(data) != `{"policies":[]}` || calls.Load() != 1 || c.statements != 0 {
			t.Fatal(direction, r.Errors, string(data), calls.Load(), c.statements)
		}
	}
}

// A managed list is a declared OpenAPI root. The host supplies the full
// unordered list. Filtering, ordering and seek positions belong to the engine.
const managedSpec = `openapi: 3.0.3
info: {title: Managed, version: '1'}
paths:
  /items:
    get:
      operationId: items
      responses:
        '200':
          description: Complete list
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  required: [id, rank]
                  properties: {id: {type: string}, rank: {type: integer}, title: {type: string, nullable: true}}
`

func TestCompilerManagedCursor(t *testing.T) {
	inv := checkedInventory(t)
	subs := compilerDocuments(t, inv, "core/system_subs_test.go", 6)
	compilerDatabases(t, inv, "core/managed_query_cursor_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		var calls atomic.Int32
		var omit atomic.Bool
		var phase atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RequestURI() != "/items" || r.Method != "GET" {
				t.Errorf("unexpected request %s", r.URL.RequestURI())
			}
			w.Header().Set("Content-Type", "application/json")
			switch phase.Load() {
			case 1:
				fmt.Fprint(w, `[{"id":"a","rank":1,"title":"one"}]`)
				return
			case 2:
				fmt.Fprint(w, `[{"id":"a","rank":1,"title":"one"},{"id":"b","rank":2,"title":"two"}]`)
				return
			}
			if omit.Load() {
				fmt.Fprint(w, `[{"id":"a","title":"one"}]`)
				return
			}
			fmt.Fprint(w, `[{"id":"d","rank":4,"title":"four"},{"id":"b","rank":2,"title":"two"},{"id":"a","rank":1,"title":"one"},{"id":"c","rank":3,"title":"three"}]`)
		}))
		defer srv.Close()
		src := openapi.Source{Document: []byte(managedSpec), BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{"items": {Name: "gjManagedItem", CursorKey: "id"}}, Authorize: func(context.Context, string, map[string]any) (openapi.Authorization, error) {
			scope := "reader"
			if phase.Load() == 3 {
				scope = "changed"
			}
			return openapi.Authorization{Scope: scope}, nil
		}}
		if _, err := db.Exec("CREATE TABLE gj_page(id CHAR(1) PRIMARY KEY,seq INTEGER NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE gj_page")
		if _, err := db.Exec("INSERT INTO gj_page VALUES('a',1),('b',2),('c',3),('d',4)"); err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{Refresh: 20 * time.Millisecond, Resources: []engine.Resource{{Table: "gj_page", Fields: []string{"id", "seq"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{src.Register}})
		if err != nil {
			t.Fatal(err)
		}
		type row = map[string]any
		counter := &queryCounter{Runner: db}
		const forward = `query page($n:Int!,$pos:String){gjManagedItem(limit:$n,after:$pos,orderBy:{rank:asc}){id rank cursor}}`
		const filtered = `query page($min:Int!,$n:Int!,$skip:Int!){gjManagedItem(limit:$n,offset:$skip,where:{rank:{gt:$min}},orderBy:{id:asc}){id cursor}}`
		const backward = `query page($pos:String!){gjManagedItem(limit:2,before:$pos,orderBy:{rank:asc}){id rank cursor}}`
		page := func(line int, doc string, vars row, clause string, count int) []string {
			t.Helper()
			calls.Store(0)
			res := api.ExecuteOn(t.Context(), counter, doc, "", vars)
			if len(res.Errors) != 0 || calls.Load() != 1 || counter.statements != 0 {
				t.Fatal(docs[line], res.Errors, calls.Load(), counter.statements)
			}
			rows := res.Data.(row)["gjManagedItem"].([]any)
			if len(rows) != count {
				t.Fatal(docs[line], rows)
			}
			oracle, err := db.Query("SELECT id,seq FROM gj_page " + clause)
			if err != nil {
				t.Fatal(err)
			}
			defer oracle.Close()
			tokens := make([]string, count)
			for i, r := range rows {
				var id string
				var rank int
				if !oracle.Next() || oracle.Scan(&id, &rank) != nil {
					t.Fatal(i, oracle.Err())
				}
				got := r.(row)
				tokens[i], _ = got["cursor"].(string)
				want := row{"id": id, "cursor": tokens[i]}
				if line != 145 {
					want["rank"] = rank
				}
				actual, _ := json.Marshal(got)
				expected, _ := json.Marshal(want)
				if tokens[i] == "" || !bytes.Equal(actual, expected) {
					t.Fatal(docs[line], string(actual), string(expected))
				}
			}
			if oracle.Next() || oracle.Err() != nil {
				t.Fatal("unexpected SQL tail", oracle.Err())
			}
			return tokens
		}
		first := page(97, forward, row{"n": 2, "pos": nil}, "ORDER BY seq LIMIT 2", 2)
		second := page(120, forward, row{"n": 2, "pos": first[1]}, "ORDER BY seq LIMIT 2 OFFSET 2", 2)
		page(120, forward, row{"n": 2, "pos": second[1]}, "ORDER BY seq LIMIT 2 OFFSET 4", 0)
		page(145, filtered, row{"min": 2, "n": 1, "skip": 1}, "WHERE seq>2 ORDER BY id LIMIT 1 OFFSET 1", 1)
		page(206, backward, row{"pos": second[0]}, "WHERE seq<3 ORDER BY seq", 2)
		calls.Store(0)
		for _, line := range []int{205, 206} {
			q := strings.NewReplacer("gj_managed_item_cursor", "pos", "gj_managed_item", "gjManagedItem", "order_by", "orderBy", "Cursor", "String").Replace(docs[line])
			if msg := rejectDocument(t, counter, api, q); !strings.Contains(msg, "last") {
				t.Fatal(q, msg)
			}
		}
		if calls.Load() != 0 {
			t.Fatal("last reached remote")
		}
		omit.Store(true)
		res := api.ExecuteOn(t.Context(), counter, "{gjManagedItem(limit:1,orderBy:{rank:asc}){id cursor}}", "", nil)
		if len(res.Errors) != 1 || res.Data.(row)["gjManagedItem"] != nil || calls.Load() != 1 || counter.statements != 0 {
			t.Fatal(docs[189], res.Errors, res.Data, calls.Load(), counter.statements)
		}
		// The upstream managed executor grows from one to two records across polls.
		if !strings.Contains(subs[225], "gj_managed_item_cursor") {
			t.Fatal(subs[225])
		}
		omit.Store(false)
		phase.Store(1)
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		const streamDoc = `subscription managed_stream {gjManagedItem(follow:true,limit:1,orderBy:{rank:asc}){id rank cursor}}`
		stream, err := api.Subscribe(ctx, streamDoc, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			var id string
			var rank int
			if err := db.QueryRowContext(ctx, "SELECT id,seq FROM gj_page ORDER BY seq LIMIT 1 OFFSET "+fmt.Sprint(i)).Scan(&id, &rank); err != nil {
				t.Fatal(err)
			}
			checkFrame(t, ctx, stream, row{"gjManagedItem": []row{{"id": id, "rank": rank, "cursor": first[i]}}})
			phase.Store(int32(i + 2))
		}
		select {
		case result, ok := <-stream:
			if !ok || len(result.Errors) != 1 || result.Data.(row)["gjManagedItem"] != nil {
				t.Fatal("expected cursor rejection after scope change", result)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case _, ok := <-stream:
			if ok {
				t.Fatal("stream still active")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}

	})
}

func TestCompilerManagedCounts(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/managed_query_aggregate_test.go", 3, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.RequestURI() != "/items" || r.Method != "GET" {
				t.Errorf("unexpected request %s", r.URL.RequestURI())
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `[{"id":"a","rank":1,"title":"one"},{"id":"b","rank":2,"title":null},{"id":"c","rank":3,"title":""}]`)
		}))
		defer srv.Close()
		src := openapi.Source{Document: []byte(managedSpec), BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{"items": {Name: "gjManagedItem", Counts: true}}, Authorize: func(context.Context, string, map[string]any) (openapi.Authorization, error) {
			return openapi.Authorization{}, nil
		}}
		if _, err := db.Exec("CREATE TABLE gj_totals(id CHAR(1) PRIMARY KEY,title VARCHAR(20))"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE gj_totals")
		if _, err := db.Exec("INSERT INTO gj_totals VALUES ('a','one'),('b',NULL),('c','')"); err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{Resources: []engine.Resource{{Table: "gj_totals", Fields: []string{"id", "title"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{src.Register}})
		if err != nil {
			t.Fatal(err)
		}
		counter := &queryCounter{Runner: db}
		check := func(q string, want []row) {
			t.Helper()
			calls.Store(0)
			result := api.ExecuteOn(t.Context(), counter, q, "", nil)
			got, _ := json.Marshal(result.Data)
			expected, _ := json.Marshal(row{"gjManagedItem": want})
			if len(result.Errors) > 0 || !bytes.Equal(got, expected) || calls.Load() != 1 || counter.statements != 0 {
				t.Fatal(q, result.Errors, string(got), string(expected), calls.Load(), counter.statements)
			}
		}
		translate := strings.NewReplacer("gj_managed_item", "gjManagedItem", "count_id", "countId", "count_title", "countTitle", "is_null", "isNull")
		var n, title, filtered string
		if err := db.QueryRow("SELECT COUNT(*),COUNT(title),COUNT(CASE WHEN title IS NOT NULL THEN id END) FROM gj_totals").Scan(&n, &title, &filtered); err != nil || n != "3" || title != "2" || filtered != "2" {
			t.Fatal(err, n, title, filtered)
		}
		check(translate.Replace(docs[64]), []row{{"countId": filtered}})
		check("{gjManagedItem{countRows}}", []row{{"countRows": n}})
		check(translate.Replace(docs[101]), []row{{"countTitle": title}})
		check(translate.Replace(docs[114]), []row{{"id": "a", "title": "one"}, {"id": "b", "title": nil}, {"id": "c", "title": ""}})
		check(`{gjManagedItem{...counts title @skip(if:true)}} fragment counts on ApiGjManagedItem {n:countRows countTitle}`, []row{{"n": n, "countTitle": title}})
		check(`{gjManagedItem(where:{rank:{lt:0}}){countRows countTitle}}`, []row{{"countRows": "0", "countTitle": "0"}})
		for _, q := range []string{"{gjManagedItem{id countRows}}", "{gjManagedItem(limit:1){countRows}}"} {
			calls.Store(0)
			result := api.ExecuteOn(t.Context(), counter, q, "", nil)
			if len(result.Errors) != 1 || result.Data.(row)["gjManagedItem"] != nil || calls.Load() != 0 || counter.statements != 0 {
				t.Fatal(q, result, calls.Load())
			}
		}
	})
}

// The host supplies a complete, bounded ticket list. The OpenAPI extension
// filters the list after loading it and never follows provider paging links.
func TestAccountSources(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/openapi_saas_test.go", 1, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("saas_")
		addAgentTables(t, db, &cfg, agentFixture{"accounts", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),salesforce_account_id VARCHAR(12),zendesk_organization_id INTEGER", "(1,'A','001A',52),(2,'B','002B',53),(3,'A','001A',52)", "id"})
		sales, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), "examples/saas-openapi/specs/salesforce.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		const tickets = `openapi: 3.0.3
info: {title: Organization tickets, version: '1'}
paths:
  /organizations/{organization_id}/tickets:
    get:
      operationId: listZendeskOrganizationTickets
      parameters:
        - {name: organization_id, in: path, required: true, schema: {type: integer}}
      responses:
        '200':
          description: Both pages of the account fixture
          content:
            application/json:
              schema:
                type: object
                properties:
                  tickets:
                    type: array
                    items:
                      type: object
                      properties:
                        id: {type: integer}
                        subject: {type: string}
                        status: {type: string}
`
		var accounts, support atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.RequestURI() {
			case "/crm/sobjects/Account/001A":
				accounts.Add(1)
				fmt.Fprint(w, `{"Id":"001A","Name":"Acme","OwnerId":"005A"}`)
			case "/support/organizations/52/tickets":
				support.Add(1)
				fmt.Fprint(w, `{"tickets":[{"id":15,"status":"closed","subject":"Done"},{"id":16,"status":"open","subject":"Blocked"}]}`)
			default:
				t.Errorf("unexpected request %s", r.URL.RequestURI())
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		register := func(doc []byte, base, op, name, column, param, key, envelope string) engine.Extension {
			src := openapi.Source{Document: doc, BaseURL: srv.URL + base, Transport: srv.Client().Transport,
				Queries: map[string]openapi.Query{op: {Name: name, Envelope: envelope, Join: &openapi.Join{Table: "saas_accounts", Column: column, Param: param}}},
				Authorize: func(_ context.Context, id string, args row) (openapi.Authorization, error) {
					if id != op || len(args) != 1 || fmt.Sprint(args[param]) != key {
						return openapi.Authorization{}, engine.ErrFieldDenied
					}
					return openapi.Authorization{}, nil
				}}
			return src.Register
		}
		cfg.Extensions = []engine.Extension{
			register(sales, "/crm", "getSalesforceAccount", "salesforceAccount", "salesforce_account_id", "recordId", "001A", ""),
			register([]byte(tickets), "/support", "listZendeskOrganizationTickets", "zendeskTickets", "zendesk_organization_id", "organizationId", "52", "tickets"),
		}
		api := exampleEngine(t, db, d, cfg)
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		q, err := schema.explicit(docs[82], nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, hidden := range []string{"salesforceAccountId", "zendeskOrganizationId"} {
			if msg := rejectDocument(t, db, api, "{accounts{"+hidden+"}}"); !strings.Contains(msg, hidden) {
				t.Fatal(msg)
			}
		}
		checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, "accounts"), db, q, nil, 0)
		if accounts.Load() != 0 || support.Load() != 0 {
			t.Fatal("lookup before authorization")
		}
		for _, tc := range []struct {
			doc, filter string
			n           int
			calls       int32
		}{
			{q, " AND id=1", 1, 1},
			{strings.Replace(q, "id: 1", "id: 2", 1), " AND id=2", 0, 0},
			{strings.Replace(q, "(id: 1)", "(orderBy:{id:asc})", 1), "", 2, 1},
		} {
			accounts.Store(0)
			support.Store(0)
			want := compilerRows(t, db)("SELECT id FROM saas_accounts WHERE tenant='A'"+tc.filter+" ORDER BY id", tc.n, "id")
			for _, item := range want {
				item["salesforce_account"] = row{"Id": "001A", "Name": "Acme", "OwnerId": "005A"}
				item["zendesk_tickets"] = []row{{"id": 16, "subject": "Blocked"}}
			}
			checkListResult(t, db, api, "account joins", tc.doc, nil, row{"accounts": want})
			if accounts.Load() != tc.calls || support.Load() != tc.calls {
				t.Fatal(accounts.Load(), support.Load())
			}
		}
	})
}

// The host publishes a new schema generation when attaching or detaching
// a source. A retained local resource must work through the same pool.
func TestServiceSourcePublication(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "serv/config_preview_drift_test.go", 2, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		const spec = `
openapi: 3.0.3
info: {title: Forum, version: '1'}
paths:
  /latest:
    get:
      operationId: latest
      responses:
        '200':
          description: Posts
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  properties:
                    id: {type: string}
                    title: {type: string}
`
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Method != "GET" || r.URL.RequestURI() != "/latest" {
				t.Error(r.Method, r.URL.RequestURI())
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `[{"id":"1","title":"Hello"}]`)
		}))
		defer srv.Close()
		source := openapi.Source{Document: []byte(spec), BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{"latest": {Name: "forumLatest"}}, Authorize: func(context.Context, string, map[string]any) (openapi.Authorization, error) {
			return openapi.Authorization{}, nil
		}}
		cfg := exampleConfig("published_")
		addAgentTables(t, db, &cfg, agentFixture{"logs", "id INTEGER PRIMARY KEY,tenant VARCHAR(2)", "(1,'A'),(2,'B')", "id"})
		local := map[string]any{"logs": compilerRows(t, db)("SELECT id FROM published_logs WHERE tenant='A'", 1, "id")}
		for _, enabled := range []bool{true, false} {
			view := cfg
			if enabled {
				view.Extensions = []engine.Extension{source.Register}
			}
			api := exampleEngine(t, db, d, view)
			defer api.Retire()
			schema, err := discover(t.Context(), api)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := findField(schema["Query"].Fields, "forumLatest"); ok != enabled {
				t.Fatal(enabled)
			}
			checkListResult(t, db, api, "local", "{logs{id}}", nil, local)
			if enabled {
				q, err := schema.explicit(docs[152], nil)
				if err != nil {
					t.Fatal(err)
				}
				c := &queryCounter{Runner: db}
				r := api.ExecuteOn(t.Context(), c, q, "", nil)
				got, err := json.Marshal(r.Data)
				if err != nil || len(r.Errors) != 0 || c.statements != 0 || string(got) != `{"forum_latest":[{"id":"1","title":"Hello"}]}` {
					t.Fatal(err, r.Errors, c.statements, string(got))
				}
			} else {
				for _, line := range []int{152, 162} {
					if msg := rejectDocument(t, db, api, strings.Replace(docs[line], "forum_latest", "forumLatest", 1)); !strings.Contains(msg, "forumLatest") {
						t.Fatal(msg)
					}
				}
			}
			if calls.Load() != 1 {
				t.Fatal(enabled, calls.Load())
			}
		}
	})
}
