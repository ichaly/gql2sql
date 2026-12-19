package gql2sql

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
)

// Computed publishes a read-only scalar from a local or to-one column.
// SQL is trusted host code. It receives a quoted column and a placeholder
// factory, never client text. Request placeholders in SQL order, once per use.
type Computed struct {
	Window                        *Window
	Column, Relation, Description string
	Type                          *gql.Scalar
	Args                          map[string]Parameter
	SQL                           func(column string, bind func(string) string) string
}

// Parameter is a required scalar argument checked before any data query.
type Parameter struct {
	Type        *gql.Scalar
	Description string
	Valid       func(any) bool
}

type computedField struct {
	Computed
	args                          gql.FieldConfigArgument
	reads                         []string
	measure                       string
	frame                         string
	grouped, orderRequired, peers bool
}

func (my *tableSchema) linkComputed() error {
	m := my.model
	if len(m.Computed) == 0 {
		return nil
	}
	my.computed = make(map[string]*computedField, len(m.Computed))
	for name, spec := range m.Computed {
		if !my.available(name) || my.unions[name].typ != nil || spec.Description == "" {
			return fmt.Errorf("%s: invalid or conflicting computed field %q", m.Table, name)
		}
		src := m
		reads := []string{name, spec.Column}
		if spec.Window != nil {
			field := &computedField{Computed: spec, reads: reads}
			if err := field.linkWindow(my, name); err != nil {
				return err
			}
			my.computed[name] = field
			continue
		}
		if spec.Relation != "" {
			rel := my.relations[spec.Relation]
			if rel.target == nil || rel.list {
				return fmt.Errorf("%s.%s: expected a single-valued relation", m.Table, name)
			}
			src = rel.target.model
			reads[1] = spec.Relation
			for _, k := range rel.keys {
				reads = append(reads, k.parent)
			}
		}
		typ := src.types[spec.Column]
		if typ == nil || typ == jsonColumn || !identifier.MatchString(spec.Column) {
			return fmt.Errorf("%s.%s: invalid source column", m.Table, name)
		}
		if spec.SQL == nil {
			if spec.Relation == "" || len(spec.Args) != 0 || spec.Type != nil {
				return fmt.Errorf("%s.%s: expected a related column or SQL function", m.Table, name)
			}
			spec.Type = typ
		} else if spec.Type == nil {
			return fmt.Errorf("%s.%s: missing result type", m.Table, name)
		}
		args := gql.FieldConfigArgument{}
		if slices.Contains(m.Conditional, name) {
			args["where"] = my.conditionArg()
		}
		spec.Args = maps.Clone(spec.Args)
		for key, arg := range spec.Args {
			if args[key] != nil || !publicField(key) || arg.Type == nil || arg.Description == "" {
				return fmt.Errorf("%s.%s: invalid argument %q", m.Table, name, key)
			}
			args[key] = inputArg(required(arg.Type), arg.Description)
		}
		my.computed[name] = &computedField{Computed: spec, args: args, reads: reads}
	}
	return nil
}

func (my tableRelation) joinGrant(ctx context.Context, e *Engine, access Access) (Grant, error) {
	for _, k := range my.keys {
		access.Filters = append(access.Filters, k.child)
	}
	access.Action = "list"
	access.Fields = slices.Concat(access.Reads, access.Filters)
	g, err := e.authorize(ctx, my.target.model, access)
	if err == nil {
		err = my.checkPartition(g, nil)
	}
	return g, err
}

func (my *tableSchema) available(name string) bool {
	m := my.model
	return publicField(name) && name != "cursor" && (name != "aggregate" || my.expr == nil) && !my.searchOutput(name) && my.physical[name] == "" && my.relations[name].target == nil && my.measures[name].function == "" && m.Loaders[name].Load == nil && m.References[strings.TrimSuffix(name, "Key")] == "" && m.columns[name].Name == "" && my.merges[name] == ""
}

func (my *computedField) project(c *tableCompiler, column string, field string, inputs map[string]any) (string, error) {
	if my.SQL == nil {
		return column, nil
	}
	for name, arg := range my.Args {
		v := inputs[name]
		if v == nil || arg.Valid != nil && !arg.Valid(v) {
			return "", fmt.Errorf("invalid argument %s.%s", field, name)
		}
	}
	c.unsafeCache = true
	var err error
	expr := my.SQL(column, func(name string) string {
		if _, ok := my.Args[name]; !ok {
			err = fmt.Errorf("unknown argument %s.%s", field, name)
			return ""
		}
		return c.bind(inputs[name])
	})
	return expr, err
}
