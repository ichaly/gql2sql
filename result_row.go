package gql2sql

import gql "github.com/gql-go/graphql"

// A layout is built once per projection. SQL and decoded JSON keep the same
// column order. Loaders and cursors can reserve extra positions at the end.
type rowLayout struct {
	index          map[string]int
	columns, width int
}

// A missing loader key or unmatched union is absent in ReadKeys maps.
// An explicitly loaded nil must remain present.
type absentSlot struct{}

type resultRow struct {
	*rowLayout
	values []any
}

func newRowLayout(columns []string) *rowLayout {
	n := len(columns)
	layout := &rowLayout{index: make(map[string]int, n), columns: n, width: n}
	for i, name := range columns {
		// Union branches share one name. Keep the first position so writing
		// the selected branch never overwrites an unread JSON value.
		if _, ok := layout.index[name]; !ok {
			layout.index[name] = i
		}
	}
	return layout
}

func (my *tableProjection) rowLayout() *rowLayout {
	if my.layout == nil {
		my.layout = newRowLayout(mapSlice(my.slots, func(s querySlot) string { return s.name }))
		for _, name := range my.loaders {
			my.layout.reserve(name)
		}
		if my.cursor != nil {
			my.layout.reserve("cursor")
		}
	}
	return my.layout
}

func (my *rowLayout) reserve(name string) {
	if _, ok := my.index[name]; !ok {
		my.index[name] = my.width
		my.width++
	}
}

func (my *rowLayout) row(values []any) *resultRow {
	for len(values) < my.width {
		values = append(values, absentSlot{})
	}
	return &resultRow{my, values}
}

func (my *resultRow) get(name string) any {
	if i, ok := my.index[name]; ok {
		if _, absent := my.values[i].(absentSlot); !absent {
			return my.values[i]
		}
	}
	return nil
}

func (my *resultRow) set(name string, value any) {
	my.values[my.index[name]] = value
}

// Resolve supplies fields without an explicit resolver through gql.FieldResolver.
func (my *resultRow) Resolve(p gql.ResolveParams) (any, error) {
	value := my.get(p.Info.FieldName)
	// Match gql.DefaultResolveFn for lazy values supplied by a loader.
	if load, ok := value.(func() any); ok {
		return load(), nil
	}
	return value, nil
}

// KeyReader exposes named maps to callers which add their own fields.
func sourceValue(source any, name string) any {
	if row, ok := source.(*resultRow); ok {
		return row.get(name)
	}
	fields, _ := source.(map[string]any)
	return fields[name]
}

func (my *resultRow) asMap() map[string]any {
	out := make(map[string]any, len(my.index))
	for name, i := range my.index {
		v := my.values[i]
		switch x := v.(type) {
		case absentSlot:
			continue
		case *resultRow:
			v = x.asMap()
		case []any:
			for j, item := range x {
				if child, ok := item.(*resultRow); ok {
					x[j] = child.asMap()
				}
			}
		}
		out[name] = v
	}
	return out
}
