package gql2sql

import (
	"errors"
	"maps"
	"slices"
	"strings"

	gql "github.com/graphql-go/graphql"
)

func (my *model) queryArgs(list, count, stats *gql.Field) {
	text, bounds := gql.InputObjectConfigFieldMap{}, gql.InputObjectConfigFieldMap{}
	order := gql.EnumValueConfigMap{}
	for _, f := range my.Fields {
		c := my.columns[f]
		kind, _, _ := strings.Cut(c.Type, "(")
		switch strings.TrimSpace(kind) {
		case "char", "character", "bpchar", "varchar", "character varying", "text", "longtext", "mediumtext", "tinytext":
			text[f] = &gql.InputObjectFieldConfig{Type: gql.String}
		case "date", "time", "datetime", "timestamp", "timestamptz":
			bounds[f] = &gql.InputObjectFieldConfig{Type: my.types[f]}
		}
		if numeric(c) {
			bounds[f] = &gql.InputObjectFieldConfig{Type: my.types[f]}
		}
		order["ASC_"+f] = &gql.EnumValueConfig{Value: "+" + f}
		order["DESC_"+f] = &gql.EnumValueConfig{Value: "-" + f}
	}
	add := func(fields gql.InputObjectConfigFieldMap, name string, args ...string) {
		if len(fields) == 0 {
			return
		}
		input := arg(gql.NewInputObject(gql.InputObjectConfig{Name: my.Name + name, Fields: fields}))
		for _, root := range []*gql.Field{list, count, stats} {
			if root != nil {
				for _, key := range args {
					root.Args[key] = input
				}
			}
		}
	}
	add(text, "Contains", "contains")
	add(bounds, "Bounds", "min", "max")
	list.Args["order"] = arg(gql.NewEnum(gql.EnumConfig{Name: my.Name + "Order", Values: order}))
	list.Args["offset"] = arg(gql.Int)
}

var likeEscape = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func (my *statement) search(args map[string]any) ([]string, error) {
	var fields []string
	for _, key := range []string{"contains", "min", "max"} {
		values, _ := args[key].(map[string]any)
		for _, f := range slices.Sorted(maps.Keys(values)) {
			v := values[f]
			if v == nil {
				return nil, errors.New("null search bound")
			}
			fields = append(fields, f)
			switch key {
			case "contains":
				pattern := likeEscape.Replace(v.(string))
				my.conditions = append(my.conditions, my.dialect.Quote(f)+" LIKE "+my.bind("%"+pattern+"%")+" ESCAPE '!'")
			case "min":
				my.match(f, ">=", v)
			case "max":
				my.match(f, "<=", v)
			}
		}
	}
	if order, _ := args["order"].(string); order != "" {
		fields = append(fields, order[1:])
	}
	return fields, nil
}
