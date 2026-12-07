package gql2sql

import (
	"context"
	"errors"
	"maps"
	"slices"
)

func (my *Engine) authorize(ctx context.Context, m *model, a Access) (Grant, error) {
	a.Resource = m.Name
	g, err := my.policy(ctx, a)
	if err != nil || m.Tenant != "" && g.Tenant == "" {
		return Grant{}, errors.New("access denied")
	}
	g.Match = maps.Clone(g.Match)
	for col := range g.Match {
		if !identifier.MatchString(col) || m.columns[col].Name == "" || col == m.Tenant {
			return Grant{}, errors.New("invalid access scope")
		}
	}
	if m.Tenant != "" {
		if g.Match == nil {
			g.Match = map[string]any{}
		}
		g.Match[m.Tenant] = g.Tenant
	}
	return g, nil
}
func (my *statement) restrict(match map[string]any) {
	for _, col := range slices.Sorted(maps.Keys(match)) {
		my.match(col, "=", match[col])
	}
}
