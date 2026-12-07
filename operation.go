package gql2sql

import (
	"errors"

	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/gqlerrors"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/lexer"
	"github.com/graphql-go/graphql/language/source"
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
	var walk func(*ast.SelectionSet, int) error
	walk = func(set *ast.SelectionSet, depth int) error {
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
			switch n := sel.(type) {
			case *ast.Field:
				child = n.SelectionSet
			case *ast.FragmentSpread:
				child = fragments[n.Name.Value]
			case *ast.InlineFragment:
				child = n.SelectionSet
			}
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for _, d := range doc.Definitions {
		switch n := d.(type) {
		case *ast.OperationDefinition:
			if err := walk(n.SelectionSet, 1); err != nil {
				return err
			}
		case *ast.FragmentDefinition:
			if err := walk(n.SelectionSet, 1); err != nil {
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
