// Package auth adapts a shared policy enforcer to module-specific engine policies.
package auth

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
)

// Model is a Casbin RBAC model with tenant-scoped roles and exact permission matches.
//
//go:embed model.conf
var Model string

// Enforcer is implemented by Casbin's SyncedEnforcer.
type Enforcer interface{ BatchEnforce([][]any) ([]bool, error) }

type Identity struct{ User, Tenant string }

type Config struct {
	Enforcer Enforcer
	// Identify reads the authenticated identity and verified tenant from the host.
	Identify func(context.Context) (Identity, error)
	// Scope optionally supplies additional ANDed row predicates (e.g. owner_id).
	Scope func(context.Context, Identity, string, engine.Access) (map[string]any, error)
}

// Policy binds a trusted module name at startup. All checks for one resource
// access run together; failures never produce a partial grant.
func (my Config) Policy(module string) (engine.Policy, error) {
	if module == "" || strings.Contains(module, ".") || my.Enforcer == nil || my.Identify == nil {
		return nil, errors.New("auth requires module, enforcer and identity provider")
	}
	return func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		id, err := my.Identify(ctx)
		if err != nil || id.User == "" {
			return engine.Grant{}, errors.New("missing identity")
		}
		domain := "single"
		if id.Tenant != "" {
			domain = "tenant:" + id.Tenant
		}
		user := "user:" + id.User
		resource := module + "." + a.Resource
		op := a.Action
		if a.Custom {
			op = "action:" + op
		}
		rules := [][]any{{user, domain, resource, op}}
		fields := func(names []string, use string) {
			for _, name := range names {
				rules = append(rules, []any{user, domain, resource + "." + name, use})
			}
		}
		fields(a.Reads, "read")
		fields(a.Filters, "filter")
		fields(a.Inputs, "write")
		fields(a.Measures, "aggregate")
		allowed, err := my.Enforcer.BatchEnforce(rules)
		if err != nil {
			return engine.Grant{}, err
		}
		if len(allowed) != len(rules) || slices.Contains(allowed, false) {
			return engine.Grant{}, errors.New("access denied")
		}
		grant := engine.Grant{Tenant: id.Tenant}
		if my.Scope != nil {
			grant.Match, err = my.Scope(ctx, id, module, a)
			if err != nil {
				return engine.Grant{}, err
			}
		}
		return grant, nil
	}, nil
}
