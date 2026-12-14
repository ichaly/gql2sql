package gql2sql

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Validate one set of permissions for the complete patch, then lock the
// permitted keys and apply all changes in one statement.
func (my *tableSchema) changeBatch(e *Engine, p gql.ResolveParams, r Runner) ([]map[string]any, error) {
	items, _ := p.Args["changes"].([]any)
	if len(items) < 1 || len(items) > 200 {
		return nil, errors.New("changes requires 1 to 200 rows")
	}
	m := my.model
	patches := make([]map[string]any, len(items))
	ids := make([]any, len(items))
	keys := map[string]bool{}
	columns := map[string][]int{}
	for i, item := range items {
		row := item.(map[string]any)
		ids[i] = row["id"]
		key := fmt.Sprint(ids[i])
		if keys[key] {
			return nil, errors.New("duplicate change key")
		}
		keys[key] = true
		patches[i] = my.inputRow(row["patch"].(map[string]any))
		if len(patches[i]) == 0 {
			return nil, errors.New("empty change patch")
		}
		for f := range patches[i] {
			columns[f] = append(columns[f], i)
		}
	}
	inputs := slices.Sorted(maps.Keys(columns))
	access := m.inputNames(inputs, patches...)
	g, err := e.authorize(p.Context, m, Access{Action: "update", Inputs: access, Filters: []string{m.key}, Fields: append(slices.Clone(access), m.key)})
	if err != nil {
		return nil, err
	}
	if err = my.validatePatch(patches, g); err != nil {
		return nil, err
	}
	if len(my.selfKeys) > 0 {
		if _, err = my.dependencies(e, p.Context, r, patches); err != nil {
			return nil, err
		}
	}
	lock := statement{dialect: e.dialect}
	lock.restrict(g.Match)
	matchIDs(&lock, m.key, ids)
	found, err := my.lockKeys(p.Context, e, r, &lock)
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		return nil, errors.New("change target unavailable")
	}
	if err = my.bindRows(e, p.Context, r, patches, 0); err != nil {
		return nil, err
	}
	if len(m.Derived) > 0 || len(m.TextInputs) > 0 {
		for i, row := range patches {
			if err = m.derive(row, g.Match); err != nil {
				return nil, err
			}
			for source, d := range m.Derived {
				if _, ok := row[source]; ok {
					for _, f := range d.Columns {
						columns[f] = append(columns[f], i)
					}
				}
			}
		}
		inputs = slices.Sorted(maps.Keys(columns))
	}
	s := statement{dialect: e.dialect}
	q := e.dialect.Quote
	var sets []string
	for _, f := range inputs {
		var b strings.Builder
		b.WriteString(q(f) + "=CASE " + q(m.key))
		for _, i := range columns[f] {
			b.WriteString(" WHEN " + s.bind(ids[i]) + " THEN " + s.assignment(m, f, patches[i][f]))
		}
		b.WriteString(" ELSE " + q(f) + " END")
		sets = append(sets, b.String())
	}
	matchIDs(&s, m.key, ids)
	s.restrict(g.Match)
	if _, err = r.ExecContext(p.Context, "UPDATE "+catalog.TableSQL(e.dialect, m.Table)+" SET "+strings.Join(sets, ",")+s.where(), s.args...); err != nil {
		return nil, e.failed(p.Context, err)
	}
	return my.returnRows(e, p, r, ids, g)
}
