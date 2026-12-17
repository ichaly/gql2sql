package gql2sql

import (
	"context"
	"fmt"
	"slices"
)

// NameHint suggests a public field for a selected key. Relationship is
// empty for the selected row's own key. Path uses response aliases.
type NameHint struct {
	Path, Table, Key, Name, Relationship string
}

// Display registers the physical label column during schema construction
// and returns its public field name. A missing label is never inferred.
func (my *Schema) Display(table, column string) (string, error) {
	t := my.tables[table]
	if t == nil || t.names[column] == "" || t.display != "" {
		return "", fmt.Errorf("invalid or repeated display column on %s", table)
	}
	t.display = column
	return t.names[column], nil
}

func (my *tableProjection) selectedKey() string {
	for _, key := range my.model.keys {
		if my.selected[key] != nil {
			return key
		}
	}
	return ""
}

// Only inspect predicates on this row, never another table's columns.
func filtersBy(where map[string]any, field string) bool {
	if _, ok := where[field]; ok {
		return true
	}
	for _, op := range []string{"and", "or", "not"} {
		switch v := where[op].(type) {
		case map[string]any:
			if filtersBy(v, field) {
				return true
			}
		case []any:
			for _, item := range v {
				if child, ok := item.(map[string]any); ok && filtersBy(child, field) {
					return true
				}
			}
		}
	}
	return false
}

type nameCheck struct {
	access Access
	field  string
	lookup bool
}

func (my *tableProjection) reportNames(ctx context.Context, c *tableCompiler, path string, parent *tableProjection) {
	allowed := func(field string) bool {
		a := my.page.label.access
		a.Reads = slices.Concat(a.Reads, []string{field})
		a.Fields = slices.Concat(a.Fields, []string{field})
		_, err := c.engine.authorize(ctx, my.model, a)
		return err == nil
	}
	if my.display != "" && my.selected[my.display] == nil && !my.page.label.lookup {
		if key := my.selectedKey(); key != "" && allowed(my.display) {
			c.observer.MissingName(NameHint{Path: path, Table: my.model.PublicName, Key: my.names[key], Name: my.names[my.display]})
		}
	}
	for _, name := range my.displayLinks {
		rel := my.relations[name]
		t := rel.target
		mapped := c.observer.mapped[t]
		joined := parent != nil && parent.tableSchema == t && my.page.label.field == rel.reverse && parent.selected[t.display] != nil
		if joined || mapped != nil && mapped != my && mapped != parent {
			continue
		}
		for _, key := range rel.keys {
			if my.selected[key.parent] == nil {
				continue
			}
			if slices.ContainsFunc(my.slots, func(s querySlot) bool {
				return s.child != nil && s.child.page.label != nil && s.child.page.label.field == name && s.child.selected[t.display] != nil
			}) || !allowed(name) {
				break
			}
			if _, err := rel.joinGrant(ctx, c.engine, Access{Reads: []string{t.display}}); err == nil {
				c.observer.MissingName(NameHint{Path: path, Table: t.model.PublicName, Key: my.names[key.parent], Name: t.names[t.display], Relationship: name})
			}
			break
		}
	}
}
