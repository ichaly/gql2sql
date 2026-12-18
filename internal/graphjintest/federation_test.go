package graphjintest

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	gql "github.com/gql-go/graphql"
)

// A token in a name is not a protocol operation. Dispatch through validated
// GraphQL fields and count actual protocol calls independently of SQL.
func TestCompilerFederation(t *testing.T) {
	inv := checkedInventory(t)
	tokens := compilerDocuments(t, inv, "core/federation_test.go", 5)
	compilerDatabases(t, inv, "core/federation_dispatch_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type obj = map[string]any
		ctx := t.Context()
		var resources []engine.Resource
		for _, name := range []string{"users", "serviceEntries"} {
			table := "fed_" + strings.ToLower(name)
			if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE " + table); err != nil {
					t.Error(err)
				}
			})
			if _, err := db.Exec("INSERT INTO " + table + " VALUES(7)"); err != nil {
				t.Fatal(err)
			}
			resources = append(resources, engine.Resource{Table: table, PublicName: name, Fields: []string{"id"}})
		}
		calls := 0
		sub := gateway.Subgraph{Keys: map[string]string{"fed_users": ""}, Authorize: func(context.Context) error { calls++; return nil }}
		cfg := engine.Config{Resources: resources, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{func(s *engine.Schema) error {
			for _, name := range []string{"myService", "entities"} {
				if err := s.Query(name, gql.Field{Type: gql.String}, func(gql.ResolveParams, engine.Runner) (any, error) { return name, nil }); err != nil {
					return err
				}
			}
			return nil
		}}}
		build := func() *engine.Engine {
			api, err := engine.New(ctx, db, d.dialect, cfg)
			if err != nil {
				t.Fatal(err)
			}
			return api
		}
		plain := build()
		cfg.Extensions = append(cfg.Extensions, sub.Register)
		api := build()
		var previous string
		for _, q := range []string{docs[46], tokens[111]} {
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, counter, q, "", nil)
			if len(r.Errors) > 0 || counter.statements != 0 {
				t.Fatal(q, r.Errors, counter.statements)
			}
			text := r.Data.(obj)["_service"].(obj)["sdl"].(string)
			if !strings.Contains(text, `type Users @key(fields: "id")`) || previous != "" && previous != text {
				t.Fatal("unexpected service SDL")
			}
			previous = text
		}
		for _, tc := range []struct{ name, q string }{{"users", docs[106]}, {"serviceEntries", strings.Replace(docs[107], "_service_entries", "serviceEntries", 1)}} {
			var id string
			query := "SELECT id FROM fed_" + strings.ToLower(tc.name)
			if err := db.QueryRow(query).Scan(&id); err != nil {
				t.Fatal(err)
			}
			checkListResult(t, db, api, query, tc.q, nil, obj{tc.name: []obj{{"id": id}}})
		}
		for _, q := range []string{docs[108], docs[109], tokens[112], tokens[115]} {
			q = strings.Replace(q, "my_service", "myService", 1)
			name := "entities"
			if strings.Contains(q, "myService") {
				name = "myService"
			}
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, counter, q, "", nil)
			if counter.statements != 0 || len(r.Errors) != 0 || !reflect.DeepEqual(r.Data, obj{name: name}) {
				t.Fatal(q, r.Errors, r.Data)
			}
		}
		for _, q := range []string{docs[110], tokens[113], tokens[114]} {
			a, b := rejectDocument(t, db, plain, q), rejectDocument(t, db, api, q)
			if q != tokens[113] && a != b || q == tokens[113] && !strings.HasPrefix(b, `Cannot query field "_serviceX"`) {
				t.Fatal(q, a, b)
			}
		}
		if calls != 2 {
			t.Fatal("unexpected protocol dispatch", calls)
		}
		var id string
		if err := db.QueryRow("SELECT id FROM fed_users").Scan(&id); err != nil {
			t.Fatal(err)
		}
		vars := obj{"r": []any{obj{"__typename": "Users", "id": id}, obj{"__typename": "Users", "id": "8"}}}
		checkListResult(t, db, api, "entities", docs[86], vars, obj{"_entities": []any{obj{"__typename": "Users"}, nil}})
		if calls != 3 {
			t.Fatal("entity dispatch count", calls)
		}
	})
}
