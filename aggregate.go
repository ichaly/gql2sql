package gql2sql

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

var arithmetic = map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/"}

// Number operands use the same allowlist as the ordinary sum fields.
func (my *tableSchema) expressionArgs(stats catalog.Statistics) gql.FieldConfigArgument {
	m := my.model
	if !m.allows("stats") || len(m.Sums) == 0 {
		return nil
	}
	columns := gql.EnumValueConfigMap{}
	for _, f := range m.Sums {
		if k := my.names[f]; k != "" {
			columns[k] = &gql.EnumValueConfig{Value: f, Description: "取 " + k + " 的数值。"}
		}
	}
	if len(columns) == 0 {
		return nil
	}
	number := gql.NewEnum(gql.EnumConfig{Name: m.typeName + "NumberColumn", Values: columns})
	// The column reference and the full expression share the very same input
	// types. Resolve edges lazily so self references never expand the schema.
	reference := sync.OnceValue(func() gql.InputObjectConfigFieldMap {
		fields := gql.InputObjectConfigFieldMap{"column": {Type: number, Description: "当前行的数值列。"}}
		related := gql.InputObjectConfigFieldMap{}
		for name, rel := range my.relations {
			if !rel.list && rel.target.numbers != nil {
				related[name] = &gql.InputObjectFieldConfig{Type: rel.target.numbers, Description: "取 " + name + " 的可见数值列。"}
			}
		}
		if len(related) > 0 {
			fields["related"] = &gql.InputObjectFieldConfig{Description: "选择一个单值关联，最多三级。目标不可见时数值为 null。", Type: gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "RelatedNumber", Fields: related})}
		}
		return fields
	})
	my.numbers = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "NumberRef", Fields: gql.InputObjectConfigFieldMapThunk(reference), Description: "选择 column 或沿 related 继续取值。"})
	var expr *gql.InputObject
	expr = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Expression", Description: "每层选择一项。聚合函数内使用列和数值，聚合结果间可继续运算。双操作数按列表顺序计算，除零返回 null。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		fields := maps.Clone(reference())
		fields["value"] = &gql.InputObjectFieldConfig{Type: gql.Float, Description: "绑定的数值常量。"}
		for _, fn := range []string{"sum", "avg", "min", "max"} {
			fields[fn] = &gql.InputObjectFieldConfig{Type: expr, Description: strings.ToUpper(fn) + " 聚合，忽略空值，不允许嵌套聚合。"}
		}
		if stats != nil {
			for key, fn := range statisticalFunctions {
				fields[key] = &gql.InputObjectFieldConfig{Type: expr, Description: fn + " 聚合，忽略空值，不允许嵌套聚合。"}
			}
		}
		arm := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "CaseArm", Fields: gql.InputObjectConfigFieldMap{
			"when": {Type: required(my.where), Description: "当前行须满足的筛选条件。"},
			"then": {Type: required(expr), Description: "命中时的数值表达式。"},
		}})
		fields["case"] = &gql.InputObjectFieldConfig{Description: "在聚合函数内按顺序取首个匹配分支，未匹配且省略 else 时返回 null。", Type: gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Case", Fields: gql.InputObjectConfigFieldMap{
			"arms": {Type: required(gql.NewList(required(arm))), Description: "至少一个条件分支。"},
			"else": {Type: expr, Description: "所有条件均未命中时的数值表达式。"},
		}})}
		pair := gql.NewList(required(expr))
		for op, symbol := range arithmetic {
			fields[op] = &gql.InputObjectFieldConfig{Type: pair, Description: "按顺序传入两个操作数，计算 a " + symbol + " b。"}
		}
		return fields
	})})
	return gql.FieldConfigArgument{"expr": inputArg(required(expr), "数值聚合表达式。最多 12 层、64 个节点。")}
}

type columnJoin struct {
	target   *tableSchema
	alias    string
	measures []string
	Access
}

func (my *tableCompiler) aggregate(t *tableSchema, alias string, v any, measures map[string]bool, link func(string) *columnJoin, predicate func(map[string]any) (string, error)) (string, error) {
	budget := 64
	hasColumn := false
	var sql strings.Builder
	var compile func(*strings.Builder, any, int, bool) error
	invalid := errors.New("invalid aggregate expression")
	compile = func(sql *strings.Builder, input any, depth int, inside bool) error {
		obj, _ := input.(map[string]any)
		budget--
		if depth > 12 || budget < 0 || len(obj) != 1 {
			return invalid
		}
		for op, arg := range obj {
			if arg == nil {
				return invalid
			}
			switch op {
			case "sum", "avg", "min", "max":
				if inside {
					return invalid
				}
				sql.WriteString(strings.ToUpper(op))
				sql.WriteByte('(')
				if err := compile(sql, arg, depth+1, true); err != nil {
					return err
				}
				sql.WriteByte(')')
			case "case":
				choice, _ := arg.(map[string]any)
				arms, _ := choice["arms"].([]any)
				if !inside || len(arms) == 0 || len(arms) > budget/2 {
					return invalid
				}
				hasColumn = true
				sql.WriteString("CASE")
				for _, raw := range arms {
					budget--
					arm, _ := raw.(map[string]any)
					when, _ := arm["when"].(map[string]any)
					term, err := predicate(when)
					if err != nil {
						return err
					}
					sql.WriteString(" WHEN ")
					sql.WriteString(term)
					sql.WriteString(" THEN ")
					if err := compile(sql, arm["then"], depth+1, true); err != nil {
						return err
					}
				}
				if fallback := choice["else"]; fallback != nil {
					sql.WriteString(" ELSE ")
					if err := compile(sql, fallback, depth+1, true); err != nil {
						return err
					}
				}
				sql.WriteString(" END")
			case "value":
				sql.WriteString("CAST(")
				sql.WriteString(my.bind(arg))
				sql.WriteString(" AS FLOAT(53))")
			case "column", "related":
				if !inside {
					return invalid
				}
				hasColumn = true
				src, ref := t, alias
				var parent *columnJoin
				path := ""
				for hops := 0; op == "related"; hops++ {
					fields, _ := arg.(map[string]any)
					budget--
					if len(fields) != 1 || hops >= 3 || budget < 0 || depth+hops+1 > 12 {
						return invalid
					}
					for name, val := range fields {
						rel := src.relations[name]
						next, _ := val.(map[string]any)
						if rel.target == nil || rel.list || rel.target.numbers == nil || len(next) != 1 {
							return invalid
						}
						if parent == nil {
							path = name
							measures[name] = true
							for _, key := range rel.keys {
								measures[key.parent] = true
							}
						} else {
							path += "." + name
							parent.measures = append(parent.measures, name)
							for _, key := range rel.keys {
								parent.Reads = append(parent.Reads, key.parent)
								parent.measures = append(parent.measures, key.parent)
							}
						}
						parent = link(path)
						src, ref = rel.target, parent.alias
						if operand, ok := next["column"]; ok {
							op, arg = "column", operand
						} else {
							arg = next["related"]
						}
					}
				}
				col, _ := arg.(string)
				if op != "column" {
					return invalid
				}
				if parent == nil {
					measures[col] = true
				} else {
					parent.Reads = append(parent.Reads, col)
					parent.measures = append(parent.measures, col)
				}
				if col == "" || src.names[col] == "" || !slices.Contains(src.model.Sums, col) {
					return invalid
				}
				sql.WriteString("CAST(")
				sql.WriteString(src.value(my.dialect, ref, col))
				sql.WriteString(" AS FLOAT(53))")
			default:
				if fn := statisticalFunctions[op]; fn != "" {
					stats, ok := my.dialect.(catalog.Statistics)
					if inside || !ok {
						return invalid
					}
					start := len(my.args)
					var operand strings.Builder
					if err := compile(&operand, arg, depth+1, true); err != nil {
						return err
					}
					expression, copies := stats.Statistic(fn, operand.String())
					// SQLite uses the operand for both the moment and COUNT. Repeat
					// only this operand's bindings, without recompiling its joins.
					params := my.args[start:]
					for i := 1; i < copies; i++ {
						my.args = append(my.args, params...)
					}
					sql.WriteString(expression)
					break
				}
				pair, _ := arg.([]any)
				symbol := arithmetic[op]
				if len(pair) != 2 || symbol == "" {
					return invalid
				}
				sql.WriteByte('(')
				if err := compile(sql, pair[0], depth+1, inside); err != nil {
					return err
				}
				sql.WriteString(symbol)
				if op == "div" {
					sql.WriteString("NULLIF(")
				}
				if err := compile(sql, pair[1], depth+1, inside); err != nil {
					return err
				}
				if op == "div" {
					sql.WriteString(",0)")
				}
				sql.WriteByte(')')
			}
		}
		return nil
	}
	if err := compile(&sql, v, 1, false); err != nil {
		return "", err
	}
	if !hasColumn {
		return "", errors.New("aggregate requires a numeric column")
	}
	return sql.String(), nil
}
