package openapi

import (
	"cmp"
	"errors"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

var direction = gql.NewEnum(gql.EnumConfig{Name: "ApiSortDirection", Values: gql.EnumValueConfigMap{"asc": {Value: "asc"}, "desc": {Value: "desc"}}})

var comparisons = map[string]func(int) bool{
	"eq":  func(n int) bool { return n == 0 },
	"neq": func(n int) bool { return n != 0 },
	"lt":  func(n int) bool { return n < 0 },
	"lte": func(n int) bool { return n <= 0 },
	"gt":  func(n int) bool { return n > 0 },
	"gte": func(n int) bool { return n >= 0 },
}

type column struct {
	key string
	typ *gql.Scalar
}

func (my column) value(row any) any {
	if my.key == "" {
		return row
	}
	obj, _ := row.(map[string]any)
	return obj[my.key]
}

func (my *operation) listArgs(name string, args gql.FieldConfigArgument, list bool) {
	where, order := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	inputs := map[*gql.Scalar]*gql.InputObject{}
	for field, col := range my.columns {
		if inputs[col.typ] == nil {
			ops := gql.InputObjectConfigFieldMap{"isNull": {Type: gql.Boolean}}
			for op := range comparisons {
				if col.typ != gql.Boolean || op == "eq" || op == "neq" {
					ops[op] = &gql.InputObjectFieldConfig{Type: col.typ}
				}
			}
			inputs[col.typ] = gql.NewInputObject(gql.InputObjectConfig{Name: name + col.typ.Name() + "Comparison", Fields: ops})
		}
		where[field] = &gql.InputObjectFieldConfig{Type: inputs[col.typ]}
		order[field] = &gql.InputObjectFieldConfig{Type: direction}
	}
	for key, typ := range map[string]gql.Input{
		"where":   gql.NewInputObject(gql.InputObjectConfig{Name: name + "Where", Fields: where}),
		"orderBy": gql.NewList(gql.NewNonNull(gql.NewInputObject(gql.InputObjectConfig{Name: name + "OrderBy", Fields: order}))),
		"offset":  gql.Int, "limit": gql.Int,
	} {
		if len(where) == 0 && (key == "where" || key == "orderBy") {
			continue
		}
		if args[key] == nil && (list || key == "where") {
			args[key] = &gql.ArgumentConfig{Type: typ, Description: "应用于本次远程响应中的记录。"}
		}
	}
}

// JSON numbers decode as float64, GraphQL Int arguments as int.
func compare(a, b any) int {
	if a == b {
		return 0
	}
	if a == nil {
		return 1
	}
	if b == nil {
		return -1
	}
	switch x := a.(type) {
	case string:
		return cmp.Compare(x, b.(string))
	case bool:
		if x {
			return 1
		}
		return -1
	default:
		return cmp.Compare(a.(float64), b.(float64))
	}
}

type condition struct {
	col    column
	accept func(int) bool
	want   any
}

func (my condition) matches(row any) bool {
	got := my.col.value(row)
	return (got != nil || my.want == nil) && my.accept(compare(got, my.want))
}

type sortKey struct {
	col  column
	desc bool
}

type page struct {
	tests         []condition
	order         []sortKey
	offset, limit int
	cursor        *engine.Cursor
	boundary      map[string]any
	backward      bool
}

func (my *operation) page(args map[string]any) (page, error) {
	p := page{limit: -1}
	// Native API parameters are sent only to the upstream service.
	local := func(name string) any {
		if my.query.Join == nil && my.params[name] != nil {
			return nil
		}
		return args[name]
	}
	if v, ok := local("limit").(int); ok {
		if v < 0 {
			return p, errors.New("negative limit")
		}
		p.limit = v
	}
	p.offset, _ = local("offset").(int)
	if p.offset < 0 {
		return p, errors.New("negative offset")
	}
	where, _ := local("where").(map[string]any)
	for name, raw := range where {
		col := my.columns[name]
		ops, _ := raw.(map[string]any)
		if len(ops) == 0 {
			return p, errors.New("empty comparison")
		}
		for op, want := range ops {
			if n, ok := want.(int); ok {
				want = float64(n)
			}
			if want == nil && op != "eq" && op != "neq" {
				return p, errors.New("null comparison")
			}
			if op == "isNull" {
				op = "eq"
				if want == false {
					op = "neq"
				}
				want = nil
			}
			p.tests = append(p.tests, condition{col, comparisons[op], want})
		}
	}
	order, _ := local("orderBy").([]any)
	for _, raw := range order {
		item, _ := raw.(map[string]any)
		if len(item) != 1 {
			return p, errors.New("expected one sort field")
		}
		for name, dir := range item {
			if dir == nil {
				return p, errors.New("missing direction")
			}
			p.order = append(p.order, sortKey{my.columns[name], dir == "desc"})
		}
	}
	if my.cursors != nil {
		key := my.columns[my.query.CursorKey]
		if !slices.ContainsFunc(p.order, func(by sortKey) bool { return by.col == key }) {
			p.order = append(p.order, sortKey{col: key})
		}
		if len(p.order) > 12 {
			return p, errors.New("cursor allows at most 12 sort keys")
		}
		p.backward = args["before"] != nil
		if p.backward && args["after"] != nil || (p.backward || args["after"] != nil || args["follow"] == true) && args["offset"] != nil {
			return p, errors.New("cursor direction and offset are mutually exclusive")
		}
	}
	return p, nil
}

func (my page) reject(row any) bool {
	for _, test := range my.tests {
		if !test.matches(row) {
			return true
		}
	}
	return false
}

type countMetric struct {
	name  string
	col   column
	total int
}

// Count before ordering or wrapping cursor rows. Never mutate a shared response.
func (my page) count(rows []any, metrics []countMetric) []any {
	if len(my.tests) == 0 && len(metrics) == 1 && metrics[0].name == "countRows" {
		return []any{map[string]any{"countRows": len(rows)}}
	}
	for _, row := range rows {
		if my.reject(row) {
			continue
		}
		for i, metric := range metrics {
			if metric.col.typ == nil || metric.col.value(row) != nil {
				metrics[i].total++
			}
		}
	}
	result := make(map[string]any, len(metrics))
	for _, metric := range metrics {
		result[metric.name] = metric.total
	}
	return []any{result}
}

func (my page) apply(rows []any, shared bool) []any {
	if my.offset >= len(rows) || my.limit == 0 {
		return rows[:0]
	}
	// A cached response or a joined value can be read by other aliases.
	if shared && (len(my.tests) > 0 || len(my.order) > 0) {
		rows = slices.Clone(rows)
	}
	if len(my.tests) > 0 {
		rows = slices.DeleteFunc(rows, my.reject)
	}
	if my.offset >= len(rows) {
		return rows[:0]
	}
	if len(my.order) > 0 {
		slices.SortStableFunc(rows, my.compare)
	}
	if my.boundary != nil {
		i, found := slices.BinarySearchFunc(rows, any(my.boundary), my.compare)
		if my.backward {
			rows = rows[:i]
			if my.limit >= 0 && len(rows) > my.limit {
				rows = rows[len(rows)-my.limit:]
			}
		} else {
			if found {
				i++
			}
			rows = rows[i:]
		}
	}
	rows = rows[my.offset:]
	if my.limit >= 0 {
		rows = rows[:min(len(rows), my.limit)]
	}
	if my.cursor != nil {
		// The mandatory key sort already gave this page a private slice.
		items := make([]cursorRow, len(rows))
		for i, row := range rows {
			items[i] = cursorRow{row.(map[string]any), &my}
			rows[i] = &items[i]
		}
	}
	return rows
}

func (my page) compare(a, b any) int {
	for _, by := range my.order {
		x, y := by.col.value(a), by.col.value(b)
		if n := compare(x, y); n != 0 {
			if by.desc && x != nil && y != nil {
				return -n
			}
			return n
		}
	}
	return 0
}
