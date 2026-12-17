package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func TestExternalMutation(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE labels(id INTEGER PRIMARY KEY,name VARCHAR(30))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE labels") })
		exec(t, db, "INSERT INTO labels VALUES(1,'before')")
		calls := 0
		cfg := engine.Config{Resources: []engine.Resource{{Table: "labels", Fields: []string{"id", "name"}, Writable: []string{"name"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{func(s *engine.Schema) error {
			return s.ExternalMutation("sendLabel", "Send", nil, gql.Fields{"sent": {Type: gql.Boolean}}, func(p gql.ResolveParams) (any, error) {
				calls++
				return map[string]any{"sent": true}, nil
			})
		}}}
		e := setup(t, db, d, &cfg)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		old := db.Stats().MaxOpenConnections
		db.SetMaxOpenConns(1)
		defer db.SetMaxOpenConns(old)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		const single = `mutation{alias:sendLabel{sent}}`
		if res := e.ExecuteOn(ctx, tx, single, "", nil); len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Message, "outside SQL transactions") {
			t.Fatal(res)
		}
		for _, doc := range []string{
			`mutation{a:sendLabel{sent} b:sendLabel{sent}}`,
			`mutation{labels(id:1,update:{name:"after"}){id} ...Remote} fragment Remote on Mutation{sendLabel{sent}}`,
			`mutation{... on Mutation{sendLabel{sent}} labels(id:1,update:{name:"after"}){id}}`,
		} {
			res := e.Execute(ctx, doc, "", nil)
			if len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Message, "external mutation must execute alone") || res.Data != nil || calls != 0 {
				t.Fatal(doc, res.Errors, calls)
			}
		}
		waits := db.Stats().WaitCount
		data, _ := json.Marshal(success(t, e.Execute(ctx, single, "", nil)))
		if string(data) != `{"alias":{"sent":true}}` || calls != 1 || db.Stats().WaitCount != waits {
			t.Fatal(string(data), calls)
		}
		var name string
		if err = tx.QueryRow("SELECT name FROM labels WHERE id=1").Scan(&name); err != nil || name != "before" {
			t.Fatal(name, err)
		}
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		cfg.ReadOnly = true
		if res := setup(t, db, d, &cfg).Execute(ctx, single, "", nil); len(res.Errors) == 0 || calls != 1 {
			t.Fatal(res, calls)
		}
	})
}
