package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// These definitions drive both comparison input types and SQL generation.
// All client values are bound parameters; only registered operators become SQL.
type comparison struct {
	name, sql, description string
}

// Shared by all schemas. Clip before a caller can append dialect operators.
var equalityOps = []comparison{
	{"eq", "=", "等于给定值，null 匹配 SQL NULL。"},
	{"neq", "<>", "不等于给定值，null 匹配非空列。"},
}
var inequalityOps = []comparison{
	{"gt", ">", "大于给定值。"},
	{"gte", ">=", "大于或等于给定值。"},
	{"lt", "<", "小于给定值。"},
	{"lte", "<=", "小于或等于给定值。"},
}
var orderedOps = slices.Concat(equalityOps, inequalityOps)
var listOps = []comparison{
	{"in", "IN", "匹配集合中的任意值。空集合不匹配任何行。"},
	{"notIn", "NOT IN", "排除集合中的值。空集合不排除任何行。"},
}
var nullOps = []comparison{
	{"isNull", "IS NULL", "true 匹配空值，false 匹配非空值。"},
}
var externalOps = slices.Concat(equalityOps, nullOps)
var booleanOps = slices.Concat(equalityOps, listOps, nullOps)
var scalarOps = slices.Concat(orderedOps, listOps, nullOps)
var patternOps = []comparison{
	{"contains", "LIKE", "匹配文字子串，百分号和下划线也按字面值处理。"},
	{"startsWith", "LIKE", "匹配字面前缀，百分号和下划线没有通配含义。"},
	{"endsWith", "LIKE", "匹配字面后缀，百分号和下划线没有通配含义。"},
	{"iContains", "LIKE", "两端转小写后匹配字面子串。"},
	{"iStartsWith", "LIKE", "两端转小写后匹配字面前缀。"},
	{"iEndsWith", "LIKE", "两端转小写后匹配字面后缀。"},
	{"iLike", "LIKE", "转为小写后按 LIKE 模式匹配，大小写转换遵循数据库规则。"},
	{"like", "LIKE", "使用 SQL LIKE 模式匹配，% 表示任意长度，_ 表示一个字符。"},
}
var textOps = slices.Concat(scalarOps, patternOps)

func columnComparisons(t *gql.Scalar, text bool) []comparison {
	switch {
	case t == jsonColumn:
		return slices.Clip(nullOps)
	case t == gql.Boolean:
		return slices.Clip(booleanOps)
	case text:
		return slices.Clip(textOps)
	default:
		return slices.Clip(scalarOps)
	}
}

func comparisonInput(name string, t *gql.Scalar, ops []comparison, fields gql.InputObjectConfigFieldMap) *gql.InputObject {
	if fields == nil {
		fields = gql.InputObjectConfigFieldMap{}
	}
	for _, op := range ops {
		var input gql.Input = t
		switch op.sql {
		case "IN", "NOT IN", "OVERLAPS", "CONTAINS":
			input = gql.NewList(required(t))
		case "IS NULL":
			input = gql.Boolean
		}
		fields[op.name] = &gql.InputObjectFieldConfig{Type: input, Description: op.description}
	}
	var result *gql.InputObject
	result = gql.NewInputObject(gql.InputObjectConfig{Name: name, Description: "同一列上的比较条件通过 AND 组合。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		fields["and"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(result)), Description: "满足列表中的全部比较条件。"}
		fields["or"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(result)), Description: "至少满足列表中的一个比较条件。"}
		fields["not"] = &gql.InputObjectFieldConfig{Type: result, Description: "对该列的比较条件取反。"}
		return fields
	})})
	return result
}

func (my tableRelation) filterKeys(name string, parent, target map[string]bool) {
	parent[name] = true
	if my.target.embedded != nil {
		parent[my.target.embedded.column] = true
	}
	for _, key := range my.keys {
		parent[key.parent] = true
		target[key.child] = true
	}
}

func (my *tableCompiler) filterGrant(ctx context.Context, rel tableRelation, used map[string]bool, where map[string]any, grants *cursorGrants) (Grant, error) {
	filters := slices.Sorted(maps.Keys(used))
	g, err := my.engine.authorize(ctx, rel.target.model, Access{Action: "list", Fields: filters, Filters: filters})
	if err == nil && rel.walk == nil {
		err = rel.checkPartition(g, where)
	}
	if err == nil {
		grants.add(g)
	}
	return g, err
}

func (my *tableCompiler) predicate(ctx context.Context, t *tableSchema, alias string, input map[string]any, used map[string]bool, depth int, grants *cursorGrants) (string, error) {
	if depth > 24 {
		return "", errors.New("filter nesting exceeds 24")
	}
	var terms []string
	for _, field := range slices.Sorted(maps.Keys(input)) {
		value := input[field]
		switch field {
		case "compare":
			term, err := my.compareColumns(ctx, t, alias, value, used, depth, grants)
			if err != nil {
				return "", err
			}
			terms = append(terms, term)
		case "and", "or", "not":
			if field == "or" && depth < 24 {
				if set := my.keySet(t, alias, value, used, depth+1); set != "" {
					terms = append(terms, set)
					continue
				}
			}
			term, err := booleanPredicate(field, value, func(child map[string]any) (string, error) {
				return my.predicate(ctx, t, alias, child, used, depth+1, grants)
			})
			if err != nil {
				return "", err
			}
			terms = append(terms, term)
		default:
			if t.model.polygon != nil && polygonInputs[field].op != "" {
				term, err := my.polygonFilter(t, alias, polygonInputs[field], value)
				if err != nil {
					return "", err
				}
				used[t.model.Polygon] = true
				terms = append(terms, term)
				continue
			}
			if t.model.points != nil && pointInputs[field].fields != nil {
				term, err := my.pointFilter(t, alias, field, value)
				if err != nil {
					return "", err
				}
				used[t.model.Point] = true
				terms = append(terms, term)
				continue
			}
			rel, exists := t.relations[field]
			u, poly := t.unions[field]
			if exists || poly {
				obj, _ := value.(map[string]any)
				var tag string
				var walk map[string]any
				if rel.walk != nil {
					walk = obj
					obj, _ = walk["where"].(map[string]any)
					if len(obj) == 0 {
						return "", errors.New("walk requires a non-empty where")
					}
				}
				if poly {
					if len(obj) != 1 {
						return "", fmt.Errorf("%s requires exactly one target", field)
					}
					if err := my.countBranches(1); err != nil {
						return "", err
					}
					for name, condition := range obj {
						rel, tag = u.filterBranch(name, used)
						obj, _ = condition.(map[string]any)
					}
					if tag == "" || len(obj) == 0 {
						return "", fmt.Errorf("invalid target filter on %s", field)
					}
				}
				targetUsed := map[string]bool{}
				rel.filterKeys(field, used, targetUsed)
				child := fmt.Sprintf("_f%d", depth)
				condition, err := my.predicate(ctx, rel.target, child, obj, targetUsed, depth+1, grants)
				if err != nil {
					return "", err
				}
				grant, err := my.filterGrant(ctx, rel, targetUsed, obj, grants)
				if err != nil {
					return "", err
				}
				if rel.walk != nil {
					path, err := my.walk(t, walk, alias, child, condition, grant)
					if err != nil {
						return "", err
					}
					terms = append(terms, path)
					continue
				}
				link, err := my.join(ctx, rel, alias, child, grants)
				if err != nil {
					return "", err
				}
				if poly {
					// Keep the discriminator inside EXISTS so NOT also matches null references.
					link += " AND " + my.discriminator(alias, u.kind) + "=" + my.bind(tag)
				}
				conditions := append([]string{condition, link}, my.scope(child, grant)...)
				query := "SELECT 1 FROM " + rel.target.source(my.dialect, alias) + " " + child + " WHERE " + strings.Join(conditions, " AND ")
				// MySQL 8.4 can decorrelate JSON_TABLE under EXISTS and drop
				// matches. Keep the array expansion local to this parent.
				if rel.target.embedded != nil {
					terms = append(terms, "("+query+" LIMIT 1) IS NOT NULL")
				} else {
					terms = append(terms, "EXISTS ("+query+")")
				}
				continue
			}
			field = t.column(field)
			ops, ok := t.comparisons[field]
			filters, typed := value.(map[string]any)
			if ok && value == nil {
				filters, typed = map[string]any{"isNull": true}, true
			}
			if !ok || !typed || len(filters) == 0 {
				return "", fmt.Errorf("invalid filter on %s", field)
			}
			if key := t.model.TextInputs[field].Key; key != nil {
				filters = maps.Clone(filters)
				for op, v := range filters {
					if s, ok := v.(string); ok {
						filters[op] = key(s)
					}
				}
			}
			used[field] = true
			column := t.value(my.dialect, alias, field)
			if t.model.Arrays[field].Type != nil {
				column = alias + "." + my.dialect.Quote(field)
			}
			term, err := my.columnPredicate(column, ops, filters, depth, my.memberPredicate(t, alias, field, used))
			if err != nil {
				return "", err
			}
			terms = append(terms, term)
		}
	}
	if len(terms) == 0 {
		return "", errors.New("where requires at least one condition")
	}
	return "(" + strings.Join(terms, " AND ") + ")", nil
}

// Collapse a batch of exact key + snapshot comparisons into a row IN list.
// Keep the original predicate for NULL (IS NULL), mixed shapes and custom
// operators. Do not publish arguments or permission fields until all rows fit.
func (my *tableCompiler) keySet(t *tableSchema, alias string, value any, used map[string]bool, depth int) string {
	rows, _ := value.([]any)
	if len(rows) < 2 || len(rows) > 200 || t.model.key == "" {
		return ""
	}
	first, _ := rows[0].(map[string]any)
	key := t.names[t.model.key]
	if first[key] == nil {
		return ""
	}
	names := slices.Sorted(maps.Keys(first))
	i, _ := slices.BinarySearch(names, key)
	names[0], names[i] = names[i], names[0]
	columns := make([]string, 0, len(names))
	// A JSON column adds one comparison per member. Match the exact member
	// set on every row, including its size, so no extra condition is lost.
	var members [][]string
	for i, name := range names {
		col := t.physical[name]
		if obj, ok := t.objects[col]; ok {
			fields, _ := first[name].(map[string]any)
			if len(fields) == 0 || depth >= 24 {
				return ""
			}
			if members == nil {
				members = make([][]string, len(names))
			}
			members[i] = slices.Sorted(maps.Keys(fields))
			for _, member := range members[i] {
				if obj.keys[member] == "" {
					return ""
				}
				columns = append(columns, t.value(my.dialect, alias, t.physical[member]))
			}
			continue
		}
		if col == "" || t.model.TextInputs[col].Key != nil || t.model.Arrays[col].Type != nil || !slices.ContainsFunc(t.comparisons[col], func(op comparison) bool { return op.name == "eq" && op.sql == "=" }) {
			return ""
		}
		columns = append(columns, t.value(my.dialect, alias, col))
	}
	width := len(columns)
	if members != nil {
		if d, ok := my.dialect.(interface{ NeedsJSONKeyRange() bool }); ok && d.NeedsJSONKeyRange() {
			width++ // Reserve the extra key list without copying the bound tuples.
		}
	}
	args := slices.Grow(my.args, width*len(rows))
	for _, item := range rows {
		row, _ := item.(map[string]any)
		if len(row) != len(names) {
			return ""
		}
		for i, name := range names {
			if members != nil && members[i] != nil {
				keys := members[i]
				fields, _ := row[name].(map[string]any)
				if len(fields) != len(keys) {
					return ""
				}
				for _, key := range keys {
					v := equalValue(fields[key])
					if v == nil {
						return ""
					}
					args = append(args, v)
				}
			} else {
				v := equalValue(row[name])
				if v == nil {
					return ""
				}
				args = append(args, v)
			}
		}
	}
	for _, name := range names {
		used[t.physical[name]] = true
	}
	for _, keys := range members {
		for _, key := range keys {
			used[t.physical[key]] = true
		}
	}
	offset := len(my.args)
	my.args = args
	if len(names) == 1 {
		return columns[0] + " IN " + catalog.BindRows(my.dialect, 1, len(rows), offset)
	}
	return my.snapshotSet(columns, offset, len(rows), width > len(columns))
}

func (my *statement) snapshotSet(columns []string, offset, count int, keyRange bool) string {
	args := my.args
	if count == 1 && len(columns) == 2 {
		return columns[0] + "=" + my.dialect.Bind(offset+1) + " AND " + columns[1] + "=" + my.dialect.Bind(offset+2)
	}
	if sameSnapshot(args[offset:], len(columns)) {
		// Rotate the first key past the shared values, then compact keys in place.
		first := args[offset]
		copy(args[offset:], args[offset+1:offset+len(columns)])
		start := offset + len(columns) - 1
		my.args = append(args[:start], first)
		for i := offset + len(columns); i < len(args); i += len(columns) {
			my.args = append(my.args, args[i])
		}
		keys := catalog.BindRows(my.dialect, 1, count, start)
		var sql strings.Builder
		size := len(keys) + 8
		for _, col := range columns {
			size += len(col) + 12
		}
		sql.Grow(size)
		sql.WriteByte('(')
		for i, col := range columns[1:] {
			sql.WriteString(col)
			sql.WriteByte('=')
			sql.WriteString(my.dialect.Bind(offset + i + 1))
			sql.WriteString(" AND ")
		}
		sql.WriteString(columns[0])
		sql.WriteString(" IN ")
		sql.WriteString(keys)
		sql.WriteByte(')')
		return sql.String()
	}
	set := "(" + strings.Join(columns, ",") + ") IN (" + catalog.BindRows(my.dialect, count, len(columns), offset) + ")"
	if keyRange {
		start := len(my.args)
		for i := offset; i < start; i += len(columns) {
			my.args = append(my.args, my.args[i])
		}
		set = "(" + set + " AND " + columns[0] + " IN " + catalog.BindRows(my.dialect, 1, count, start) + ")"
	}
	return set
}

// Rows are key first, followed by non-null equality arguments in field order.
func sameSnapshot(args []any, width int) bool {
	for row := range slices.Chunk(args[width:], width) {
		if !slices.EqualFunc(args[1:width], row[1:], reflect.DeepEqual) {
			return false
		}
	}
	return true
}

func equalValue(value any) any {
	test, _ := value.(map[string]any)
	if len(test) != 1 {
		return nil
	}
	return test["eq"]
}

var escapeLike = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func (my *statement) textMatch(column, op, value string) string {
	escape := ""
	if op != "like" && op != "iLike" {
		value = escapeLike.Replace(value)
		escape = " ESCAPE '!'"
		switch op {
		case "startsWith", "iStartsWith":
			value += "%"
		case "endsWith", "iEndsWith":
			value = "%" + value
		default:
			value = "%" + value + "%"
		}
	}
	arg := my.bind(value)
	if strings.HasPrefix(op, "i") {
		return "LOWER(" + column + ") LIKE LOWER(" + arg + ")" + escape
	}
	return column + " LIKE " + arg + escape
}

func (my *tableCompiler) columnPredicate(column string, ops []comparison, filters map[string]any, depth int, member func(string, any, int) (string, error)) (string, error) {
	if depth > 24 || len(filters) == 0 {
		return "", errors.New("empty or excessively nested column filter")
	}
	var terms []string
	for _, key := range slices.Sorted(maps.Keys(filters)) {
		switch key {
		case "and", "or", "not":
			term, err := booleanPredicate(key, filters[key], func(child map[string]any) (string, error) {
				return my.columnPredicate(column, ops, child, depth+1, member)
			})
			if err != nil {
				return "", err
			}
			terms = append(terms, term)
			continue
		}
		i := slices.IndexFunc(ops, func(op comparison) bool { return op.name == key })
		if i < 0 && member != nil {
			expr, err := member(key, filters[key], depth+1)
			if err != nil {
				return "", err
			}
			terms = append(terms, expr)
			continue
		}
		if i >= 0 && filters[key] == nil {
			switch ops[i].sql {
			case "=":
				terms = append(terms, column+" IS NULL")
				continue
			case "<>":
				terms = append(terms, column+" IS NOT NULL")
				continue
			}
		}
		if i == -1 || filters[key] == nil {
			return "", fmt.Errorf("invalid comparison %s.%s", column, key)
		}
		if ops[i].sql == "LIKE" {
			terms = append(terms, my.textMatch(column, key, filters[key].(string)))
			continue
		}
		expr := column
		switch key {
		case "regex", "iRegex":
			expr = my.dialect.(catalog.Regexp).Regexp(column, my.bind(filters[key]), key == "iRegex")
		case "containsAll", "containedIn":
			expr = my.dialect.(catalog.Arrays).ArrayContains(column, my.bindArray(filters[key]), key == "containedIn")
		case "overlaps":
			expr = my.dialect.(catalog.Arrays).ArrayOverlap(column, my.bindArray(filters[key]))
		case "isNull":
			if filters[key] == true {
				expr += " IS NULL"
			} else {
				expr += " IS NOT NULL"
			}
		case "in", "notIn":
			items, ok := filters[key].([]any)
			if !ok {
				return "", errors.New("expected a list")
			}
			if len(items) == 0 {
				expr = "1=0"
				if ops[i].sql == "NOT IN" {
					expr = "1=1"
				}
			} else {
				expr += " " + ops[i].sql + " " + bindList(&my.statement, items)
			}
		default:
			expr += " " + ops[i].sql + " " + my.bind(filters[key])
		}
		terms = append(terms, expr)
	}
	return "(" + strings.Join(terms, " AND ") + ")", nil
}

func booleanPredicate(operator string, value any, compile func(map[string]any) (string, error)) (string, error) {
	if operator == "not" {
		child, _ := value.(map[string]any)
		term, err := compile(child)
		return "NOT (" + term + ")", err
	}
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		return "", fmt.Errorf("%s requires at least one condition", operator)
	}
	var terms []string
	for _, item := range items {
		child, _ := item.(map[string]any)
		term, err := compile(child)
		if err != nil {
			return "", err
		}
		terms = append(terms, term)
	}
	return "(" + strings.Join(terms, " "+strings.ToUpper(operator)+" ") + ")", nil
}
