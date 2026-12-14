package gql2sql

import (
	"encoding/json"
	"fmt"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Array declares a homogeneous list. Table replaces the key list with a
// relation to that table, using its public name for reads and writes.
type Array struct {
	Type  *gql.Scalar
	Table string
}

func (my *model) initArrays(d catalog.Dialect) error {
	for _, f := range my.Fields {
		var elem *gql.Scalar
		switch my.columns[f].Type {
		case "_text", "_varchar":
			elem = gql.String
		case "_int4":
			elem = gql.Int
		default:
			continue
		}
		if my.Arrays == nil {
			my.Arrays = map[string]Array{}
		}
		if a, ok := my.Arrays[f]; ok && a.Type != elem {
			return fmt.Errorf("%s.%s: conflicting array type", my.Table, f)
		} else if !ok {
			my.Arrays[f] = Array{Type: elem}
		}
	}
	for f, a := range my.Arrays {
		dialect, ok := d.(catalog.Arrays)
		if !ok || !dialect.ArrayStorage(my.columns[f].Type) || my.types[f] != jsonColumn || my.JSONKeys[f] != nil || a.Type != gql.String && a.Type != gql.Int {
			return fmt.Errorf("%s.%s: invalid array configuration", my.Table, f)
		}
	}
	return nil
}

func (my Array) matches(c catalog.Column) bool {
	if my.Type == gql.Int {
		return unionKeyType(c.Type) == "int"
	}
	return my.Type == gql.String && (c.Type == "text" || c.Type == "varchar" || c.Type == "character varying")
}

func (my Array) decode(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	text, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("unexpected array storage %T", v)
	}
	var values []any
	if err := json.Unmarshal([]byte(text), &values); err != nil || values == nil {
		return nil, fmt.Errorf("expected a JSON array")
	}
	for _, item := range values {
		switch x := item.(type) {
		case string:
			if my.Type == gql.String {
				continue
			}
		case float64:
			if my.Type == gql.Int && float64(int32(x)) == x {
				continue
			}
		}
		return nil, fmt.Errorf("expected %s array element", my.Type.Name())
	}
	return values, nil
}

func (my *statement) bindColumn(m *model, f string, v any) string {
	if v == nil || m.Arrays[f].Type == nil {
		return my.bind(v)
	}
	return my.bindArray(v)
}
func (my *statement) bindArray(v any) string {
	if my.dialect.(catalog.Arrays).ArrayStorage("json") {
		v = jsonParameter(v)
	}
	return my.bind(v)
}
