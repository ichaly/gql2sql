package gql2sql

import (
	"errors"

	gql "github.com/gql-go/graphql"
	"github.com/peterstace/simplefeatures/geom"
)

var errInvalidGeometry = errors.New("invalid WGS84 geometry")

type polygonInput struct {
	op, description string
	point           bool
}

var polygonInputs = map[string]polygonInput{
	"containsPoint":     {"Contains", "点位于多边形内部，不含边界。", true},
	"coversPoint":       {"Covers", "点位于多边形内部或边界。", true},
	"touchesPoint":      {"Touches", "点位于多边形边界，包括孔的边界。", true},
	"intersectsPolygon": {"Intersects", "两个多边形有公共点。", false},
	"overlapsPolygon":   {"Overlaps", "两个多边形部分重叠且互不包含。", false},
	"coveredByPolygon":  {"CoveredBy", "记录多边形完全位于输入多边形内，包含边界。", false},
}

func (my *model) spatial(name string) bool {
	return my.points != nil && pointInputs[name].fields != nil || my.polygon != nil && polygonInputs[name].op != ""
}

func polygonFields(name string, filter gql.InputObjectConfigFieldMap) error {
	coord := gql.NewInputObject(gql.InputObjectConfig{Name: name + "Coordinate", Fields: gql.InputObjectConfigFieldMap{
		"longitude": {Type: required(gql.Float), Description: "经度 -180 至 180。"},
		"latitude":  {Type: required(gql.Float), Description: "纬度 -90 至 90。"},
	}})
	region := gql.NewInputObject(gql.InputObjectConfig{Name: name + "Polygon", Fields: gql.InputObjectConfigFieldMap{
		"rings": {Type: required(gql.NewList(required(gql.NewList(required(coord))))), Description: "首环为外边界，其余为孔。各环首尾点相同，按经纬度平面计算。"},
	}})
	for k, spec := range polygonInputs {
		if filter[k] != nil {
			return errors.New(name + "." + k + " collides with polygon filter")
		}
		input := region
		if spec.point {
			input = coord
		}
		filter[k] = &gql.InputObjectFieldConfig{Type: input, Description: spec.description}
	}
	return nil
}

func (my *tableCompiler) polygonFilter(t *tableSchema, alias string, spec polygonInput, v any) (string, error) {

	xy := func(v any) (float64, float64, bool) {
		obj, _ := v.(map[string]any)
		x, xok := obj["longitude"].(float64)
		y, yok := obj["latitude"].(float64)
		return x, y, xok && yok && x >= -180 && x <= 180 && y >= -90 && y <= 90
	}
	var wkt string
	if spec.point {
		x, y, ok := xy(v)
		if !ok {
			return "", errInvalidGeometry
		}
		wkt = geom.NewPointXY(x, y).AsText()
	} else {
		obj, _ := v.(map[string]any)
		rings, _ := obj["rings"].([]any)
		if len(rings) == 0 {
			return "", errInvalidGeometry
		}
		lines := make([]geom.LineString, len(rings))
		for i, ring := range rings {
			points, _ := ring.([]any)
			if len(points) < 4 {
				return "", errInvalidGeometry
			}
			coords := make([]float64, 0, len(points)*2)
			for _, pt := range points {
				x, y, ok := xy(pt)
				if !ok {
					return "", errInvalidGeometry
				}
				coords = append(coords, x, y)
			}
			lines[i] = geom.NewLineString(geom.NewSequence(coords, geom.DimXY))
		}
		shape := geom.NewPolygon(lines)
		if shape.Validate() != nil {
			return "", errInvalidGeometry
		}
		wkt = shape.AsText()
	}
	m := t.model
	return m.polygon(spec.op, t.value(my.dialect, alias, m.Polygon), my.bind(wkt)), nil
}
