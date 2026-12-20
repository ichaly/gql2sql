package gql2sql

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// Each leaf is projected by the outer SELECT. Keep aliases from separate
// windows and value functions distinct without rebuilding nested maps per row.
func windowObject(p gql.ResolveParams) (any, error) { return p.Source, nil }
func windowResult(p gql.ResolveParams) (any, error) {
	key := p.Info.Path
	return sourceValue(p.Source, "\x00"+key.Prev.Key.(string)+"."+key.Key.(string)), nil
}
func windowValue(p gql.ResolveParams) (any, error) {
	key := p.Info.Path
	return sourceValue(p.Source, "\x00"+key.Prev.Prev.Key.(string)+"."+key.Prev.Key.(string)+"."+key.Key.(string)), nil
}

var movingRows = gql.FieldConfigArgument{"rows": inputArg(gql.Int, "含当前行的最近行数，省略时从分区起点累计。")}

func (my *tableSchema) addWindows() error {
	m := my.model
	if !m.analytics || !m.allows("list") || len(m.keys) == 0 {
		return nil
	}
	for _, key := range m.keys {
		if !m.exposed[key].sortable {
			return nil
		}
	}
	if !my.available("window") {
		return fmt.Errorf("%s.window conflicts with analytics", m.Table)
	}
	values := gql.Fields{}
	keys := gql.EnumValueConfigMap{}
	orders := gql.InputObjectConfigFieldMap{}
	for col, f := range m.exposed {
		if !f.sortable || m.Arrays[col].Type != nil || strings.Contains(col, ".") {
			continue
		}
		keys[f.name] = &gql.EnumValueConfig{Value: col, Description: "按 " + f.name + " 分区。"}
		orders[f.name] = my.order[f.name]
		values[f.name] = &gql.Field{Type: gql.GetNamed(my.output[f.name].Type).(*gql.Scalar), Description: my.output[f.name].Description, Resolve: windowValue}
	}
	source := gql.NewObject(gql.ObjectConfig{Name: m.typeName + "WindowValues", Fields: values})
	fields := gql.Fields{}
	for fn, spec := range windowFunctions {
		switch spec.kind {
		case windowRank, windowPosition:
			fields[fn] = &gql.Field{Type: my.numberOutput, Description: spec.sql + "，按窗口顺序计算。", Resolve: windowResult}
		case windowNeighbor, windowEdge:
			fields[fn] = &gql.Field{Type: source, Description: spec.sql + "，没有对应行时各列为空。", Resolve: windowObject}
		}
	}
	for name, metric := range my.measures {
		fn := windowFunctions[metric.name]
		if fn.sql == "" || fn.kind != windowAggregate || values[my.name(metric.column)] == nil || metric.timeKind != "" {
			continue
		}
		fields[name] = &gql.Field{Type: my.numberOutput, Args: movingRows, Description: my.output[name].Description, Resolve: windowResult}
	}
	order := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "WindowOrder", Fields: orders})
	key := gql.NewEnum(gql.EnumConfig{Name: m.typeName + "WindowKey", Values: keys})
	my.window = gql.FieldConfigArgument{
		"orderBy":     inputArg(required(listOf(order)), "依次指定排序列，默认空值在后。"),
		"partitionBy": inputArg(listOf(key), "每组独立计算，省略时使用全部可见行。"),
	}
	my.output["window"] = &gql.Field{Type: gql.NewObject(gql.ObjectConfig{Name: m.typeName + "Window", Fields: fields}), Args: my.window, Description: "按可见明细行计算窗口，先于分页。", Resolve: windowObject}
	return nil
}

func (my *rowPlan) selectWindow(info gql.ResolveInfo, fields []*ast.Field) error {
	t := my.tableSchema
	args := nestedArguments(fields[0], info.VariableValues, t.window)
	list, _ := args["orderBy"].([]any)
	if len(list) == 0 {
		return errors.New("window requires orderBy")
	}
	m := t.model
	by, _ := args["partitionBy"].([]any)
	if len(list) > len(m.exposed) || len(by) > len(m.exposed) {
		return errors.New("window has too many keys")
	}
	w := Window{PartitionBy: make([]string, 0, len(by)), OrderBy: make([]WindowOrder, 0, len(list))}
	for _, item := range by {
		key, _ := item.(string)
		w.PartitionBy = append(w.PartitionBy, key)
	}
	for _, item := range list {
		name, v := singleOperand(item)
		dir, _ := v.(string)
		if name == "" || orderDirections[dir].sql == "" {
			return errors.New("each window orderBy entry requires one column and direction")
		}
		w.OrderBy = append(w.OrderBy, WindowOrder{Column: t.physical[name], Descending: strings.HasPrefix(dir, "desc"), NullsFirst: strings.HasSuffix(dir, "NullsFirst")})
	}
	my.reads["window"] = true
	if !w.bindOrder(m, false, func(key string) { my.reads[key] = true }) {
		return errors.New("window contains an empty or duplicate key")
	}
	peers, rows := w.orderSQL(my.expression, m.keys)
	useKeys := false
	info.FieldASTs = fields
	prefix := "\x00" + responseName(fields[0]) + "."
	selected := selection{}.collect(info, nil)
	for _, fn := range sortedKeys(selected) {
		if fn == "__typename" {
			continue
		}
		for _, group := range fieldAliases(selected[fn]) {
			key := prefix + responseName(group[0])
			if windowFunctions[fn].kind != windowRank {
				useKeys = true
			}
			if metric, ok := t.measures[fn]; ok {
				frame := ""
				if a := argument(group[0].Arguments, "rows"); a != nil {
					if arg, _ := inputLiteral(a, gql.Int, info.VariableValues); arg != nil {
						n, ok := arg.(int)
						if !ok || n <= 0 {
							return errors.New("window rows must be positive")
						}
						frame = " ROWS BETWEEN " + strconv.Itoa(n-1) + " PRECEDING AND CURRENT ROW"
					}
				}
				my.reads[metric.column], my.metrics[metric.column] = true, true
				my.add(querySlot{name: key}, renderWindow(metric.name, metric.column, my.expression, rows, frame))
				continue
			}
			switch windowFunctions[fn].kind {
			case windowNeighbor, windowEdge:
				info.FieldASTs = group
				values := selection{}.collect(info, nil)
				for _, name := range sortedKeys(values) {
					if name == "__typename" {
						continue
					}
					source := t.physical[name]
					my.reads[source] = true
					def := m.columns[source]
					my.dateProbe(m, def)
					sql := my.json.JSONScalar(def, renderWindow(fn, source, my.expression, rows, ""))
					for _, v := range fieldAliases(values[name]) {
						my.add(querySlot{name: key + "." + responseName(v[0]), kind: def.Type}, sql)
					}
				}
			case windowRank:
				my.add(querySlot{name: key}, renderWindow(fn, "", my.expression, peers, ""))
			case windowPosition:
				my.add(querySlot{name: key}, renderWindow(fn, "", my.expression, rows, ""))
			}
		}
	}
	if useKeys {
		for _, key := range m.keys {
			my.reads[key] = true
		}
	}
	return nil
}
