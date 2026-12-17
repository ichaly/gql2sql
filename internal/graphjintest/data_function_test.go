package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
	"github.com/mattn/go-sqlite3"
)

const dataCase = "Example_queryFunctionWithJsonbParam"

func dataFunction() engine.TableFunction {
	userData := gql.NewInputObject(gql.InputObjectConfig{Name: "UserDataInput", Fields: gql.InputObjectConfigFieldMap{
		"field": {Type: gql.NewNonNull(gql.String)}, "value": {Type: gql.NewNonNull(gql.Int)},
	}})
	return engine.TableFunction{Name: "process_user_data", Description: "处理用户数据", Filters: []string{"id"}, Fields: []string{"id", "result_data"},
		Args:     []engine.FunctionArgument{{Name: "userId", Type: gql.ID, Description: "用户编号"}, {Name: "userData", Type: userData, Description: "用户数据"}},
		JSONKeys: map[string]map[string]engine.JSONKey{"result_data": {"field": {Type: gql.String}, "value": {Type: gql.Int}}},
	}
}

// Only the test host knows the exact result columns of its JSON-returning
// database functions. PostgreSQL obtains them directly from pg_proc.
type dataSource struct{ call func([]string) string }
type mysqlData struct {
	mysql.Dialect
	dataSource
}
type sqliteData struct {
	sqlite.Dialect
	dataSource
}

func (my dataSource) TableFunction(_ context.Context, _ *sql.DB, table, name string, types []string) (catalog.Function, error) {
	if table != "users" || name != "process_user_data" || !slices.Equal(types, []string{"ID", "Object"}) {
		return catalog.Function{}, fmt.Errorf("unexpected signature %s.%s%v", table, name, types)
	}
	return catalog.Function{Columns: []catalog.Column{{Name: "id", Type: "bigint", View: true}, {Name: "result_data", Type: "json", View: true}}, Call: my.call}, nil
}

func checkPortableData(t *testing.T, d database, cases inventory, dsn string) {
	ctx := t.Context()
	db, err := sql.Open(d.driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	switch d.name {
	case "mysql":
		if _, err = db.ExecContext(ctx, `CREATE FUNCTION process_user_data(user_id BIGINT,user_data JSON) RETURNS JSON DETERMINISTIC NO SQL SQL SECURITY INVOKER RETURN JSON_ARRAY(JSON_OBJECT('id',user_id,'result_data',user_data))`); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := db.Exec("DROP FUNCTION process_user_data"); err != nil {
				t.Error(err)
			}
		}()
		d.dialect = mysqlData{dataSource: dataSource{func(args []string) string {
			return "JSON_TABLE(process_user_data(" + args[0] + "," + args[1] + "),'$[*]' COLUMNS (id BIGINT PATH '$.id',result_data JSON PATH '$.result_data'))"
		}}}
	case "sqlite":
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = conn.Raw(func(c any) error {
			return c.(*sqlite3.SQLiteConn).RegisterFunc("process_user_data", func(id int64, data string) (string, error) {
				b, err := json.Marshal([]map[string]any{{"id": id, "result_data": json.RawMessage(data)}})
				return string(b), err
			}, true)
		})
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		d.dialect = sqliteData{dataSource: dataSource{func(args []string) string {
			return "(SELECT json_extract(value,'$.id') AS id,json_extract(value,'$.result_data') AS result_data FROM json_each(process_user_data(CAST(" + args[0] + " AS INTEGER)," + args[1] + ")))"
		}}}
	default:
		t.Fatal(d.name)
	}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "users", Fields: []string{"id"}, Functions: map[string]engine.TableFunction{"processUserData": dataFunction()}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, OnError: func(_ context.Context, err error) { t.Error(err) }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	checkDataFunction(t, db, api, schema, cases, d.name)
}

func checkDataFunction(t *testing.T, db *sql.DB, api *engine.Engine, schema clientSchema, cases inventory, dialect string) {
	op := explicitSample(t, schema, cases, dataCase)
	input, err := json.Marshal(op.vars["userData"])
	if err != nil || string(input) == "null" {
		t.Fatal(err)
	}
	control := map[string]string{
		"postgres": `SELECT json_build_object('process_user_data',json_build_array(json_build_object('id',1,'result_data',$1::jsonb)))`,
		"mysql":    `SELECT JSON_OBJECT('process_user_data',JSON_ARRAY(JSON_OBJECT('id',1,'result_data',CAST(? AS JSON))))`,
		"sqlite":   `SELECT json_object('process_user_data',json_array(json_object('id',1,'result_data',json(?))))`,
	}
	var want []byte
	if err = db.QueryRowContext(t.Context(), control[dialect], string(input)).Scan(&want); err != nil {
		t.Fatal(err)
	}
	for doc, expected := range map[string][]byte{
		op.query: want,
		`query($userData:UserDataInput!){processUserData(userId:1,userData:$userData,where:{resultData:{value:{gt:100}}}){field value}}`: []byte(`{"processUserData":[{"field":"Alex","value":123}]}`),
		`query($userData:UserDataInput!){processUserData(userId:1,userData:$userData,where:{resultData:{value:{gt:123}}}){field value}}`: []byte(`{"processUserData":[]}`),
	} {
		c := &queryCounter{Runner: db}
		r := api.ExecuteOn(t.Context(), c, doc, "", op.vars)
		data, err := json.Marshal(r.Data)
		if v := result(data, err, expected); len(r.Errors) != 0 || c.statements != 1 || v.status != "matched" {
			t.Fatal(doc, r.Errors, c.statements, v, string(data))
		}
	}
	cases.verified(t, dataCase)
}
