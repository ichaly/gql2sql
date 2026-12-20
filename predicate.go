package gql2sql

import (
	"context"
	"errors"
	"fmt"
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

// Immutable operator lists are shared by schema generation and SQL validation.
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
var comparableOps = slices.Concat(equalityOps, []comparison{
	{"distinct", "IS DISTINCT FROM", "将空值也视为一个值，仅两边不同时匹配。"},
})
var orderedOps = slices.Concat(comparableOps, inequalityOps)
var listOps = []comparison{
	{"in", "IN", "匹配集合中的任意值。空集合不匹配任何行。"},
	{"notIn", "NOT IN", "排除集合中的值。空集合不排除任何行。"},
}
var nullOps = []comparison{
	{"isNull", "IS NULL", "true 匹配空值，false 匹配非空值。"},
}
var externalOps = slices.Concat(equalityOps, nullOps)
var booleanOps = slices.Concat(comparableOps, listOps, nullOps)
var scalarOps = slices.Concat(orderedOps, listOps, nullOps)
var literalOps = []comparison{
	{"contains", "LIKE", "匹配文字子串，百分号和下划线也按字面值处理。"},
	{"startsWith", "LIKE", "匹配字面前缀，百分号和下划线没有通配含义。"},
	{"endsWith", "LIKE", "匹配字面后缀，百分号和下划线没有通配含义。"},
	{"iContains", "LIKE", "两端转小写后匹配字面子串。"},
	{"iStartsWith", "LIKE", "两端转小写后匹配字面前缀。"},
	{"iEndsWith", "LIKE", "两端转小写后匹配字面后缀。"},
}
var wildcards = []comparison{
	{"iLike", "LIKE", "转为小写后按 LIKE 模式匹配，大小写转换遵循数据库规则。"},
	{"like", "LIKE", "使用 SQL LIKE 模式匹配，% 表示任意长度，_ 表示一个字符。"},
}
var patternOps = slices.Concat(literalOps, wildcards)
var regex = []comparison{
	{"regex", "REGEXP", "使用数据库正则表达式匹配，区分大小写。"},
	{"iRegex", "REGEXP", "使用数据库正则表达式匹配，忽略大小写。"},
}
var similar = []comparison{
	{"similar", "SIMILAR TO", "按 SQL 正则表达式匹配整个字符串。"},
}

type textComparison struct {
	name            string
	values, columns []comparison
}

func textOperators(name string, extra ...[]comparison) textComparison {
	patterns := slices.Concat(wildcards, slices.Concat(extra...))
	return textComparison{name, slices.Concat(scalarOps, literalOps, patterns), slices.Concat(orderedOps, patterns)}
}

var (
	plainText   = textOperators("TextComparison")
	regexText   = textOperators("RegexTextComparison", regex)
	similarText = textOperators("SimilarTextComparison", regex, similar)
)
var arrayOps = slices.Concat(nullOps, []comparison{
	{"overlaps", "OVERLAPS", "匹配至少一个相同元素，空列表无匹配。"},
	{"containsAll", "CONTAINS", "列包含输入的全部元素，忽略顺序和重复。"},
	{"containedIn", "CONTAINS", "列中的每个元素都在输入中，忽略顺序和重复。"},
})

func comparisonInput(name string, t *gql.Scalar, ops []comparison, fields gql.InputObjectConfigFieldMap) *gql.InputObject {
	if fields == nil {
		fields = gql.InputObjectConfigFieldMap{}
	}
	for _, op := range ops {
		var input gql.Input = t
		switch op.sql {
		case "IN", "NOT IN", "OVERLAPS", "CONTAINS":
			input = listOf(t)
		case "IS NULL":
			input = gql.Boolean
		}
		fields[op.name] = &gql.InputObjectFieldConfig{Type: input, Description: op.description}
	}
	var result *gql.InputObject
	result = gql.NewInputObject(gql.InputObjectConfig{Name: name, Description: "同一列上的比较条件通过 AND 组合。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		children := listOf(result)
		fields["and"] = &gql.InputObjectFieldConfig{Type: children, Description: "满足列表中的全部比较条件。"}
		fields["or"] = &gql.InputObjectFieldConfig{Type: children, Description: "至少满足列表中的一个比较条件。"}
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
	filters := sortedKeys(used)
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
	if len(input) == 0 {
		return "", errors.New("where requires at least one condition")
	}
	return conjunction(input, func(field string, value any) (string, error) {
		switch field {
		case "compare":
			return my.compareColumns(ctx, t, alias, value, used, depth, grants)
		case "and", "or", "not":
			if field == "or" && depth < 24 {
				if set := my.keySet(t, alias, value, used, depth+1); set != "" {
					return set, nil
				}
			}
			return booleanPredicate(field, value, func(child map[string]any) (string, error) {
				return my.predicate(ctx, t, alias, child, used, depth+1, grants)
			})
		}
		if spec, col, render := t.model.topology(field); render != nil {
			wkt, err := spec.geometry(value)
			if err != nil {
				return "", err
			}
			used[col] = true
			return render(spec.op, t.value(my.dialect, alias, col), my.bind(wkt)), nil
		}
		if t.model.points != nil && pointInputs[field].fields != nil {
			used[t.model.Point] = true
			return my.pointFilter(t, alias, field, value)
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
				name, condition := singleOperand(obj)
				if name == "" {
					return "", fmt.Errorf("%s requires exactly one target", field)
				}
				if err := my.countBranches(1); err != nil {
					return "", err
				}
				rel, tag = u.filterBranch(name, used)
				obj, _ = condition.(map[string]any)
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
				return my.walk(t, walk, alias, child, condition, grant)
			}
			link, err := my.join(ctx, rel, alias, child, grants)
			if err != nil {
				return "", err
			}
			if poly {
				// Keep the discriminator inside EXISTS so NOT also matches null references.
				link += " AND " + my.discriminator(alias, u.kind) + "=" + my.bind(tag)
			}
			conditions := my.appendScope([]string{condition, link}, child+".", grant.Match)
			query := "SELECT 1 FROM " + rel.target.source(my.dialect, alias) + " " + child + " WHERE " + strings.Join(conditions, " AND ")
			// MySQL 8.4 can decorrelate JSON_TABLE under EXISTS and drop
			// matches. Keep the array expansion local to this parent.
			if rel.target.embedded != nil {
				return "(" + query + " LIMIT 1) IS NOT NULL", nil
			}
			return "EXISTS (" + query + ")", nil
		}
		return my.columnPredicate(t, alias, t.column(field), value, used, depth)
	})
}

// Field and column filters share deterministic binding order and AND semantics.
func conjunction(input map[string]any, compile func(string, any) (string, error)) (string, error) {
	terms := sortedKeys(input)
	for i, key := range terms {
		term, err := compile(key, input[key])
		if err != nil {
			return "", err
		}
		terms[i] = term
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
	key := t.name(t.model.key)
	if first[key] == nil {
		return ""
	}
	names := sortedKeys(first)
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
			members[i] = sortedKeys(fields)
			for _, member := range members[i] {
				if obj.keys[member] == "" {
					return ""
				}
				columns = append(columns, t.value(my.dialect, alias, t.physical[member]))
			}
			continue
		}
		if col == "" || t.model.TextInputs[col].Key != nil || t.model.Arrays[col].Type != nil || !slices.ContainsFunc(t.model.exposed[col].ops, func(op comparison) bool { return op.name == "eq" && op.sql == "=" }) {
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
	return like(column, arg, strings.HasPrefix(op, "i")) + escape
}

func like(left, right string, fold bool) string {
	if fold {
		return "LOWER(" + left + ") LIKE LOWER(" + right + ")"
	}
	return left + " LIKE " + right
}

// The right operand can be a bound value, a local column or an authorized subquery.
func (my *statement) compare(left string, op comparison, right string) string {
	switch op.name {
	case "distinct":
		return my.dialect.Distinct(left, right)
	case "regex", "iRegex":
		return my.dialect.(catalog.Regexp).Regexp(left, right, op.name == "iRegex")
	case "similar":
		return my.dialect.(catalog.Similar).Similar(left, right)
	case "iLike":
		return like(left, right, true)
	}
	return left + " " + op.sql + " " + right
}

func (my *tableCompiler) columnPredicate(t *tableSchema, alias, field string, input any, used map[string]bool, depth int) (string, error) {
	if depth > 24 {
		return "", errors.New("empty or excessively nested column filter")
	}
	ops := t.model.exposed[field].ops
	filters, _ := input.(map[string]any)
	if ops == nil || input != nil && len(filters) == 0 {
		return "", fmt.Errorf("invalid filter on %s", field)
	}
	used[field] = true
	column := t.value(my.dialect, alias, field)
	if t.model.Arrays[field].Type != nil {
		column = alias + "." + my.dialect.Quote(field)
	}
	if input == nil {
		return "(" + nullTest(column, true) + ")", nil
	}
	return conjunction(filters, func(key string, value any) (string, error) {
		switch key {
		case "and", "or", "not":
			return booleanPredicate(key, value, func(child map[string]any) (string, error) {
				return my.columnPredicate(t, alias, field, child, used, depth+1)
			})
		}
		i := slices.IndexFunc(ops, func(op comparison) bool { return op.name == key })
		if i < 0 && t.objects[field].keys != nil {
			return my.memberPredicate(t, alias, field, key, value, used, depth+1)
		}
		if i < 0 || value == nil {
			if i >= 0 && (ops[i].sql == "=" || ops[i].sql == "<>" || key == "distinct") {
				return nullTest(column, ops[i].sql == "="), nil
			}
			return "", fmt.Errorf("invalid comparison %s.%s", column, key)
		}
		op := ops[i].sql
		switch key {
		case "containsAll", "containedIn":
			return my.dialect.(catalog.Arrays).ArrayContains(column, my.bind(my.arrayArg(value)), key == "containedIn"), nil
		case "overlaps":
			return my.dialect.(catalog.Arrays).ArrayOverlap(column, my.bind(my.arrayArg(value))), nil
		case "isNull":
			return nullTest(column, value == true), nil
		case "in", "notIn":
			items, ok := value.([]any)
			switch {
			case !ok:
				return "", errors.New("expected a list")
			case len(items) == 0 && key == "notIn":
				return "1=1", nil
			case len(items) == 0:
				return "1=0", nil
			}
			return column + " " + op + " " + bindList(&my.statement, items), nil
		}
		if op == "LIKE" {
			return my.textMatch(column, key, value.(string)), nil
		}
		if encode := t.model.TextInputs[field].Key; encode != nil {
			value = encode(value.(string))
		}
		return my.compare(column, ops[i], my.bind(value)), nil
	})
}

func nullTest(column string, isNull bool) string {
	if isNull {
		return column + " IS NULL"
	}
	return column + " IS NOT NULL"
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
	terms := make([]string, len(items))
	for i, item := range items {
		child, _ := item.(map[string]any)
		term, err := compile(child)
		if err != nil {
			return "", err
		}
		terms[i] = term
	}
	return "(" + strings.Join(terms, " "+strings.ToUpper(operator)+" ") + ")", nil
}
