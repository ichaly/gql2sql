package gql2sql

import (
	"context"
	"errors"
	"maps"
	"slices"

	gql "github.com/gql-go/graphql"
)

// Action extends the query or mutation root. Query handlers must be read-only. A successful standalone action commits one
// transaction. ExecuteOn leaves the surrounding transaction to its caller.
type Action struct {
	Description string
	Resource    string
	Type        gql.Output
	Args        gql.FieldConfigArgument
	Run         func(context.Context, Runner, Grant, map[string]any) (any, error)
}

func (my *Engine) action(name string, m *model, a Action) *gql.Field {
	description := a.Description
	if description == "" {
		description = "执行 " + m.Name + " 的业务动作 " + name + "。"
	}
	return &gql.Field{Description: description, Type: a.Type, Args: a.Args, Resolve: func(p gql.ResolveParams) (any, error) {
		grant, err := my.authorize(p.Context, m, Access{Action: name, Custom: true, Inputs: slices.Sorted(maps.Keys(p.Args))})
		if err != nil {
			return nil, errors.New("access denied")
		}
		scope := p.Context.Value(executionKey{}).(execution)
		value, err := a.Run(p.Context, scope.runner, grant, p.Args)
		if err != nil {
			return nil, my.failed(p.Context, err)
		}
		return value, nil
	}}
}
