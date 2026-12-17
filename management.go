package gql2sql

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/printer"
)

// Management provides optional, independently authorized configuration operations.
type Management struct{ Queries, Mutations, Subscriptions gql.Fields }

func ManagementField(name string) bool {
	switch name {
	case "schemaSnapshot", "schemaDiff", "schemaApply", "engineConfig", "engineCatalog", "engineNamespace", "engineConfigHistory", "engineConfigEvents", "previewEngineConfig", "saveEngineConfigDraft", "publishEngineConfig", "restoreEngineConfig":
		return true
	}
	return false
}

// rootKinds follows fragments and uses field names rather than response aliases.
func rootKinds(doc *ast.Document, op *ast.OperationDefinition, match func(string) bool) (matched, other int) {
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
				if match(n.Name.Value) {
					matched++
				} else {
					other++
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
	seen := map[gql.Named]bool{}
	var visit func(gql.Type)
	visit = func(t gql.Type) {
		named := gql.GetNamed(t)
		if seen[named] {
			return
		}
		seen[named] = true
		switch obj := named.(type) {
		case *gql.InputObject:
			for f, field := range obj.Fields() {
				fields = append(fields, obj.Name()+"."+f)
				visit(field.Type)
			}
		case *gql.Object:
			root := my.managed && (obj == my.schema.QueryType() || obj == my.schema.MutationType() || obj == my.schema.SubscriptionType())
			for f, field := range obj.Fields() {
				if root && ManagementField(f) {
					continue
				}
				coordinate := obj.Name() + "." + f
				fields = append(fields, coordinate)
				visit(field.Type)
				for _, arg := range field.Args {
					fields = append(fields, coordinate+"("+arg.Name()+":)")
					visit(arg.Type)
				}
			}
		case *gql.Union, *gql.Interface:
			for _, child := range my.schema.PossibleTypes(obj.(gql.Abstract)) {
				visit(child)
			}
		}
	}
	for _, root := range []*gql.Object{my.schema.QueryType(), my.schema.MutationType(), my.schema.SubscriptionType()} {
		if root != nil {
			visit(root)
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

// RegisteredDocument describes a complete allowlisted document, without its
// literal values. Its hash covers the exact source, including whitespace.
type RegisteredDocument struct {
	SourceHash string
	Operations []RegisteredOperation
	Fragments  []RegisteredFragment
}

type RegisteredOperation struct {
	Name, Operation string
	Variables       []string
}

type RegisteredFragment struct {
	Name, TypeCondition string
}

// RegisteredDocuments is for trusted management clients. Runtime persisted
// queries and unregistered operations are never included.
func (my *Engine) RegisteredDocuments() ([]RegisteredDocument, error) {
	docs := make([]RegisteredDocument, 0, len(my.documents))
	for _, source := range slices.Sorted(maps.Keys(my.documents)) {
		parsed, errs := my.prepare(source)
		if len(errs) != 0 {
			return nil, errors.New("invalid registered document")
		}
		doc := RegisteredDocument{SourceHash: fmt.Sprintf("%x", sha256.Sum256([]byte(source)))}
		for _, def := range parsed.Definitions {
			switch node := def.(type) {
			case *ast.OperationDefinition:
				op := RegisteredOperation{Operation: node.Operation}
				if node.Name != nil {
					op.Name = node.Name.Value
				}
				for _, v := range node.VariableDefinitions {
					op.Variables = append(op.Variables, fmt.Sprintf("$%s: %s", v.Variable.Name.Value, printer.Print(v.Type)))
				}
				doc.Operations = append(doc.Operations, op)
			case *ast.FragmentDefinition:
				doc.Fragments = append(doc.Fragments, RegisteredFragment{node.Name.Value, node.TypeCondition.Name.Value})
			}
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// CheckMutationRoots checks distributed plans before they can split a mixed operation.
func CheckMutationRoots(query string, managed bool, rules MutationRules) error {
	doc, err := parseDocument(query)
	if err != nil {
		return err
	}
	for _, def := range doc.Definitions {
		if op, ok := def.(*ast.OperationDefinition); ok && op.Operation == ast.OperationTypeMutation {
			if managed {
				n, b := rootKinds(doc, op, ManagementField)
				if n > 0 && (n != 1 || b != 0) {
					return errors.New("configuration mutation must execute alone")
				}
			}
			if _, err := rules.check(doc, op, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// MutationRules identifies fields that must stay isolated before planning.
type MutationRules map[string]MutationMode
type MutationMode uint8

const (
	ExternalMutation MutationMode = iota + 1
	ExclusiveMutation
	// ExclusivePrefix carries the restriction through standard introspection.
	ExclusivePrefix = "仅可与同一动作的其他别名一起执行。\n\n"
)

func (my MutationRules) check(doc *ast.Document, op *ast.OperationDefinition, pooled bool) (bool, error) {
	if len(my) == 0 || op.Operation != ast.OperationTypeMutation {
		return false, nil
	}
	var first string
	n, others := rootKinds(doc, op, func(name string) bool {
		if my[name] == 0 {
			return false
		}
		if first == "" {
			first = name
		}
		return first == name
	})
	switch my[first] {
	case ExternalMutation:
		if n != 1 || others != 0 || !pooled {
			return false, errors.New("external mutation must execute alone outside SQL transactions")
		}
		return true, nil
	case ExclusiveMutation:
		if others != 0 {
			return false, errors.New("exclusive action cannot be combined with other mutations")
		}
	}
	return false, nil
}
