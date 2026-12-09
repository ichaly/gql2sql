package gql2sql

import (
	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
)

// Only the immediate projection is needed here. GraphQL handles output
// completion and aliases; loaders sharing a field are called once per page.
func selectedFields(info gql.ResolveInfo) map[string][]*ast.Field {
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
				if included(n.Directives, info.VariableValues) {
					visit(n.SelectionSet)
				}
			case *ast.FragmentSpread:
				name := n.Name.Value
				if !seen[name] && included(n.Directives, info.VariableValues) {
					seen[name] = true
					visit(info.Fragments[name].(*ast.FragmentDefinition).SelectionSet)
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

// Projects reports whether the requested object field is selected after resolving fragments and directives.
func Projects(info gql.ResolveInfo, name string) bool { return len(selectedFields(info)[name]) != 0 }
