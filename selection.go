package gql2sql

import (
	"errors"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// Only the immediate projection is needed here. GraphQL handles output
// completion and aliases; loaders sharing a field are called once per page.
type selection map[string][]*ast.Field

func (my selection) collect(info gql.ResolveInfo, table *tableSchema) selection {
	matches := func(cond *ast.Named) bool {
		if table == nil || cond == nil || cond.Name.Value == table.row.Name() {
			return true
		}
		typ := info.Schema.Type(cond.Name.Value)
		return gql.IsAbstractType(typ) && info.Schema.IsPossibleType(typ, table.row)
	}
	seen := map[string]bool{}
	var visit func(*ast.SelectionSet)
	visit = func(set *ast.SelectionSet) {
		if set == nil {
			return
		}
		for _, item := range set.Selections {
			switch n := item.(type) {
			case *ast.Field:
				if included(n.Directives, info.VariableValues) {
					name := n.Name.Value
					if table != nil {
						name = table.column(name)
					}
					my[name] = append(my[name], n)
				}
			case *ast.InlineFragment:
				if matches(n.TypeCondition) && included(n.Directives, info.VariableValues) {
					visit(n.SelectionSet)
				}
			case *ast.FragmentSpread:
				name := n.Name.Value
				if !seen[name] && included(n.Directives, info.VariableValues) {
					seen[name] = true
					fragment := info.Fragments[name].(*ast.FragmentDefinition)
					if matches(fragment.TypeCondition) {
						visit(fragment.SelectionSet)
					}
				}
			}
		}
	}
	for _, f := range info.FieldASTs {
		visit(f.SelectionSet)
	}
	return my
}

func argument(args []*ast.Argument, name string) ast.Value {
	for _, arg := range args {
		if arg.Name.Value == name {
			return arg.Value
		}
	}
	return nil
}

func included(ds []*ast.Directive, vars map[string]any) bool {
	for _, d := range ds {
		if name := d.Name.Value; name == "skip" || name == "include" {
			value, _ := inputLiteral(argument(d.Arguments, "if"), gql.Boolean, vars)
			enabled, _ := value.(bool)
			if name == "skip" && enabled || name == "include" && !enabled {
				return false
			}
		}
	}
	return true
}

// Only repeated fields need grouping. Fragments with the same alias share a projection.
func fieldAliases(fields []*ast.Field) [][]*ast.Field {
	if len(fields) == 1 {
		return [][]*ast.Field{fields}
	}
	aliases := map[string][]*ast.Field{}
	for _, field := range fields {
		name := responseName(field)
		aliases[name] = append(aliases[name], field)
	}
	return mapSlice(sortedKeys(aliases), func(name string) []*ast.Field { return aliases[name] })
}

// Projection resolves fragments and directives once for all field checks in a resolver.
func Projection(info gql.ResolveInfo) func(string) bool {
	fields := selection{}.collect(info, nil)
	return func(name string) bool { return len(fields[name]) != 0 }
}

// Nested selections are compiled before graphql-go invokes their resolvers.
// Use their declared input types for the same enum, scalar and list coercion.
func nestedArguments(field *ast.Field, vars map[string]any, defs gql.FieldConfigArgument) map[string]any {
	args := map[string]any{}
	for _, a := range field.Arguments {
		if d := defs[a.Name.Value]; d != nil {
			if value, ok := inputLiteral(a.Value, d.Type, vars); ok {
				args[a.Name.Value] = value
			}
		}
	}
	return args
}

func inputLiteral(v ast.Value, t gql.Input, vars map[string]any) (any, bool) {
	if v == nil {
		return nil, false
	}
	if _, ok := v.(*ast.NullValue); ok {
		return nil, true
	}
	if variable, ok := v.(*ast.Variable); ok {
		value, exists := vars[variable.Name.Value]
		return value, exists
	}
	switch d := t.(type) {
	case *gql.NonNull:
		return inputLiteral(v, d.OfType, vars)
	case *gql.List:
		nodes := []ast.Value{v}
		if list, ok := v.(*ast.ListValue); ok {
			nodes = list.Values
		}
		values := make([]any, len(nodes))
		for i, node := range nodes {
			values[i], _ = inputLiteral(node, d.OfType, vars)
		}
		return values, true
	case *gql.InputObject:
		obj, ok := v.(*ast.ObjectValue)
		if !ok {
			return nil, false
		}
		values := map[string]any{}
		for _, f := range obj.Fields {
			if def := d.Fields()[f.Name.Value]; def != nil {
				if item, exists := inputLiteral(f.Value, def.Type, vars); exists {
					values[f.Name.Value] = item
				}
			}
		}
		return values, true
	case interface{ ParseLiteral(ast.Value) any }:
		return d.ParseLiteral(v), true
	}
	return nil, false
}

// GraphQL omits an optional input field when its variable is absent.
// A requested count check or nested write must never silently disappear.
func checkRelatedInput(value ast.Value, input any, links bool) error {
	obj, ok := value.(*ast.ObjectValue)
	if !ok {
		return nil
	}
	data, _ := input.(map[string]any)
	for _, field := range obj.Fields {
		name := field.Name.Value
		if !links && name != "expectedCount" && name != "related" && name != "changes" {
			continue
		}
		if data[name] == nil {
			return errors.New(name + " cannot be null or missing")
		}
		if err := checkRelatedInput(field.Value, data[name], !links); err != nil {
			return err
		}
	}
	return nil
}

// Some coercion paths omit null arguments. A requested lookup must never
// silently become an unbounded read or a predicate-based write.
func checkSelector(info gql.ResolveInfo, args map[string]any, write bool) error {
	changes := write && args["changes"] != nil
	for _, field := range info.FieldASTs {
		for _, arg := range field.Arguments {
			name := arg.Name.Value
			switch name {
			case "related", "attach", "detach", "returning", "expectedCount":
				if !write {
					continue
				}
				if args[name] == nil {
					return errors.New(name + " cannot be null or missing")
				}
				if name == "related" {
					if err := checkRelatedInput(arg.Value, args[name], true); err != nil {
						return err
					}
				}
			case "where":
				if changes && args[name] == nil {
					return errors.New("changes where cannot be null or missing")
				}
			case "id":
				switch {
				case changes:
					return errors.New("changes already specify primary keys")
				case args[name] == nil:
					return errors.New("id cannot be null or missing")
				case !write && len(field.Arguments) != 1:
					return errors.New("id cannot be combined with other arguments")
				case write && argument(field.Arguments, "where") != nil:
					return errors.New("id and where are mutually exclusive")
				}
			}
		}
	}
	return nil
}
