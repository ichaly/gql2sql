package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// JSONRows exposes a JSON array of objects as a nested list. Explicitly
// including the column in Writable enables full-array replacement.
// Fields are physical keys. Joins reference registered single-column keys.
type JSONRows struct {
	Fields map[string]JSONKey
	Joins  map[string]Join
}

func (my *model) listColumn(name string) bool {
	_, rows := my.JSONRows[name]
	return rows || my.Arrays[name].Table != ""
}

type embeddedSource struct {
	input              *gql.List
	column, projection string
	text               bool
}

func (my JSONRows) compile(d catalog.Dialect, parent *model, column string, build func(*model, map[string]string) (*tableSchema, error)) (*tableSchema, error) {
	dialect, ok := d.(catalog.JSONRows)
	if !ok || len(my.Fields) == 0 || parent.types[column] != jsonColumn || parent.JSONKeys[column] != nil || parent.Arrays[column].Type != nil {
		return nil, fmt.Errorf("invalid JSON rows %s.%s", parent.Table, column)
	}
	name := parent.typeName + strcase.ToPascal(column)
	m := &model{
		Resource: Resource{Name: name, PublicName: strcase.ToCamel(name), Table: parent.Table + "." + column, Operations: []string{"list", "count", "stats"}},
		typeName: name, columns: map[string]catalog.Column{}, types: map[string]*gql.Scalar{},
		// Preserve source order when explicit sort keys tie. Positions are not stable IDs.
		keys: []string{"_position"},
	}
	projection := []string{"_position"}
	for _, key := range slices.Sorted(maps.Keys(my.Fields)) {
		def := my.Fields[key]
		kind := def.kind()
		if kind == "" || !identifier.MatchString(key) {
			return nil, fmt.Errorf("invalid JSON row member %s.%s", column, key)
		}
		m.columns[key] = catalog.Column{Name: key, Type: kind, Generated: true}
		m.types[key] = def.Type
		m.Fields = append(m.Fields, key)
		if def.Aggregate {
			m.Sums = append(m.Sums, key)
		}
		projection = append(projection, dialect.JSONMember("_item", key, kind)+" AS "+d.Quote(key))
	}
	m.Groups = m.Fields
	child, err := build(m, nil)
	if err != nil {
		return nil, err
	}
	child.embedded = &embeddedSource{column: column, projection: strings.Join(projection, ","), text: unionKeyType(parent.columns[column].Type) == "text"}
	if slices.Contains(parent.Writable, column) {
		if parent.jsonRowInputs == nil {
			parent.jsonRowInputs = make(map[string][]string)
		}
		paths := make([]string, 0, len(m.Fields))
		fields := gql.InputObjectConfigFieldMap{}
		for _, key := range m.Fields {
			paths = append(paths, column+"."+key)
			fields[child.names[key]] = &gql.InputObjectFieldConfig{Type: my.Fields[key].Type, Description: "写入 JSON 成员 " + key + "。"}
		}
		parent.jsonRowInputs[column] = paths
		item := gql.NewInputObject(gql.InputObjectConfig{Name: name + "Input", Fields: fields, Description: "数组元素，整列替换时按输入顺序保存。"})
		child.embedded.input = gql.NewList(required(item))
	}
	return child, nil
}

func (my *tableSchema) source(d catalog.Dialect, parent string) string {
	if s := my.embedded; s != nil {
		from, object := d.(catalog.JSONRows).JSONRows(parent+"."+d.Quote(s.column), s.text)
		return "(SELECT " + s.projection + " FROM " + from + " WHERE " + object + ")"
	}
	return catalog.TableSQL(d, my.model.Table)
}

// A whole-array replacement must never discard rows or members hidden by a
// nested list policy. The parent mutation has already authorized the column.
func (my *tableSchema) bindJSONRows(ctx context.Context, e *Engine, r Runner, rows []map[string]any, locate rowLocator) error {
	col := my.embedded.column
	var checked bool
	var targets map[*tableSchema]map[string]bool
	for index, row := range rows {
		value, present := row[col]
		if !present {
			continue
		}
		if !checked {
			fields := slices.Clone(my.model.Fields)
			grant, err := e.authorize(ctx, my.model, Access{Action: "list", Fields: fields, Reads: fields})
			if err != nil {
				return err
			}
			if len(grant.Match) > 0 {
				return errors.New("cannot replace a filtered JSON list")
			}
			checked = true
		}
		if value == nil {
			continue
		}
		items, ok := value.([]any)
		if !ok || len(items) > 200 {
			return locate.field(index, col, errors.New("expected at most 200 JSON rows"))
		}
		objects := make([]map[string]any, len(items))
		for i, item := range items {
			input, ok := item.(map[string]any)
			if !ok {
				return locate.field(index, col, errors.New("expected a JSON row"))
			}
			obj := my.inputRow(input)
			objects[i] = obj
			for _, rel := range my.relations {
				id := obj[rel.keys[0].parent]
				if id == nil {
					continue
				}
				if targets == nil {
					targets = make(map[*tableSchema]map[string]bool)
				}
				if targets[rel.target] == nil {
					targets[rel.target] = make(map[string]bool)
				}
				targets[rel.target][fmt.Sprint(id)] = true
			}
		}
		row[col] = jsonParameter(objects)
		if row[col] == nil {
			return locate.field(index, col, errors.New("invalid JSON rows"))
		}
	}
	for _, target := range slices.SortedFunc(maps.Keys(targets), func(a, b *tableSchema) int { return strings.Compare(a.model.Table, b.model.Table) }) {
		ids := targets[target]
		g, err := e.targetGrant(ctx, target.model, target.model.key, nil)
		if err != nil {
			return err
		}
		if err = target.checkTargets(e, ctx, r, g, target.model.key, ids, statement{}); err != nil {
			return err
		}
	}
	return nil
}
