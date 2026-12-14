package gql2sql

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/gqlerrors"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/lexer"
	"github.com/gql-go/graphql/language/source"
)

func failure(message string) *gql.Result {
	return &gql.Result{Errors: []gqlerrors.FormattedError{{Message: message}}}
}
func operation(doc *ast.Document, name string) (*ast.OperationDefinition, error) {
	var found *ast.OperationDefinition
	for _, def := range doc.Definitions {
		op, ok := def.(*ast.OperationDefinition)
		if !ok {
			continue
		}
		if name != "" && (op.Name == nil || op.Name.Value != name) {
			continue
		}
		if found != nil {
			return nil, errors.New("operation name required")
		}
		found = op
	}
	if found == nil {
		return nil, errors.New("unknown operation")
	}
	return found, nil
}

// Count expanded selections before validation, including introspection and
// fragments, so validation and execution share a bounded input contract.
func budget(doc *ast.Document) error {
	fragments := map[string]*ast.SelectionSet{}
	for _, d := range doc.Definitions {
		if f, ok := d.(*ast.FragmentDefinition); ok {
			fragments[f.Name.Value] = f.SelectionSet
		}
	}
	remaining := 2048
	var root string
	var walk func(*ast.SelectionSet, int, bool) error
	walk = func(set *ast.SelectionSet, depth int, subscriptionRoot bool) error {
		if set == nil {
			return nil
		}
		if depth > 24 {
			return errors.New("selection depth exceeds 24")
		}
		for _, sel := range set.Selections {
			remaining--
			if remaining < 0 {
				return errors.New("too many selections")
			}
			var child *ast.SelectionSet
			var directives []*ast.Directive
			childRoot := subscriptionRoot
			switch n := sel.(type) {
			case *ast.Field:
				child, directives, childRoot = n.SelectionSet, n.Directives, false
				if subscriptionRoot {
					name := n.Name.Value
					if strings.HasPrefix(name, "__") {
						return errors.New("subscription root cannot be an introspection field")
					}
					if n.Alias != nil {
						name = n.Alias.Value
					}
					if root != "" && root != name {
						return errors.New("subscription requires one root field")
					}
					root = name
				}
			case *ast.FragmentSpread:
				child, directives = fragments[n.Name.Value], n.Directives
			case *ast.InlineFragment:
				child, directives = n.SelectionSet, n.Directives
			}
			if subscriptionRoot {
				for _, d := range directives {
					if d.Name.Value == "skip" || d.Name.Value == "include" {
						return errors.New("conditional directives are invalid at the subscription root")
					}
				}
			}
			if err := walk(child, depth+1, childRoot); err != nil {
				return err
			}
		}
		return nil
	}
	for _, d := range doc.Definitions {
		switch n := d.(type) {
		case *ast.OperationDefinition:
			root = ""
			if err := walk(n.SelectionSet, 1, n.Operation == ast.OperationTypeSubscription); err != nil {
				return err
			}
		case *ast.FragmentDefinition:
			if err := walk(n.SelectionSet, 1, false); err != nil {
				return err
			}
		default:
			return errors.New("expected executable document")
		}
	}
	return nil
}

// Bound nesting before parsing deeply nested input literals or type references.
func checkTokens(doc string) error {
	lex := lexer.Lex(&source.Source{Body: []byte(doc), Name: "request"})
	depth := 0
	for i := 0; i < 8192; i++ {
		tok, err := lex(0)
		if err != nil {
			return err
		}
		switch tok.Kind {
		case lexer.EOF:
			return nil
		case lexer.BRACE_L, lexer.BRACKET_L, lexer.PAREN_L:
			depth++
			if depth > 64 {
				return errors.New("document nesting exceeds 64")
			}
		case lexer.BRACE_R, lexer.BRACKET_R, lexer.PAREN_R:
			depth--
			if depth < 0 {
				return errors.New("unmatched delimiter")
			}
		}
	}
	return errors.New("too many tokens")
}

// gql-go rejects T! with a default and applies nullable defaults even to an
// explicit null. For missing values its validator treats T = value as T!.
// Copy only the affected branch, keeping cached documents request-independent.
func variableDefaults(doc *ast.Document, vars map[string]any) *ast.Document {
	out := doc
	for i, def := range doc.Definitions {
		op, ok := def.(*ast.OperationDefinition)
		if !ok {
			continue
		}
		next := op
		for j, v := range op.VariableDefinitions {
			if v.DefaultValue == nil {
				continue
			}
			value, given := vars[v.Variable.Name.Value]
			modified := *v
			typ, required := v.Type.(*ast.NonNull)
			_, null := v.DefaultValue.(*ast.NullValue)
			switch {
			case given && value == nil:
				modified.DefaultValue = nil
			case !given && required && !null:
				modified.Type = typ.Type
			default:
				continue
			}
			if out == doc {
				cp := *doc
				cp.Definitions = slices.Clone(doc.Definitions)
				out = &cp
			}
			if next == op {
				cp := *op
				cp.VariableDefinitions = slices.Clone(op.VariableDefinitions)
				next = &cp
				out.Definitions[i] = next
			}
			next.VariableDefinitions[j] = &modified
		}
	}
	return out
}

// graphql-go accepts numbers as strings and booleans as integers in variables.
// Reject those conversions before values reach predicates or write inputs.
func (my *Engine) validateVariables(op *ast.OperationDefinition, vars map[string]any) error {
	for _, def := range op.VariableDefinitions {
		name := def.Variable.Name.Value
		if !my.validInput(def.Type, vars[name]) {
			return fmt.Errorf("invalid scalar value in $%s", name)
		}
	}
	return nil
}

// Variable declarations use AST nodes, nested input fields use schema types.
func (my *Engine) validInput(typ, v any) bool {
	if v == nil {
		return true
	}
	var elem any
	switch t := typ.(type) {
	case *ast.NonNull:
		return my.validInput(t.Type, v)
	case *ast.List:
		elem = t.Type
	case *ast.Named:
		return my.validInput(my.schema.Type(t.Name.Value), v)
	case *gql.NonNull:
		return my.validInput(t.OfType, v)
	case *gql.List:
		elem = t.OfType
	case *gql.InputObject:
		obj, ok := v.(map[string]any)
		if !ok {
			return false
		}
		fields := t.Fields()
		for name, value := range obj {
			if f := fields[name]; f != nil && !my.validInput(f.Type, value) {
				return false
			}
		}
	case *gql.Scalar:
		switch t {
		case gql.String:
			_, ok := v.(string)
			return ok
		case gql.Int:
			switch x := v.(type) {
			case json.Number, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
				return true
			case float64:
				return float64(int32(x)) == x
			case float32:
				return float32(int32(x)) == x
			default:
				return false
			}
		}
	}
	if elem != nil {
		list := reflect.ValueOf(v)
		if list.Kind() != reflect.Slice {
			return my.validInput(elem, v)
		}
		for i := range list.Len() {
			if !my.validInput(elem, list.Index(i).Interface()) {
				return false
			}
		}
	}
	return true
}
