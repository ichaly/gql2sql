package gql2sql

import (
	"errors"

	gql "github.com/gql-go/graphql"
)

var boundsFields = [...]string{"west", "south", "east", "north"}

func boundsInput(name string) *gql.InputObjectFieldConfig {
	fields := gql.InputObjectConfigFieldMap{}
	for _, key := range boundsFields {
		fields[key] = &gql.InputObjectFieldConfig{Type: required(gql.Float)}
	}
	return &gql.InputObjectFieldConfig{Type: gql.NewInputObject(gql.InputObjectConfig{Name: name + "Bounds", Fields: fields}), Description: "严格位于 WGS84 矩形内，不含边界。经度 -180 至 180，纬度 -90 至 90，西小于东，南小于北。"}
}

func (my *tableCompiler) inside(t *tableSchema, alias string, value any) (string, error) {
	obj, _ := value.(map[string]any)
	var bounds [4]float64
	for i, key := range boundsFields {
		n, ok := obj[key].(float64)
		limit := 180.0
		if i%2 != 0 {
			limit = 90
		}
		if !ok || !(n >= -limit && n <= limit) {
			return "", errors.New("invalid coordinate: " + key)
		}
		bounds[i] = n
	}
	if bounds[0] >= bounds[2] || bounds[1] >= bounds[3] {
		return "", errors.New("inside requires west < east and south < north")
	}
	params := make([]string, len(bounds))
	for i, v := range bounds {
		params[i] = my.bind(v)
	}
	return t.model.inside(t.value(my.dialect, alias, t.model.Point), params), nil
}
