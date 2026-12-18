package gql2sql

import (
	"context"
	"errors"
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
	for _, name := range sortedKeys(my.links) {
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
		ensureMap(&g.Match)[parentScopeKey] = scopes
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

// MemberOf restricts a primary key in Grant.Match or MatchAny to rows
// linked to a trusted ID through a registered many-to-many field.
// The policy supplies the verified ID. Only the junction is read.
type MemberOf struct {
	Field string
	ID    string
}

// Include the resolved junction and its complete grant in cursor identity.
type memberScope struct {
	Table, From, To, ID string
	Grant               Grant
}

func (my MemberOf) scope(ctx context.Context, e *Engine, m *model, tenant string) (memberScope, error) {
	c, ok := m.many[my.Field]
	// Standalone pivots have no outbound policy dependencies.
	if !ok || my.ID == "" || c.pivot.key != "" || m.Tenant != "" && c.pivot.Tenant == "" {
		return memberScope{}, errors.New("invalid membership scope")
	}
	keys := []string{c.from, c.to}
	g, err := e.authorize(ctx, c.pivot, Access{Related: true, Action: "list", Fields: keys, Reads: keys, Filters: keys})
	if err != nil {
		return memberScope{}, err
	}
	if m.Tenant != "" && g.Tenant != tenant {
		return memberScope{}, errors.New("inconsistent membership tenant")
	}
	return memberScope{c.pivot.Table, c.from, c.to, my.ID, g}, nil
}

func (my memberScope) predicate(s *statement, col string) string {
	q := s.dialect.Quote
	terms := s.appendScope([]string{q(my.To) + "=" + s.bind(my.ID)}, "", my.Grant.Match)
	return col + " IN (SELECT " + q(my.From) + " FROM " + catalog.TableSQL(s.dialect, my.Table) + " WHERE " + strings.Join(terms, " AND ") + ")"
}
