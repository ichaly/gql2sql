package gql2sql

import (
	"context"
	"errors"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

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
