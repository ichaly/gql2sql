package gql2sql

import (
	"encoding/json"
	"fmt"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// Bind JSON as text to preserve the distinction between a JSON string and an
// object across database/sql drivers. Nested SQL projections also use JSON text.
var jsonColumn = gql.NewScalar(gql.ScalarConfig{
	Name: "JSON", Description: "完整的 JSON 值。支持对象、数组、字符串、数字和布尔值。变量应传原生 JSON 值。列过滤支持 isNull。",
	Serialize: func(value any) any {
		data := json.RawMessage(fmt.Sprint(value))
		if !json.Valid(data) {
			return nil
		}
		return data
	},
	ParseValue: jsonParameter,
	ParseLiteral: func(node ast.Value) any {
		value, ok := jsonLiteral(node)
		if !ok {
			return nil
		}
		return jsonParameter(value)
	},
})

func jsonParameter(value any) any {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return string(data)
}

func jsonLiteral(node ast.Value) (any, bool) {
	switch v := node.(type) {
	case *ast.IntValue:
		return json.Number(v.Value), true
	case *ast.FloatValue:
		return json.Number(v.Value), true
	case *ast.StringValue:
		return v.Value, true
	case *ast.BooleanValue:
		return v.Value, true
	case *ast.NullValue:
		return nil, true
	case *ast.ObjectValue:
		fields := make(map[string]any, len(v.Fields))
		for _, f := range v.Fields {
			value, ok := jsonLiteral(f.Value)
			if !ok {
				return nil, false
			}
			fields[f.Name.Value] = value
		}
		return fields, true
	case *ast.ListValue:
		items := make([]any, len(v.Values))
		for i, item := range v.Values {
			value, ok := jsonLiteral(item)
			if !ok {
				return nil, false
			}
			items[i] = value
		}
		return items, true
	}
	return nil, false
}

// JSONScalar returns the shared JSON type for custom GraphQL actions.
// Resolvers receive and return JSON-encoded strings.
func JSONScalar() *gql.Scalar { return jsonColumn }
