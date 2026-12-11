package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	collect "github.com/99designs/gqlgen/graphql"
	"github.com/nautilus/graphql"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/validator"
)

type backend struct {
	schema *ast.Schema
	raw    graphql.Queryer
	links  map[string]edge
}
type edge struct {
	field, target, key string
	to                 *backend
}

// Coordinates use service.Type.field. The target filter exposes the physical
// primary key as ID; computed ID fields are never part of that filter.
func coordinate(s string) (service, resource, field string, ok bool) {
	service, rest, _ := strings.Cut(s, ".")
	resource, field, ok = strings.Cut(rest, ".")
	return service, resource, field, ok && !strings.Contains(field, ".") && field != ""
}
func (my *backend) listRoot(entity *ast.Definition, key string) string {
	field := entity.Fields.ForName(key)
	if field == nil || field.Type.Name() != "ID" {
		return ""
	}
	for _, root := range my.schema.Query.Fields {
		if root.Type.String() != "["+entity.Name+"!]!" || root.Arguments.ForName("limit") == nil {
			continue
		}
		where := root.Arguments.ForName("where")
		if where == nil {
			continue
		}
		filter := my.schema.Types[where.Type.Name()]
		if filter == nil {
			continue
		}
		pk := filter.Fields.ForName(key)
		if pk == nil {
			continue
		}
		comparison := my.schema.Types[pk.Type.Name()]
		if comparison != nil {
			if in := comparison.Fields.ForName("in"); in != nil && in.Type.String() == "[ID!]" {
				return root.Name
			}
		}
	}
	return ""
}
func connect(services map[string]*backend, relations map[string]string) error {
	for from, to := range relations {
		srcName, resource, field, ok := coordinate(from)
		dstName, target, key, valid := coordinate(to)
		src, dst := services[srcName], services[dstName]
		if !ok || !valid || src == nil || dst == nil {
			return fmt.Errorf("invalid relation %s -> %s", from, to)
		}
		parent, entity := src.schema.Types[resource], dst.schema.Types[target]
		if parent == nil || parent.Kind != ast.Object || entity == nil || entity.Kind != ast.Object {
			return fmt.Errorf("unknown resource in %s -> %s", from, to)
		}
		for _, other := range services {
			if other != src && other.schema.Types[resource] != nil || other != dst && other.schema.Types[target] != nil {
				return fmt.Errorf("ambiguous type ownership in %s -> %s", from, to)
			}
		}
		ref := parent.Fields.ForName(field + "Key")
		if parent.Fields.ForName(field) != nil || ref == nil || ref.Type.String() != "ID" {
			return fmt.Errorf("missing reference or duplicate field %s", from)
		}
		if dst.listRoot(entity, key) == "" {
			return fmt.Errorf("missing primary key batch lookup for %s", to)
		}
		parent.Fields = append(parent.Fields, &ast.FieldDefinition{Name: field, Type: ast.NamedType(target, nil)})
		src.links[resource+"."+field] = edge{field, target, key, dst}
	}
	// A delegated source resolves the full selection through its batch edges.
	// Advertise reachable target objects to the existing same-location planner.
	for _, b := range services {
		seen := map[*ast.Definition]bool{}
		var expose func(*backend, *ast.Definition) error
		expose = func(owner *backend, t *ast.Definition) error {
			if t == nil || seen[t] || t.Kind != ast.Object {
				return nil
			}
			seen[t] = true
			if current := b.schema.Types[t.Name]; current != nil && current != t {
				return fmt.Errorf("ambiguous object %s", t.Name)
			}
			b.schema.Types[t.Name] = t
			for _, f := range t.Fields {
				next := owner
				if e, ok := owner.links[t.Name+"."+f.Name]; ok {
					next = e.to
				}
				if err := expose(next, next.schema.Types[f.Type.Name()]); err != nil {
					return err
				}
			}
			return nil
		}
		for _, e := range b.links {
			if err := expose(e.to, e.to.schema.Types[e.target]); err != nil {
				return err
			}
		}
	}
	return nil
}

type join struct {
	path      []string
	edge      edge
	selection ast.SelectionSet
}
type projection struct {
	fields ast.SelectionSet
	joins  []join
	used   map[string]bool
}

func (my *backend) project(op *collect.OperationContext, parent string, set ast.SelectionSet, path []string, p *projection) (ast.SelectionSet, error) {
	if len(path) > 24 {
		return nil, errors.New("selection depth exceeds 24")
	}
	t := my.schema.Types[parent]
	if t == nil || t.Kind != ast.Object {
		return nil, fmt.Errorf("expected concrete GraphQL object %s in joined query", parent)
	}
	var result ast.SelectionSet
	for _, f := range collect.CollectFields(op, set, append(slices.Clone(t.Interfaces), parent, "")) {
		field := *f.Field
		field.Directives = nil // CollectFields evaluated skip/include.
		for _, v := range graphql.ExtractVariables(field.Arguments) {
			p.used[v] = true
		}
		child := append(slices.Clone(path), field.Alias)
		if e, ok := my.links[parent+"."+field.Name]; ok {
			p.joins = append(p.joins, join{child, e, f.Selections})
			field.Name += "Key"
			field.SelectionSet = nil
		} else if len(f.Selections) > 0 {
			def := t.Fields.ForName(field.Name)
			if def == nil {
				return nil, fmt.Errorf("unknown field %s.%s", parent, field.Name)
			}
			var err error
			field.SelectionSet, err = my.project(op, def.Type.Name(), f.Selections, child, p)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, &field)
	}
	// When all selected children are skipped, preserve the object and strip the
	// temporary field before returning its value.
	if len(result) == 0 {
		result = append(result, &ast.Field{Name: "__typename", Alias: "__empty"})
		p.joins = append(p.joins, join{path: append(slices.Clone(path), "__empty")})
	}
	return result, nil
}

type joined struct {
	*backend
	composed *ast.Schema
}

// Inspect named fragments separately, once each. A field with the same alias
// or a matching string argument must not change ordinary delegation.
func (my joined) needs(doc *ast.QueryDocument) bool {
	var visit func(ast.SelectionSet) bool
	visit = func(set ast.SelectionSet) bool {
		for _, s := range set {
			switch n := s.(type) {
			case *ast.Field:
				if n.ObjectDefinition != nil && my.links[n.ObjectDefinition.Name+"."+n.Name].to != nil || visit(n.SelectionSet) {
					return true
				}
			case *ast.InlineFragment:
				if visit(n.SelectionSet) {
					return true
				}
			}
		}
		return false
	}
	for _, f := range doc.Fragments {
		if visit(f.SelectionSet) {
			return true
		}
	}
	return visit(doc.Operations[0].SelectionSet)
}
func (my joined) Query(ctx context.Context, in *graphql.QueryInput, out any) error {
	doc := in.QueryDocument
	if !my.needs(doc) {
		return my.raw.Query(ctx, in, out)
	}
	operation := doc.Operations.ForName(in.OperationName)
	if operation == nil {
		return errors.New("operation missing")
	}
	vars, err := validator.VariableValues(my.composed, operation, in.Variables)
	if err != nil {
		return err
	}
	op := &collect.OperationContext{Doc: doc, Operation: operation, Variables: vars}
	root := my.schema.Query
	if operation.Operation == ast.Mutation {
		root = my.schema.Mutation
	}
	p := projection{used: map[string]bool{}}
	p.fields, err = my.project(op, root.Name, operation.SelectionSet, nil, &p)
	if err != nil {
		return err
	}
	data, err := my.fetch(ctx, op, p, "", nil)
	if err != nil {
		return err
	}
	*out.(*map[string]any) = data
	return nil
}
func (my *backend) fetch(ctx context.Context, op *collect.OperationContext, p projection, key string, keys []string) (map[string]any, error) {
	sub := *op.Operation
	sub.SelectionSet = p.fields
	sub.VariableDefinitions = nil
	vars := map[string]any{}
	for _, v := range op.Operation.VariableDefinitions {
		if p.used[v.Variable] {
			sub.VariableDefinitions = append(sub.VariableDefinitions, v)
			if x, ok := op.Variables[v.Variable]; ok {
				vars[v.Variable] = x
			}
		}
	}
	if keys != nil {
		name := "joinIDs"
		for p.used[name] {
			name += "_"
		}
		sub.Operation = ast.Query
		sub.VariableDefinitions = append(sub.VariableDefinitions, &ast.VariableDefinition{Variable: name, Type: ast.NonNullListType(ast.NonNullNamedType("ID", nil), nil)})
		vars[name] = keys
		p.fields[0].(*ast.Field).Arguments = ast.ArgumentList{
			&ast.Argument{Name: "where", Value: &ast.Value{Kind: ast.ObjectValue, Children: ast.ChildValueList{
				&ast.ChildValue{Name: key, Value: &ast.Value{Kind: ast.ObjectValue, Children: ast.ChildValueList{
					&ast.ChildValue{Name: "in", Value: &ast.Value{Kind: ast.Variable, Raw: name}},
				}}},
			}}},
			&ast.Argument{Name: "limit", Value: &ast.Value{Kind: ast.IntValue, Raw: "200"}},
		}
	}
	query, err := graphql.PrintQuery(&ast.QueryDocument{Operations: ast.OperationList{&sub}})
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err = my.raw.Query(ctx, &graphql.QueryInput{Query: query, OperationName: sub.Name, Variables: vars}, &data); err != nil {
		return nil, err
	}
	for _, j := range p.joins {
		if err := j.fill(ctx, op, data); err != nil {
			return nil, err
		}
	}
	return data, nil
}
func parents(value any, path []string, visit func(map[string]any)) {
	switch v := value.(type) {
	case []any:
		for _, r := range v {
			parents(r, path, visit)
		}
	case map[string]any:
		if len(path) == 0 {
			visit(v)
		} else {
			parents(v[path[0]], path[1:], visit)
		}
	}
}
func (my join) fill(ctx context.Context, op *collect.OperationContext, data map[string]any) error {
	field := my.path[len(my.path)-1]
	groups := map[string][]map[string]any{}
	parents(data, my.path[:len(my.path)-1], func(row map[string]any) {
		if my.edge.to == nil {
			delete(row, field)
			return
		}
		id, ok := row[field].(string)
		row[field] = nil
		if ok {
			groups[id] = append(groups[id], row)
		}
	})
	if len(groups) == 0 {
		return nil
	}
	e := my.edge
	p := projection{used: map[string]bool{}}
	set, err := e.to.project(op, e.target, my.selection, []string{"rows"}, &p)
	if err != nil {
		return err
	}
	alias := "joinKey"
	for slices.ContainsFunc(set, func(s ast.Selection) bool { return s.(*ast.Field).Alias == alias }) {
		alias += "_"
	}
	set = append(set, &ast.Field{Name: e.key, Alias: alias})
	p.fields = ast.SelectionSet{&ast.Field{Name: e.to.listRoot(e.to.schema.Types[e.target], e.key), Alias: "rows", SelectionSet: set}}
	for keys := range slices.Chunk(slices.Sorted(maps.Keys(groups)), 200) {
		data, err := e.to.fetch(ctx, op, p, e.key, keys)
		if err != nil {
			return err
		}
		parents(data["rows"], nil, func(record map[string]any) {
			id, _ := record[alias].(string)
			delete(record, alias)
			for _, row := range groups[id] {
				row[field] = record
			}
		})
	}
	return nil
}
