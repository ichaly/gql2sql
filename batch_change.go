package gql2sql

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func validVersion(value any) bool {
	v, _ := value.(int)
	return v > 0 && v < 1<<31-1
}

type changeSet struct {
	versions []int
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
	if h := my.model.guard; h != nil && h.Version != "" {
		batch.versions = make([]int, len(items))
	}
	patches := make([]map[string]any, len(items))
	ids := make([]any, len(items))
	keys := make(map[string]bool, len(items))
	columns := map[string][]int{}
	guarded := false
	for i, item := range items {
		row := item.(map[string]any)
		if batch.versions != nil {
			if !validVersion(row["expectedVersion"]) {
				return nil, batch.at(i, "expectedVersion", errors.New("invalid version"))
			}
			batch.versions[i] = row["expectedVersion"].(int)
		}
		guarded = guarded || row["expected"] != nil
		ids[i] = row["id"]
		key := loaderKey(ids[i])
		if keys[key] {
			return nil, batch.at(i, "id", errors.New("duplicate change key"))
		}
		keys[key] = true
		patches[i], _ = my.inputRow(row["patch"].(map[string]any))
		if len(patches[i]) == 0 && (!intermediate || row["expected"] == nil) {
			return nil, batch.at(i, "patch", errors.New("empty change patch"))
		}
		for f := range patches[i] {
			columns[f] = nil
		}
	}
	batch.ids, batch.patches, batch.columns, batch.guarded = ids, patches, columns, guarded
	batch.inputs = sortedKeys(columns)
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
func (my *tableSchema) changeBatch(e *Engine, p gql.ResolveParams, r Runner, filter map[string]any, source *Grant) ([]*resultRow, error) {
	items, _ := p.Args["changes"].([]any)
	batch, err := my.parseChanges(items, source != nil, false)
	if err != nil {
		return nil, err
	}
	m := my.model
	ids := batch.ids
	c := tableCompiler{engine: e, dialect: e.dialect}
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
		filters = sortedKeys(used)
	}
	if batch.versions != nil {
		filters = append(filters, m.guard.Version)
	}
	g, err := e.authorize(p.Context, m, m.changeAccess("update", filters, nil, batch))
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
	batch.matchTargets(&c.statement, m)
	found, err := my.lockMatchingKeys(p.Context, e, r, &c.statement, condition, 0)
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		return nil, errors.New("change target unavailable")
	}
	if filter != nil && slices.Contains(found, nil) {
		keys := changeKeys(found)
		if len(keys) == 0 {
			return []*resultRow{}, nil
		}
		batch.retain(func(i int) bool { return keys[loaderKey(ids[i])] })
		if len(batch.ids) != len(keys) {
			return nil, errors.New("noncanonical change key")
		}
	}
	if err := my.applyChanges(p.Context, e, r, batch, g, items); err != nil {
		return nil, err
	}
	return my.returnRows(e, p, r, batch.ids, g)
}

// Lock and UPDATE must match the same keys. Within this exact key set
// the assignment expression is also an equality test for the old versions.
func (my *changeSet) matchTargets(s *statement, m *model) {
	s.matchIDs(m.key, my.ids)
	if my.versions != nil {
		s.conditions = append(s.conditions, my.bindVersions(s, m, my.versions))
	}
}

func (my *changeSet) bindVersions(s *statement, m *model, versions []int) string {
	return catalog.BindAssignment(s.dialect, m.key, m.guard.Version, len(my.ids), &s.args, func(i int) (any, any) {
		return my.ids[i], versions[i]
	})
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
		if _, err := my.dependencies(e, ctx, r, patches, g.Tenant); err != nil {
			return err
		}
	}
	if err := my.bindRows(e, ctx, r, patches, 0, rowLocator{tenant: g.Tenant, at: patchError}); err != nil {
		return err
	}
	effect, err := m.guard.prepare(ctx, r, "update", ids, batch.versions)
	if err != nil {
		return e.failed(ctx, err)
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
		inputs = sortedKeys(columns)
	}
	// One key per target, then a key/value pair per assigned column.
	bindings := len(ids) + len(g.Match) + len(effect.Values) + 2*len(batch.versions)
	for _, indices := range columns {
		bindings += 2 * len(indices)
	}
	s := statement{dialect: e.dialect, args: make([]any, 0, bindings)}
	sets := make([]string, 0, len(inputs)+len(effect.Values)+min(1, len(batch.versions)))
	if len(batch.versions) > 1 {
		col := e.dialect.Quote(m.guard.Version)
		set := col + "=" + col + "+1"
		// Plugins that assign custom versions must keep each value with its key.
		if !slices.EqualFunc(batch.versions, effect.Versions, func(old, next int) bool { return next == old+1 }) {
			set = batch.bindVersions(&s, m, effect.Versions)
		}
		sets = append(sets, set)
	}
	// Common fills have one binding for the entire batch.
	for _, col := range sortedKeys(effect.Values) {
		sets = append(sets, e.dialect.Quote(col)+"="+s.assignment(m, col, effect.Values[col]))
	}
	for _, f := range inputs {
		indices := columns[f]
		sets = append(sets, catalog.CaseAssignment(e.dialect, m.key, f, len(indices), func(j int) (string, string) {
			i := indices[j]
			return s.bind(ids[i]), s.assignment(m, f, patches[i][f])
		}))
	}
	batch.matchTargets(&s, m)
	s.restrict(g.Match)
	result, err := r.ExecContext(ctx, "UPDATE "+catalog.TableSQL(e.dialect, m.Table)+" SET "+strings.Join(sets, ",")+s.where(), s.args...)
	if err != nil {
		return e.failed(ctx, err)
	}
	if batch.versions != nil {
		n, err := result.RowsAffected()
		if err != nil {
			return e.failed(ctx, err)
		}
		if n != int64(len(ids)) {
			return errors.New("change target unavailable")
		}
	}
	if err := effect.apply(ctx, e, r, ids); err != nil {
		return err
	}
	m.trackWrites(ctx, ids, columns)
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

func changeKeys(found []any) map[string]bool {
	keys := make(map[string]bool, len(found))
	for _, id := range found {
		if id != nil {
			keys[loaderKey(id)] = true
		}
	}
	return keys
}

func (my *changeSet) conflict(found []any) error {
	keys := changeKeys(found)
	err := errors.New("change target unavailable")
	for i, id := range my.ids {
		if !keys[loaderKey(id)] {
			return my.at(i, "expected", err)
		}
	}
	return err
}
