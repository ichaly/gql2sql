package gql2sql

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// JSONKey exposes a top-level JSON member as a typed field. Numeric aggregates
// require a separate opt-in. Writes follow the source column's permissions.
type JSONKey struct {
	Type      *gql.Scalar
	Aggregate bool
}

type jsonObject struct {
	merge string
	keys  map[string]string // GraphQL key -> physical JSON key
	input *gql.InputObject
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
			if !identifier.MatchString(key) || !identifier.MatchString(name) || slices.Contains([]string{"has", "isNull", "and", "or", "not", "true", "false", "null"}, name) || obj.keys[name] != "" || (def.Type != gql.Int && def.Type != gql.String) || def.Aggregate && def.Type != gql.Int {
				return nil, fmt.Errorf("invalid JSON key %s.%s", col, key)
			}
			path := col + "." + key
			obj.keys[name] = key
			m.jsonPaths[col] = append(m.jsonPaths[col], path)
			fields = append(fields, path)
			kind := "text"
			if def.Type == gql.Int {
				kind = "integer"
			}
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
			names[name] = &gql.EnumValueConfig{Value: name}
			members[name] = filter[name]
			delete(filter, name)
			patch[name] = &gql.InputObjectFieldConfig{Type: m.types[path], Description: "设置 " + path + "，显式 null 写入 JSON null。"}
		}
		members["has"] = &gql.InputObjectFieldConfig{Type: gql.NewEnum(gql.EnumConfig{Name: prefix + "Key", Values: names}), Description: "存在此键即匹配，含 JSON null。"}
		filter[my.names[col]].Type = comparisonInput(prefix+"Comparison", jsonColumn, my.comparisons[col], members)
		if slices.Contains(m.Writable, col) {
			merge := "merge" + strcase.ToPascal(col)
			if my.physical[merge] != "" || my.relations[merge].target != nil {
				return fmt.Errorf("conflicting merge field %s", merge)
			}
			obj.merge = merge
			my.merges[merge] = col
			obj.input = gql.NewInputObject(gql.InputObjectConfig{Name: prefix + "Input", Fields: patch})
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
			return d.(catalog.JSONObjects).JSONMember(alias+sep+d.Quote(col), key, my.model.types[f] == gql.Int)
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
		if name == "has" {
			selected, _ := v.(string)
			key := obj.keys[selected]
			if key == "" {
				return "", errors.New("invalid JSON key")
			}
			used[field+"."+key] = true
			return my.dialect.(catalog.JSONObjects).JSONHas(alias+"."+my.dialect.Quote(field), key), nil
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

func (my *statement) assignment(m *model, col string, value any) string {
	patch, ok := value.(jsonPatch)
	if !ok {
		return my.bindColumn(m, col, value)
	}
	keys := slices.Sorted(maps.Keys(patch))
	values := make([]string, len(keys))
	for i, k := range keys {
		values[i] = my.bind(jsonParameter(patch[k]))
	}
	return my.dialect.(catalog.JSONObjects).JSONMerge(m.columns[col], my.dialect.Quote(col), keys, values)
}

func (my *model) inputNames(names []string, rows ...map[string]any) []string {
	if len(my.jsonPaths) == 0 {
		return names
	}
	names = slices.Clone(names)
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
