package gql2sql

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/catalog/quicksearch"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

var statisticalFunctions = map[string]string{
	"stddevPop": "STDDEV_POP", "stddevSamp": "STDDEV_SAMP", "varPop": "VAR_POP", "varSamp": "VAR_SAMP",
}

// The GraphQL name is shared by metrics, windows and result metadata.
// Precompute the SQL prefix once, including DISTINCT and dialect statistics.
type measureOp struct{ name, prefix string }

var countRows = measureOp{"count", "COUNT("}
var measureOps = func() []measureOp {
	ops := []measureOp{
		countRows, {"avg", "AVG("}, {"sum", "SUM("}, {"min", "MIN("}, {"max", "MAX("},
		{"countDistinct", "COUNT(DISTINCT "}, {"avgDistinct", "AVG(DISTINCT "}, {"sumDistinct", "SUM(DISTINCT "},
	}
	for key, fn := range statisticalFunctions {
		ops = append(ops, measureOp{key, fn + "("})
	}
	return ops
}()

type measure struct {
	*measureOp
	column, timeKind string
}

func (my measure) expression(d catalog.Dialect, column string) string {
	if fn := statisticalFunctions[my.name]; fn != "" {
		expr, _ := d.(catalog.Statistics).Statistic(fn, column)
		return expr
	}
	return my.prefix + column + ")"
}

type tableSchema struct {
	resultList                    *gql.NonNull
	leaves                        []string // physical columns with typed JSON members expanded in field order
	operands                      map[string]*operandGroup
	numberOutput                  *gql.Scalar
	searchKinds                   []string
	headlines                     []string
	output                        gql.Fields
	write                         gql.Field // Standard mutation, independent of custom actions sharing a table name.
	displayLinks                  []string
	display                       string
	maxLimit                      int
	insertFields, children, order gql.InputObjectConfigFieldMap
	listOrder                     map[string]string
	positionColumn                string
	numbers                       *gql.InputObject
	expr, window                  gql.FieldConfigArgument
	function                      *functionSource
	embedded                      *embeddedSource
	rowWrites                     []*tableSchema
	computed                      map[string]*computedField
	unions                        map[string]unionField
	objects                       map[string]jsonObject
	merges                        map[string]string
	physical                      map[string]string
	model                         *model
	row                           *gql.Object
	where                         *gql.InputObject
	relatedOrder, targetOrder     *gql.InputObject
	insert, connect, link         *gql.InputObject
	attachInput                   *gql.InputObject
	bindings                      map[string]string
	writeKeys, selfKeys           []string
	args                          gql.FieldConfigArgument
	measures                      map[string]measure
	relations                     map[string]tableRelation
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

var standardOperations = []string{"get", "list", "count", "stats", "create", "update", "delete"}

func (my *model) allows(op string) bool {
	if my.Operations == nil {
		return op != "delete" || my.discovered
	}
	return slices.Contains(my.Operations, op)
}

func required(t gql.Type) *gql.NonNull { return gql.NewNonNull(t) }

// Every generated list has non-null elements. The list itself may be optional.
func listOf(t gql.Type) *gql.List { return gql.NewList(required(t)) }

func inputArg(t gql.Input, description string) *gql.ArgumentConfig {
	return &gql.ArgumentConfig{Type: t, Description: description}
}

func inputField(t gql.Input, description string) *gql.InputObjectFieldConfig {
	return &gql.InputObjectFieldConfig{Type: t, Description: description}
}

// objectArg only publishes inputs with at least one supported field.
func (my *tableSchema) objectArg(args gql.FieldConfigArgument, name, suffix string, fields gql.InputObjectConfigFieldMap, description string) {
	if len(fields) > 0 {
		args[name] = inputArg(gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + suffix, Fields: fields}), description)
	}
}

// Forward and reverse index scans invert both comparison and NULL placement.
var orderDirections = map[string]struct{ sql, reverse, description string }{
	"asc":            {"ASC", "DESC", "升序。"},
	"desc":           {"DESC", "ASC", "降序。"},
	"ascNullsFirst":  {"ASC NULLS FIRST", "DESC NULLS LAST", "升序，空值在前。"},
	"ascNullsLast":   {"ASC NULLS LAST", "DESC NULLS FIRST", "升序，空值在后。"},
	"descNullsFirst": {"DESC NULLS FIRST", "ASC NULLS LAST", "降序，空值在前。"},
	"descNullsLast":  {"DESC NULLS LAST", "ASC NULLS FIRST", "降序，空值在后。"},
}

func sortDirections() *gql.Enum {
	values := gql.EnumValueConfigMap{}
	for name, dir := range orderDirections {
		values[name] = &gql.EnumValueConfig{Value: name, Description: dir.description}
	}
	return gql.NewEnum(gql.EnumConfig{Name: "SortDirection", Description: "排序方向，未指定空值位置时使用数据库默认值。", Values: values})
}

func (my *Schema) addColumns(t *tableSchema, fields []string, filter gql.InputObjectConfigFieldMap, comments map[string]string) error {
	m := t.model
	for _, f := range fields {
		arr, field := m.Arrays[f], m.exposed[f]
		if field.list {
			continue
		}
		name := field.name
		if name == "" {
			name = strcase.ToCamel(f)
		}
		if name == "" || !identifier.MatchString(name) || t.physical[name] != "" {
			return fmt.Errorf("%s: invalid or conflicting column %s (%s)", m.Table, f, t.physical[name])
		}
		field.name, t.physical[name] = name, f
		column := m.columns[f]
		if my.numberOutput != gql.String && field.scalar == gql.String && numeric(column) {
			field.scalar = my.numberOutput
		}
		elem := field.scalar
		external := m.TextInputs[f].Key != nil
		var typ gql.Output = elem
		comparisonName, ops := elem.Name()+"Comparison", scalarOps
		switch {
		case arr.Type != nil:
			elem = arr.Type
			typ = listOf(elem)
			comparisonName, ops = elem.Name()+"ArrayComparison", arrayOps
		case external:
			comparisonName, ops = "ExternalTextComparison", externalOps
		case elem == jsonColumn:
			ops = nullOps
		case elem == gql.Boolean:
			ops = booleanOps
		case elem == gql.String && !numeric(column) && !strings.Contains(column.Type, "time") && column.Type != "date" && column.Type != "uuid":
			comparisonName, ops = my.text.name, my.text.values
		}
		field.ops, field.sortable = ops, field.scalar != jsonColumn && !external
		m.exposed[f] = field
		if my.comparisons[comparisonName] == nil {
			my.comparisons[comparisonName] = comparisonInput(comparisonName, elem, ops, nil)
		}
		filter[name] = inputField(my.comparisons[comparisonName], "过滤 "+m.Table+"."+f+"，显式 null 匹配 SQL NULL。")
		if field.sortable {
			t.order[name] = inputField(my.sortDirection, "按 "+f+" 排序。")
		}
		if my.numberOutput != gql.String && numeric(column) && (typ == gql.ID || typ == gql.String) {
			typ = my.numberOutput
		}
		if column.Required || column.Primary {
			typ = required(typ)
		}
		description := comments[f]
		if description == "" {
			description = m.Table + "." + f + "（" + column.Type + "）。"
		}
		t.output[name] = &gql.Field{Type: typ, Description: description, Resolve: func(p gql.ResolveParams) (any, error) {
			v := sourceValue(p.Source, f)
			if arr.Type != nil {
				return arr.decode(v)
			}
			return v, nil
		}}
	}
	if err := t.jsonInputs(filter); err != nil {
		return err
	}
	if len(t.order) > 0 {
		t.relatedOrder = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "ColumnOrder", Fields: gql.InputObjectConfigFieldMapThunk(t.columnOrders), Description: "每项指定一个可排序列及其方向。"})
	}
	return nil
}

// Related sorts expose only columns, never measures or the relation's own joins.
func (my *tableSchema) columnOrders() gql.InputObjectConfigFieldMap {
	fields := make(gql.InputObjectConfigFieldMap, len(my.physical))
	for name, col := range my.physical {
		if my.model.exposed[col].sortable {
			fields[name] = my.order[name]
		}
	}
	return fields
}

func (my *Schema) addMeasures(t *tableSchema, fields []string, stats catalog.Statistics) error {
	m := t.model
	for _, f := range fields {
		field := m.exposed[f]
		if field.list {
			continue
		}
		suffix := strcase.ToPascal(field.name)
		temporal := temporalColumn(m.columns[f].Type)
		for i := range measureOps {
			op := &measureOps[i]
			metric := measure{measureOp: op, column: f}
			var enabled bool
			switch op.name {
			case "count":
				enabled = true
			case "countDistinct":
				enabled = field.groupable
			case "min", "max":
				enabled = field.summable || field.groupable && temporal
			case "sum", "avg":
				enabled = field.summable
			case "avgDistinct", "sumDistinct":
				enabled = field.summable && field.groupable
			default:
				enabled = stats != nil && field.summable
			}
			if !enabled {
				continue
			}
			name := op.name + suffix
			if t.output[name] != nil {
				return fmt.Errorf("%s.%s collides with an aggregate", m.Table, name)
			}
			expr := op.prefix + f + ")"
			var typ gql.Output = my.numberOutput
			note := ""
			if strings.HasPrefix(op.name, "count") {
				typ = required(typ)
			} else {
				note = " 没有非空输入时返回 null。"
				if strings.HasSuffix(op.name, "Samp") {
					note = " 非空输入少于两个时返回 null。"
				}
				if temporal {
					metric.timeKind, typ = m.columns[f].Type, gql.String
				}
			}
			t.measures[name] = metric
			t.output[name] = &gql.Field{Type: typ, Description: expr + "，忽略 NULL。" + note}
			t.order[name] = inputField(my.sortDirection, "按 "+expr+" 排序。")
		}
	}
	return nil
}

func (my *tableSchema) addSearch(sortDirection *gql.Enum) error {
	m := my.model
	if m.Search.CrossField {
		for _, name := range m.Search.Columns {
			text := slices.ContainsFunc(m.exposed[name].ops, func(op comparison) bool { return op.name == "iContains" })
			kind := quicksearch.Kind(m.columns[name].Type, text, m.exposed[name].scalar == gql.ID)
			if kind == "" {
				return fmt.Errorf("%s: unsupported search column %s", m.Table, name)
			}
			my.searchKinds = append(my.searchKinds, kind)
		}
		my.args["search"] = inputArg(gql.String, "跨字段搜索，文本按不区分大小写的字面子串匹配，编号和数值按类型精确匹配。不接受空文本。")
	} else if m.fullText != nil {
		if my.output["searchRank"] != nil || m.exposed["searchRank"].scalar != nil {
			return fmt.Errorf("%s.searchRank conflicts with full text search", m.Table)
		}
		if m.fullText.Headline != nil {
			for _, column := range m.Search.Columns {
				name := "searchHeadline" + strcase.ToPascal(column)
				if !my.available(name) {
					return fmt.Errorf("%s.%s conflicts with search headline", m.Table, name)
				}
				my.headlines = append(my.headlines, name)
				my.output[name] = &gql.Field{Type: gql.String, Description: "全文检索命中片段，须传入 search。<b> 标记匹配词，内容为未转义文本。"}
			}
		}
		my.output["searchRank"] = &gql.Field{Type: gql.Float, Description: "当前行的全文相关度，须传入 search，不能与分组聚合混用。"}
		my.order["searchRank"] = inputField(sortDirection, "按全文相关度排序，须传入 search。")
		my.args["search"] = inputArg(gql.String, m.fullText.Description+"，不接受空文本。")
	}
	return nil
}

func (my *Schema) readTable(m *model, comments map[string]string) (*tableSchema, error) {
	d := my.engine.dialect
	t := &tableSchema{model: m, numberOutput: my.numberOutput, maxLimit: my.maxLimit, relations: map[string]tableRelation{}}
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
	// Count, distinct counts, numeric aggregates and optional dialect statistics.
	cols, metrics := len(fields), 0
	if m.allows("stats") {
		metrics = cols + len(m.Groups) + 6*len(m.Sums)
		if stats != nil {
			metrics += len(statisticalFunctions) * len(m.Sums)
		}
	}
	t.measures = make(map[string]measure, metrics)
	t.physical = make(map[string]string, cols)
	filter := make(gql.InputObjectConfigFieldMap, cols+3)
	order := make(gql.InputObjectConfigFieldMap, cols*2+metrics)
	output := make(gql.Fields, cols+metrics)
	t.order, t.output = order, output
	group := gql.EnumValueConfigMap{}
	buckets := gql.InputObjectConfigFieldMap{}
	if err := my.addColumns(t, fields, filter, comments); err != nil {
		return nil, err
	}
	if m.allows("count") {
		if output["countRows"] != nil {
			return nil, fmt.Errorf("%s.countRows conflicts with the row count", m.Table)
		}
		t.measures["countRows"] = measure{measureOp: &countRows, column: "*"}
		output["countRows"] = &gql.Field{Type: required(my.numberOutput), Description: "COUNT(*)，统计可见行数。"}
		order["countRows"] = inputField(my.sortDirection, "按分组行数排序。")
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
				choices := my.dates
				if clockColumn(m.columns[f].Type) {
					choices, zoned = my.unit, true
				}
				buckets[t.name(f)] = &gql.InputObjectFieldConfig{Type: choices}
			}
			group[t.name(f)] = &gql.EnumValueConfig{Value: f, Description: "按 " + f + " 分组。"}
		}
		if err := my.addMeasures(t, fields, stats); err != nil {
			return nil, err
		}
	}
	resolve := func(p gql.ResolveParams) (any, error) {
		return sourceValue(p.Source, "\x00"+p.Info.Path.Key.(string)), nil
	}
	if t.expr = t.expressionArgs(my, stats); t.expr != nil {
		if output["aggregate"] != nil {
			return nil, fmt.Errorf("%s.aggregate conflicts with the aggregate field", m.Table)
		}
		output["aggregate"] = &gql.Field{Args: t.expr, Type: gql.Float, Description: "基于可见行计算浮点聚合。裸列必须在聚合函数内。", Resolve: resolve}
		order["aggregate"] = inputField(my.sortDirection, "按选中且仅有的一个 aggregate 结果排序。")
	}
	if err := t.buildFilter(filter, my.text.columns); err != nil {
		return nil, err
	}
	for i, col := range m.Conditional {
		if _, ok := m.Computed[col]; ok && !slices.Contains(m.Conditional[:i], col) {
			continue
		}
		field := output[t.name(col)]
		if field == nil || field.Args != nil || !identifier.MatchString(col) || m.Arrays[col].Type != nil || m.exposed[col].scalar == jsonColumn || m.TextInputs[col].Key != nil {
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
			return sourceValue(p.Source, col), nil
		}
	}
	if err := t.readArguments(my, fields); err != nil {
		return nil, err
	}
	if zoned {
		t.args["timeZone"] = inputArg(gql.String, "日历分组的 IANA 时区，默认 UTC。非 UTC 最多展开 64 个转换边界，超出时在 where 顶层用 UTC gte、lt 缩小范围。")
	}
	t.objectArg(t.args, "bucket", "TimeBucket", buckets, "按日历分组，须选择对应时间列和聚合指标。筛选使用原值。")
	if len(group) > 0 {
		t.args["distinct"] = inputArg(listOf(gql.NewEnum(gql.EnumConfig{Name: m.typeName + "Distinct", Values: group, Description: "允许作为分组键的列。"})), "每个不同的键组合按 orderBy 取第一行，主键用于稳定排序。聚合默认按所选普通列和关联所需的本表键分组，只允许枚举中的列。指定此参数时严格按指定键分组。")
	}
	if err := t.addWindows(); err != nil {
		return nil, err
	}
	t.publishOrder()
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
				typ = r.target.resultList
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
	t.resultList = required(listOf(t.row))
	return t, nil
}

func (my *tableSchema) buildFilter(filter gql.InputObjectConfigFieldMap, columns []comparison) error {
	m := my.model
	my.initOperands(columns)
	for _, key := range filterOperators {
		if filter[key] != nil {
			return fmt.Errorf("%s.%s collides with a filter operator", m.Table, key)
		}
	}
	if m.polygon != nil || m.points != nil {
		if err := m.polygonFields(filter); err != nil {
			return err
		}
	}
	if m.points != nil {
		for key, spec := range pointInputs {
			if filter[key] != nil {
				return fmt.Errorf("%s.%s collides with point filter", m.Table, key)
			}
			filter[key] = spec.input(m.typeName)
		}
	}
	my.where = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Where", Description: "同层条件取交集。布尔组合必须包含有效条件。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		for f, rel := range my.relations {
			if rel.walk != nil {
				filter[f] = inputField(walkFilter(my, rel.walk), "至少有一个可见的祖先或后代满足条件，不含起点。")
				continue
			}
			filter[f] = inputField(rel.target.where, "至少有一条可见关联记录满足这些条件。")
		}
		for name, u := range my.unions {
			branches := make(gql.InputObjectConfigFieldMap, len(u.branches))
			for _, b := range u.branches {
				branches[b.target.model.PublicName] = inputField(b.target.where, "按可见的 "+b.target.model.PublicName+" 记录筛选。")
			}
			filter[name] = inputField(gql.NewInputObject(gql.InputObjectConfig{Name: u.typ.Name() + "Where", Fields: branches, Description: "选择一个目标集合。跨集合匹配用外层 or。"}), "类型匹配且目标可见并满足条件。")
		}
		if len(my.operands) > 0 {
			filter["compare"] = inputField(my.compareInput(), "比较一对列。多个条件请用 and 或 or 组合。")
		}
		children := listOf(my.where)
		filter["and"] = inputField(children, "同时满足所有子条件。")
		filter["or"] = inputField(children, "至少满足一个子条件。")
		filter["not"] = inputField(my.where, "对子条件取反。")
		return filter
	})})
	return nil
}

func (my *tableSchema) readArguments(schema *Schema, columns []string) error {
	m := my.model
	my.args = gql.FieldConfigArgument{
		"where":  inputArg(my.where, "先过滤行，再计算分组和分页。"),
		"limit":  {Type: gql.Int, DefaultValue: schema.defaultLimit, Description: "请求的行或组数，参数范围 0 至 200。"},
		"offset": inputArg(gql.Int, "跳过指定行或分组，最小为 0。"),
	}
	if schema.maxLimit < 200 {
		my.args["limit"].Description += fmt.Sprintf(" 本实例每页最多返回 %d 条，超出时按此上限取数。", schema.maxLimit)
	}
	if m.analytics {
		my.args["limit"].DefaultValue = nil
		my.args["limit"].Description += " 分析模式省略时返回全部可见结果。"
	}
	if m.implicitPartition {
		my.args["unrestricted"] = inputArg(gql.Boolean, "申请豁免自动识别的时间分区条件，须经服务端授权。")
	}
	if key := m.PartitionKey; key != "" {
		bounds := "上下界同时限定"
		if m.analytics {
			bounds = "至少一个范围边界"
		}
		my.args["where"].Description += " 分区列 " + my.name(key) + " 需等值、非空 in 或" + bounds + "，除非授权豁免或已由关联键或策略限定。"
	}
	if err := my.addSearch(schema.sortDirection); err != nil {
		return err
	}
	if len(m.keys) > 0 && m.allows("list") {
		my.listOrder = make(map[string]string, len(columns))
		my.positionColumn = "_gql_position"
		for name := range m.columns {
			if strings.EqualFold(name, my.positionColumn) {
				return fmt.Errorf("%s.%s conflicts with list ordering", m.Table, name)
			}
		}
		for _, f := range columns {
			name := my.name(f)
			if my.order[name] == nil || m.Arrays[f].Type != nil {
				continue
			}
			list := name + "List"
			if my.order[list] != nil {
				return fmt.Errorf("%s.%s conflicts with list ordering", m.Table, list)
			}
			my.listOrder[list] = f
			my.order[list] = inputField(listOf(m.exposed[f].scalar), "按 "+name+" 在 1 至 200 个值中首次出现的位置排序，未列出或为空的排在后面。每次限一列，不筛选。")
		}
	}
	if m.hasSingleID() {
		if m.allows("get") {
			my.args["id"] = inputArg(gql.ID, "按主键返回零或一项，不能为 null 或与筛选、排序、分页混用。")
		}
		if m.allows("list") {
			if my.output["cursor"] != nil {
				return fmt.Errorf("%s.cursor conflicts with pagination", m.Table)
			}
			my.output["cursor"] = &gql.Field{Type: required(gql.ID), Description: "当前排序与授权范围的加密续读位置。用于根列表、关联列表和有分组键的统计，排序字段须可读。分组、时间粒度与时区须保持一致。递归列表续读须保持方向和深度。"}
		}
		my.args["after"] = inputArg(gql.ID, "传入相同密钥、列表字段、排序、条件与授权范围的 cursor。关联列表对每个父行独立应用同一位置。按主键升序时也接受原始主键。不能和 before 或非零 offset 混用。")
		my.args["before"] = inputArg(gql.ID, "取该位置之前最近的 limit 条，保持原排序。传入当前页首行的 cursor，或主键升序时的原始主键。不能和 after、非零 offset 或 follow 混用。")
	}
	if len(m.keys) > 1 && m.allows("get") {
		fields := gql.InputObjectConfigFieldMap{}
		for _, key := range m.keys {
			if typ := m.exposed[key].scalar; typ != nil && typ != jsonColumn && my.name(key) != "" {
				fields[my.name(key)] = inputField(required(typ), "主键列 "+m.Table+"."+key+"。")
			}
		}
		if len(fields) == len(m.keys) {
			id := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "PrimaryKey", Fields: fields})
			my.args["id"] = inputArg(id, "按完整复合主键返回零或一项，不能为 null 或与其他参数混用。")
		}
	}
	return nil
}

// A table may gain its first sort key from a to-one relation during linking.
func (my *tableSchema) publishOrder() {
	if len(my.order) == 0 || my.args["orderBy"] != nil {
		return
	}
	order := gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "OrderBy", Description: "每项选择一个排序字段，多项按列表顺序生效。", Fields: my.order})
	my.args["orderBy"] = inputArg(listOf(order), "每项指定一列或一个聚合指标及方向，可按优先级传入列表。")
}

func (my *tableSchema) occupied(name string) bool {
	return name == "" || name == "cursor" || my.output[name] != nil || my.merges[name] != "" ||
		my.relations[name].target != nil || my.unions[name].typ != nil || my.computed[name] != nil
}

func (my *tableSchema) available(name string) bool {
	m := my.model
	return publicField(name) && !my.occupied(name) && m.References[strings.TrimSuffix(name, "Key")] == "" && m.columns[name].Name == ""
}

var filterOperators = []string{"and", "or", "not", "compare"}

func (my *tableSchema) addRelation(name string, r tableRelation) error {
	name = strcase.ToCamel(name)
	embedded := r.target.embedded != nil && r.target.embedded.column == name
	if my.occupied(name) || my.listOrder[name] != "" || my.model.spatial(name) || slices.Contains(filterOperators, name) || !embedded && my.model.exposed[name].scalar != nil {
		return fmt.Errorf("ambiguous relation %s.%s", my.model.Table, name)
	}
	if len(r.keys) == 1 && (r.array == arrayParent || !r.list && r.keys[0].child == r.target.model.key) && my.model.exposed[r.keys[0].parent].writable {
		f := r.keys[0].parent
		if _, custom := my.model.TextInputs[f]; custom {
			return fmt.Errorf("text input conflicts with relation on %s.%s", my.model.Table, f)
		}
		if r.target == my {
			my.selfKeys = append(my.selfKeys, f)
		} else {
			if my.bindings[f] != "" {
				return fmt.Errorf("ambiguous writable relation on %s.%s", my.model.Table, f)
			}
			ensureMap(&my.bindings)[f] = name
			my.writeKeys = append(my.writeKeys, f)
		}
	}
	if !r.list && r.target.relatedOrder != nil {
		my.order[name] = inputField(r.target.relatedOrder, "按可见关联记录的列排序，不可见关联按空值处理。")
		my.publishOrder()
	}
	if r.list && r.target.args["after"] != nil {
		r.cursorScope = my.model.Table + "." + name
	}
	my.relations[name] = r
	return nil
}

func (my *Schema) linkJSONRows(t *tableSchema) error {
	m := t.model
	for _, col := range sortedKeys(m.JSONRows) {
		def := m.JSONRows[col]
		child, err := def.compile(my, m, col)
		if err != nil {
			return err
		}
		if child.embedded.input != nil {
			t.rowWrites = append(t.rowWrites, child)
		}
		field := m.exposed[col]
		field.name = strcase.ToCamel(col)
		m.exposed[col] = field
		if err = t.addRelation(col, tableRelation{target: child, list: true}); err != nil {
			return err
		}
		for name, j := range def.Joins {
			target := my.tables[j.Table]
			kind := catalog.KeyType(child.model.columns[j.Column].Type)
			if target == nil || target.model.key == "" || !target.model.allows("list") || !identifier.MatchString(name) || kind == "" || kind != catalog.KeyType(target.model.columns[target.model.key].Type) {
				return fmt.Errorf("invalid JSON row relation %s.%s", col, name)
			}
			if err = child.addRelation(name, tableRelation{target: target, keys: []joinKey{{j.Column, target.model.key}}}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (my *Schema) linkTables(unique catalog.KeySets) error {
	tables := my.tables
	for _, t := range tables {
		m := t.model
		if err := my.linkJSONRows(t); err != nil {
			return err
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
			if err := t.addRelation(target.model.PublicName, tableRelation{target: target, list: true, array: arrayParent, keys: []joinKey{{col, key}}}); err != nil {
				return err
			}
			if m.allows("list") {
				if err := target.addRelation(m.PublicName, tableRelation{target: t, list: true, array: arrayChild, keys: []joinKey{{key, col}}}); err != nil {
					return err
				}
			}
		}
		for name, l := range m.links {
			target := tables[l.target.Table]
			if target == nil || !target.model.allows("list") {
				continue
			}
			if err := t.addRelation(name, tableRelation{target: target, keys: l.keys}); err != nil {
				return err
			}
		}
		for name, c := range m.many {
			target := tables[c.target.Table]
			if target == nil || !target.model.allows("list") {
				continue
			}
			if err := t.addRelation(name, tableRelation{target: target, keys: []joinKey{{m.key, c.target.key}}, pivot: c.pivot, from: c.from, to: c.to, list: true}); err != nil {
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
				if err := t.addRelation("walk", tableRelation{target: t, list: true, walk: walkArguments(t), keys: []joinKey{{key, key}, {parent, parent}}}); err != nil {
					return err
				}
			}
			target := tables[l.target.Table]
			if target == nil || !t.model.allows("list") {
				continue
			}
			reverse := t.model.PublicName
			if counts[l.target] > 1 || target.relations[reverse].target != nil || target.model.exposed[reverse].scalar != nil {
				reverse += "_by_" + name
			}
			reverseKeys := mapSlice(l.keys, func(k joinKey) joinKey { return joinKey{k.child, k.parent} })
			if err := target.addRelation(reverse, tableRelation{target: t, keys: reverseKeys, list: true}); err != nil {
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
			switch v.(type) {
			case *ast.IntValue, *ast.FloatValue, *ast.StringValue:
				return number(v.GetValue())
			}
			return nil
		},
	})
}

func (my *tableSchema) name(column string) string { return my.model.exposed[column].name }

func (my *tableSchema) column(name string) string {
	return cmp.Or(my.physical[name], name)
}
func (my *tableSchema) inputRow(row map[string]any) (map[string]any, bool) {
	nested := false
	out := make(map[string]any, len(row))
	for k, v := range row {
		col := cmp.Or(my.merges[k], my.column(k))
		if obj, ok := my.objects[col]; ok {
			keys, _ := v.(map[string]any)
			out[col] = obj.patch(keys)
		} else if r, ok := my.relations[k]; ok {
			if r.target.embedded != nil {
				out[r.target.embedded.column] = v
				continue
			}
			if r.list && r.array != arrayParent {
				// Reverse inserts run after the parent gets its key.
				children, _ := v.([]any)
				nested = nested || len(children) > 0 && my.children[k] != nil
				continue
			}
			out[r.keys[0].parent] = v
		} else {
			out[col] = v
		}
	}
	return out, nested
}
func (my *tableSchema) conditionArg() *gql.ArgumentConfig {
	return inputArg(my.where, "只在当前行满足条件时返回该字段，否则返回 null。不能用于聚合。")
}

func (my *tableSchema) conditional(col string, fields []*ast.Field) bool {
	return slices.Contains(my.model.Conditional, col) && slices.ContainsFunc(fields, func(field *ast.Field) bool { return len(field.Arguments) > 0 })
}
