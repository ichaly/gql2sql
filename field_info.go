package gql2sql

import (
	"context"
	"maps"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
)

// FieldInfo describes an exposed leaf in the compiled schema, before policy checks.
type FieldInfo struct {
	Column, Name, Type, Binding, JSONColumn, MergeField                    string
	Operators, Metrics                                                     []string
	Required, Nullable, Writable, Creatable, Sortable, Groupable, Computed bool
}

type LinkInfo struct {
	Column, Name, Target, Set, Discriminator string
	Targets                                  []string
}

// Links describes single-key references, polymorphic targets and writable memberships.
// Targets use physical table names.
func (my *Table) Links() []LinkInfo {
	t := my.schema
	var links []LinkInfo
	for name, r := range t.relations {
		if !r.list && len(r.keys) == 1 {
			links = append(links, LinkInfo{Column: r.keys[0].parent, Name: name, Target: r.target.model.Table})
		}
	}
	for name, u := range t.unions {
		link := LinkInfo{Column: u.id, Name: name, Discriminator: u.kind}
		for _, b := range u.branches {
			link.Targets = append(link.Targets, b.target.model.Table)
		}
		links = append(links, link)
	}
	for _, name := range slices.Sorted(maps.Keys(t.model.many)) {
		rel := t.model.many[name]
		if rel.set != "" {
			links = append(links, LinkInfo{Name: name, Target: rel.target.Table, Set: rel.set})
		}
	}
	return links
}

// CanSet checks grants for replacing a membership.
func (my *Table) CanSet(ctx context.Context, name string) bool {
	m := my.schema.model
	rel, ok := m.many[name]
	if !ok || rel.set == "" {
		return false
	}
	_, _, _, err := my.engine.membershipGrants(ctx, m, name, rel)
	return err == nil
}

// Readable includes the dependencies of a computed projection.
func (my *Table) Readable(ctx context.Context, column string) bool {
	t := my.schema
	reads := []string{column}
	calc := t.computed[column]
	if calc != nil {
		reads = slices.Clone(calc.reads)
	} else if t.names[column] == "" {
		return false
	}
	if !my.Allowed(ctx, Access{Action: "list", Fields: reads, Reads: reads}) {
		return false
	}
	if calc != nil && calc.Relation != "" {
		_, err := t.relations[calc.Relation].joinGrant(ctx, my.engine, Access{Reads: []string{calc.Column}})
		return err == nil
	}
	return true
}

// Fields returns a fresh description, including argument-free computed fields.
func (my *Table) Fields() []FieldInfo {
	t, m := my.schema, my.schema.model
	action := func(op string) *gql.ArgumentConfig {
		if f := my.mutation; f != nil {
			return f.Args[op]
		}
		return nil
	}
	var insert gql.InputObjectFieldMap
	if a := action("insert"); a != nil {
		insert = gql.GetNamed(a.Type).(*gql.InputObject).Fields()
	}
	metrics := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(t.measures)) {
		measure := t.measures[name]
		if measure.column != "*" {
			metrics[measure.column] = append(metrics[measure.column], name)
		}
	}
	fields := slices.Clip(m.Fields)
	if len(m.jsonPaths) > 0 {
		fields = make([]string, 0, len(t.names))
		for _, column := range m.Fields {
			if paths := m.jsonPaths[column]; len(paths) > 0 {
				fields = append(fields, paths...)
			} else {
				fields = append(fields, column)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.computed)) {
		if len(t.computed[name].args) == 0 {
			fields = append(fields, name)
		}
	}
	out := make([]FieldInfo, 0, len(fields))
	for _, f := range fields {
		if m.Arrays[f].Table != "" {
			continue
		}
		c := m.columns[f]
		source, _, member := strings.Cut(f, ".")
		writable := slices.Contains(m.Writable, source)
		binding := t.bindings[f]
		name := t.names[source]
		var sourceName string
		if member {
			sourceName = name
		}
		if binding != "" {
			name = binding
		}
		input, add := insert[name]
		mandatory := false
		if add && !member {
			_, mandatory = input.Type.(*gql.NonNull)
		}
		ops := make([]string, len(t.comparisons[f]))
		for i, op := range t.comparisons[f] {
			ops[i] = op.name
		}
		public, typ := t.names[f], m.types[f]
		if calc, ok := t.computed[f]; ok {
			public, typ = f, calc.Type
		}
		fieldType := typ.Name()
		if a := m.Arrays[f]; a.Type != nil {
			fieldType = "[" + a.Type.Name() + "!]"
		}

		out = append(out, FieldInfo{Column: f, Name: public, Type: fieldType, Binding: binding, JSONColumn: sourceName, MergeField: t.objects[source].merge,
			Required: mandatory, Nullable: !(c.Required || c.Primary), Writable: writable && action("update") != nil, Creatable: add, Operators: ops, Sortable: t.relatedOrder != nil && t.relatedOrder.Fields()[public] != nil, Groupable: m.allows("stats") && slices.Contains(m.Groups, f), Metrics: metrics[f], Computed: t.computed[f] != nil})
	}
	return out
}
