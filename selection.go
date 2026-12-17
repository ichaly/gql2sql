package gql2sql

import (
	"errors"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// Only the immediate projection is needed here. GraphQL handles output
// completion and aliases; loaders sharing a field are called once per page.
func selectedFields(info gql.ResolveInfo) map[string][]*ast.Field {
	return fieldsFor(info, nil)
}
func fieldsFor(info gql.ResolveInfo, runtime *gql.Object) map[string][]*ast.Field {
	matches := func(cond *ast.Named) bool {
		if runtime == nil || cond == nil || cond.Name.Value == runtime.Name() {
			return true
		}
		switch typ := info.Schema.Type(cond.Name.Value).(type) {
		case *gql.Union:
			return info.Schema.IsPossibleType(typ, runtime)
		case *gql.Interface:
			return info.Schema.IsPossibleType(typ, runtime)
		}
		return false
	}
	fields, seen := map[string][]*ast.Field{}, map[string]bool{}
	var visit func(*ast.SelectionSet)
	visit = func(set *ast.SelectionSet) {
		if set == nil {
			return
		}
		for _, item := range set.Selections {
			switch n := item.(type) {
			case *ast.Field:
				if included(n.Directives, info.VariableValues) {
					fields[n.Name.Value] = append(fields[n.Name.Value], n)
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
	return fields
}
func included(ds []*ast.Directive, vars map[string]any) bool {
	for _, d := range ds {
		name := d.Name.Value
		if name != "include" && name != "skip" {
			continue
		}
		for _, a := range d.Arguments {
			if a.Name.Value != "if" {
				continue
			}
			var enabled bool
			switch v := a.Value.(type) {
			case *ast.BooleanValue:
				enabled = v.Value
			case *ast.Variable:
				enabled, _ = vars[v.Name.Value].(bool)
			}
			if name == "skip" && enabled || name == "include" && !enabled {
				return false
			}
		}
	}
	return true
}

// Projection resolves fragments and directives once for all field checks in a resolver.
func Projection(info gql.ResolveInfo) func(string) bool {
	fields := selectedFields(info)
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
	case *gql.Scalar:
		return d.ParseLiteral(v), true
	case *gql.Enum:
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
	for _, field := range info.FieldASTs {
		for _, arg := range field.Arguments {
			if write && args[arg.Name.Value] == nil {
				switch arg.Name.Value {
				case "related", "attach", "detach", "returning", "expectedCount":
					return errors.New(arg.Name.Value + " cannot be null or missing")
				}
			}
			if write && arg.Name.Value == "related" {
				if err := checkRelatedInput(arg.Value, args["related"], true); err != nil {
					return err
				}
			}
			if write && args["changes"] != nil {
				switch arg.Name.Value {
				case "id":
					return errors.New("changes already specify primary keys")
				case "where":
					if args["where"] == nil {
						return errors.New("changes where cannot be null or missing")
					}
				}
				continue
			}
			if arg.Name.Value != "id" {
				continue
			}
			if args["id"] == nil {
				return errors.New("id cannot be null or missing")
			}
			if !write && len(field.Arguments) != 1 {
				return errors.New("id cannot be combined with other arguments")
			}
			if write {
				for _, other := range field.Arguments {
					if other.Name.Value == "where" {
						return errors.New("id and where are mutually exclusive")
					}
				}
			}
		}
	}
	return nil
}
