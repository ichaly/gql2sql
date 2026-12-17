package gql2sql

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

// Match keys supplied by policies must be identifiers. This private slot is
// added only after validation, so every scope consumer (including cursors)
// sees the same tree, without exposing a SQL input to the caller.
const parentScopeKey = ""

type parentLink struct {
	keys   []joinKey
	Local  []string
	Select string
}
type parentLinks struct {
	target *model
	links  []parentLink
}
type parentScope struct {
	Links     []parentLink
	Match     map[string]any
	Partition string
}

// Group once at schema construction. Stable order also stabilizes cursor keys.
func (my *model) parentLinks(d catalog.Dialect) []parentLinks {
	var parents []parentLinks
	index := map[*model]int{}
	for _, name := range slices.Sorted(maps.Keys(my.links)) {
		rel := my.links[name]
		if rel.target == my {
			continue
		}
		i, ok := index[rel.target]
		if !ok {
			i = len(parents)
			index[rel.target] = i
			parents = append(parents, parentLinks{target: rel.target})
		}
		var local, remote []string
		for _, k := range rel.keys {
			local = append(local, d.Quote(k.parent))
			remote = append(remote, d.Quote(k.child))
		}
		query := "SELECT " + strings.Join(remote, ",") + " FROM " + catalog.TableSQL(d, rel.target.Table) + " WHERE "
		parents[i].links = append(parents[i].links, parentLink{rel.keys, local, query})
	}
	return parents
}

func (my *Engine) inherit(ctx context.Context, m *model, g *Grant, path []*model, copies int, budget *int) error {
	var scopes []parentScope
	for _, p := range m.parents {
		if slices.Contains(path, p.target) {
			continue
		}
		// Each link repeats the entire parent predicate in the generated SQL.
		cost := copies * len(p.links)
		if len(path) > 16 || cost > *budget {
			return errors.New("inherited scope too complex")
		}
		*budget -= cost
		parent, err := my.grant(ctx, p.target, Access{Related: true, Action: "list"})
		if err != nil {
			return err
		}
		if parent.Inherit && len(p.target.parents) > 0 {
			if err := my.inherit(ctx, p.target, &parent, append(path, p.target), cost, budget); err != nil {
				return err
			}
		}
		if len(parent.Match) == 0 {
			continue
		}
		if !parent.coversPartition(p.target.PartitionKey) {
			return errors.New("related read requires a partition bound")
		}
		scopes = append(scopes, parentScope{p.links, parent.Match, parent.Partition})
	}
	if len(scopes) > 0 {
		if g.Match == nil {
			g.Match = map[string]any{}
		}
		g.Match[parentScopeKey] = scopes
	}
	return nil
}

func (my parentScope) predicate(s *statement, prefix string) string {
	parts := make([]string, len(my.Links))
	for i, link := range my.Links {
		lhs := prefix + strings.Join(link.Local, ","+prefix)
		if len(link.Local) > 1 {
			lhs = "(" + lhs + ")"
		}
		where := s.appendScope(nil, "", my.Match)
		parts[i] = lhs + " IN (" + link.Select + strings.Join(where, " AND ") + ")"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}
