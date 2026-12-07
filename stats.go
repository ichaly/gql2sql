package gql2sql

import (
	"errors"
	"slices"
	"strings"

	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
)

type rootField func(string, gql.Output, gql.FieldConfigArgument) *gql.Field

func (my *model) statsField(where *gql.ArgumentConfig, field rootField) *gql.Field {
	out := gql.Fields{"count": {Type: required(gql.String)}}
	args := gql.FieldConfigArgument{"where": where, "first": {Type: gql.Int, DefaultValue: 50}}
	if len(my.Groups) > 0 {
		out["group"] = &gql.Field{Type: gql.String}
		enum := gql.EnumValueConfigMap{}
		for _, f := range my.Groups {
			enum["BY_"+f] = &gql.EnumValueConfig{Value: f}
		}
		args["group"] = arg(gql.NewEnum(gql.EnumConfig{Name: my.Name + "Group", Values: enum}))
	}
	for _, f := range my.Sums {
		out["sum_"+f] = &gql.Field{Type: gql.String}
	}
	return field("stats", required(gql.NewList(required(gql.NewObject(gql.ObjectConfig{Name: my.Name + "Stats", Fields: out})))), args)
}
func (my *model) measureFields(args map[string]any, sel map[string][]*ast.Field) []string {
	var fields []string
	if group, ok := args["group"].(string); ok {
		fields = append(fields, group)
	}
	for _, f := range my.Sums {
		if sel["sum_"+f] != nil {
			fields = append(fields, f)
		}
	}
	return fields
}
func (my *Engine) stats(p gql.ResolveParams, m *model, run execution, s *statement, grant Grant, where map[string]any, sel map[string][]*ast.Field) (any, error) {
	limit, _ := p.Args["first"].(int)
	if limit < 0 || limit > 200 {
		return nil, errors.New("first must be between 0 and 200")
	}
	s.restrict(grant.Match)
	s.restrict(where)
	q := my.dialect.Quote
	cols := []string{"count"}
	projection := []string{"COUNT(*)"}
	group, _ := p.Args["group"].(string)
	var suffix string
	if group != "" {
		if !slices.Contains(m.Groups, group) {
			return nil, errors.New("unknown group")
		}
		col := q(group)
		cols = append(cols, "group")
		projection = append(projection, col)
		suffix = " GROUP BY " + col + " ORDER BY " + col
	}
	for _, f := range m.Sums {
		key := "sum_" + f
		if sel[key] != nil {
			cols = append(cols, key)
			projection = append(projection, "SUM("+q(f)+")")
		}
	}
	query := "SELECT " + strings.Join(projection, ",") + " FROM " + q(m.Table) + s.where() + suffix + " LIMIT " + s.bind(limit)
	return my.fetch(p.Context, run, m, grant, query, s.args, cols)
}
