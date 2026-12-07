package gql2sql

import (
	"errors"
	"fmt"
	gql "github.com/graphql-go/graphql"
	"maps"
	"slices"
)

func required(t gql.Type) *gql.NonNull    { return gql.NewNonNull(t) }
func arg(t gql.Input) *gql.ArgumentConfig { return &gql.ArgumentConfig{Type: t} }

func (my *Engine) register(m *model, q, mu gql.Fields) error {
	output := gql.Fields{}
	filters := gql.InputObjectConfigFieldMap{}
	create, patch := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	for _, f := range m.Fields {
		t := m.types[f]
		var out gql.Output = t
		if m.columns[f].Required {
			out = required(t)
		}
		output[f] = &gql.Field{Type: out}
		filters[f] = &gql.InputObjectFieldConfig{Type: t}
	}
	for f := range m.Loaders {
		output[f] = &gql.Field{Type: gql.String}
	}
	for _, f := range m.Writable {
		var input gql.Input = m.types[f]
		if m.columns[f].Required && !m.columns[f].Default {
			input = required(input)
		}
		create[f] = &gql.InputObjectFieldConfig{Type: input}
		patch[f] = &gql.InputObjectFieldConfig{Type: m.types[f]}
	}
	object := gql.NewObject(gql.ObjectConfig{Name: m.Name, Fields: output})
	filter := gql.NewInputObject(gql.InputObjectConfig{Name: m.Name + "Filter", Fields: filters})
	add := func(fields gql.Fields, name string, field *gql.Field) error {
		if fields[name] != nil {
			return fmt.Errorf("duplicate operation %s", name)
		}
		fields[name] = field
		return nil
	}
	for _, op := range []string{"list", "count", "create", "update", "delete"} {
		var name string
		args := gql.FieldConfigArgument{}
		var result gql.Output = gql.String
		fields := mu
		switch op {
		case "list", "count":
			fields = q
			args["where"] = arg(filter)
			name = op + m.Name
			if op == "list" {
				result = required(gql.NewList(required(object)))
				args["first"] = &gql.ArgumentConfig{Type: gql.Int, DefaultValue: 50}
				args["after"] = arg(gql.ID)
			}
		case "create", "update":
			if len(m.Writable) == 0 {
				continue
			}
			inputs := patch
			if op == "create" {
				inputs = create
			} else {
				args["id"] = arg(required(gql.ID))
			}
			args["input"] = arg(required(gql.NewInputObject(gql.InputObjectConfig{Name: op + m.Name + "Input", Fields: inputs})))
			name = op + m.Name
		case "delete":
			if !m.Delete {
				continue
			}
			args["id"] = arg(required(gql.ID))
			name = op + m.Name
		}
		field := &gql.Field{Type: result, Args: args, Resolve: func(p gql.ResolveParams) (any, error) { return my.resolve(p, m, op) }}
		if err := add(fields, name, field); err != nil {
			return err
		}
	}
	return nil
}
func (my *Engine) resolve(p gql.ResolveParams, m *model, op string) (any, error) {
	where, _ := p.Args["where"].(map[string]any)
	input, _ := p.Args["input"].(map[string]any)
	selected := selectedFields(p.Info)
	columns := map[string]bool{}
	access := slices.Sorted(maps.Keys(where))
	access = append(access, slices.Sorted(maps.Keys(input))...)
	for _, f := range selected {
		if l, ok := m.Loaders[f]; ok {
			columns[l.Key] = true
			access = append(access, l.Key, f)
		} else if m.types[f] != nil {
			columns[f] = true
			access = append(access, f)
		}
	}
	slices.Sort(access)
	tenant, err := my.policy(p.Context, Access{m.Name, op, slices.Compact(access)})
	if err != nil || m.Tenant != "" && tenant == "" {
		return nil, errors.New("access denied")
	}
	run := p.Context.Value(executionKey{}).(execution)
	stmt := statement{dialect: my.dialect}
	if op == "list" || op == "count" {
		return my.read(p, m, run, &stmt, op, tenant, where, columns, selected)
	}
	return my.write(p, m, run, &stmt, op, tenant, input)
}
