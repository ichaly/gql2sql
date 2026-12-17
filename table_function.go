package gql2sql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// TableFunction registers a trusted, read-only function in the resource's
// schema. Filters lists the source columns used to select rows.
type TableFunction struct {
	Name, Description string
	Args              []FunctionArgument
	Filters           []string
	// For a distinct result shape, Fields is the public allowlist and Key
	// optionally identifies a unique, non-null column for cursor pagination.
	Fields []string
	Key    string
	// JSONKeys registers typed members of independently declared result columns.
	JSONKeys map[string]map[string]JSONKey
}

// FunctionArgument is required. Position matches the database signature.
type FunctionArgument struct {
	Name, Description string
	Type              gql.Input
}

type functionSource struct {
	name    string
	args    []FunctionArgument
	filters []string
	call    func([]string) string
}

func (my *tableSchema) functionRoot(ctx context.Context, db *sql.DB, d catalog.Dialect, name string, f TableFunction, build func(*model, map[string]string) (*tableSchema, error)) (*tableSchema, error) {
	dialect, ok := d.(catalog.TableFunctions)
	if !ok || !my.model.allows("list") || !publicField(name) || !identifier.MatchString(f.Name) || f.Description == "" || f.Filters == nil {
		return nil, fmt.Errorf("invalid or unsupported table function %q", name)
	}
	for _, col := range f.Filters {
		if my.model.types[col] == nil {
			return nil, fmt.Errorf("%s: unknown filter column %q", name, col)
		}
	}
	types := make([]string, len(f.Args))
	for i, a := range f.Args {
		switch a.Type {
		case gql.ID, gql.Int, gql.Float, gql.Boolean, gql.String:
			types[i] = a.Type.Name()
		default:
			if obj, ok := a.Type.(*gql.InputObject); !ok || obj == nil {
				return nil, fmt.Errorf("%s: unsupported argument %q", name, a.Name)
			}
			types[i] = "Object"
		}
	}
	source, err := dialect.TableFunction(ctx, db, my.model.Table, f.Name, types)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	root := *my
	if source.Columns != nil {
		projected, err := my.functionResult(name, f, source.Columns)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		t, err := build(projected, nil)
		if err != nil {
			return nil, err
		}
		root = *t
	} else {
		if f.Fields != nil || f.Key != "" || f.JSONKeys != nil {
			return nil, fmt.Errorf("%s: table rows use the registered resource fields", name)
		}
		root.args = maps.Clone(my.args)
	}
	delete(root.args, "id")
	for _, a := range f.Args {
		if !publicField(a.Name) || slices.Contains([]string{"id", "direction", "search", "after", "before", "distinct", "bucket", "timeZone", "follow", "unrestricted"}, a.Name) || root.args[a.Name] != nil || a.Description == "" {
			return nil, fmt.Errorf("%s: invalid argument %q", name, a.Name)
		}
		root.args[a.Name] = inputArg(required(a.Type), a.Description)
	}
	root.function = &functionSource{name, slices.Clone(f.Args), slices.Clone(f.Filters), source.Call}
	return &root, nil
}

func (my *tableSchema) functionResult(name string, f TableFunction, cols []catalog.Column) (*model, error) {
	base := my.model
	r := Resource{Name: base.Name, Table: base.Table, PublicName: name, Fields: f.Fields, JSONKeys: f.JSONKeys, View: &View{Key: f.Key}, Tenant: base.Tenant, PartitionKey: base.PartitionKey}
	for _, op := range []string{"list", "stats", "count"} {
		if base.allows(op) {
			r.Operations = append(r.Operations, op)
		}
	}
	for _, field := range f.Fields {
		if base.columns[field].Name != "" && (base.types[field] == nil || base.TextInputs[field].Key != nil) {
			return nil, fmt.Errorf("unavailable source column %s", field)
		}
	}
	if err := r.checkView(cols); err != nil {
		return nil, err
	}
	if err := infer(&r, cols, nil); err != nil {
		return nil, err
	}
	m, err := describe(cols, r, base.analytics, false)
	if err != nil {
		return nil, err
	}
	m.typeName = strcase.ToPascal(name)
	m.implicitPartition = m.implicitPartition || base.implicitPartition
	return m, nil
}

func (my *functionSource) values(args map[string]any) ([]any, error) {
	values := make([]any, len(my.args))
	for i, a := range my.args {
		v := args[a.Name]
		if v == nil {
			return nil, fmt.Errorf("%s requires %s", my.name, a.Name)
		}
		if _, ok := a.Type.(*gql.InputObject); ok {
			data, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			v = string(data)
		}
		values[i] = v
	}
	return values, nil
}
