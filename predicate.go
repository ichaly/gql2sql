package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"gitee.com/ichaly/gql2sql/catalog"
	"maps"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
)

// These definitions drive both comparison input types and SQL generation.
// All client values are bound parameters; only registered operators become SQL.
type comparison struct {
	name, sql, description string
}

var comparisons = []comparison{
	{"eq", "=", "等于给定值，null 匹配 SQL NULL。"},
	{"neq", "<>", "不等于给定值，null 匹配非空列。"},
	{"gt", ">", "大于给定值。"},
	{"gte", ">=", "大于或等于给定值。"},
	{"lt", "<", "小于给定值。"},
	{"lte", "<=", "小于或等于给定值。"},
	{"in", "IN", "匹配集合中的任意值。空集合不匹配任何行。"},
	{"notIn", "NOT IN", "排除集合中的值。空集合不排除任何行。"},
	{"isNull", "IS NULL", "true 匹配空值，false 匹配非空值。"},
	{"contains", "LIKE", "匹配文字子串，百分号和下划线也按字面值处理。"},
	{"like", "LIKE", "使用 SQL LIKE 模式匹配，% 表示任意长度，_ 表示一个字符。"},
}

func columnComparisons(t *gql.Scalar, text bool) []comparison {
	ops := slices.DeleteFunc(slices.Clone(comparisons), func(op comparison) bool {
		if t == jsonColumn {
			return op.name != "isNull"
		}
		switch op.name {
		case "like", "contains":
			return !text
		case "gt", "gte", "lt", "lte":
			return t == gql.Boolean
		}
		return false
	})
	return ops
}

func comparisonInput(name string, t *gql.Scalar, ops []comparison, fields gql.InputObjectConfigFieldMap) *gql.InputObject {
	if fields == nil {
		fields = gql.InputObjectConfigFieldMap{}
	}
	for _, op := range ops {
		var input gql.Input = t
		switch op.sql {
		case "IN", "NOT IN", "OVERLAPS":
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

func (my *tableCompiler) predicate(ctx context.Context, t *tableSchema, alias string, input map[string]any, used map[string]bool, depth int) (string, error) {
	if depth > 24 {
		return "", errors.New("filter nesting exceeds 24")
	}
	var terms []string
	for _, field := range slices.Sorted(maps.Keys(input)) {
		value := input[field]
		switch field {
		case "and", "or", "not":
			term, err := booleanPredicate(field, value, func(child map[string]any) (string, error) {
				return my.predicate(ctx, t, alias, child, used, depth+1)
			})
			if err != nil {
				return "", err
			}
			terms = append(terms, term)
		default:
			if field == "inside" && t.model.inside != nil {
				term, err := my.inside(t, alias, value)
				if err != nil {
					return "", err
				}
				used[t.model.Point] = true
				terms = append(terms, term)
				continue
			}
			if rel, exists := t.relations[field]; exists {
				obj, _ := value.(map[string]any)
				used[field] = true
				targetUsed := map[string]bool{}
				for _, key := range rel.keys {
					used[key.parent] = true
					targetUsed[key.child] = true
				}
				child := fmt.Sprintf("_f%d", depth)
				link, err := my.join(ctx, rel, alias, child)
				if err != nil {
					return "", err
				}

				condition, err := my.predicate(ctx, rel.target, child, obj, targetUsed, depth+1)
				if err != nil {
					return "", err
				}
				filters := slices.Sorted(maps.Keys(targetUsed))
				grant, err := my.engine.authorize(ctx, rel.target.model, Access{Action: "list", Fields: filters, Filters: filters})
				if err != nil {
					return "", err
				}
				if err := rel.checkPartition(grant, obj); err != nil {
					return "", err
				}
				conditions := append([]string{link, condition}, my.scope(child, grant)...)
				terms = append(terms, "EXISTS (SELECT 1 FROM "+catalog.TableSQL(my.dialect, rel.target.model.Table)+" "+child+" WHERE "+strings.Join(conditions, " AND ")+")")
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
		expr := column
		switch key {
		case "overlaps":
			expr = my.dialect.(catalog.Arrays).ArrayOverlap(column, my.bindArray(filters[key]))
		case "contains":
			expr += " LIKE " + my.bind("%"+strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(filters[key].(string))+"%") + " ESCAPE '!'"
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
				params := make([]string, len(items))
				for j, item := range items {
					params[j] = my.bind(item)
				}
				expr += " " + ops[i].sql + " (" + strings.Join(params, ",") + ")"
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
