package gql2sql

import (
	"errors"
	"math"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"github.com/peterstace/simplefeatures/geom"
)

var errInvalidGeometry = errors.New("invalid WGS84 geometry")

type geometryPair uint8

const (
	regionPoint geometryPair = iota
	regionRegion
	pointRegion
)

type polygonInput struct {
	op, description string
	pair            geometryPair
}

var polygonInputs = map[string]polygonInput{
	"containsPoint":         {"Contains", "点位于多边形内部，不含边界。", regionPoint},
	"coversPoint":           {"Covers", "点位于多边形内部或边界。", regionPoint},
	"touchesPoint":          {"Touches", "点位于多边形边界，包括孔的边界。", regionPoint},
	"intersectsPolygon":     {"Intersects", "两个多边形有公共点。", regionRegion},
	"overlapsPolygon":       {"Overlaps", "两个多边形部分重叠且互不包含。", regionRegion},
	"coveredByPolygon":      {"CoveredBy", "记录多边形完全位于输入多边形内，包含边界。", regionRegion},
	"containsPolygon":       {"Contains", "记录多边形包含输入多边形，允许边界重合。", regionRegion},
	"touchesPolygon":        {"Touches", "两区域边界相接且内部不相交。", regionRegion},
	"pointWithinPolygon":    {"Within", "记录点在输入区域内部，不含边界。", pointRegion},
	"pointCoveredByPolygon": {"Intersects", "记录点在输入区域内部或边界。", pointRegion},
	"pointTouchesPolygon":   {"Touches", "记录点落在外环或孔的边界上。", pointRegion},
}

func (my *model) topology(name string) (polygonInput, string, catalog.PolygonPredicate) {
	if my.points != nil || my.polygon != nil {
		if spec, ok := polygonInputs[name]; ok {
			if spec.pair != pointRegion {
				return spec, my.Polygon, my.polygon
			}
			if my.points != nil {
				return spec, my.Point, my.points.Polygon
			}
		}
	}
	return polygonInput{}, "", nil
}

func (my *model) spatial(name string) bool {
	_, _, render := my.topology(name)
	return render != nil || my.points != nil && pointInputs[name].fields != nil
}

func (my *model) polygonFields(filter gql.InputObjectConfigFieldMap) error {
	name := my.typeName
	coord := gql.NewInputObject(gql.InputObjectConfig{Name: name + "Coordinate", Fields: gql.InputObjectConfigFieldMap{
		"longitude": {Type: required(gql.Float), Description: "经度 -180 至 180。"},
		"latitude":  {Type: required(gql.Float), Description: "纬度 -90 至 90。"},
	}})
	region := gql.NewInputObject(gql.InputObjectConfig{Name: name + "Polygon", Fields: gql.InputObjectConfigFieldMap{
		"rings": {Type: required(listOf(listOf(coord))), Description: "首环为外边界，其余为孔。各环首尾点相同，按经纬度平面计算。"},
	}})
	for k, spec := range polygonInputs {
		if _, _, render := my.topology(k); render == nil {
			continue
		}
		if filter[k] != nil {
			return errors.New(name + "." + k + " collides with polygon filter")
		}
		input := region
		if spec.pair == regionPoint {
			input = coord
		}
		filter[k] = &gql.InputObjectFieldConfig{Type: input, Description: spec.description}
	}
	return nil
}

func (my polygonInput) geometry(v any) (string, error) {
	xy := func(v any) (float64, float64, bool) {
		obj, _ := v.(map[string]any)
		x, xok := obj["longitude"].(float64)
		y, yok := obj["latitude"].(float64)
		return x, y, xok && yok && x >= -180 && x <= 180 && y >= -90 && y <= 90
	}
	if my.pair == regionPoint {
		x, y, ok := xy(v)
		if !ok {
			return "", errInvalidGeometry
		}
		return geom.NewPointXY(x, y).AsText(), nil
	}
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
	return shape.AsText(), nil
}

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
		limit := [...]float64{180, 90}[i%2]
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
