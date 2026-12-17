package gql2sql

import (
	"errors"
	"fmt"
	"slices"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// KeyReader binds one indexed column to the engine's selection and access rules.
type KeyReader struct {
	*Table
	column string
}

// KeyReaders maps physical tables to lookup columns. Empty chooses the primary
// key. Verify alternate keys together using the configured catalog reader.
func (my *Schema) KeyReaders(columns map[string]string) (map[string]*KeyReader, error) {
	readers := make(map[string]*KeyReader, len(columns))
	var check []string
	for name, col := range columns {
		t := my.Table(name)
		if t == nil || t.Key() == "" || t.Field(t.Key()) == "" || !t.Supports("list") {
			return nil, fmt.Errorf("invalid lookup table %q", name)
		}
		if col == "" {
			col = t.Key()
		}
		if col != t.Key() {
			m := t.schema.model
			if t.Field(col) == "" || (m.types[col] != gql.String && m.types[col] != gql.ID) || m.TextInputs[col].Load != nil || m.Arrays[col].Type != nil {
				return nil, fmt.Errorf("invalid lookup column %s.%s", name, col)
			}
			check = append(check, name)
		}
		readers[name] = &KeyReader{t, col}
	}
	if err := my.requireUnique(check, columns); err != nil {
		return nil, err
	}
	return readers, nil
}

// RequireTenantKeys verifies that each table can contain at most one row
// per tenant. It does not expose the tenant column to GraphQL.
func (my *Schema) RequireTenantKeys(tables []string) error {
	if len(tables) == 0 {
		return nil
	}
	columns := make(map[string]string, len(tables))
	for _, name := range tables {
		t := my.Table(name)
		if t == nil || t.schema.model.Tenant == "" {
			return fmt.Errorf("expected tenant column on %s", name)
		}
		columns[name] = t.schema.model.Tenant
	}
	return my.requireUnique(tables, columns)
}

func (my *Schema) requireUnique(tables []string, columns map[string]string) error {
	if len(tables) == 0 {
		return nil
	}
	keys, err := my.unique(tables)
	if err != nil {
		return err
	}
	for _, name := range tables {
		col := columns[name]
		if !slices.ContainsFunc(keys[name], func(key catalog.UniqueKey) bool { return len(key.Columns) == 1 && key.Columns[0] == col }) {
			return fmt.Errorf("expected a unique key for %s.%s", name, col)
		}
	}
	return nil
}

// KeyField returns the public lookup field name.
func (my *KeyReader) KeyField() string { return my.Field(my.column) }

// Object exposes the compiled output type for extension unions. Do not mutate it.
func (my *KeyReader) Object() *gql.Object { return my.schema.row }

// ReadKeys resolves a selection by unique key in input order, preserving
// duplicates and leaving missing or filtered rows nil. One batch per table.
func (my *KeyReader) ReadKeys(p gql.ResolveParams, r Runner, ids []any) ([]map[string]any, error) {
	t := my.schema
	if len(ids) == 0 || len(ids) > min(actionBatch, t.maxLimit) {
		return nil, errors.New("invalid key batch size")
	}
	for _, id := range ids {
		if id == nil || !my.engine.validInput(t.model.types[my.column], id) {
			return nil, errors.New("invalid key")
		}
	}
	b := my.engine.newReadBatch()
	c := b.compiler
	c.keyed = my.column
	root, err := c.selectRows(t, p, map[string]any{"limit": len(ids)}, 0, "", func(alias string, filters map[string]bool, _ *cursorGrants) (string, error) {
		filters[my.column] = true
		return inList(&c.statement, alias+"."+c.dialect.Quote(my.column), ids), nil
	})
	if err != nil {
		return nil, err
	}
	b.roots = []rootSelection{root}
	if err := b.fetch(p.Context, r); err != nil {
		return nil, err
	}
	rows := b.values[0].([]map[string]any)
	index := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		index[loaderKey(row[my.column])] = row
	}
	result := make([]map[string]any, len(ids))
	for i, id := range ids {
		result[i] = index[loaderKey(id)]
	}
	return result, nil
}
