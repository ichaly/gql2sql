package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

type lockingDialect interface{ LockRows() string }

func editableMany(ctx context.Context, db *sql.DB, d catalog.Dialect, p *model, r Many) error {
	keys, ok := d.(catalog.UniqueKeys)
	_, locks := d.(lockingDialect)
	if !ok || !locks || !publicField(r.Set) {
		return errors.New("invalid membership mutation or unsupported dialect")
	}
	tenant := p.Tenant
	if r.Tenant != "" {
		tenant = r.Tenant
	}
	pair := []string{r.From.Column, r.To.Column}
	for name, col := range p.columns {
		if name != tenant && !slices.Contains(pair, name) {
			return fmt.Errorf("%s: editable junction must contain only membership and tenant columns", p.Table)
		}
		if col.View {
			return fmt.Errorf("%s: read-only view cannot be an editable junction", p.Table)
		}
		if !col.Required {
			return fmt.Errorf("%s: editable junction columns must be required", p.Table)
		}
	}
	unique, err := keys.UniqueKeys(ctx, db, p.Table)
	if err != nil {
		return err
	}
	var primary []string
	for name, col := range p.columns {
		if col.Primary {
			primary = append(primary, name)
		}
	}
	for _, key := range append(unique, primary) {
		if tenant != "" {
			key = slices.DeleteFunc(slices.Clone(key), func(k string) bool { return k == tenant })
		}
		if len(key) == 2 && slices.Contains(key, pair[0]) && slices.Contains(key, pair[1]) {
			return nil
		}
	}
	return fmt.Errorf("%s: membership requires a unique endpoint pair", p.Table)
}

func (my *Engine) setField(src *model, field string, c collection) *gql.Field {
	return &gql.Field{Description: "以提供的主键集合替换可见的关联成员，返回写入后的成员数。", Type: required(gql.Int), Args: gql.FieldConfigArgument{
		"id": inputArg(required(gql.ID), "来源记录主键。"), "ids": inputArg(required(gql.NewList(required(gql.ID))), "目标主键列表，最多 200 项；空列表清空成员。"),
	}, Resolve: func(p gql.ResolveParams) (any, error) {
		raw := p.Args["ids"].([]any)
		if len(raw) > 200 {
			return nil, errors.New("at most 200 memberships allowed")
		}
		want := map[string]bool{}
		for _, id := range raw {
			want[fmt.Sprint(id)] = true
		}
		ctx := p.Context
		db := ctx.Value(executionKey{}).(execution).runner
		parent, target, scope, err := my.membershipGrants(ctx, src, field, c)
		if err != nil {
			return nil, err
		}
		id := fmt.Sprint(p.Args["id"])
		s := statement{dialect: my.dialect}
		s.restrict(parent.Match)
		s.match(src.key, "=", id)
		rows, err := my.lockedKeys(ctx, db, src.Table, src.key, &s, 1)
		if err != nil {
			return nil, err
		}
		if !rows[id] {
			return nil, errors.New("membership parent unavailable")
		}
		bridge := func() statement {
			s := statement{dialect: my.dialect}
			s.restrict(scope)
			s.match(c.from, "=", id)
			return s
		}
		s = bridge()
		old, err := my.lockedKeys(ctx, db, c.pivot.Table, c.to, &s, 201)
		if err != nil {
			return nil, err
		}
		if len(old) > 200 {
			return nil, errors.New("existing membership exceeds limit")
		}
		keys := maps.Clone(old)
		maps.Copy(keys, want)
		if len(keys) > 0 {
			s = statement{dialect: my.dialect}
			s.restrict(target.Match)
			matchIDs(&s, c.target.key, slices.Sorted(maps.Keys(keys)))
			visible, err := my.lockedKeys(ctx, db, c.target.Table, c.target.key, &s, len(keys))
			if err != nil {
				return nil, err
			}
			if !maps.Equal(keys, visible) {
				return nil, errors.New("membership target unavailable")
			}
		}
		q := my.dialect.Quote
		var remove []string
		for k := range old {
			if !want[k] {
				remove = append(remove, k)
			}
		}
		if len(remove) > 0 {
			s = bridge()
			matchIDs(&s, c.to, remove)
			if _, err = db.ExecContext(ctx, "DELETE FROM "+catalog.TableSQL(my.dialect, c.pivot.Table)+s.where(), s.args...); err != nil {
				return nil, my.failed(ctx, err)
			}
		}
		s = statement{dialect: my.dialect}
		cols := []string{q(c.from), q(c.to)}
		if c.pivot.Tenant != "" {
			cols = append(cols, q(c.pivot.Tenant))
		}
		var values []string
		for _, k := range slices.Sorted(maps.Keys(want)) {
			if old[k] {
				continue
			}
			args := []string{s.bind(id), s.bind(k)}
			if c.pivot.Tenant != "" {
				args = append(args, s.bind(scope[c.pivot.Tenant]))
			}
			values = append(values, "("+strings.Join(args, ",")+")")
		}
		if len(values) > 0 {
			query := "INSERT INTO " + catalog.TableSQL(my.dialect, c.pivot.Table) + " (" + strings.Join(cols, ",") + ") VALUES " + strings.Join(values, ",")
			if _, err = db.ExecContext(ctx, query, s.args...); err != nil {
				return nil, my.failed(ctx, err)
			}
		}
		return len(want), nil
	}}
}

func (my *Engine) membershipScope(ctx context.Context, c collection) (map[string]any, error) {
	fields := []string{c.from, c.to}
	var scope map[string]any
	for _, op := range []string{"list", "create", "delete"} {
		a := Access{Action: op, Fields: fields}
		switch op {
		case "list":
			a.Reads = fields
			a.Filters = fields
		case "create":
			a.Inputs = fields
		case "delete":
			a.Filters = fields
		}
		g, err := my.authorize(ctx, c.pivot, a)
		if err != nil {
			return nil, err
		}
		// Replacing the entire set requires the same complete tenant slice for all three operations.
		for k := range g.Match {
			if k != c.pivot.Tenant {
				return nil, errors.New("membership scope must cover the junction tenant")
			}
		}
		if op != "list" && !maps.Equal(scope, g.Match) {
			return nil, errors.New("inconsistent membership scope")
		}
		scope = g.Match
	}
	return scope, nil
}

func (my *Engine) lockedKeys(ctx context.Context, db Runner, table, column string, stmt *statement, limit int) (map[string]bool, error) {
	q := my.dialect.Quote
	query := "SELECT " + q(column) + " FROM " + catalog.TableSQL(my.dialect, table) + stmt.where() + " ORDER BY " + q(column) + " LIMIT " + stmt.bind(limit) + my.dialect.(lockingDialect).LockRows()
	rows, err := readRows(ctx, db, query, stmt.args, []string{column})
	if err != nil {
		return nil, my.failed(ctx, err)
	}
	out := map[string]bool{}
	for _, row := range rows {
		out[fmt.Sprint(row[column])] = true
	}
	return out, nil
}

func (my *Engine) membershipGrants(ctx context.Context, src *model, field string, c collection) (Grant, Grant, map[string]any, error) {
	parent, err := my.authorize(ctx, src, Access{Action: c.set, Custom: true, Fields: []string{src.key, field}, Filters: []string{src.key}, Inputs: []string{field}})
	if err != nil {
		return Grant{}, Grant{}, nil, err
	}
	target, err := my.targetGrant(ctx, c.target)
	if err != nil {
		return Grant{}, Grant{}, nil, err
	}
	scope, err := my.membershipScope(ctx, c)
	if err != nil {
		return Grant{}, Grant{}, nil, err
	}
	return parent, target, scope, nil
}
