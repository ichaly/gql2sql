package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func TestActionJSONScalar(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE packets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(12),payload JSON)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE packets") })
		exec(t, db, `INSERT INTO packets VALUES(1,'A','[false,0,null]')`)
		cfg := engine.Config{Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil },
			Queries: map[string]engine.Action{"echo": {Resource: "Packets", Type: engine.JSONScalar(), Args: gql.FieldConfigArgument{"value": {Type: gql.NewNonNull(engine.JSONScalar())}},
				Run: func(_ context.Context, _ engine.Runner, _ engine.Grant, args map[string]any) (any, error) {
					return args["value"].(string), nil
				}}}}
		e := setup(t, db, d, &cfg)
		data, err := json.Marshal(success(t, e.Execute(t.Context(), `query($v:JSON!){echo(value:$v) inline:echo(value:{nested:[false,0,null]}) packets(id:1){payload}}`, "", map[string]any{"v": []any{false, 0, nil}})))
		if err != nil || string(data) != `{"echo":[false,0,null],"inline":{"nested":[false,0,null]},"packets":[{"payload":[false,0,null]}]}` {
			t.Fatal(string(data), err)
		}
	})
}
