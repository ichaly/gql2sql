package auth_test

import (
	"context"
	"errors"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/auth"
)

type batch func([][]any) ([]bool, error)

func (my batch) BatchEnforce(rules [][]any) ([]bool, error) { return my(rules) }

func TestIncompleteDecisionDenies(t *testing.T) {
	for _, decide := range []batch{
		func([][]any) ([]bool, error) { return []bool{true}, nil },
		func([][]any) ([]bool, error) { return []bool{true, false}, nil },
		func([][]any) ([]bool, error) { return nil, errors.New("offline") },
	} {
		c := auth.Config{Enforcer: decide, Identify: func(context.Context) (auth.Identity, error) { return auth.Identity{User: "alice", Tenant: "A"}, nil },
			Scope: func(context.Context, auth.Identity, string, engine.Access) (map[string]any, error) {
				t.Fatal("denied request reached scope")
				return nil, nil
			}}
		p, err := c.Policy("crm")
		if err != nil {
			t.Fatal(err)
		}
		if g, err := p(t.Context(), engine.Access{Resource: "Customer", Action: "list", Reads: []string{"name"}}); err == nil || g.Tenant != "" {
			t.Fatal(g, err)
		}
	}
}
