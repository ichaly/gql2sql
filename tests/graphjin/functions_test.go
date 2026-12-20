package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
)

func checkScalarFunctions(t *testing.T, db *sql.DB, api *engine.Engine, schema clientSchema, cases inventory) {
	var name string
	var hot bool
	if err := db.QueryRowContext(t.Context(), `SELECT name,EXISTS(SELECT 1 FROM hot_products WHERE product_id=p.id) FROM products p WHERE p.id=51`).Scan(&name, &hot); err != nil || !hot || name != "Product 51" {
		t.Fatal(err, hot, name)
	}
	for _, suffix := range []string{"Fields", "FieldsArgList", "AndDirectives"} {
		fn := "Example_queryWithFunction" + suffix
		op := explicitSample(t, schema, cases, fn)
		var value any = hot
		if suffix == "AndDirectives" {
			value = nil
		}
		type row = map[string]any
		checkListResult(t, db, api, fn, op.query, op.vars, row{"products": []row{{"id": 51, "name": name, "is_hot_product": value}}})
		cases.verified(t, fn)
	}
}

// Require rejection on the original VOLATILE declarations. Execute the same
// bodies on the reviewed STABLE copy and retain every upstream output check.
func checkStableTableFunctions(t *testing.T, original *sql.DB, inv inventory) {
	dsn := os.Getenv("GRAPHJIN_TEST_FUNCTIONS")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL function fixture")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	type blockEmail struct{}
	config := engine.Config{NumericScalars: true, Discovery: &engine.Discovery{}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if ctx.Value(blockEmail{}) == true && slices.Contains(a.Fields(), "email") {
			return engine.Grant{}, fmt.Errorf("blocked email")
		}
		return engine.Grant{}, nil
	}}
	id := func(name string) engine.FunctionArgument {
		return engine.FunctionArgument{Name: name, Type: gql.ID, Description: name}
	}
	functions := map[string]engine.TableFunction{}
	for _, spec := range []struct {
		table, name string
		fields      []string
		args        []engine.FunctionArgument
	}{
		{"products", "get_oldest5_products", []string{"id", "name"}, nil},
		{"users", "get_oldest_users", []string{"id", "full_name", "tag_name"}, []engine.FunctionArgument{{Name: "userCount", Type: gql.Int, Description: "人数"}, {Name: "tag", Type: gql.String, Description: "标签"}}},
		{"products", "get_product", []string{"id", "name"}, []engine.FunctionArgument{id("productId")}},
		{"users", "get_users_up_to", nil, []engine.FunctionArgument{id("maxId")}},
		{"products", "get_products_up_to", nil, []engine.FunctionArgument{id("maxId")}},
		{"users", "get_user_row", nil, []engine.FunctionArgument{id("userId")}},
	} {
		r := fixtureResource(config.Discovery, spec.table)
		if r.Functions == nil {
			r.Functions = map[string]engine.TableFunction{}
		}
		fn := engine.TableFunction{Name: spec.name, Description: spec.name, Fields: spec.fields, Args: spec.args, Filters: []string{"id"}}
		r.Functions[strcase.ToCamel(spec.name)] = fn
		functions[spec.name] = fn
	}
	fixtureResource(config.Discovery, "users").Functions["processUserData"] = dataFunction()
	// The copy must differ only in volatility, not in the function body.
	const metadata = `SELECT prosrc,provolatile FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname=$1`
	for _, r := range config.Discovery.Overrides {
		for key, fn := range r.Functions {
			var before, after, initial, current string
			if err := original.QueryRowContext(ctx, metadata, fn.Name).Scan(&before, &initial); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRowContext(ctx, metadata, fn.Name).Scan(&after, &current); err != nil || before != after || initial != "v" || current != "s" {
				t.Fatal(fn.Name, err, initial, current)
			}
			one := config
			one.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: r.Table, Functions: map[string]engine.TableFunction{key: fn}}}}
			if _, err := engine.New(ctx, original, postgres.Dialect{}, one); err == nil || !strings.Contains(err.Error(), "expected accessible stable invoker row function "+fn.Name) {
				t.Fatal(fn.Name, err)
			}
		}
	}
	api, err := engine.New(ctx, db, postgres.Dialect{}, config)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	// The upstream regression (#521) has no Output comment. Compare against
	// a separate parameterized SQL projection, without calling the function.
	t.Run(dataCase, func(t *testing.T) { checkDataFunction(t, db, api, schema, inv, "postgres") })
	// These independent projections use the seed tables directly. The pinned
	// get_product body compares p.id with its own id, so the outer limit applies.
	controls := map[string]string{
		"get_oldest5_products": "SELECT id,name FROM products ORDER BY id LIMIT 3",
		"get_oldest_users":     "SELECT id,full_name,'boo' AS tag_name FROM users ORDER BY id LIMIT 2",
		"get_product":          "SELECT id,name FROM products ORDER BY id LIMIT 2",
		"get_users_up_to":      "SELECT id,full_name,email FROM users WHERE id<=2",
		"get_products_up_to":   "SELECT id,name,tags FROM products WHERE id<=2 AND 'Tag 1'=ANY(tags) ORDER BY id LIMIT 1",
		"get_user_row":         "SELECT id,full_name FROM users WHERE id=3",
	}
	count := 0
	for _, s := range inv.samples {
		blocked := s.function == "Example_queryWithFunctionReturningTableBlockedColumn"
		if s.path != "tests/query_pg_test.go" || len(s.want) == 0 && !blocked {
			continue
		}
		doc, err := parser.Parse(parser.ParseParams{Source: s.query})
		if err != nil || len(doc.Definitions) != 1 {
			continue
		}
		op, ok := doc.Definitions[0].(*ast.OperationDefinition)
		if !ok || len(op.SelectionSet.Selections) != 1 {
			continue
		}
		f, ok := op.SelectionSet.Selections[0].(*ast.Field)
		if !ok {
			continue
		}
		fn, ok := functions[f.Name.Value]
		if !ok {
			continue
		}
		count++
		t.Run(s.function, func(t *testing.T) {
			// Expand the test protocol's args object using the registered signature.
			// The normal introspection translator handles names, variables and filters.
			for i, arg := range f.Arguments {
				if arg.Name.Value != "args" {
					continue
				}
				obj, ok := arg.Value.(*ast.ObjectValue)
				if !ok {
					t.Fatal("expected argument object")
				}
				args := append(f.Arguments[:i:i], f.Arguments[i+1:]...)
				for _, pair := range obj.Fields {
					name := strcase.ToCamel(pair.Name.Value)
					for j, a := range fn.Args {
						if pair.Name.Value == fmt.Sprintf("a%d", j) {
							name = a.Name
						}
					}
					args = append(args, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: name}), Value: pair.Value}))
				}
				f.Arguments = args
				break
			}
			q, err := schema.translateDocument(doc, s.vars, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(context.WithValue(ctx, blockEmail{}, blocked), c, q, "", s.vars)
			if blocked {
				if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil || c.statements != 0 {
					t.Fatal(q, r.Errors, c.statements)
				}
				inv.verified(t, s.function)
				return
			}
			if len(r.Errors) != 0 || c.statements != 1 {
				t.Fatal(q, r.Errors, c.statements)
			}
			data, err := json.Marshal(r.Data)
			if v := result(data, err, s.want); v.status != "matched" {
				t.Fatal(q, v, string(data))
			}
			var ref []byte
			control := "SELECT json_build_object($1::text,json_agg(x ORDER BY x.id)) FROM (" + controls[fn.Name] + ") x"
			if err := original.QueryRowContext(ctx, control, fn.Name).Scan(&ref); err != nil {
				t.Fatal(err)
			}
			if v := result(data, nil, ref); v.status != "matched" {
				t.Fatal(q, v, string(data), string(ref))
			}
			inv.verified(t, s.function)
		})
	}
	t.Run("excludedColumn", func(t *testing.T) {
		// A deployment-wide exclusion must also disappear from the function's row type.
		d := *config.Discovery
		d.Exclude = []string{"*.tag_name"}
		restricted := config
		restricted.Discovery = &d
		if _, err := engine.New(ctx, db, postgres.Dialect{}, restricted); err == nil || !strings.Contains(err.Error(), "get_oldest_users.tag_name") {
			t.Fatal("explicit result exposed blocked column", err)
		}
		d.Exclude = []string{"*.email"}
		api, err := engine.New(ctx, db, postgres.Dialect{}, restricted)
		if err != nil {
			t.Fatal(err)
		}
		public, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"users", "getUsersUpTo", "getUserRow"} {
			for i, view := range []clientSchema{schema, public} {
				root, ok := findField(view["Query"].Fields, name)
				if !ok {
					t.Fatal(name)
				}
				fields := view[root.Type.base()].Fields
				_, email := findField(fields, "email")
				if _, id := findField(fields, "id"); !id || email != (i == 0) {
					t.Fatal("unexpected fields", name, email)
				}
			}
		}
		counter := &queryCounter{Runner: db}
		for _, q := range []string{
			"{getUsersUpTo(maxId:2){alias:email}}",
			"{getUsersUpTo(maxId:2,where:{email:{eq:\"a\"}}){id}}",
			"{getUsersUpTo(maxId:2,orderBy:{email:asc}){id}}",
		} {
			if r := api.ExecuteOn(ctx, counter, q, "", nil); len(r.Errors) == 0 || counter.statements != 0 {
				t.Fatal(q, r.Errors, counter.statements)
			}
		}
		var want []byte
		if err := db.QueryRowContext(ctx, `SELECT json_build_object('getUsersUpTo',json_agg(json_build_object('id',id) ORDER BY id)) FROM users WHERE id <= $1`, 2).Scan(&want); err != nil {
			t.Fatal(err)
		}
		r := api.ExecuteOn(ctx, counter, "{getUsersUpTo(maxId:2,orderBy:{id:asc}){id}}", "", nil)
		data, err := json.Marshal(r.Data)
		if v := result(data, err, want); len(r.Errors) != 0 || counter.statements != 1 || v.status != "matched" {
			t.Fatal(r.Errors, counter.statements, v, string(data))
		}
	})
	if count != 8 {
		t.Fatalf("expected eight table-function documents, got %d", count)
	}
}
