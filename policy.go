package gql2sql

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
)

func (my *Engine) authorize(ctx context.Context, m *model, a Access) (Grant, error) {
	a.Resource = m.Name
	if len(m.jsonPaths) != 0 {
		// Reading a complete object reveals every configured member.
		for _, f := range a.Reads {
			if paths := m.jsonPaths[f]; len(paths) > 0 {
				a.Reads = slices.Concat(a.Reads, paths)
				a.Fields = slices.Concat(a.Fields, paths)
			}
		}
		a.Inputs = jsonSources(a.Inputs)
		a.Reads = jsonSources(a.Reads)
		a.Measures = jsonSources(a.Measures)
		a.Filters = jsonSources(a.Filters)
		a.Fields = jsonSources(a.Fields)
	}
	g, err := my.policy(ctx, a)
	if err != nil || m.Tenant != "" && g.Tenant == "" {
		return Grant{}, errors.New("access denied")
	}
	if a.Action == "create" {
		for _, f := range m.Presets {
			if g.Match[f] == nil {
				return Grant{}, errors.New("missing insert preset")
			}
		}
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

func jsonSources(fields []string) []string {
	for _, f := range fields {
		if source, _, ok := strings.Cut(f, "."); ok && !slices.Contains(fields, source) {
			fields = append(slices.Clone(fields), source)
		}
	}
	return fields
}
