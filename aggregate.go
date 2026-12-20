package gql2sql

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

var arithmetic = map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/", "mod": "%"}

// Only this schema's enum can supply an SQL cast target.
type castType struct {
	SQL     string
	Numeric bool
}

func (my *Schema) castTypes() *gql.Enum {
	if my.casts == nil {
		d, ok := my.engine.dialect.(catalog.ScalarCasts)
		if !ok {
			return nil
		}
		values := gql.EnumValueConfigMap{}
		enum, types := d.ScalarCasts()
		for name, typ := range types {
			target := castType{SQL: typ}
			switch name {
			case "integer", "smallint", "bigint", "decimal", "real", "double":
				target.Numeric = true
			}
			values[name] = &gql.EnumValueConfig{Value: target, Description: "转换为 " + typ + "。"}
		}
		my.casts = gql.NewEnum(gql.EnumConfig{Name: enum, Values: values})
	}
	return my.casts
}

// Number operands use the same allowlist as the ordinary sum fields.
func (my *tableSchema) expressionArgs(schema *Schema, stats catalog.Statistics) gql.FieldConfigArgument {
	m := my.model
	if !m.allows("stats") {
		return nil
	}
	base := gql.InputObjectConfigFieldMap{}
	register := func(key, suffix, desc string, columns []string) {
		values := gql.EnumValueConfigMap{}
		for _, col := range columns {
			if name := my.name(col); name != "" && (key == "column" || !numeric(m.columns[col])) {
				values[name] = &gql.EnumValueConfig{Value: col, Description: "取 " + name + " 的列值。"}
			}
		}
		if len(values) > 0 {
			base[key] = inputField(gql.NewEnum(gql.EnumConfig{Name: m.typeName + suffix, Values: values}), desc)
		}
	}
	register("column", "NumberColumn", "允许参与计算的数值列。", m.Sums)
	register("attribute", "AttributeColumn", "非数值分组列，仅用于计数或显式转换。", m.Groups)
	if len(base) == 0 {
		return nil
	}
	// Resolve edges lazily so self references never expand the schema.
	reference := sync.OnceValue(func() gql.InputObjectConfigFieldMap {
		fields := base
		related := gql.InputObjectConfigFieldMap{}
		for name, rel := range my.relations {
			if !rel.list && rel.target.numbers != nil {
				related[name] = inputField(rel.target.numbers, "取 "+name+" 的可见列。")
			}
		}
		if len(related) > 0 {
			fields["related"] = &gql.InputObjectFieldConfig{Description: "选择一个单值关联，最多三级。目标不可见时数值为 null。", Type: gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "RelatedNumber", Fields: related})}
		}
		return fields
	})
	my.numbers = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "NumberRef", Fields: gql.InputObjectConfigFieldMapThunk(reference), Description: "选择 column、attribute 或沿 related 继续取值。"})
	casts := schema.castTypes()
	var expr *gql.InputObject
	expr = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Expression", Description: "每层选择一项。聚合函数内使用列和数值，聚合结果间可继续运算。列表按顺序计算，除数为零返回 null。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		fields := maps.Clone(reference())
		fields["value"] = inputField(gql.Float, "绑定的数值常量。")
		fields["boolean"] = inputField(gql.Boolean, "绑定布尔常量，用于计数、条件分支或显式转换。")
		if casts != nil {
			fields["text"] = inputField(gql.String, "绑定文本常量，用于计数、条件分支或显式转换。")
			fields["cast"] = &gql.InputObjectFieldConfig{Description: "显式转换，非数值结果须计数或再转成数值。", Type: gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Cast", Fields: gql.InputObjectConfigFieldMap{
				"as":   {Type: required(casts), Description: "当前数据库支持的转换目标。"},
				"expr": {Type: required(expr), Description: "待转换的表达式。"},
			}})}
		}
		for _, fn := range []string{"sum", "avg", "min", "max", "count"} {
			fields[fn] = inputField(expr, strings.ToUpper(fn)+" 聚合，忽略空值，不允许嵌套聚合。")
		}
		if stats != nil {
			for key, fn := range statisticalFunctions {
				fields[key] = inputField(expr, fn+" 聚合，忽略空值，不允许嵌套聚合。")
			}
		}
		arm := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "CaseArm", Fields: gql.InputObjectConfigFieldMap{
			"when": {Type: required(my.where), Description: "当前行须满足的筛选条件。"},
			"then": {Type: required(expr), Description: "命中时的表达式。"},
		}})
		fields["case"] = &gql.InputObjectFieldConfig{Description: "在聚合函数内按顺序取首个匹配分支，未匹配且省略 else 时返回 null。", Type: gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Case", Fields: gql.InputObjectConfigFieldMap{
			"arms": {Type: required(listOf(arm)), Description: "至少一个条件分支。"},
			"else": {Type: expr, Description: "所有条件均未命中时的表达式。"},
		}})}
		list := listOf(expr)
		fields["neg"] = inputField(expr, "对数值取负。")
		fields["coalesce"] = inputField(list, "依次取首个非空值，至少一项。")
		fields["nullIf"] = inputField(list, "两项相等时返回 null，否则取第一项。")
		for op, symbol := range arithmetic {
			fields[op] = inputField(list, "至少两项，按顺序计算 a "+symbol+" b "+symbol+" …。")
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

var errInvalidAggregate = errors.New("invalid aggregate expression")

// One budget covers the entire expression, including joins and case arms.
type expressionCompiler struct {
	*rowPlan
	budget    int
	hasColumn bool
}

func (my *rowPlan) aggregate(ctx context.Context, v any) (string, error) {
	c := expressionCompiler{rowPlan: my, budget: 64}
	var sql strings.Builder
	if err := c.compile(ctx, &sql, v, 1, false, false); err != nil {
		return "", err
	}
	if !c.hasColumn {
		return "", errors.New("aggregate requires a measure or attribute")
	}
	return sql.String(), nil
}

func (my *expressionCompiler) compile(ctx context.Context, sql *strings.Builder, input any, depth int, inside, allowScalar bool) error {
	op, arg := singleOperand(input)
	my.budget--
	if depth > 12 || my.budget < 0 || arg == nil {
		return errInvalidAggregate
	}
	switch op {
	case "neg", "cast", "sum", "avg", "min", "max", "count":
		start, end := "(-", ")"
		switch op {
		case "neg":
			allowScalar = false
		case "cast":
			cast, _ := arg.(map[string]any)
			typ, ok := cast["as"].(castType)
			if !ok || !allowScalar && !typ.Numeric {
				return errInvalidAggregate
			}
			arg, start, end, allowScalar = cast["expr"], "CAST(", " AS "+typ.SQL+")", true
			if typ.Numeric {
				start, end = "CAST("+start, end+" AS FLOAT(53))"
			}
		default:
			if inside {
				return errInvalidAggregate
			}
			inside = true
			allowScalar = op == "count" || allowScalar && (op == "min" || op == "max")
			start = strings.ToUpper(op) + "("
			if op == "count" {
				start, end = "CAST(COUNT(", ") AS FLOAT(53))"
			}
		}
		sql.WriteString(start)
		if err := my.compile(ctx, sql, arg, depth+1, inside, allowScalar); err != nil {
			return err
		}
		sql.WriteString(end)
	case "case":
		choice, _ := arg.(map[string]any)
		arms, _ := choice["arms"].([]any)
		if !inside || len(arms) == 0 || len(arms) > my.budget/2 {
			return errInvalidAggregate
		}
		my.hasColumn = true
		sql.WriteString("CASE")
		for _, item := range arms {
			my.budget--
			arm, _ := item.(map[string]any)
			when, _ := arm["when"].(map[string]any)
			term, err := my.predicate(ctx, my.tableSchema, my.alias, when, my.filters, 0, my.grants)
			if err != nil {
				return err
			}
			sql.WriteString(" WHEN ")
			sql.WriteString(term)
			sql.WriteString(" THEN ")
			if err := my.compile(ctx, sql, arm["then"], depth+1, true, allowScalar); err != nil {
				return err
			}
		}
		if fallback := choice["else"]; fallback != nil {
			sql.WriteString(" ELSE ")
			if err := my.compile(ctx, sql, fallback, depth+1, true, allowScalar); err != nil {
				return err
			}
		}
		sql.WriteString(" END")
	case "value":
		sql.WriteString("CAST(")
		sql.WriteString(my.bind(arg))
		sql.WriteString(" AS FLOAT(53))")
	case "boolean":
		if !allowScalar {
			return errInvalidAggregate
		}
		sql.WriteString("(" + my.bind(arg) + " IS TRUE)")
	case "text":
		casts, ok := my.dialect.(catalog.ScalarCasts)
		if !allowScalar || !ok {
			return errInvalidAggregate
		}
		sql.WriteString(casts.TextParameter(my.bind(arg)))
	case "column", "attribute", "related":
		if !inside {
			return errInvalidAggregate
		}
		my.hasColumn = true
		return my.column(sql, op, arg, depth, allowScalar)
	default:
		if fn := statisticalFunctions[op]; fn != "" {
			stats, ok := my.dialect.(catalog.Statistics)
			if inside || !ok {
				return errInvalidAggregate
			}
			start := len(my.tableCompiler.args)
			var operand strings.Builder
			if err := my.compile(ctx, &operand, arg, depth+1, true, false); err != nil {
				return err
			}
			expression, copies := stats.Statistic(fn, operand.String())
			// SQLite uses the operand for both the moment and COUNT. Repeat
			// only this operand's bindings, without recompiling its joins.
			params := my.tableCompiler.args[start:]
			for i := 1; i < copies; i++ {
				my.tableCompiler.args = append(my.tableCompiler.args, params...)
			}
			sql.WriteString(expression)
			break
		}
		return my.list(ctx, sql, op, arg, depth, inside, allowScalar)
	}
	return nil
}

func (my *expressionCompiler) column(sql *strings.Builder, op string, arg any, depth int, allowScalar bool) error {
	src, ref := my.tableSchema, my.alias
	var parent *columnJoin
	path := ""
	for hops := 0; op == "related"; hops++ {
		name, val := singleOperand(arg)
		my.budget--
		rel := src.relations[name]
		if hops >= 3 || my.budget < 0 || depth+hops+1 > 12 || rel.target == nil || rel.list || rel.target.numbers == nil {
			return errInvalidAggregate
		}
		if parent == nil {
			path = name
			my.metrics[name] = true
		} else {
			path += "." + name
			parent.measures = append(parent.measures, name)
		}
		for _, key := range rel.keys {
			my.useColumn(parent, key.parent)
		}
		parent = my.link(path)
		src, ref = rel.target, parent.alias
		op, arg = singleOperand(val)
	}
	col, _ := arg.(string)
	field := src.model.exposed[col]
	if col == "" || field.name == "" {
		return errInvalidAggregate
	}
	value := src.value(my.dialect, ref, col)
	switch {
	case op == "column" && field.summable:
		sql.WriteString("CAST(")
		sql.WriteString(value)
		sql.WriteString(" AS FLOAT(53))")
	case op == "attribute" && allowScalar && field.groupable && !numeric(src.model.columns[col]):
		sql.WriteString(value)
	default:
		return errInvalidAggregate
	}
	my.useColumn(parent, col)
	return nil
}

func (my *expressionCompiler) useColumn(parent *columnJoin, col string) {
	if parent == nil {
		my.metrics[col] = true
		return
	}
	parent.Reads = append(parent.Reads, col)
	parent.measures = append(parent.measures, col)
}

func (my *expressionCompiler) list(ctx context.Context, sql *strings.Builder, op string, arg any, depth int, inside, allowScalar bool) error {
	args, _ := arg.([]any)
	if len(args) == 0 || len(args) > my.budget {
		return errInvalidAggregate
	}
	sep := arithmetic[op]
	switch op {
	case "coalesce":
		if len(args) == 1 {
			return my.compile(ctx, sql, args[0], depth+1, inside, allowScalar)
		}
		sql.WriteString("COALESCE")
		sep = ","
	case "nullIf":
		if len(args) != 2 {
			return errInvalidAggregate
		}
		sql.WriteString("NULLIF")
		sep = ","
	default:
		allowScalar = false
		if len(args) < 2 || sep == "" {
			return errInvalidAggregate
		}
	}
	sql.WriteByte('(')
	for i, child := range args {
		if i != 0 {
			sql.WriteString(sep)
		}
		// Modulo uses a decimal operand even on the left. Only divisors need a zero guard.
		var start, end string
		switch {
		case op == "mod" && i > 0:
			start, end = "NULLIF(CAST(", " AS DECIMAL(65,25)),0)"
		case op == "mod":
			start, end = "CAST(", " AS DECIMAL(65,25))"
		case op == "div" && i > 0:
			start, end = "NULLIF(", ",0)"
		}
		sql.WriteString(start)
		if err := my.compile(ctx, sql, child, depth+1, inside, allowScalar); err != nil {
			return err
		}
		sql.WriteString(end)
	}
	sql.WriteByte(')')
	return nil
}
