package gql2sql

import (
	"errors"

	"maps"
	"slices"

	gql "github.com/graphql-go/graphql"
)

func required(t gql.Type) *gql.NonNull    { return gql.NewNonNull(t) }
func arg(t gql.Input) *gql.ArgumentConfig { return &gql.ArgumentConfig{Type: t} }

func (my *Engine) register(m *model, q, mu gql.Fields) {
	field := func(op string, t gql.Output, args gql.FieldConfigArgument) *gql.Field {
		return &gql.Field{Type: t, Args: args, Resolve: func(p gql.ResolveParams) (any, error) { return my.resolve(p, m, op) }}
	}
	filters := gql.InputObjectConfigFieldMap{}
	for _, f := range m.Fields {
		filters[f] = &gql.InputObjectFieldConfig{Type: m.types[f]}
	}
	where := arg(gql.NewInputObject(gql.InputObjectConfig{Name: m.Name + "Filter", Fields: filters}))
	id := arg(required(gql.ID))
	q["get"+m.Name] = field("get", m.object, gql.FieldConfigArgument{"id": id})
	q["list"+m.Name] = field("list", required(gql.NewList(required(m.object))), gql.FieldConfigArgument{"where": where, "after": arg(gql.ID), "first": {Type: gql.Int, DefaultValue: 50}})
	if m.types[m.key] != nil {
		q["list"+m.Name].Args["ids"] = arg(gql.NewList(required(gql.ID)))
	}
	q["count"+m.Name] = field("count", required(gql.String), gql.FieldConfigArgument{"where": where})
	if len(m.Groups)+len(m.Sums) > 0 {
		q["stats"+m.Name] = m.statsField(where, field)
	}
	m.queryArgs(q["list"+m.Name], q["count"+m.Name], q["stats"+m.Name])
	if m.Delete {
		mu["delete"+m.Name] = field("delete", required(gql.String), gql.FieldConfigArgument{"id": id})
	}
	hiddenKey := m.discovered && m.types[m.key] == nil
	if hiddenKey {
		delete(q, "get"+m.Name)
		delete(q["list"+m.Name].Args, "after")
		delete(mu, "delete"+m.Name)
	}
	key := m.columns[m.key]
	if len(m.Writable) == 0 && !m.discovered {
		return
	}
	create, patch := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	for _, f := range m.Writable {
		var t gql.Input = m.types[f]
		patch[f] = &gql.InputObjectFieldConfig{Type: t}
		if m.columns[f].Required && !m.columns[f].Default {
			t = required(t)
		}
		create[f] = &gql.InputObjectFieldConfig{Type: t}
	}
	if !key.Generated && !key.Default {
		create[m.key] = &gql.InputObjectFieldConfig{Type: required(gql.ID)}
	}
	input := func(prefix string, fields gql.InputObjectConfigFieldMap) *gql.ArgumentConfig {
		return arg(required(gql.NewInputObject(gql.InputObjectConfig{Name: prefix + m.Name + "Input", Fields: fields})))
	}
	canCreate := key.Generated || key.Default || m.types[m.key] != nil
	if m.discovered {
		for _, c := range m.columns {
			if c.Required && !c.Default && !c.Generated && !c.Primary && c.Name != m.Tenant && !slices.Contains(m.Writable, c.Name) {
				canCreate = false
				break
			}
		}
	}
	if canCreate {
		var args gql.FieldConfigArgument
		if len(create) > 0 {
			args = gql.FieldConfigArgument{"input": input("Create", create)}
		}
		mu["create"+m.Name] = field("create", required(gql.String), args)
	}
	if !hiddenKey && len(patch) > 0 {
		mu["update"+m.Name] = field("update", required(gql.String), gql.FieldConfigArgument{"id": id, "input": input("Update", patch)})
	}
}
func (my *Engine) resolve(p gql.ResolveParams, m *model, op string) (any, error) {
	where, _ := p.Args["where"].(map[string]any)
	input, _ := p.Args["input"].(map[string]any)
	selected := selectedFields(p.Info)
	columns, projected := m.project(selected)
	slices.Sort(projected)
	projected = slices.Compact(projected)
	var reads []string
	if op == "get" || op == "list" {
		reads = projected
	}
	filters, inputs := slices.Sorted(maps.Keys(where)), slices.Sorted(maps.Keys(input))
	stmt := statement{dialect: my.dialect}
	extra, err := stmt.search(p.Args)
	if err != nil {
		return nil, err
	}
	filters = append(filters, extra...)
	ids, byID := p.Args["ids"].([]any)
	if byID || p.Args["id"] != nil || p.Args["after"] != nil {
		filters = append(filters, m.key)
	}
	slices.Sort(filters)
	filters = slices.Compact(filters)
	var measures []string
	if op == "stats" {
		measures = m.measureFields(p.Args, selected)
	}
	access := append(slices.Clip(projected), filters...)
	access = append(access, inputs...)
	access = append(access, measures...)
	slices.Sort(access)
	grant, err := my.authorize(p.Context, m, Access{Action: op, Reads: reads, Fields: slices.Compact(access), Filters: filters, Inputs: inputs, Measures: measures})
	if err != nil {
		return nil, errors.New("access denied")
	}
	run := p.Context.Value(executionKey{}).(execution)
	if byID {
		if len(ids) > 200 {
			return nil, errors.New("at most 200 ids allowed")
		}
		matchIDs(&stmt, m.key, ids)
	}
	if op == "stats" {
		return my.stats(p, m, run, &stmt, grant, where, selected)
	}
	if op == "get" {
		stmt.match(m.key, "=", p.Args["id"])
		p.Args = map[string]any{"first": 1}
		result, err := my.read(p, m, run, &stmt, "list", grant, nil, columns, selected)
		if err != nil {
			return nil, err
		}
		rows := result.([]map[string]any)
		if len(rows) == 0 {
			return nil, nil
		}
		return rows[0], nil
	}
	if op == "list" || op == "count" {
		return my.read(p, m, run, &stmt, op, grant, where, columns, selected)
	}
	return my.write(p, m, run, &stmt, op, grant, input)
}
