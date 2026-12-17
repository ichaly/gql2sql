package gql2sql

import (
	"context"
	"iter"
	"maps"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
)

// FieldInfo describes an exposed leaf in the compiled schema, before policy checks.
type FieldInfo struct {
	Column, Name, Type, StorageType, Binding, JSONColumn, MergeField, SearchHeadline string
	Operators, Metrics                                                               []string
	Required, Nullable, Writable, Creatable, Sortable, Groupable, Zoned, Computed    bool
}

type LinkInfo struct {
	MaxDepth                                          int
	Column, Name, Target, Set, Discriminator, Reverse string
	Targets                                           []string
}

// Links describes single-key references, polymorphic targets and writable memberships.
// Targets use physical table names. Reverse is the target's public list field.
func (my *Table) Links() []LinkInfo {
	t := my.schema
	var links []LinkInfo
	for name, r := range t.relations {
		if !r.list && len(r.keys) == 1 {
			links = append(links, LinkInfo{Column: r.keys[0].parent, Name: name, Target: r.target.model.Table, Reverse: r.reverse})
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
		if rel.set != "" && !my.engine.readOnly {
			links = append(links, LinkInfo{Name: name, Target: rel.target.Table, Set: rel.set})
		}
	}
	return links
}

// FilterLinks returns public relation names accepted by where, with physical
// target tables. Polymorphic branches use "field.target" paths.
// Use CanFilter for the current caller before offering a link.
func (my *Table) FilterLinks() []LinkInfo {
	var links []LinkInfo
	for _, name := range slices.Sorted(maps.Keys(my.schema.relations)) {
		rel := my.schema.relations[name]
		link := LinkInfo{Name: name, Target: rel.target.model.Table}
		if rel.walk != nil {
			link.MaxDepth = maxWalkDepth
		}
		links = append(links, link)
	}
	for _, name := range slices.Sorted(maps.Keys(my.schema.unions)) {
		for _, b := range my.schema.unions[name].branches {
			links = append(links, LinkInfo{Name: name + "." + b.target.model.PublicName, Target: b.target.model.Table})
		}
	}
	return links
}

// CanFilter checks a public field or one edge of a list filter without running
// SQL. A full query also checks the combined fields, scopes and partitions.
func (my *Table) CanFilter(ctx context.Context, name string) bool {
	t := my.schema
	if !t.model.allows("list") {
		return false
	}
	allowed := func(m *model, cols []string) bool {
		_, err := my.engine.authorize(ctx, m, Access{Action: "list", Fields: cols, Filters: cols})
		return err == nil
	}
	if col := t.physical[name]; col != "" {
		return len(t.comparisons[col]) > 0 && allowed(t.model, []string{col})
	}
	field, branch, poly := strings.Cut(name, ".")
	rel := t.relations[field]
	parent, target := map[string]bool{}, map[string]bool{}
	if poly {
		rel, _ = t.unions[field].filterBranch(branch, parent)
	}
	if rel.target == nil {
		return false
	}
	rel.filterKeys(field, parent, target)
	if !allowed(t.model, slices.Sorted(maps.Keys(parent))) || !allowed(rel.target.model, slices.Sorted(maps.Keys(target))) {
		return false
	}
	if rel.pivot != nil {
		_, err := rel.pivotGrant(ctx, my.engine)
		return err == nil
	}
	return true
}

// CanSet checks the read and replacement grants needed by a membership editor.
func (my *Table) CanSet(ctx context.Context, name string) bool {
	_, _, ok := my.membershipAccess(ctx, name)
	return ok
}

func (my *Table) membershipAccess(ctx context.Context, name string) (Grant, Grant, bool) {
	m := my.schema.model
	rel, ok := m.many[name]
	if my.engine.readOnly || !ok || rel.set == "" || !m.allows("list") {
		return Grant{}, Grant{}, false
	}
	fields := []string{m.key, name}
	read, err := my.engine.authorize(ctx, m, Access{Action: "list", Fields: fields, Reads: fields, Filters: []string{m.key}})
	if err != nil {
		return Grant{}, Grant{}, false
	}
	parent, _, _, err := my.engine.membershipGrants(ctx, m, name, rel)
	return read, parent, err == nil
}

// Readable includes the dependencies of a computed projection.
func (my *Table) Readable(ctx context.Context, column string) bool {
	t := my.schema
	reads := []string{column}
	calc := t.computed[column]
	if calc != nil {
		if calc.grouped {
			return false
		}
		reads = slices.Clone(calc.reads)
	} else if t.names[column] == "" {
		return false
	}
	a := Access{Action: "list", Fields: reads, Reads: reads}
	if calc != nil && calc.measure != "" {
		a.Measures = []string{calc.measure}
	}
	if !my.Allowed(ctx, a) {
		return false
	}
	if calc != nil && calc.Relation != "" {
		_, err := t.relations[calc.Relation].joinGrant(ctx, my.engine, Access{Reads: []string{calc.Column}})
		return err == nil
	}
	return true
}

// GroupRanks yields metric and field names for authorized, unpartitioned
// descending ranks. The caller still needs a readable dimension.
func (my *Table) GroupRanks(ctx context.Context) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, name := range slices.Sorted(maps.Keys(my.schema.computed)) {
			calc := my.schema.computed[name]
			w := calc.Window
			if !calc.grouped || w.Function != "rank" || !w.Descending || w.OrderBy != calc.Column || len(w.PartitionBy) != 0 {
				continue
			}
			a := Access{Action: "stats", Reads: []string{name}}
			if calc.measure != "*" {
				a.Measures = []string{calc.measure}
			}
			a.Fields = slices.Concat(a.Reads, a.Measures)
			if my.Allowed(ctx, a) && !yield(calc.Column, name) {
				return
			}
		}
	}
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
		// Numeric metrics feed charts. Temporal extrema retain their string type.
		if measure.column != "*" && measure.timeKind == "" {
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
		if calc := t.computed[name]; len(calc.Args) == 0 && !calc.grouped {
			fields = append(fields, name)
		}
	}
	out := make([]FieldInfo, 0, len(fields))
	for _, f := range fields {
		if m.listColumn(f) {
			continue
		}
		c := m.columns[f]
		source, _, member := strings.Cut(f, ".")
		writable := slices.Contains(m.Writable, source)
		binding, merge := t.bindings[f], t.objects[source].merge
		if my.ReadOnly() {
			binding, merge = "", ""
		}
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

		var headline string
		if len(t.headlines) > 0 {
			if i := slices.Index(m.Search.Columns, f); i >= 0 {
				headline = t.headlines[i]
			}
		}
		out = append(out, FieldInfo{Column: f, Name: public, SearchHeadline: headline, Type: fieldType, StorageType: c.Type, Binding: binding, JSONColumn: sourceName, MergeField: merge,
			Required: mandatory, Nullable: !(c.Required || c.Primary), Writable: writable && action("update") != nil, Creatable: add, Operators: ops, Sortable: t.relatedOrder != nil && t.relatedOrder.Fields()[public] != nil, Zoned: t.args["timeZone"] != nil && clockColumn(c.Type), Groupable: m.allows("stats") && slices.Contains(m.Groups, f), Metrics: metrics[f], Computed: t.computed[f] != nil})
	}
	return out
}
