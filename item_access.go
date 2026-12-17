package gql2sql

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

// ItemSelection limits policy evaluation to the requested capabilities.
type ItemSelection struct {
	Update, Delete           bool
	Memberships, Transitions []string
}

// ItemAccess describes permitted operations at the time of a
// check. It never replaces authorization or validation during a mutation.
type ItemAccess struct {
	Update, Memberships, Transitions []string
	Delete                           bool
}

// Combine independent grants without emitting the same parent subquery twice.
func (my *statement) restrictGrants(grants ...Grant) {
	for i, g := range grants {
		if len(g.Match) > 0 && !slices.ContainsFunc(grants[:i], func(prev Grant) bool { return reflect.DeepEqual(prev.Match, g.Match) }) {
			my.restrict(g.Match)
		}
	}
}

func (my *Table) itemVisibility(ctx context.Context, extra ...string) (Grant, Grant, bool) {
	t, e := my.schema, my.engine
	m := t.model
	if m.key == "" || m.types[m.key] == nil || !m.allows("list") {
		return Grant{}, Grant{}, false
	}
	keys := []string{m.key}
	reads := append(keys, extra...)
	read := Access{Action: "list", Fields: reads, Reads: reads, Filters: keys}
	visible, err := e.authorize(ctx, m, read)
	if err != nil || t.requirePartition(visible, nil, m.key == m.PartitionKey) != nil {
		return Grant{}, Grant{}, false
	}
	lookup := visible
	if m.allows("get") {
		read.Action = "get"
		lookup, err = e.authorize(ctx, m, read)
		if err != nil || t.requirePartition(lookup, nil, m.key == m.PartitionKey) != nil {
			return Grant{}, Grant{}, false
		}
	}
	return visible, lookup, true
}

func (my *statement) scopeTests(base Grant, projections *[]string) func(Grant) int {
	// Most fields share a scope. Emit one CASE per distinct predicate, in
	// placeholder order before the primary-key and visibility conditions.
	scopes := []map[string]any{nil, base.Match}
	*projections = []string{"0", "1"}
	return func(g Grant) int {
		if len(g.Match) == 0 {
			return 1
		}
		for i := 1; i < len(scopes); i++ {
			if reflect.DeepEqual(g.Match, scopes[i]) {
				return i
			}
		}
		scopes = append(scopes, g.Match)
		cond := my.appendScope(nil, "", g.Match)
		*projections = append(*projections, "CASE WHEN "+strings.Join(cond, " AND ")+" THEN 1 ELSE 0 END")
		return len(*projections) - 1
	}
}

// VisibleKeys checks the same keys under several trusted viewer contexts.
// Each result is the unordered subset visible to that viewer under both list
// and primary-key policies. Columns are physical read dependencies. This
// read-only check neither locks rows nor authorizes a subsequent write.
func (my *Table) VisibleKeys(ctx context.Context, r Runner, ids []any, viewers []context.Context, columns ...string) ([][]any, error) {
	if len(ids) > actionBatch || len(viewers) > actionBatch {
		return nil, errors.New("too many visibility targets")
	}
	for _, col := range columns {
		if my.schema.names[col] == "" || my.schema.model.types[col] == nil {
			return nil, errors.New("invalid visibility column")
		}
	}
	result := make([][]any, len(viewers))
	if len(ids) == 0 {
		return result, nil
	}
	d := my.engine.dialect
	s := statement{dialect: d}
	var projections []string
	test := s.scopeTests(Grant{}, &projections)
	checks := make([][2]int, len(viewers))
	anyVisible := false
	for i, viewer := range viewers {
		if list, get, ok := my.itemVisibility(viewer, columns...); ok {
			checks[i] = [2]int{test(list), test(get)}
			anyVisible = true
		}
	}
	if !anyVisible {
		return result, nil
	}
	key := d.Quote(my.Key())
	s.conditions = []string{inList(&s, key, ids)}
	rows, err := r.QueryContext(ctx, "SELECT "+key+","+strings.Join(projections, ",")+" FROM "+catalog.TableSQL(d, my.schema.model.Table)+s.where(), s.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var id any
	flags, dest := scopeDestinations(len(projections), &id)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if b, ok := id.([]byte); ok {
			id = string(b)
		}
		for i, pair := range checks {
			if flags[pair[0]] && flags[pair[1]] {
				result[i] = append(result[i], id)
			}
		}
	}
	return result, rows.Err()
}

func scopeDestinations(n int, dest ...any) ([]bool, []any) {
	flags := make([]bool, n)
	dest = slices.Grow(dest, n)
	for i := range flags {
		dest = append(dest, &flags[i])
	}
	return flags, dest
}

// ItemAccess checks a visible primary key without loading any record values.
// A missing record and a record outside the caller's scope both return nil.
// Requested membership names are checked against read and replacement scopes.
// Current and proposed members are validated only during the mutation.
func (my *Table) ItemAccess(ctx context.Context, r Runner, id any, selection ItemSelection) (*ItemAccess, error) {
	t, e := my.schema, my.engine
	m := t.model
	visible, lookup, ok := my.itemVisibility(ctx)
	if !ok {
		return nil, nil
	}
	keys := []string{m.key}
	s := statement{dialect: e.dialect}
	var projections []string
	scope := s.scopeTests(visible, &projections)
	check := func(action string, inputs ...string) int {
		g, err := e.authorize(ctx, m, Access{Action: action, Filters: keys, Inputs: inputs, Fields: append(inputs, m.key)})
		if err != nil {
			return 0
		}
		return scope(g)
	}
	del := 0
	if selection.Delete && !my.ReadOnly() && my.Supports("delete") {
		del = check("delete")
	}
	type field struct {
		name string
		test int
	}
	var updates []field
	if selection.Update && !my.ReadOnly() && my.Supports("update") {
		for _, f := range my.Fields() {
			if !f.Writable || !my.Readable(ctx, f.Column) {
				continue
			}
			inputs := []string{f.Column}
			if source, _, member := strings.Cut(f.Column, "."); member {
				inputs = []string{source, f.Column}
			}
			if i := check("update", inputs...); i != 0 {
				updates = append(updates, field{f.Name, i})
			}
		}
	}
	type membership struct {
		name        string
		read, write int
	}
	var links []membership
	for _, name := range selection.Memberships {
		if read, write, ok := my.membershipAccess(ctx, name); ok {
			links = append(links, membership{name, scope(read), scope(write)})
		}
	}
	type step struct {
		name       string
		conditions [4]int
	}
	var steps []step
	var column string
	var list, get int
	for _, name := range selection.Transitions {
		guard, registered := m.transitions[name]
		if !registered || e.readOnly {
			continue
		}
		if column != guard.column {
			column = guard.column
			v, l, ok := my.itemVisibility(ctx, column)
			list, get = 0, 0
			if ok {
				list, get = scope(v), scope(l)
			}
		}
		if list == 0 {
			continue
		}
		g, err := e.authorize(ctx, m, Access{Action: name, Custom: true, Inputs: []string{"id"}})
		if err != nil {
			continue
		}
		state := scope(Grant{Match: map[string]any{column: guard.from}})
		steps = append(steps, step{name, [4]int{list, get, scope(g), state}})
	}
	s.match(m.key, "=", id)
	s.restrictGrants(visible, lookup)
	rows, err := r.QueryContext(ctx, "SELECT "+strings.Join(projections, ",")+" FROM "+catalog.TableSQL(e.dialect, m.Table)+s.where(), s.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	flags, dest := scopeDestinations(len(projections))
	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}
	access := &ItemAccess{Delete: flags[del], Update: []string{}, Memberships: []string{}, Transitions: []string{}}
	for _, f := range updates {
		if flags[f.test] {
			access.Update = append(access.Update, f.name)
		}
	}
	for _, link := range links {
		if flags[link.read] && flags[link.write] {
			access.Memberships = append(access.Memberships, link.name)
		}
	}
	for _, step := range steps {
		if !slices.ContainsFunc(step.conditions[:], func(index int) bool { return !flags[index] }) {
			access.Transitions = append(access.Transitions, step.name)
		}
	}
	return access, nil
}
