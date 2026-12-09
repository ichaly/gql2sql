package gql2sql

import (
	"errors"
	"slices"

	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
)

// Management provides optional, independently authorized configuration operations.
type Management struct{ Queries, Mutations gql.Fields }

func ManagementField(name string) bool {
	switch name {
	case "engineConfig", "engineCatalog", "engineConfigHistory", "previewEngineConfig", "saveEngineConfigDraft", "publishEngineConfig", "restoreEngineConfig":
		return true
	}
	return false
}

// rootKinds follows fragments and uses field names rather than response aliases.
func rootKinds(doc *ast.Document, op *ast.OperationDefinition) (admin, business int) {
	fragments := map[string]*ast.SelectionSet{}
	for _, def := range doc.Definitions {
		if f, ok := def.(*ast.FragmentDefinition); ok {
			fragments[f.Name.Value] = f.SelectionSet
		}
	}
	var visit func(*ast.SelectionSet)
	visit = func(set *ast.SelectionSet) {
		if set == nil {
			return
		}
		for _, s := range set.Selections {
			switch n := s.(type) {
			case *ast.Field:
				if ManagementField(n.Name.Value) {
					admin++
				} else {
					business++
				}
			case *ast.FragmentSpread:
				visit(fragments[n.Name.Value])
			case *ast.InlineFragment:
				visit(n.SelectionSet)
			}
		}
	}
	visit(op.SelectionSet)
	return
}

// Fields lists the publicly generated business coordinates for schema previews.
func (my *Engine) Fields() []string {
	var fields []string
	for name, t := range my.schema.TypeMap() {
		if len(name) > 1 && name[:2] == "__" {
			continue
		}
		if obj, ok := t.(*gql.InputObject); ok {
			for f := range obj.Fields() {
				fields = append(fields, name+"."+f)
			}
		}
		if obj, ok := t.(*gql.Object); ok {
			for f := range obj.Fields() {
				if !ManagementField(f) {
					fields = append(fields, name+"."+f)
				}
			}
		}
	}
	slices.Sort(fields)
	return fields
}

type PublicResource struct {
	Table, Name, Tenant string
	Fields, Output      []string
}

// PublicResources returns the tables and fields of the constructed schema.
func (my *Engine) PublicResources() []PublicResource {
	out := slices.Clone(my.resources)
	for i := range out {
		out[i].Fields = slices.Clone(out[i].Fields)
		out[i].Output = slices.Clone(out[i].Output)
	}
	return out
}

// CheckManagementMutations also guards distributed plans before they can split a mixed operation.
func CheckManagementMutations(query string) error {
	if err := checkTokens(query); err != nil {
		return err
	}
	doc, err := parser.Parse(parser.ParseParams{Source: query})
	if err != nil {
		return err
	}
	if err = budget(doc); err != nil {
		return err
	}
	for _, def := range doc.Definitions {
		if op, ok := def.(*ast.OperationDefinition); ok && op.Operation == ast.OperationTypeMutation {
			n, b := rootKinds(doc, op)
			if n > 0 && (n != 1 || b != 0) {
				return errors.New("configuration mutation must execute alone")
			}
		}
	}
	return nil
}
