package gql2sql

import (
	"encoding/json"
	"fmt"
	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	"maps"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

type measure struct{ function, column string }

type tableSchema struct {
	function              *functionSource
	computed              map[string]*computedField
	unions                map[string]unionField
	objects               map[string]jsonObject
	merges                map[string]string
	physical              map[string]string
	names                 map[string]string
	model                 *model
	row                   *gql.Object
	where                 *gql.InputObject
	relatedOrder          *gql.InputObject
	insert, connect, link *gql.InputObject
	bindings              map[string]string
	writeKeys, selfKeys   []string
	args                  gql.FieldConfigArgument
	comparisons           map[string][]comparison
	measures              map[string]measure
	relations             map[string]tableRelation
}

type tableRelation struct {
	target      *tableSchema
	keys        []joinKey
	pivot       *model
	from, to    string
	list, array bool
	walk        gql.FieldConfigArgument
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

func newTableSchema(d catalog.Dialect, m *model, comments map[string]string, sortDirection *gql.Enum, comparisonTypes map[string]*gql.InputObject, numberOutput *gql.Scalar, defaultLimit int) (*tableSchema, error) {
	t := &tableSchema{model: m, physical: map[string]string{}, names: map[string]string{}, comparisons: map[string][]comparison{}, measures: map[string]measure{}, relations: map[string]tableRelation{}}
	filter, order := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	output := gql.Fields{}
	group := gql.EnumValueConfigMap{}
	if err := m.initArrays(d); err != nil {
		return nil, err
	}
	fields, err := t.jsonFields(d)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		arr := m.Arrays[f]
		if arr.Table != "" {
			continue
		}
		_, key, member := strings.Cut(f, ".")
		name := strcase.ToCamel(f)
		if member {
			name = strcase.ToCamel(key)
		}
		if name == "" || !identifier.MatchString(name) || t.physical[name] != "" {
			return nil, fmt.Errorf("%s: invalid or conflicting column %s (%s)", m.Table, f, t.physical[name])
		}
		t.names[f], t.physical[name] = name, f
		column := m.columns[f]
		if numberOutput != gql.String && m.types[f] == gql.String && numeric(column) {
			m.types[f] = numberOutput
		}
		textType := m.types[f] == gql.String && !numeric(column) && !strings.Contains(column.Type, "time") && column.Type != "date" && column.Type != "uuid"
		ops := columnComparisons(m.types[f], textType)
		elem := m.types[f]
		if arr.Type != nil {
			elem = arr.Type
			ops = append(ops, comparison{"overlaps", "OVERLAPS", "匹配至少一个相同元素，空列表无匹配。"})
		}
		external := m.TextInputs[f].Key != nil
		if external {
			ops = slices.DeleteFunc(ops, func(op comparison) bool { return op.name != "eq" && op.name != "neq" && op.name != "isNull" })
		}
		t.comparisons[f] = ops
		comparisonName := elem.Name() + "Comparison"
		if arr.Type != nil {
			comparisonName = elem.Name() + "ArrayComparison"
		}
		if textType {
			comparisonName = "TextComparison"
		}
		if external {
			comparisonName = "ExternalTextComparison"
		}
		if comparisonTypes[comparisonName] == nil {
			comparisonTypes[comparisonName] = comparisonInput(comparisonName, elem, ops, nil)
		}
		filter[name] = &gql.InputObjectFieldConfig{Type: comparisonTypes[comparisonName], Description: "过滤 " + m.Table + "." + f + "，显式 null 匹配 SQL NULL。"}
		if m.types[f] != jsonColumn && !external {
			order[name] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按 " + f + " 排序。"}
		}
		var typ gql.Output = m.types[f]
		if arr.Type != nil {
			typ = gql.NewList(required(elem))
		}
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
		output[name] = &gql.Field{Type: typ, Description: description, Resolve: func(p gql.ResolveParams) (any, error) {
			v := p.Source.(map[string]any)[f]
			if arr.Type != nil {
				return arr.decode(v)
			}
			return v, nil
		}}
	}
	if err := t.jsonInputs(filter); err != nil {
		return nil, err
	}
	if len(order) > 0 {
		t.relatedOrder = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "ColumnOrder", Fields: maps.Clone(order), Description: "按单值关联的一个可排序列排序。"})
	}
	if m.allows("count") {
		if output["countRows"] != nil {
			return nil, fmt.Errorf("%s.countRows conflicts with the row count", m.Table)
		}
		t.measures["countRows"] = measure{"COUNT", "*"}
		output["countRows"] = &gql.Field{Type: required(numberOutput), Description: "COUNT(*)，统计可见行数。"}
		order["countRows"] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按分组行数排序。"}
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
		if output[f+"Key"] != nil || output[f] != nil {
			return nil, fmt.Errorf("%s.%s conflicts with a reference", m.Table, f)
		}
		output[f+"Key"] = &gql.Field{Type: gql.ID, Description: "供网关关联的键，来源列为 " + col + "。"}
	}
	if m.allows("stats") {
		for _, f := range m.Groups {
			group[t.names[f]] = &gql.EnumValueConfig{Value: f, Description: "按 " + f + " 分组。"}
		}
		for _, f := range fields {
			if m.Arrays[f].Table != "" {
				continue
			}
			functions := []string{"COUNT"}
			if slices.Contains(m.Sums, f) {
				functions = append(functions, "AVG", "SUM", "MIN", "MAX")
			}
			for _, fn := range functions {
				name := strings.ToLower(fn) + strcase.ToPascal(t.names[f])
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
	if m.inside != nil {
		if filter["inside"] != nil {
			return nil, fmt.Errorf("%s.inside collides with point filter", m.Table)
		}
		filter["inside"] = boundsInput(m.typeName)
	}
	t.where = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Where", Description: "同层条件取交集。布尔组合必须包含有效条件。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		for f, rel := range t.relations {
			if rel.walk != nil {
				continue
			}
			filter[f] = &gql.InputObjectFieldConfig{Type: rel.target.where, Description: "至少有一条可见关联记录满足这些条件。"}
		}
		filter["and"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(t.where)), Description: "同时满足所有子条件。"}
		filter["or"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(t.where)), Description: "至少满足一个子条件。"}
		filter["not"] = &gql.InputObjectFieldConfig{Type: t.where, Description: "对子条件取反。"}
		return filter
	})})
	t.args = gql.FieldConfigArgument{
		"where": inputArg(t.where, "先过滤行，再计算分组和分页。"),
		"orderBy": inputArg(gql.NewList(required(gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "OrderBy", Description: "每项选择一个排序字段，多项按列表顺序生效。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
			for name, rel := range t.relations {
				if !rel.list && rel.target.relatedOrder != nil {
					order[name] = &gql.InputObjectFieldConfig{Type: rel.target.relatedOrder, Description: "按可见关联记录的列排序，不可见关联按空值处理。"}
				}
			}
			return order
		})}))), "每项指定一列或一个聚合指标及方向，可按优先级传入列表。"),
		"limit":  {Type: gql.Int, DefaultValue: defaultLimit, Description: "最多返回的行或组数，范围 0 至 200。"},
		"offset": inputArg(gql.Int, "跳过指定行或分组，最小为 0。"),
	}
	if key := m.PartitionKey; key != "" {
		t.args["where"].Description += " 分区列 " + t.names[key] + " 需等值、非空 in 或上下界同时限定，除非授权豁免或已由关联键或策略限定。"
	}
	if m.fullText != nil {
		t.args["search"] = inputArg(gql.String, "按配置的全文索引匹配全部搜索词，不接受空文本。")
	}
	if m.types[m.key] != nil {
		if m.allows("get") {
			t.args["id"] = inputArg(gql.ID, "按主键返回零或一项，不能为 null 或与筛选、排序、分页混用。")
		}
		if m.allows("list") {
			if output["cursor"] != nil {
				return nil, fmt.Errorf("%s.cursor conflicts with pagination", m.Table)
			}
			output["cursor"] = &gql.Field{Type: required(gql.ID), Description: "当前实例签发的续读位置。仅用于未分组的根列表，需要排序列读取权限。"}
		}
		t.args["after"] = inputArg(gql.ID, "传入同一实例、排序、条件与身份范围的 cursor。按主键升序时也接受原始主键。不能和 offset 混用。")
	}
	if len(group) > 0 {
		t.args["distinct"] = inputArg(gql.NewList(required(gql.NewEnum(gql.EnumConfig{Name: m.typeName + "Distinct", Values: group, Description: "允许作为分组键的列。"}))), "每个不同的键组合按 orderBy 取第一行，主键用于稳定排序。有聚合时按键分组，普通列须列入此参数。")
	}
	t.row = gql.NewObject(gql.ObjectConfig{Name: m.typeName, Description: comments[""] + " 表 " + m.Table + " 的记录或分组。仅选聚合字段且未分组时返回全表过滤后的汇总。", Fields: gql.FieldsThunk(func() gql.Fields {
		resolve := func(p gql.ResolveParams) (any, error) {
			return p.Source.(map[string]any)["\x00"+p.Info.Path.Key.(string)], nil
		}
		for name, field := range t.computed {
			output[name] = &gql.Field{Type: field.Type, Description: field.Description, Args: field.args, Resolve: resolve}
		}
		for name, u := range t.unions {
			output[name] = &gql.Field{Type: u.typ, Description: "按登记的类型读取可见目标，目标不可见时为空。", Resolve: resolve}
		}
		for name, r := range t.relations {
			var typ gql.Output = r.target.row
			var args gql.FieldConfigArgument
			if r.list {
				typ = required(gql.NewList(required(typ)))
				args = r.target.args
				if r.walk != nil {
					args = r.walk
				}
			}
			output[name] = &gql.Field{Type: typ, Args: args, Description: "当前记录关联的 " + r.target.model.Table + " 数据，应用目标表权限。", Resolve: resolve}
		}
		return output
	})})
	return t, nil
}

func linkTableSchemas(tables map[string]*tableSchema) error {
	add := func(t *tableSchema, name string, r tableRelation) error {
		name = strcase.ToCamel(name)
		if t.model.inside != nil && name == "inside" || t.merges[name] != "" || name == "cursor" || name == "" || t.physical[name] != "" || name == "and" || name == "or" || name == "not" || t.model.Loaders[name].Load != nil || strings.HasSuffix(name, "Key") && t.model.References[strings.TrimSuffix(name, "Key")] != "" || t.model.types[name] != nil || t.measures[name].function != "" || t.relations[name].target != nil {
			return fmt.Errorf("ambiguous relation %s.%s", t.model.Table, name)
		}
		if (!r.list || r.array) && len(r.keys) == 1 && r.keys[0].child == r.target.model.key && slices.Contains(t.model.Writable, r.keys[0].parent) {
			f := r.keys[0].parent
			if _, custom := t.model.TextInputs[f]; custom {
				return fmt.Errorf("text input conflicts with relation on %s.%s", t.model.Table, f)
			}
			if r.target == t {
				t.selfKeys = append(t.selfKeys, f)
			} else {
				if t.bindings == nil {
					t.bindings = map[string]string{}
				}
				if t.bindings[f] != "" {
					return fmt.Errorf("ambiguous writable relation on %s.%s", t.model.Table, f)
				}
				t.bindings[f] = name
				t.writeKeys = append(t.writeKeys, f)
			}
		}
		t.relations[name] = r
		return nil
	}
	for _, t := range tables {
		m := t.model
		for col, a := range m.Arrays {
			if a.Table == "" {
				continue
			}
			target := tables[a.Table]
			if target == nil || target == t || !target.model.allows("list") || target.model.key == "" || !a.matches(target.model.columns[target.model.key]) {
				return fmt.Errorf("%s.%s: invalid array relation target", m.Table, col)
			}
			if err := add(t, target.model.PublicName, tableRelation{target: target, list: true, array: true, keys: []joinKey{{col, target.model.key}}}); err != nil {
				return err
			}
		}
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
		slices.Sort(t.writeKeys)
		counts := map[*model]int{}
		for _, l := range t.model.links {
			counts[l.target]++
		}
		for name, l := range t.model.links {
			if l.target == t.model && counts[l.target] == 1 && len(l.keys) == 1 && l.keys[0].child == t.model.key && t.model.allows("list") {
				key, parent := t.model.key, l.keys[0].parent
				if err := add(t, "walk", tableRelation{target: t, list: true, walk: walkArguments(t), keys: []joinKey{{key, key}, {parent, parent}}}); err != nil {
					return err
				}
			}
			target := tables[l.target.Table]
			if target == nil || !t.model.allows("list") {
				continue
			}
			reverse := t.model.PublicName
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
	for _, t := range tables {
		if err := t.linkUnions(tables); err != nil {
			return err
		}
		if err := t.linkComputed(); err != nil {
			return err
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

func (my *tableSchema) column(name string) string {
	if f := my.physical[name]; f != "" {
		return f
	}
	return name
}
func (my *tableSchema) inputRow(row map[string]any) map[string]any {
	out := make(map[string]any, len(row))
	for k, v := range row {
		col := my.column(k)
		if target := my.merges[k]; target != "" {
			col = target
		}
		if obj, ok := my.objects[col]; ok {
			keys, _ := v.(map[string]any)
			patch := make(jsonPatch, len(keys))
			for name, value := range keys {
				patch[obj.keys[name]] = value
			}
			out[col] = patch
		} else if r, ok := my.relations[k]; ok {
			out[r.keys[0].parent] = v
		} else {
			out[col] = v
		}
	}
	return out
}
func (my *tableSchema) selected(info gql.ResolveInfo) map[string][]*ast.Field {
	fields := fieldsFor(info, my.row)
	for name, v := range fields {
		if col := my.column(name); col != name {
			delete(fields, name)
			fields[col] = v
		}
	}
	return fields
}
