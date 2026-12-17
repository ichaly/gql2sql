package gql2sql

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// A PostgreSQL bigint may exceed both GraphQL Int and the exact range of JS numbers.
var bigInt = gql.NewScalar(gql.ScalarConfig{
	Name: "BigInt", Description: "有符号 64 位整数。输入支持整数和十进制字符串，输出为十进制字符串。",
	Serialize:  func(v any) any { return fmt.Sprint(v) },
	ParseValue: parseBigInt,
	ParseLiteral: func(v ast.Value) any {
		switch n := v.(type) {
		case *ast.IntValue:
			return parseBigInt(n.Value)
		case *ast.StringValue:
			return parseBigInt(n.Value)
		}
		return nil
	},
})

func parseBigInt(v any) any {
	if f, ok := v.(float64); ok {
		if f > 1<<53-1 || f < -(1<<53-1) || f != float64(int64(f)) {
			return nil
		}
		return int64(f)
	}
	n, err := strconv.ParseInt(fmt.Sprint(v), 10, 64)
	if err != nil {
		return nil
	}
	return n
}

// Array declares a homogeneous list. Table replaces the key list with a
// relation to that table. Both sides expose lists, only the owning column
// accepts key replacements. Native PostgreSQL arrays infer Type.
type Array struct {
	Type   *gql.Scalar
	Table  string
	Column string // Optional non-null unique target column, defaults to the primary key.
}

// A declared list stored in text has the same public type as a JSON list.
// Keep the physical column type intact for dialect-specific SQL.
func (my *Resource) fieldKind(c catalog.Column) string {
	if _, rows := my.JSONRows[c.Name]; (rows || my.Arrays[c.Name].Type != nil) && unionKeyType(c.Type) == "text" {
		return "json"
	}
	return c.Type
}

func (my *model) initArrays(d catalog.Dialect) error {
	for _, f := range my.Fields {
		var elem *gql.Scalar
		switch my.columns[f].Type {
		case "_text", "_varchar":
			elem = gql.String
		case "_int8":
			elem = bigInt
		case "_int4":
			elem = gql.Int
		default:
			continue
		}
		if my.Arrays == nil {
			my.Arrays = map[string]Array{}
		}
		a := my.Arrays[f]
		if a.Type != nil && a.Type != elem {
			return fmt.Errorf("%s.%s: conflicting array type", my.Table, f)
		}
		a.Type = elem
		my.Arrays[f] = a
	}
	dialect, ok := d.(catalog.Arrays)
	for f, a := range my.Arrays {
		storage := ok && my.types[f] == jsonColumn && dialect.ArrayStorage(my.fieldKind(my.columns[f]))
		supported := a.Type == gql.String || a.Type == gql.Int || a.Type == bigInt
		if a.Column != "" && a.Table == "" || !supported || !storage || my.JSONKeys[f] != nil {
			return fmt.Errorf("%s.%s: invalid array configuration", my.Table, f)
		}
	}
	return nil
}

func (my Array) matches(target *model, key string, unique []catalog.UniqueKey) bool {
	c := target.columns[key]
	if key != target.key {
		if target.types[key] == nil || target.types[key] == jsonColumn || !c.Required {
			return false
		}
		if !slices.ContainsFunc(unique, func(k catalog.UniqueKey) bool { return len(k.Columns) == 1 && k.Columns[0] == key }) {
			return false
		}
	}
	if my.Type == gql.Int || my.Type == bigInt {
		return unionKeyType(c.Type) == "int"
	}
	return my.Type == gql.String && unionKeyType(c.Type) == "text"
}

func (my Array) decode(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	text, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("unexpected array storage %T", v)
	}
	if my.Type == bigInt {
		var nums []json.Number
		if err := json.Unmarshal([]byte(text), &nums); err != nil || nums == nil {
			return nil, fmt.Errorf("expected a bigint array")
		}
		for _, n := range nums {
			if n == "" {
				return nil, fmt.Errorf("expected BigInt array element")
			}
		}
		return nums, nil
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
