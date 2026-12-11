package gql2sql

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

type measure struct{ function, column string }

type tableSchema struct {
	model       *model
	row         *gql.Object
	where       *gql.InputObject
	args        gql.FieldConfigArgument
	comparisons map[string][]comparison
	measures    map[string]measure
	relations   map[string]tableRelation
}

type tableRelation struct {
	target   *tableSchema
	keys     []joinKey
	pivot    *model
	from, to string
	list     bool
}

func (my *model) allows(op string) bool {
	return my.Operations == nil || slices.Contains(my.Operations, op)
}

func required(t gql.Type) *gql.NonNull { return gql.NewNonNull(t) }

func inputArg(t gql.Input, description string) *gql.ArgumentConfig {
	return &gql.ArgumentConfig{Type: t, Description: description}
}

func sortDirections() *gql.Enum {
	return gql.NewEnum(gql.EnumConfig{Name: "SortDirection", Description: "排序方向。", Values: gql.EnumValueConfigMap{
		"asc": {Value: "ASC", Description: "升序。"}, "desc": {Value: "DESC", Description: "降序。"},
	}})
}

func newTableSchema(m *model, comments map[string]string, sortDirection *gql.Enum, comparisonTypes map[string]*gql.InputObject, numberOutput *gql.Scalar, defaultLimit int) (*tableSchema, error) {
	t := &tableSchema{model: m, comparisons: map[string][]comparison{}, measures: map[string]measure{}, relations: map[string]tableRelation{}}
	filter, order := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	output := gql.Fields{}
	group := gql.EnumValueConfigMap{}
	for _, f := range m.Fields {
		column := m.columns[f]
		if numberOutput != gql.String && m.types[f] == gql.String && numeric(column) {
			m.types[f] = numberOutput
		}
		textType := m.types[f] == gql.String && !numeric(column) && !strings.Contains(column.Type, "time") && column.Type != "date" && column.Type != "uuid"
		ops := columnComparisons(m.types[f], textType)
		t.comparisons[f] = ops
		comparisonName := m.types[f].Name() + "Comparison"
		if textType {
			comparisonName = "TextComparison"
		}
		if comparisonTypes[comparisonName] == nil {
			comparisonTypes[comparisonName] = comparisonInput(comparisonName, m.types[f], ops)
		}
		filter[f] = &gql.InputObjectFieldConfig{Type: comparisonTypes[comparisonName], Description: "过滤 " + m.Table + "." + f + "，显式 null 匹配 SQL NULL。"}
		if m.types[f] != jsonColumn {
			order[f] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按 " + f + " 排序。"}
		}
		var typ gql.Output = m.types[f]
		if numberOutput != gql.String && numeric(column) && (typ == gql.ID || typ == gql.String) {
			typ = numberOutput
		}
		if column.Required || column.Primary {
			typ = required(typ)
		}
		description := comments[f]
		if description == "" {
			description = m.Table + "." + f + "（" + column.Type + "）。"
		}
		output[f] = &gql.Field{Type: typ, Description: description}
	}
	if m.allows("count") {
		if output["count_rows"] != nil {
			return nil, fmt.Errorf("%s.count_rows conflicts with the row count", m.Table)
		}
		t.measures["count_rows"] = measure{"COUNT", "*"}
		output["count_rows"] = &gql.Field{Type: required(numberOutput), Description: "COUNT(*)，统计可见行数。"}
		order["count_rows"] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按分组行数排序。"}
	}
	for f, loader := range m.Loaders {
		if output[f] != nil {
			return nil, fmt.Errorf("%s.%s conflicts with a loader", m.Table, f)
		}
		typ := loader.Type
		if typ == nil {
			typ = gql.String
		}
		desc := loader.Description
		if desc == "" {
			desc = "通过宿主加载器按 " + loader.Key + " 批量获取。"
		}
		output[f] = &gql.Field{Type: typ, Description: desc}
	}
	for f, col := range m.References {
		output[f+"Key"] = &gql.Field{Type: gql.ID, Description: "供网关关联的键，来源列为 " + col + "。"}
	}
	if m.allows("stats") {
		for _, f := range m.Groups {
			group[f] = &gql.EnumValueConfig{Value: f, Description: "按 " + f + " 分组。"}
		}
		for _, f := range m.Fields {
			functions := []string{"COUNT"}
			if slices.Contains(m.Sums, f) {
				functions = append(functions, "AVG", "SUM", "MIN", "MAX")
			}
			for _, fn := range functions {
				name := strings.ToLower(fn) + "_" + f
				if output[name] != nil {
					return nil, fmt.Errorf("%s.%s collides with an aggregate", m.Table, name)
				}
				t.measures[name] = measure{fn, f}
				desc := fn + "(" + f + ")，忽略 NULL。"
				var typ gql.Output = numberOutput
				if fn == "COUNT" {
					typ = required(typ)
				} else {
					desc += " 没有非空输入时返回 null。"
				}
				output[name] = &gql.Field{Type: typ, Description: desc}
				order[name] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按 " + fn + "(" + f + ") 的数值排序。"}
			}
		}
	}
	for _, key := range []string{"and", "or", "not"} {
		if filter[key] != nil {
			return nil, fmt.Errorf("%s.%s collides with a filter operator", m.Table, key)
		}
	}
	t.where = gql.NewInputObject(gql.InputObjectConfig{Name: m.Name + "Where", Description: "同层条件取交集。布尔组合必须包含有效条件。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		for f, rel := range t.relations {
			filter[f] = &gql.InputObjectFieldConfig{Type: rel.target.where, Description: "至少有一条可见关联记录满足这些条件。"}
		}
		filter["and"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(t.where)), Description: "同时满足所有子条件。"}
		filter["or"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(t.where)), Description: "至少满足一个子条件。"}
		filter["not"] = &gql.InputObjectFieldConfig{Type: t.where, Description: "对子条件取反。"}
		return filter
	})})
	t.args = gql.FieldConfigArgument{
		"where":    inputArg(t.where, "先过滤行，再计算分组和分页。"),
		"order_by": inputArg(gql.NewList(required(gql.NewInputObject(gql.InputObjectConfig{Name: m.Name + "OrderBy", Description: "每项选择一个排序字段，多项按列表顺序生效。", Fields: order}))), "每项指定一列或一个聚合指标及方向，可按优先级传入列表。"),
		"limit":    {Type: gql.Int, DefaultValue: defaultLimit, Description: "最多返回的行或组数，范围 0 至 200。"},
		"offset":   inputArg(gql.Int, "跳过指定行或分组，最小为 0。"),
	}
	if m.types[m.key] != nil {
		if m.allows("get") {
			t.args["id"] = inputArg(gql.ID, "按主键读取，表集合返回零或一项；单对象入口为表名加 _by_id。")
		}
		t.args["after"] = inputArg(gql.ID, "排除该主键及其之前的记录；仅适用于未分组、按主键升序且没有 offset 的查询。")
	}
	if len(group) > 0 {
		t.args["distinct"] = inputArg(gql.NewList(required(gql.NewEnum(gql.EnumConfig{Name: m.Name + "Distinct", Values: group, Description: "允许作为分组键的列。"}))), "每个不同的键组合按 order_by 取第一行，主键用于稳定排序。有聚合时按键分组，普通列须列入此参数。")
	}
	t.row = gql.NewObject(gql.ObjectConfig{Name: m.Name, Description: comments[""] + " 表 " + m.Table + " 的记录或分组。仅选聚合字段且未分组时返回全表过滤后的汇总。", Fields: gql.FieldsThunk(func() gql.Fields {
		for name, r := range t.relations {
			var typ gql.Output = r.target.row
			var args gql.FieldConfigArgument
			if r.list {
				typ = required(gql.NewList(required(typ)))
				args = r.target.args
			}
			output[name] = &gql.Field{Type: typ, Args: args, Description: "当前记录关联的 " + r.target.model.Table + " 数据，应用目标表权限。", Resolve: func(p gql.ResolveParams) (any, error) {
				return p.Source.(map[string]any)["\x00"+p.Info.Path.Key.(string)], nil
			}}
		}
		return output
	})})
	return t, nil
}

func linkTableSchemas(tables map[string]*tableSchema) error {
	add := func(t *tableSchema, name string, r tableRelation) error {
		if name == "and" || name == "or" || name == "not" || t.model.Loaders[name].Load != nil || strings.HasSuffix(name, "Key") && t.model.References[strings.TrimSuffix(name, "Key")] != "" || t.model.types[name] != nil || t.measures[name].column != "" || t.relations[name].target != nil {
			return fmt.Errorf("ambiguous relation %s.%s", t.model.Table, name)
		}
		t.relations[name] = r
		return nil
	}
	for _, t := range tables {
		m := t.model
		for name, l := range m.links {
			target := tables[l.target.Table]
			if target == nil || !target.model.allows("list") {
				continue
			}
			if err := add(t, name, tableRelation{target: target, keys: l.keys}); err != nil {
				return err
			}
		}
		for name, c := range m.many {
			target := tables[c.target.Table]
			if target == nil || !target.model.allows("list") {
				continue
			}
			if err := add(t, name, tableRelation{target: target, keys: []joinKey{{m.key, c.target.key}}, pivot: c.pivot, from: c.from, to: c.to, list: true}); err != nil {
				return err
			}
		}
	}
	// Distinguish several foreign keys to the same table by their source column.
	for _, t := range tables {
		counts := map[*model]int{}
		for _, l := range t.model.links {
			counts[l.target]++
		}
		for name, l := range t.model.links {
			target := tables[l.target.Table]
			if target == nil || !t.model.allows("list") {
				continue
			}
			reverse := t.model.Table
			if counts[l.target] > 1 || target.relations[reverse].target != nil || target.model.types[reverse] != nil {
				reverse += "_by_" + name
			}
			reverseKeys := make([]joinKey, len(l.keys))
			for i, k := range l.keys {
				reverseKeys[i] = joinKey{k.child, k.parent}
			}
			if err := add(target, reverse, tableRelation{target: t, keys: reverseKeys, list: true}); err != nil {
				return err
			}
		}
	}
	return nil
}

// The SQL driver provides numeric columns as integers, floats or decimal text.
// json.Number preserves the database digits without a float64 round trip.
func databaseNumber() *gql.Scalar {
	number := func(v any) any {
		if data, ok := v.([]byte); ok {
			v = string(data)
		}
		n := json.Number(fmt.Sprint(v))
		if n == "" {
			return nil
		}
		if _, err := json.Marshal(n); err != nil {
			return nil
		}
		return n
	}
	return gql.NewScalar(gql.ScalarConfig{
		Name:        "DatabaseNumber",
		Description: "以 JSON 数字返回数据库数值，不经 float64 转换。输入支持数字及十进制数字字符串。读取大整数和高精度小数时客户端须使用精确数字解析器。",
		Serialize:   number, ParseValue: number,
		ParseLiteral: func(v ast.Value) any {
			switch n := v.(type) {
			case *ast.IntValue:
				return number(n.Value)
			case *ast.FloatValue:
				return number(n.Value)
			case *ast.StringValue:
				return number(n.Value)
			}
			return nil
		},
	})
}
