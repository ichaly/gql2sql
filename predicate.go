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
	{"gteq", ">=", "大于或等于给定值。"},
	{"lt", "<", "小于给定值。"},
	{"lte", "<=", "小于或等于给定值。"},
	{"lteq", "<=", "小于或等于给定值。"},
	{"in", "IN", "匹配集合中的任意值。空集合不匹配任何行。"},
	{"nin", "NOT IN", "排除集合中的值。空集合不排除任何行。"},
	{"is_null", "IS NULL", "true 匹配空值，false 匹配非空值。"},
	{"contains", "LIKE", "匹配文字子串，百分号和下划线也按字面值处理。"},
	{"like", "LIKE", "使用 SQL LIKE 模式匹配，% 表示任意长度，_ 表示一个字符。"},
}

// The long and short names are aliases of the same typed SQL comparison.
var comparisonAliases = map[string][]string{
	"eq": {"equals"}, "neq": {"not_equals", "notEquals"},
	"lt": {"lesser_than", "lesserThan"}, "gt": {"greater_than", "greaterThan"},
	"lte": {"lesser_or_equals", "lesserOrEquals"}, "gte": {"greater_or_equals", "greaterOrEquals"},
	"nin": {"not_in", "notIn"},
}

func columnComparisons(t *gql.Scalar, text bool) []comparison {
	ops := slices.DeleteFunc(slices.Clone(comparisons), func(op comparison) bool {
		if t == jsonColumn {
			return op.name != "is_null"
		}
		switch op.name {
		case "like", "contains":
			return !text
		case "gt", "gte", "gteq", "lt", "lte", "lteq":
			return t == gql.Boolean
		}
		return false
	})
	for _, op := range ops {
		for _, name := range comparisonAliases[op.name] {
			ops = append(ops, comparison{name, op.sql, op.description})
		}
	}
	return ops
}

func comparisonInput(name string, t *gql.Scalar, ops []comparison) *gql.InputObject {
	fields := gql.InputObjectConfigFieldMap{}
	for _, op := range ops {
		var input gql.Input = t
		switch op.sql {
		case "IN", "NOT IN":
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
				conditions := append([]string{link, condition}, my.scope(child, grant)...)
				terms = append(terms, "EXISTS (SELECT 1 FROM "+catalog.TableSQL(my.dialect, rel.target.model.Table)+" "+child+" WHERE "+strings.Join(conditions, " AND ")+")")
				continue
			}
			ops, ok := t.comparisons[field]
			filters, typed := value.(map[string]any)
			if ok && value == nil {
				filters, typed = map[string]any{"is_null": true}, true
			}
			if !ok || !typed || len(filters) == 0 {
				return "", fmt.Errorf("invalid filter on %s", field)
			}
			used[field] = true
			term, err := my.columnPredicate(catalog.ValueSQL(my.dialect, t.model.columns[field], alias+"."+my.dialect.Quote(field)), ops, filters, depth)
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

func (my *tableCompiler) columnPredicate(column string, ops []comparison, filters map[string]any, depth int) (string, error) {
	if depth > 24 || len(filters) == 0 {
		return "", errors.New("empty or excessively nested column filter")
	}
	var terms []string
	for _, key := range slices.Sorted(maps.Keys(filters)) {
		switch key {
		case "and", "or", "not":
			term, err := booleanPredicate(key, filters[key], func(child map[string]any) (string, error) {
				return my.columnPredicate(column, ops, child, depth+1)
			})
			if err != nil {
				return "", err
			}
			terms = append(terms, term)
			continue
		}
		i := slices.IndexFunc(ops, func(op comparison) bool { return op.name == key })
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
		case "contains":
			expr += " LIKE " + my.bind("%"+strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(filters[key].(string))+"%") + " ESCAPE '!'"
		case "is_null":
			if filters[key] == true {
				expr += " IS NULL"
			} else {
				expr += " IS NOT NULL"
			}
		case "in", "nin", "notIn", "not_in":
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
