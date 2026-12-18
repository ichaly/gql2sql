package gateway_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

type entityRunner struct {
	*sql.DB
	reads int
}

func (my *entityRunner) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	my.reads++
	return my.DB.QueryContext(ctx, q, args...)
}

// GraphJin core/federation_dispatch_test.go and core/federation_test.go.
func TestSubgraph(t *testing.T) {
	for _, d := range gatewayDatabases() {
		t.Run(d.driver, func(t *testing.T) {
			db := d.open(t)
			ctx := t.Context()
			for _, table := range []string{"users", "products"} {
				if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY,name VARCHAR(30) NOT NULL UNIQUE,tenant VARCHAR(10),group_id VARCHAR(10))"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Exec("DROP TABLE " + table) })
				if _, err := db.Exec("INSERT INTO " + table + "(id,name,tenant) VALUES(1,'" + table + "-A','a'),(2,'hidden','b'),(3,'" + table + "-C','a')"); err != nil {
					t.Fatal(err)
				}
			}
			denied := false
			blocked := ""
			detailOnly := false
			narrow := false
			cfg := engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id", "name", "group_id"}, Tenant: "tenant"}, {Table: "products", Fields: []string{"id", "name"}, Tenant: "tenant"}}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				if blocked != "" && (!detailOnly || a.Action == "get") && slices.Contains(a.Reads, blocked) {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				if narrow && a.Action == "get" {
					return engine.Grant{Tenant: "a", Match: map[string]any{"id": 3}}, nil
				}
				return engine.Grant{Tenant: "a"}, nil
			}, OnError: func(_ context.Context, err error) { t.Log(err) }}
			sub := gateway.Subgraph{Keys: map[string]string{"users": "", "products": ""}, Authorize: func(context.Context) error {
				if denied {
					return errors.New("denied")
				}
				return nil
			}}
			build := func() *engine.Engine {
				e, err := engine.New(ctx, db, d.d, cfg)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			const service = `query { _service { sdl } }`
			if res := build().Execute(ctx, service, "", nil); len(res.Errors) == 0 {
				t.Fatal("unregistered subgraph")
			}
			for _, bad := range []gateway.Subgraph{
				{Keys: sub.Keys},
				{Keys: map[string]string{"users": "tenant"}, Authorize: sub.Authorize},
				{Keys: map[string]string{"users": "group_id"}, Authorize: sub.Authorize},
				{Keys: sub.Keys, Version: "2.3", Authorize: sub.Authorize},
				{Keys: sub.Keys, Fields: map[string]gateway.FederationField{"users.tenant": {}}, Authorize: sub.Authorize},
			} {
				cfg.Extensions = []engine.Extension{bad.Register}
				if _, err := engine.New(ctx, db, d.d, cfg); err == nil {
					t.Fatal("invalid subgraph accepted", bad.Keys)
				}
			}
			cfg.Extensions = []engine.Extension{sub.Register}
			api := build()
			checkGuide(t, api, "Discover")
			runner := &entityRunner{DB: db}
			type obj = map[string]any
			var sdl string
			for range 2 {
				res := api.ExecuteOn(ctx, runner, service, "", nil)
				if len(res.Errors) != 0 || runner.reads != 0 {
					t.Fatal(res.Errors, runner.reads)
				}
				got := res.Data.(obj)["_service"].(obj)["sdl"].(string)
				if sdl != "" && sdl != got {
					t.Fatal("SDL changed")
				}
				sdl = got
			}
			for _, part := range []string{"@link(url:", `@key(fields: "id")`, "_Service", "_entities", "scalar _Any", "union _Entity"} {
				if !strings.Contains(sdl, part) {
					t.Fatal(part, sdl)
				}
			}
			if _, err := parser.ParseSchema(&ast.Source{Input: sdl}); err != nil {
				t.Fatal(err)
			}
			if path := os.Getenv("GQL2SQL_SUBGRAPH_TEST_OUT"); path != "" && d.driver == "sqlite3" {
				raw, err := api.Introspect(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path+".json", raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path+".graphql", []byte(sdl), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(doc string, vars obj, want string, n int) {
				t.Helper()
				runner.reads = 0
				res := api.ExecuteOn(ctx, runner, doc, "", vars)
				raw, _ := json.Marshal(res.Data)
				if runner.reads != n || want == "" && (len(res.Errors) == 0 || res.Data != nil) || want != "" && (len(res.Errors) != 0 || string(raw) != want) {
					t.Fatalf("%s %s %v reads=%d", doc, raw, res.Errors, runner.reads)
				}
			}
			var a, c string
			if err := db.QueryRow("SELECT u.name,p.name FROM users u CROSS JOIN products p WHERE u.id=1 AND p.id=3 AND u.tenant='a' AND p.tenant='a'").Scan(&a, &c); err != nil {
				t.Fatal(err)
			}
			const entities = `query Q($r: [_Any!]!) { rows:_entities(representations:$r) { __typename ...U ... on Products { name } } } fragment U on Users { label:name }`
			user := obj{"__typename": "Users", "id": "1", "name": "ignored"}
			vars := obj{"r": []any{user, obj{"__typename": "Products", "id": 3}, obj{"__typename": "Users", "id": "2"}, user, obj{"__typename": "Users", "id": 9}}}
			check(entities, vars, fmt.Sprintf(`{"rows":[{"__typename":"Users","label":%q},{"__typename":"Products","name":%q},null,{"__typename":"Users","label":%q},null]}`, a, c, a), 2)
			check(`query Q($r: [_Any!]!) { _entities(representations: $r) { __typename } }`, obj{"r": []any{user}}, `{"_entities":[{"__typename":"Users"}]}`, 1)
			check(`{ _entities(representations:[{__typename:"Users",id:1}]) { ... on Users { id } } }`, nil, `{"_entities":[{"id":"1"}]}`, 1)
			check(`query { users { id } }`, nil, `{"users":[{"id":"1"},{"id":"3"}]}`, 1)
			check(entities, obj{"r": []any{}}, `{"rows":[]}`, 0)
			for _, v := range []any{obj{"__typename": "Users", "id": false}, obj{"__typename": "Users"}, obj{"__typename": "Secrets", "id": "1"}} {
				check(entities, obj{"r": []any{v}}, "", 0)
			}
			check(`{_service_entries:users(id:1){id} entities:products(id:3){id}}`, nil, `{"_service_entries":[{"id":"1"}],"entities":[{"id":"3"}]}`, 1)
			check(`{_entities(representations:[{__typename:"Users",id:1}]){... on Users{countRows}}}`, nil, "", 0)
			narrow = true
			check(entities, obj{"r": []any{user, obj{"__typename": "Users", "id": "3"}}}, `{"rows":[null,{"__typename":"Users","label":"users-C"}]}`, 1)
			narrow = false
			primary := api
			sub.Keys["users"] = "name"
			sub.Fields = map[string]gateway.FederationField{"users.name": {Shareable: true, Tags: []string{"pii", "display"}}, "products.name": {Inaccessible: true}}
			sub.Version = "v2.3"
			cfg.Extensions = []engine.Extension{sub.Register}
			api = build()
			alt := api.Execute(ctx, service, "", nil)
			if len(alt.Errors) != 0 {
				t.Fatal(alt.Errors)
			}
			text := alt.Data.(obj)["_service"].(obj)["sdl"].(string)
			for _, part := range []string{"federation/v2.3", `type Users @key(fields: "name")`, `@shareable @tag(name: "pii") @tag(name: "display")`, "@inaccessible"} {
				if !strings.Contains(text, part) {
					t.Fatal(part)
				}
			}
			check(`{_entities(representations:[{__typename:"Users",name:"users-A"},{__typename:"Users",name:"hidden"}]){... on Users{id}}}`, nil, `{"_entities":[{"id":"1"},null]}`, 1)
			api = primary
			blocked = "name"
			check(entities, obj{"r": []any{user}}, "", 0)
			detailOnly = true
			check(entities, obj{"r": []any{user}}, "", 0)
			check(`{ users { name } }`, nil, `{"users":[{"name":"users-A"},{"name":"users-C"}]}`, 1)
			denied = true
			check(service, nil, "", 0)
			check(entities, vars, "", 0)
		})
	}
}
