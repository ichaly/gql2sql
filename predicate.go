package gql2sql

import (
	"context"
	"errors"
	"fmt"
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
	{"eq", "=", "等于给定值。"},
	{"neq", "<>", "不等于给定值。"},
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

func columnComparisons(t *gql.Scalar, text bool) []comparison {
	return slices.DeleteFunc(slices.Clone(comparisons), func(op comparison) bool {
		switch op.name {
		case "like", "contains":
			return !text
		case "gt", "gte", "gteq", "lt", "lte", "lteq":
			return t == gql.Boolean
		}
		return false
	})
}

func comparisonInput(name string, t *gql.Scalar, ops []comparison) *gql.InputObject {
	fields := gql.InputObjectConfigFieldMap{}
	for _, op := range ops {
		var input gql.Input = t
		switch op.name {
		case "in", "nin":
			input = gql.NewList(required(t))
		case "is_null":
			input = gql.Boolean
		}
		fields[op.name] = &gql.InputObjectFieldConfig{Type: input, Description: op.description}
	}
	return gql.NewInputObject(gql.InputObjectConfig{Name: name, Description: "同一列上的比较条件通过 AND 组合。", Fields: fields})
}

func (my *tableCompiler) predicate(ctx context.Context, t *tableSchema, alias string, input map[string]any, used map[string]bool, depth int) (string, error) {
	if depth > 24 {
		return "", errors.New("filter nesting exceeds 24")
	}
	var terms []string
	for _, field := range slices.Sorted(maps.Keys(input)) {
		value := input[field]
		switch field {
		case "and", "or":
			items, ok := value.([]any)
			if !ok || len(items) == 0 {
				return "", fmt.Errorf("%s requires at least one condition", field)
			}
			var children []string
			for _, item := range items {
				obj, _ := item.(map[string]any)
				child, err := my.predicate(ctx, t, alias, obj, used, depth+1)
				if err != nil {
					return "", err
				}
				children = append(children, child)
			}
			terms = append(terms, "("+strings.Join(children, " "+strings.ToUpper(field)+" ")+")")
		case "not":
			obj, _ := value.(map[string]any)
			child, err := my.predicate(ctx, t, alias, obj, used, depth+1)
			if err != nil {
				return "", err
			}
			terms = append(terms, "NOT ("+child+")")
		default:
			if rel, exists := t.relations[field]; exists {
				obj, _ := value.(map[string]any)
				used[field] = true
				used[rel.parentKey] = true
				child := fmt.Sprintf("_f%d", depth)
				link, err := my.join(ctx, rel, alias, child)
				if err != nil {
					return "", err
				}
				targetUsed := map[string]bool{rel.childKey: true}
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
				terms = append(terms, "EXISTS (SELECT 1 FROM "+my.dialect.Quote(rel.target.model.Table)+" "+child+" WHERE "+strings.Join(conditions, " AND ")+")")
				continue
			}
			ops, ok := t.comparisons[field]
			filters, typed := value.(map[string]any)
			if !ok || !typed || len(filters) == 0 {
				return "", fmt.Errorf("invalid filter on %s", field)
			}
			used[field] = true
			for _, key := range slices.Sorted(maps.Keys(filters)) {
				i := slices.IndexFunc(ops, func(op comparison) bool { return op.name == key })
				if i == -1 || filters[key] == nil {
					return "", fmt.Errorf("invalid comparison %s.%s", field, key)
				}
				expr := alias + "." + my.dialect.Quote(field)
				switch key {
				case "contains":
					expr += " LIKE " + my.bind("%"+strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(filters[key].(string))+"%") + " ESCAPE '!'"
				case "is_null":
					if filters[key] == true {
						expr += " IS NULL"
					} else {
						expr += " IS NOT NULL"
					}
				case "in", "nin":
					items, ok := filters[key].([]any)
					if !ok {
						return "", errors.New("expected a list")
					}
					if len(items) == 0 {
						expr = "1=0"
						if key == "nin" {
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
		}
	}
	if len(terms) == 0 {
		return "", errors.New("where requires at least one condition")
	}
	return "(" + strings.Join(terms, " AND ") + ")", nil
}
