package openapi

import (
	"context"
	"errors"
	"strconv"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
	"golang.org/x/sync/errgroup"
)

func (my *operation) join(parent *engine.Table, name string, field gql.Field, list bool) error {
	j := *my.query.Join
	param := my.params[j.Param]
	if len(my.params) != 1 || param == nil {
		return errors.New("expected exactly one bound parameter")
	}
	typ := scalar(param.Schema.Value)
	if typ != gql.String && typ != gql.Int {
		return errors.New("expected a string or integer key")
	}
	args := gql.FieldConfigArgument{}
	my.listArgs(name, args, list)
	return parent.Loader(my.query.Name, engine.Loader{
		Key: j.Column, Type: field.Type, Description: field.Description, Args: args,
		Load: func(ctx context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
			// Single-key endpoints cannot batch. Bound fan-out and cancel siblings on failure.
			ctx, cancel := context.WithTimeout(ctx, my.client.Timeout)
			defer cancel()
			group, child := errgroup.WithContext(ctx)
			group.SetLimit(4)
			values := make([]any, len(keys))
			for i, key := range keys {
				if child.Err() != nil {
					break
				}
				group.Go(func() error {
					var arg any = key
					if typ == gql.Int {
						n, err := strconv.ParseInt(key, 10, 32)
						if err != nil {
							return err
						}
						arg = int(n)
					}
					value, err := my.fetch(child, map[string]any{j.Param: arg}, nil)
					values[i] = value
					return err
				})
			}
			if err := group.Wait(); err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			out := make(map[string]any, len(keys))
			for i, key := range keys {
				out[key] = values[i]
			}
			return out, nil
		},
		Project: func(value any, args map[string]any) (any, error) {
			if len(args) == 0 {
				return value, nil
			}
			page, err := my.page(args)
			if err != nil {
				return nil, err
			}
			if rows, ok := value.([]any); ok {
				return page.apply(rows, true), nil
			}
			if page.reject(value) {
				return nil, nil
			}
			return value, nil
		},
	})
}
