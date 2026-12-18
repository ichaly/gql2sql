package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

type changeSet struct {
	ids      []any
	patches  []map[string]any
	columns  map[string][]int
	inputs   []string
	guarded  bool
	internal bool
}

func (my *tableSchema) parseChanges(items []any, restore, intermediate bool) (*changeSet, error) {
	if len(items) < 1 || len(items) > 200 {
		return nil, errors.New("changes requires 1 to 200 rows")
	}
	batch := &changeSet{internal: restore}
	patches := make([]map[string]any, len(items))
	ids := make([]any, len(items))
	keys := make(map[string]bool, len(items))
	columns := map[string][]int{}
	guarded := false
	for i, item := range items {
		row := item.(map[string]any)
		guarded = guarded || row["expected"] != nil
		ids[i] = row["id"]
		key := fmt.Sprint(ids[i])
		if keys[key] {
			return nil, batch.at(i, "id", errors.New("duplicate change key"))
		}
		keys[key] = true
		patches[i] = my.inputRow(row["patch"].(map[string]any))
		if len(patches[i]) == 0 && (!intermediate || row["expected"] == nil) {
			return nil, batch.at(i, "patch", errors.New("empty change patch"))
		}
		for f := range patches[i] {
			columns[f] = nil
		}
	}
	batch.ids, batch.patches, batch.columns, batch.guarded = ids, patches, columns, guarded
	batch.inputs = slices.Sorted(maps.Keys(columns))
	return batch, nil
}

// Internal batches have no public changes argument.
func (my *changeSet) at(i int, part string, err error) error {
	if my.internal {
		return err
	}
	return &inputError{error: err, arg: "changes", row: i, tail: []any{part}}
}

func (my *changeSet) validate(t *tableSchema, g Grant) error {
	for i, row := range my.patches {
		if err := t.validatePatch(row, g); err != nil {
			return my.at(i, "patch", err)
		}
	}
	return nil
}

// Validate one set of permissions for the complete patch, then lock the
// permitted keys and apply all changes in one statement.
func (my *tableSchema) changeBatch(e *Engine, p gql.ResolveParams, r Runner, filter map[string]any, source *Grant) ([]map[string]any, error) {
	items, _ := p.Args["changes"].([]any)
	batch, err := my.parseChanges(items, source != nil, false)
	if err != nil {
		return nil, err
	}
	m := my.model
	ids, patches := batch.ids, batch.patches
	access := m.inputNames(batch.inputs, patches...)
	c := tableCompiler{engine: e, statement: statement{dialect: e.dialect}}
	var condition string
	filters := []string{m.key}
	if filter != nil || batch.guarded {
		used := map[string]bool{m.key: true}
		q := e.dialect.Quote
		compile := func(test map[string]any) (string, error) {
			return c.predicate(p.Context, my, q(m.Table), test, used, 0, nil)
		}
		// SELECT parameters precede WHERE parameters on positional dialects.
		if filter != nil {
			var err error
			condition, err = compile(filter)
			if err != nil {
				return nil, err
			}
		}
		if batch.guarded {
			var checks strings.Builder
			checks.WriteString("CASE " + q(m.key))
			for i, item := range items {
				test, ok := item.(map[string]any)["expected"].(map[string]any)
				if !ok {
					continue
				}
				id := c.bind(ids[i])
				match, err := compile(test)
				if err != nil {
					return nil, batch.at(i, "expected", err)
				}
				// A failed expectation excludes the key from the locked set,
				// causing the same failure as a missing or unauthorized target.
				checks.WriteString(" WHEN " + id + " THEN " + match)
			}
			checks.WriteString(" ELSE TRUE END")
			c.conditions = append(c.conditions, checks.String())
		}
		filters = slices.Sorted(maps.Keys(used))
	}
	g, err := e.authorize(p.Context, m, Access{Action: "update", Inputs: access, Filters: filters, Fields: slices.Concat(access, filters)})
	if err != nil {
		return nil, err
	}
	if source != nil && source.Tenant != "" && m.Tenant != "" && g.Tenant != source.Tenant {
		return nil, errors.New("snapshot unavailable")
	}
	if err := batch.validate(my, g); err != nil {
		return nil, err
	}
	c.restrict(g.Match)
	matchIDs(&c.statement, m.key, ids)
	found, err := my.lockMatchingKeys(p.Context, e, r, &c.statement, condition, 0)
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		return nil, errors.New("change target unavailable")
	}
	if filter != nil && slices.Contains(found, nil) {
		keys := map[string]bool{}
		for _, id := range found {
			if id != nil {
				keys[fmt.Sprint(id)] = true
			}
		}
		if len(keys) == 0 {
			return []map[string]any{}, nil
		}
		batch.retain(func(i int) bool { return keys[fmt.Sprint(ids[i])] })
		if len(batch.ids) != len(keys) {
			return nil, errors.New("noncanonical change key")
		}
	}
	if err := my.applyChanges(p.Context, e, r, batch, g, items); err != nil {
		return nil, err
	}
	return my.returnRows(e, p, r, batch.ids, g)
}

// Compact only after every target has been authorized and locked. Keep the
// original request intact for inputPath when a later write fails.
func (my *changeSet) retain(keep func(int) bool) {
	n := 0
	for i, id := range my.ids {
		if keep(i) {
			my.ids[n], my.patches[n] = id, my.patches[i]
			n++
		}
	}
	if n != len(my.ids) {
		my.ids, my.patches = my.ids[:n], my.patches[:n]
		clear(my.columns)
		my.inputs = nil
	}
}

// Apply a validated batch after its callers have locked every target.
func (my *tableSchema) applyChanges(ctx context.Context, e *Engine, r Runner, batch *changeSet, g Grant, items []any) error {
	if len(batch.ids) == 0 {
		return nil
	}
	patchError := func(i int, err error) error {
		if !batch.internal && len(batch.ids) != len(items) {
			id := batch.ids[i]
			i = slices.IndexFunc(items, func(v any) bool { return v.(map[string]any)["id"] == id })
		}
		return batch.at(i, "patch", err)
	}
	m := my.model
	ids, patches, inputs, columns := batch.ids, batch.patches, batch.inputs, batch.columns
	if len(my.selfKeys) > 0 {
		if _, err := my.dependencies(e, ctx, r, patches); err != nil {
			return err
		}
	}
	if err := my.bindRows(e, ctx, r, patches, 0, patchError); err != nil {
		return err
	}
	for i, row := range patches {
		if err := m.prepareWrite(ctx, row, g.Match, false); err != nil {
			return patchError(i, err)
		}
		for f := range row {
			columns[f] = append(columns[f], i)
		}
	}
	if inputs == nil || len(m.Derived) > 0 {
		inputs = slices.Sorted(maps.Keys(columns))
	}
	// One key per target, then a key/value pair per assigned column.
	bindings := len(ids) + len(g.Match)
	for _, indices := range columns {
		bindings += 2 * len(indices)
	}
	s := statement{dialect: e.dialect, args: make([]any, 0, bindings)}
	sets := make([]string, 0, len(inputs))
	for _, f := range inputs {
		indices := columns[f]
		sets = append(sets, catalog.CaseAssignment(e.dialect, m.key, f, len(indices), func(j int) (string, string) {
			i := indices[j]
			return s.bind(ids[i]), s.assignment(m, f, patches[i][f])
		}))
	}
	matchIDs(&s, m.key, ids)
	s.restrict(g.Match)
	if _, err := r.ExecContext(ctx, "UPDATE "+catalog.TableSQL(e.dialect, m.Table)+" SET "+strings.Join(sets, ",")+s.where(), s.args...); err != nil {
		return e.failed(ctx, err)
	}
	trackWrites(ctx, m, ids, columns)
	return nil
}

// Keep each expected condition paired with its key. The relation constraint
// is applied to their union, so children cannot be moved between parents.
func (my *changeSet) targets(key string, items []any) (map[string]any, error) {
	or := make([]any, len(items))
	for i, item := range items {
		row := item.(map[string]any)
		test := map[string]any{key: map[string]any{"eq": my.ids[i]}}
		if expected, ok := row["expected"].(map[string]any); ok {
			if len(expected) == 0 {
				return nil, my.at(i, "expected", errors.New("empty change expectation"))
			}
			if _, same := expected[key]; same {
				test = map[string]any{"and": []any{test, expected}}
			} else {
				maps.Copy(test, expected)
			}
		}
		or[i] = test
	}
	return map[string]any{"or": or}, nil
}

func (my *changeSet) conflict(found []any) error {
	keys := make(map[string]bool, len(found))
	for _, id := range found {
		keys[fmt.Sprint(id)] = true
	}
	err := errors.New("change target unavailable")
	for i, id := range my.ids {
		if !keys[fmt.Sprint(id)] {
			return my.at(i, "expected", err)
		}
	}
	return err
}
