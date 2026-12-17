package gql2sql

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/internal/gqlname"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// JSONKey exposes a top-level JSON member as a typed field. Numeric aggregates
// require a separate opt-in. Writes follow the source column's permissions.
type JSONKey struct {
	Type      *gql.Scalar
	Aggregate bool
}

func (my JSONKey) kind() string {
	kind := ""
	switch my.Type {
	case gql.Int:
		kind = "integer"
	case gql.Float:
		kind = "double"
	case gql.Boolean:
		if !my.Aggregate {
			kind = "boolean"
		}
	case gql.String:
		if !my.Aggregate {
			kind = "text"
		}
	}
	return kind
}

type jsonObject struct {
	merge         string
	keys          map[string]string // GraphQL key -> physical JSON key
	input, update *gql.InputObject
}

func (my *tableSchema) jsonFields(d catalog.Dialect) ([]string, error) {
	m := my.model
	if len(m.JSONKeys) == 0 {
		return m.Fields, nil
	}
	if _, ok := d.(catalog.JSONObjects); !ok {
		return nil, errors.New("dialect does not support JSON members")
	}
	fields := slices.Clone(m.Fields)
	my.objects = make(map[string]jsonObject, len(m.JSONKeys))
	m.jsonPaths = make(map[string][]string, len(m.JSONKeys))
	my.merges = map[string]string{}
	for _, col := range slices.Sorted(maps.Keys(m.JSONKeys)) {
		keys := m.JSONKeys[col]
		if m.types[col] != jsonColumn || len(keys) == 0 {
			return nil, fmt.Errorf("invalid JSON column %s.%s", m.Table, col)
		}
		if _, derived := m.Derived[col]; derived {
			return nil, fmt.Errorf("cannot derive from a partial JSON update on %s", col)
		}
		obj := jsonObject{keys: map[string]string{}}
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			def := keys[key]
			name := strcase.ToCamel(key)
			kind := def.kind()
			if !identifier.MatchString(key) || !identifier.MatchString(name) || slices.Contains([]string{"has", "hasAny", "removeKeys", "isNull", "and", "or", "not"}, name) || gqlname.ReservedEnum(name) || obj.keys[name] != "" || kind == "" {
				return nil, fmt.Errorf("invalid JSON key %s.%s", col, key)
			}
			path := col + "." + key
			obj.keys[name] = key
			m.jsonPaths[col] = append(m.jsonPaths[col], path)
			fields = append(fields, path)
			m.columns[path] = catalog.Column{Name: path, Type: kind, Generated: true}
			m.types[path] = def.Type
			if def.Aggregate {
				m.Sums = append(m.Sums, path)
			}
		}
		my.objects[col] = obj
	}
	return fields, nil
}

// Move the normal typed comparisons under their JSON column. There is only
// one public filter spelling, while projection and ordering use the key name.
func (my *tableSchema) jsonInputs(filter gql.InputObjectConfigFieldMap) error {
	m := my.model
	for col, obj := range my.objects {
		prefix := m.typeName + strcase.ToPascal(col)
		members := gql.InputObjectConfigFieldMap{}
		patch := gql.InputObjectConfigFieldMap{}
		names := gql.EnumValueConfigMap{}
		for name, key := range obj.keys {
			path := col + "." + key
			names[name] = &gql.EnumValueConfig{Value: name, Description: "检查 " + path + " 是否存在。"}
			members[name] = filter[name]
			delete(filter, name)
			patch[name] = &gql.InputObjectFieldConfig{Type: m.types[path], Description: "设置 " + path + "，显式 null 写入 JSON null。"}
		}
		keys := gql.NewList(required(gql.NewEnum(gql.EnumConfig{Name: prefix + "Key", Values: names})))
		members["has"] = &gql.InputObjectFieldConfig{Type: keys, Description: "存在全部指定键，含 JSON null。至少指定一个键。"}
		members["hasAny"] = &gql.InputObjectFieldConfig{Type: keys, Description: "存在任一指定键，含 JSON null。至少指定一个键。"}
		filter[my.names[col]].Type = comparisonInput(prefix+"Comparison", jsonColumn, my.comparisons[col], members)
		if slices.Contains(m.Writable, col) {
			merge := "merge" + strcase.ToPascal(col)
			if my.physical[merge] != "" || my.relations[merge].target != nil {
				return fmt.Errorf("conflicting merge field %s", merge)
			}
			obj.merge = merge
			my.merges[merge] = col
			obj.input = gql.NewInputObject(gql.InputObjectConfig{Name: prefix + "Input", Fields: patch})
			update := maps.Clone(patch)
			update["removeKeys"] = &gql.InputObjectFieldConfig{Type: keys, Description: "删除指定成员。不可同时设置同名成员。"}
			obj.update = gql.NewInputObject(gql.InputObjectConfig{Name: prefix + "Patch", Fields: update})
			my.objects[col] = obj
		}
	}
	return nil
}

func (my *tableSchema) value(d catalog.Dialect, alias, f string) string {
	sep := ""
	if alias != "" {
		sep = "."
	}
	if len(my.objects) > 0 {
		if col, key, ok := strings.Cut(f, "."); ok {
			return d.(catalog.JSONObjects).JSONMember(alias+sep+d.Quote(col), key, my.model.columns[f].Type)
		}
	}
	return catalog.ValueSQL(d, my.model.columns[f], alias+sep+d.Quote(f))
}

func (my *tableCompiler) memberPredicate(t *tableSchema, alias, field string, used map[string]bool) func(string, any, int) (string, error) {
	obj, ok := t.objects[field]
	if !ok {
		return nil
	}
	return func(name string, v any, depth int) (string, error) {
		if name == "has" || name == "hasAny" {
			values, _ := v.([]any)
			if len(values) == 0 {
				return "", errors.New("expected at least one JSON key")
			}
			join := " AND "
			if name == "hasAny" {
				join = " OR "
			}
			column := alias + "." + my.dialect.Quote(field)
			seen := make(map[string]bool, min(len(values), len(obj.keys)))
			var terms []string
			for _, value := range values {
				selected, _ := value.(string)
				key := obj.keys[selected]
				if key == "" {
					return "", errors.New("invalid JSON key")
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				used[field+"."+key] = true
				terms = append(terms, my.dialect.(catalog.JSONObjects).JSONHas(column, key))
			}
			return "(" + strings.Join(terms, join) + ")", nil
		}
		key := obj.keys[name]
		ops, ok := v.(map[string]any)
		if v == nil {
			ops, ok = map[string]any{"isNull": true}, true
		}
		if !ok || key == "" {
			return "", errors.New("invalid JSON member filter")
		}
		path := field + "." + key
		used[path] = true
		return my.columnPredicate(t.value(my.dialect, alias, path), t.comparisons[path], ops, depth, nil)
	}
}

// JSON patches are distinct from ordinary JSON scalar parameters.
type jsonPatch map[string]any
type removeJSONKey struct{}

func (my jsonObject) patch(input map[string]any) jsonPatch {
	patch := make(jsonPatch, len(input))
	for name, value := range input {
		if name != "removeKeys" {
			patch[my.keys[name]] = value
		}
	}
	if raw, ok := input["removeKeys"]; ok {
		names, _ := raw.([]any)
		if len(names) == 0 {
			return nil
		}
		for _, v := range names {
			name, _ := v.(string)
			k := my.keys[name]
			if _, set := input[name]; set || k == "" {
				return nil
			}
			patch[k] = removeJSONKey{}
		}
	}
	return patch
}

func (my *statement) assignment(m *model, col string, value any) string {
	patch, ok := value.(jsonPatch)
	if !ok {
		return my.bindColumn(m, col, value)
	}
	keys := slices.Sorted(maps.Keys(patch))
	values := make([]string, 0, len(keys))
	var remove []string
	for _, k := range keys {
		if _, drop := patch[k].(removeJSONKey); drop {
			remove = append(remove, k)
			continue
		}
		keys[len(values)] = k
		values = append(values, my.bind(jsonParameter(patch[k])))
	}
	d := my.dialect.(catalog.JSONObjects)
	expr := my.dialect.Quote(col)
	if len(remove) > 0 {
		expr = d.JSONRemove(m.columns[col], expr, remove)
	}
	if len(values) > 0 {
		expr = d.JSONMerge(m.columns[col], expr, keys[:len(values)], values)
	}
	return expr
}

func (my *model) inputNames(names []string, rows ...map[string]any) []string {
	if len(my.jsonPaths) == 0 && len(my.jsonRowInputs) == 0 {
		return names
	}
	names = slices.Clone(names)
	// Full replacement can erase omitted members too, including on null or [].
	for _, col := range names {
		names = append(names, my.jsonRowInputs[col]...)
	}
	for _, row := range rows {
		for col, v := range row {
			if obj, ok := v.(jsonPatch); ok {
				for key := range obj {
					names = append(names, col+"."+key)
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
