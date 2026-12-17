package gql2sql

import (
	"errors"
	"math"

	gql "github.com/gql-go/graphql"
)

type pointInput struct {
	suffix, description string
	fields              []string
}

var pointInputs = map[string]pointInput{
	"inside": {"Bounds", "严格位于 WGS84 矩形内，不含边界。西小于东，南小于北。", []string{"west", "south", "east", "north"}},
	"near":   {"Radius", "与 WGS84 中心点的椭球距离不超过 meters 米，含边界。", []string{"longitude", "latitude", "meters"}},
}

func (my pointInput) input(name string) *gql.InputObjectFieldConfig {
	fields := gql.InputObjectConfigFieldMap{}
	for _, key := range my.fields {
		fields[key] = &gql.InputObjectFieldConfig{Type: required(gql.Float)}
	}
	return &gql.InputObjectFieldConfig{Type: gql.NewInputObject(gql.InputObjectConfig{Name: name + my.suffix, Fields: fields}), Description: my.description + "经度 -180 至 180，纬度 -90 至 90。"}
}

func (my *tableCompiler) pointFilter(t *tableSchema, alias, field string, value any) (string, error) {
	obj, _ := value.(map[string]any)
	var coord [4]float64
	keys := pointInputs[field].fields
	for i, key := range keys {
		n, ok := obj[key].(float64)
		limit := 180.0
		if i%2 != 0 {
			limit = 90
		}
		if key == "meters" {
			if !ok || !(n >= 0 && n <= math.MaxFloat64) {
				return "", errors.New("near requires a nonnegative distance")
			}
		} else if !ok || !(n >= -limit && n <= limit) {
			return "", errors.New("invalid coordinate: " + key)
		}
		coord[i] = n
	}
	render := t.model.points.Near
	if field == "inside" {
		if coord[0] >= coord[2] || coord[1] >= coord[3] {
			return "", errors.New("inside requires west < east and south < north")
		}
		render = t.model.points.Inside
	}
	params := make([]string, len(keys))
	for i := range keys {
		params[i] = my.bind(coord[i])
	}
	return render(t.value(my.dialect, alias, t.model.Point), params), nil
}
