package gql2sql

import (
	"cmp"
	"encoding/json"
	"fmt"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/internal/quicksearch"
	"github.com/ettle/strcase"
	"maps"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

var statisticalFunctions = map[string]string{
	"stddevPop": "STDDEV_POP", "stddevSamp": "STDDEV_SAMP", "varPop": "VAR_POP", "varSamp": "VAR_SAMP",
}

type measure struct {
	function, column, timeKind string
	statistic                  catalog.Statistics
}

func (my measure) expression(column string) string {
	if my.statistic != nil {
		expr, _ := my.statistic.Statistic(my.function, column)
		return expr
	}
	fn, distinct := strings.CutSuffix(my.function, " DISTINCT")
	if distinct {
		return fn + "(DISTINCT " + column + ")"
	}
	return fn + "(" + column + ")"
}

type tableSchema struct {
	operands                  map[string]*operandGroup
	numberOutput              *gql.Scalar
	searchKinds               []string
	headlines                 []string
	output                    gql.Fields
	displayLinks              []string
	display                   string
	maxLimit                  int
	insertFields, children    gql.InputObjectConfigFieldMap
	listOrder                 map[string]string
	positionColumn            string
	numbers                   *gql.InputObject
	expr                      gql.FieldConfigArgument
	function                  *functionSource
	embedded                  *embeddedSource
	rowWrites                 []*tableSchema
	computed                  map[string]*computedField
	unions                    map[string]unionField
	objects                   map[string]jsonObject
	merges                    map[string]string
	physical                  map[string]string
	names                     map[string]string
	model                     *model
	row                       *gql.Object
	where                     *gql.InputObject
	relatedOrder, targetOrder *gql.InputObject
	insert, connect, link     *gql.InputObject
	attachInput               *gql.InputObject
	bindings                  map[string]string
	writeKeys, selfKeys       []string
	args                      gql.FieldConfigArgument
	comparisons               map[string][]comparison
	measures                  map[string]measure
	relations                 map[string]tableRelation
}

type arraySide uint8

const (
	noArray arraySide = iota
	arrayParent
	arrayChild
)

type tableRelation struct {
	target      *tableSchema
	keys        []joinKey
	pivot       *model
	from, to    string
	list        bool
	array       arraySide
	cursorScope string
	reverse     string
	walk        gql.FieldConfigArgument
}

func (my *model) allows(op string) bool {
	return my.Operations == nil || slices.Contains(my.Operations, op)
}

func required(t gql.Type) *gql.NonNull { return gql.NewNonNull(t) }

func inputArg(t gql.Input, description string) *gql.ArgumentConfig {
	return &gql.ArgumentConfig{Type: t, Description: description}
}

var orderDirections = map[string]struct{ sql, description string }{
	"asc":            {"ASC", "升序。"},
	"desc":           {"DESC", "降序。"},
	"ascNullsFirst":  {"ASC NULLS FIRST", "升序，空值在前。"},
	"ascNullsLast":   {"ASC NULLS LAST", "升序，空值在后。"},
	"descNullsFirst": {"DESC NULLS FIRST", "降序，空值在前。"},
	"descNullsLast":  {"DESC NULLS LAST", "降序，空值在后。"},
}

func sortDirections() *gql.Enum {
	values := gql.EnumValueConfigMap{}
	for name, dir := range orderDirections {
		values[name] = &gql.EnumValueConfig{Value: name, Description: dir.description}
	}
	return gql.NewEnum(gql.EnumConfig{Name: "SortDirection", Description: "排序方向，未指定空值位置时使用数据库默认值。", Values: values})
}

func newTableSchema(d catalog.Dialect, m *model, comments map[string]string, sortDirection, dates, unit *gql.Enum, comparisonTypes map[string]*gql.InputObject, numberOutput *gql.Scalar, defaultLimit, maxLimit int) (*tableSchema, error) {
	t := &tableSchema{model: m, numberOutput: numberOutput, maxLimit: maxLimit, physical: map[string]string{}, names: map[string]string{}, comparisons: map[string][]comparison{}, measures: map[string]measure{}, relations: map[string]tableRelation{}}
	m.publicFields = t.names
	filter, order := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	output := gql.Fields{}
	t.output = output
	group := gql.EnumValueConfigMap{}
	buckets := gql.InputObjectConfigFieldMap{}
	zoned := false
	_, calendar := d.(catalog.Calendar)
	stats, _ := d.(catalog.Statistics)
	if err := m.initArrays(d); err != nil {
		return nil, err
	}
	fields, err := t.jsonFields(d)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		arr := m.Arrays[f]
		if m.listColumn(f) {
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
		textComparison := "TextComparison"
		if _, ok := d.(catalog.Regexp); ok && textType {
			textComparison = "RegexTextComparison"
			ops = append(ops, comparison{"regex", "REGEXP", "使用数据库正则表达式匹配，区分大小写。"}, comparison{"iRegex", "REGEXP", "使用数据库正则表达式匹配，忽略大小写。"})
		}
		elem := m.types[f]
		if arr.Type != nil {
			elem = arr.Type
			ops = append(ops,
				comparison{"overlaps", "OVERLAPS", "匹配至少一个相同元素，空列表无匹配。"},
				comparison{"containsAll", "CONTAINS", "列包含输入的全部元素，忽略顺序和重复。"},
				comparison{"containedIn", "CONTAINS", "列中的每个元素都在输入中，忽略顺序和重复。"},
			)
		}
		external := m.TextInputs[f].Key != nil
		if external {
			ops = externalOps
		}
		t.comparisons[f] = ops
		comparisonName := elem.Name() + "Comparison"
		if arr.Type != nil {
			comparisonName = elem.Name() + "ArrayComparison"
		}
		if textType {
			comparisonName = textComparison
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
		t.relatedOrder = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "ColumnOrder", Fields: maps.Clone(order), Description: "每项指定一个可排序列及其方向。"})
	}
	if m.allows("count") {
		if output["countRows"] != nil {
			return nil, fmt.Errorf("%s.countRows conflicts with the row count", m.Table)
		}
		t.measures["countRows"] = measure{function: "COUNT", column: "*"}
		output["countRows"] = &gql.Field{Type: required(numberOutput), Description: "COUNT(*)，统计可见行数。"}
		order["countRows"] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按分组行数排序。"}
	}
	for f, loader := range m.Loaders {
		if output[f] != nil {
			return nil, fmt.Errorf("%s.%s conflicts with a loader", m.Table, f)
		}
		output[f] = loader.field(f)
	}
	for f, col := range m.References {
		if output[f+"Key"] != nil || output[f] != nil {
			return nil, fmt.Errorf("%s.%s conflicts with a reference", m.Table, f)
		}
		output[f+"Key"] = &gql.Field{Type: gql.ID, Description: "供网关关联的键，来源列为 " + col + "。"}
	}
	if m.allows("stats") {
		for _, f := range m.Groups {
			if calendar && temporalColumn(m.columns[f].Type) {
				choices := dates
				if clockColumn(m.columns[f].Type) {
					choices, zoned = unit, true
				}
				buckets[t.names[f]] = &gql.InputObjectFieldConfig{Type: choices}
			}
			group[t.names[f]] = &gql.EnumValueConfig{Value: f, Description: "按 " + f + " 分组。"}
		}
		for _, f := range fields {
			if m.listColumn(f) {
				continue
			}
			functions := []string{"COUNT"}
			numeric := slices.Contains(m.Sums, f)
			if numeric {
				functions = append(functions, "AVG", "SUM")
				if stats != nil {
					for _, fn := range statisticalFunctions {
						functions = append(functions, fn)
					}
				}
			}
			if numeric || group[t.names[f]] != nil && temporalColumn(m.columns[f].Type) {
				functions = append(functions, "MIN", "MAX")
			}
			if group[t.names[f]] != nil {
				functions = append(functions, "COUNT DISTINCT")
				if numeric {
					functions = append(functions, "AVG DISTINCT", "SUM DISTINCT")
				}
			}
			for _, fn := range functions {
				prefix := strcase.ToCamel(fn)
				name := prefix + strcase.ToPascal(t.names[f])
				if output[name] != nil {
					return nil, fmt.Errorf("%s.%s collides with an aggregate", m.Table, name)
				}
				metric := measure{function: fn, column: f}
				expr := metric.expression(f)
				if statisticalFunctions[prefix] != "" {
					metric.statistic = stats
				}
				desc := expr + "，忽略 NULL。"
				var typ gql.Output = numberOutput
				if strings.HasPrefix(fn, "COUNT") {
					typ = required(typ)
				} else {
					if strings.HasSuffix(fn, "_SAMP") {
						desc += " 非空输入少于两个时返回 null。"
					} else {
						desc += " 没有非空输入时返回 null。"
					}
					if temporalColumn(m.columns[f].Type) {
						metric.timeKind = m.columns[f].Type
						typ = gql.String
					}
				}
				t.measures[name] = metric
				output[name] = &gql.Field{Type: typ, Description: desc}
				order[name] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按 " + expr + " 排序。"}
			}
		}
	}
	resolve := func(p gql.ResolveParams) (any, error) {
		return p.Source.(map[string]any)["\x00"+p.Info.Path.Key.(string)], nil
	}
	if t.expr = t.expressionArgs(stats); t.expr != nil {
		if output["aggregate"] != nil {
			return nil, fmt.Errorf("%s.aggregate conflicts with the aggregate field", m.Table)
		}
		output["aggregate"] = &gql.Field{Args: t.expr, Type: gql.Float, Description: "基于可见行计算浮点聚合。裸列必须在聚合函数内。", Resolve: resolve}
		order["aggregate"] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按选中且仅有的一个 aggregate 结果排序。"}
	}
	t.initOperands()
	for _, key := range []string{"and", "or", "not", "compare"} {
		if filter[key] != nil {
			return nil, fmt.Errorf("%s.%s collides with a filter operator", m.Table, key)
		}
	}
	if m.polygon != nil {
		if err := polygonFields(m.typeName, filter); err != nil {
			return nil, err
		}
	}
	if m.points != nil {
		for key, spec := range pointInputs {
			if filter[key] != nil {
				return nil, fmt.Errorf("%s.%s collides with point filter", m.Table, key)
			}
			filter[key] = spec.input(m.typeName)
		}
	}
	t.where = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Where", Description: "同层条件取交集。布尔组合必须包含有效条件。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		for f, rel := range t.relations {
			if rel.walk != nil {
				filter[f] = &gql.InputObjectFieldConfig{Type: walkFilter(t, rel.walk), Description: "至少有一个可见的祖先或后代满足条件，不含起点。"}
				continue
			}
			filter[f] = &gql.InputObjectFieldConfig{Type: rel.target.where, Description: "至少有一条可见关联记录满足这些条件。"}
		}
		for name, u := range t.unions {
			branches := make(gql.InputObjectConfigFieldMap, len(u.branches))
			for _, b := range u.branches {
				branches[b.target.model.PublicName] = &gql.InputObjectFieldConfig{Type: b.target.where, Description: "按可见的 " + b.target.model.PublicName + " 记录筛选。"}
			}
			filter[name] = &gql.InputObjectFieldConfig{Type: gql.NewInputObject(gql.InputObjectConfig{Name: u.typ.Name() + "Where", Fields: branches, Description: "选择一个目标集合。跨集合匹配用外层 or。"}), Description: "类型匹配且目标可见并满足条件。"}
		}
		if len(t.operands) > 0 {
			filter["compare"] = &gql.InputObjectFieldConfig{Type: t.compareInput(), Description: "比较一对列。多个条件请用 and 或 or 组合。"}
		}
		filter["and"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(t.where)), Description: "同时满足所有子条件。"}
		filter["or"] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(t.where)), Description: "至少满足一个子条件。"}
		filter["not"] = &gql.InputObjectFieldConfig{Type: t.where, Description: "对子条件取反。"}
		return filter
	})})
	for i, col := range m.Conditional {
		if _, ok := m.Computed[col]; ok && !slices.Contains(m.Conditional[:i], col) {
			continue
		}
		field := output[t.names[col]]
		if field == nil || field.Args != nil || !identifier.MatchString(col) || m.Arrays[col].Type != nil || m.types[col] == jsonColumn || m.TextInputs[col].Key != nil {
			return nil, fmt.Errorf("%s: invalid conditional column %q", m.Table, col)
		}
		if required, ok := field.Type.(*gql.NonNull); ok {
			field.Type = required.OfType
		}
		field.Args = gql.FieldConfigArgument{"where": t.conditionArg()}
		field.Resolve = func(p gql.ResolveParams) (any, error) {
			if len(p.Info.FieldASTs[0].Arguments) != 0 {
				return resolve(p)
			}
			return p.Source.(map[string]any)[col], nil
		}
	}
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
		"limit":  {Type: gql.Int, DefaultValue: defaultLimit, Description: "请求的行或组数，参数范围 0 至 200。"},
		"offset": inputArg(gql.Int, "跳过指定行或分组，最小为 0。"),
	}
	if maxLimit < 200 {
		t.args["limit"].Description += fmt.Sprintf(" 本实例每页最多返回 %d 条，超出时按此上限取数。", maxLimit)
	}
	if m.analytics {
		t.args["limit"].DefaultValue = nil
		t.args["limit"].Description += " 分析模式省略时返回全部可见结果。"
	}
	if m.implicitPartition {
		t.args["unrestricted"] = inputArg(gql.Boolean, "申请豁免自动识别的时间分区条件，须经服务端授权。")
	}
	if key := m.PartitionKey; key != "" {
		bounds := "上下界同时限定"
		if m.analytics {
			bounds = "至少一个范围边界"
		}
		t.args["where"].Description += " 分区列 " + t.names[key] + " 需等值、非空 in 或" + bounds + "，除非授权豁免或已由关联键或策略限定。"
	}
	if m.Search.CrossField {
		for _, name := range m.Search.Columns {
			text := slices.ContainsFunc(t.comparisons[name], func(op comparison) bool { return op.name == "iContains" })
			kind := quicksearch.Kind(m.columns[name].Type, text, m.types[name] == gql.ID)
			if kind == "" {
				return nil, fmt.Errorf("%s: unsupported search column %s", m.Table, name)
			}
			t.searchKinds = append(t.searchKinds, kind)
		}
		t.args["search"] = inputArg(gql.String, "跨字段搜索，文本按不区分大小写的字面子串匹配，编号和数值按类型精确匹配。不接受空文本。")
	} else if m.fullText != nil {
		if output["searchRank"] != nil || m.types["searchRank"] != nil {
			return nil, fmt.Errorf("%s.searchRank conflicts with full text search", m.Table)
		}
		if m.fullText.Headline != nil {
			for _, column := range m.Search.Columns {
				name := "searchHeadline" + strcase.ToPascal(column)
				if !t.available(name) || output[name] != nil {
					return nil, fmt.Errorf("%s.%s conflicts with search headline", m.Table, name)
				}
				t.headlines = append(t.headlines, name)
				output[name] = &gql.Field{Type: gql.String, Description: "全文检索命中片段，须传入 search。<b> 标记匹配词，内容为未转义文本。"}
			}
		}
		output["searchRank"] = &gql.Field{Type: gql.Float, Description: "当前行的全文相关度，须传入 search，不能与分组聚合混用。"}
		order["searchRank"] = &gql.InputObjectFieldConfig{Type: sortDirection, Description: "按全文相关度排序，须传入 search。"}
		t.args["search"] = inputArg(gql.String, m.fullText.Description+"，不接受空文本。")
	}
	if len(m.keys) > 0 && m.allows("list") {
		t.listOrder = make(map[string]string, len(fields))
		t.positionColumn = "_gql_position"
		for name := range m.columns {
			if strings.EqualFold(name, t.positionColumn) {
				return nil, fmt.Errorf("%s.%s conflicts with list ordering", m.Table, name)
			}
		}
		for _, f := range fields {
			name := t.names[f]
			if order[name] == nil || m.Arrays[f].Type != nil {
				continue
			}
			list := name + "List"
			if order[list] != nil {
				return nil, fmt.Errorf("%s.%s conflicts with list ordering", m.Table, list)
			}
			t.listOrder[list] = f
			order[list] = &gql.InputObjectFieldConfig{Type: gql.NewList(required(m.types[f])), Description: "按 " + name + " 在 1 至 200 个值中首次出现的位置排序，未列出或为空的排在后面。每次限一列，不筛选。"}
		}
	}
	if m.types[m.key] != nil {
		if m.allows("get") {
			t.args["id"] = inputArg(gql.ID, "按主键返回零或一项，不能为 null 或与筛选、排序、分页混用。")
		}
		if m.allows("list") {
			if output["cursor"] != nil {
				return nil, fmt.Errorf("%s.cursor conflicts with pagination", m.Table)
			}
			output["cursor"] = &gql.Field{Type: required(gql.ID), Description: "当前排序与授权范围的加密续读位置。用于根列表、关联列表和有分组键的统计，排序字段须可读。分组、时间粒度与时区须保持一致。递归列表续读须保持方向和深度。"}
		}
		t.args["after"] = inputArg(gql.ID, "传入相同密钥、列表字段、排序、条件与授权范围的 cursor。关联列表对每个父行独立应用同一位置。按主键升序时也接受原始主键。不能和 before 或非零 offset 混用。")
		t.args["before"] = inputArg(gql.ID, "取该位置之前最近的 limit 条，保持原排序。传入当前页首行的 cursor，或主键升序时的原始主键。不能和 after、非零 offset 或 follow 混用。")
	}
	if len(m.keys) > 1 && m.allows("get") {
		fields := gql.InputObjectConfigFieldMap{}
		for _, key := range m.keys {
			if typ := m.types[key]; typ != nil && typ != jsonColumn && t.names[key] != "" {
				fields[t.names[key]] = &gql.InputObjectFieldConfig{Type: required(typ), Description: "主键列 " + m.Table + "." + key + "。"}
			}
		}
		if len(fields) == len(m.keys) {
			id := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "PrimaryKey", Fields: fields})
			t.args["id"] = inputArg(id, "按完整复合主键返回零或一项，不能为 null 或与其他参数混用。")
		}
	}
	if zoned {
		t.args["timeZone"] = inputArg(gql.String, "日历分组的 IANA 时区，默认 UTC。非 UTC 最多展开 64 个转换边界，超出时在 where 顶层用 UTC gte、lt 缩小范围。")
	}
	if len(buckets) > 0 {
		t.args["bucket"] = inputArg(gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "TimeBucket", Fields: buckets}), "按日历分组，须选择对应时间列和聚合指标。筛选使用原值。")
	}
	if len(group) > 0 {
		t.args["distinct"] = inputArg(gql.NewList(required(gql.NewEnum(gql.EnumConfig{Name: m.typeName + "Distinct", Values: group, Description: "允许作为分组键的列。"}))), "每个不同的键组合按 orderBy 取第一行，主键用于稳定排序。聚合默认按所选普通列和关联所需的本表键分组，只允许枚举中的列。指定此参数时严格按指定键分组。")
	}
	t.row = gql.NewObject(gql.ObjectConfig{Name: m.typeName, Description: comments[""] + " 表 " + m.Table + " 的记录或分组。仅选聚合字段且未分组时返回全表过滤后的汇总。", Fields: gql.FieldsThunk(func() gql.Fields {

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
			} else {
				args = gql.FieldConfigArgument{"where": inputArg(r.target.where, "仅过滤关联目标，不匹配时返回空值，保留当前记录。")}
				if search := r.target.args["search"]; search != nil {
					args["search"] = search
				}
			}
			output[name] = &gql.Field{Type: typ, Args: args, Description: "当前记录关联的 " + r.target.model.Table + " 数据，应用目标表权限。", Resolve: resolve}
		}
		return output
	})})
	return t, nil
}

func linkTableSchemas(tables map[string]*tableSchema, d catalog.Dialect, unique catalog.KeySets, build func(*model, map[string]string) (*tableSchema, error)) error {
	add := func(t *tableSchema, name string, r tableRelation) error {
		name = strcase.ToCamel(name)
		if t.listOrder[name] != "" || t.model.spatial(name) || t.merges[name] != "" || name == "cursor" || name == "aggregate" && t.expr != nil || t.searchOutput(name) || name == "" || t.physical[name] != "" || name == "and" || name == "or" || name == "not" || name == "compare" || t.model.Loaders[name].Load != nil || strings.HasSuffix(name, "Key") && t.model.References[strings.TrimSuffix(name, "Key")] != "" || t.model.types[name] != nil && (r.target.embedded == nil || r.target.embedded.column != name) || t.measures[name].function != "" || t.relations[name].target != nil {
			return fmt.Errorf("ambiguous relation %s.%s", t.model.Table, name)
		}
		if len(r.keys) == 1 && (r.array == arrayParent || !r.list && r.keys[0].child == r.target.model.key) && slices.Contains(t.model.Writable, r.keys[0].parent) {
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
		if r.list && r.target.args["after"] != nil {
			r.cursorScope = t.model.Table + "." + name
		}
		t.relations[name] = r
		return nil
	}
	for _, t := range tables {
		m := t.model
		for _, col := range slices.Sorted(maps.Keys(m.JSONRows)) {
			def := m.JSONRows[col]
			child, err := def.compile(d, m, col, build)
			if err != nil {
				return err
			}
			if child.embedded.input != nil {
				t.rowWrites = append(t.rowWrites, child)
			}
			t.names[col] = strcase.ToCamel(col)
			if err = add(t, col, tableRelation{target: child, list: true}); err != nil {
				return err
			}
			for name, j := range def.Joins {
				target := tables[j.Table]
				kind := unionKeyType(child.model.columns[j.Column].Type)
				if target == nil || target.model.key == "" || !target.model.allows("list") || !identifier.MatchString(name) || kind == "" || kind != unionKeyType(target.model.columns[target.model.key].Type) {
					return fmt.Errorf("invalid JSON row relation %s.%s", col, name)
				}
				if err = add(child, name, tableRelation{target: target, keys: []joinKey{{j.Column, target.model.key}}}); err != nil {
					return err
				}
			}
		}
		for col, a := range m.Arrays {
			if a.Table == "" {
				continue
			}
			target := tables[a.Table]
			if target == nil || target == t || !target.model.allows("list") || target.model.key == "" {
				return fmt.Errorf("%s.%s: invalid array relation target", m.Table, col)
			}
			key := cmp.Or(a.Column, target.model.key)
			if !a.matches(target.model, key, unique[a.Table]) {
				return fmt.Errorf("%s.%s: invalid array relation key %s.%s", m.Table, col, a.Table, key)
			}
			if err := add(t, target.model.PublicName, tableRelation{target: target, list: true, array: arrayParent, keys: []joinKey{{col, key}}}); err != nil {
				return err
			}
			if m.allows("list") {
				if err := add(target, m.PublicName, tableRelation{target: t, list: true, array: arrayChild, keys: []joinKey{{key, col}}}); err != nil {
					return err
				}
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
			key := strcase.ToCamel(name)
			if forward, ok := t.relations[key]; ok && forward.target == target && !forward.list {
				forward.reverse = strcase.ToCamel(reverse)
				t.relations[key] = forward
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
			out[col] = obj.patch(keys)
		} else if r, ok := my.relations[k]; ok {
			if r.target.embedded != nil {
				out[r.target.embedded.column] = v
				continue
			}
			if r.list && r.array != arrayParent {
				continue
			} // reverse inserts run after the parent gets its key
			out[r.keys[0].parent] = v
		} else {
			out[col] = v
		}
	}
	return out
}
func (my *tableSchema) conditionArg() *gql.ArgumentConfig {
	return inputArg(my.where, "只在当前行满足条件时返回该字段，否则返回 null。不能用于聚合。")
}

func (my *tableSchema) conditional(col string, fields []*ast.Field) bool {
	return slices.Contains(my.model.Conditional, col) && slices.ContainsFunc(fields, func(field *ast.Field) bool { return len(field.Arguments) > 0 })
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
