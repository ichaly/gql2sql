package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

type lockingDialect interface{ LockRows() string }

func editableMany(d catalog.Dialect, p *model, r Many, unique []catalog.UniqueKey) error {
	_, locks := d.(lockingDialect)
	if _, ok := d.(catalog.UniqueKeys); !ok || !locks || !publicField(r.Set) {
		return errors.New("invalid membership mutation or unsupported dialect")
	}
	tenant := p.Tenant
	if r.Tenant != "" {
		tenant = r.Tenant
	}
	var primary []string
	for name, col := range p.columns {
		if col.Primary {
			primary = append(primary, name)
		}
	}
	pair := []string{r.From.Column, r.To.Column}
	// A registered junction can own optional attributes through its regular
	// update operation. Membership edits never supply or replace these values.
	attributes := p.key != "" && p.key != tenant && !slices.Contains(pair, p.key) &&
		p.allows("update") && !p.allows("create") && !p.allows("delete") &&
		!slices.Contains(p.Writable, pair[0]) && !slices.Contains(p.Writable, pair[1])
	for name, col := range p.columns {
		// The database supplies a surrogate key only for newly inserted pairs.
		identity := col.Primary && len(primary) == 1 && (col.Default || col.Generated)
		if col.View {
			return fmt.Errorf("%s: read-only view cannot be an editable junction", p.Table)
		}
		if name != tenant && !slices.Contains(pair, name) && !identity {
			if attributes && !col.Required && slices.Contains(p.Writable, name) {
				continue
			}
			return fmt.Errorf("%s: unexpected editable junction column %s", p.Table, name)
		}
		if !col.Required {
			return fmt.Errorf("%s: editable junction columns must be required", p.Table)
		}
	}
	for _, key := range append(unique, catalog.UniqueKey{Columns: primary}) {
		a, b := endpointPair(key.Columns, tenant)
		if a != "" && b != "" && (a == pair[0] && b == pair[1] || a == pair[1] && b == pair[0]) {
			return nil
		}
	}
	return fmt.Errorf("%s: membership requires a unique endpoint pair", p.Table)
}

func memberID(v any) string {
	switch id := v.(type) {
	case time.Time:
		return id.Format(time.RFC3339Nano)
	case []byte:
		return string(id)
	default:
		return loaderKey(v)
	}
}

func membershipIDs(raw []any) map[string]bool {
	ids := make(map[string]bool, len(raw))
	for _, id := range raw {
		ids[memberID(id)] = true
	}
	return ids
}

func membershipInput() *gql.InputObject {
	ids := gql.NewList(required(gql.ID))
	return gql.NewInputObject(gql.InputObjectConfig{Name: "MembershipChangeInput", Fields: gql.InputObjectConfigFieldMap{
		"id":          {Type: required(gql.ID), Description: "来源记录主键。"},
		"ids":         {Type: required(ids), Description: "目标主键列表，最多 200 项。空列表清空成员。"},
		"expectedIds": {Type: ids, Description: "编辑前的完整成员集合，最多 200 项。提供时仅在集合未改变时保存。"},
	}})
}

func (my *Engine) setField(src *model, field string, c collection, input *gql.InputObject) *gql.Field {
	return &gql.Field{Description: "逐条替换可见的关联成员，返回保存后的成员总数。", Type: required(gql.Int), Args: gql.FieldConfigArgument{
		"changes": inputArg(required(gql.NewList(required(input))), "同一事务内替换 1 至 200 条来源记录的成员。来源主键不能重复。"),
	}, Resolve: func(p gql.ResolveParams) (any, error) {
		changes := p.Args["changes"].([]any)
		if len(changes) == 0 || len(changes) > 200 {
			return nil, errors.New("expected 1 to 200 membership changes")
		}
		return my.replaceMembers(p.Context, src, field, c, changes)
	}}
}

type memberSet struct {
	old, want, expected map[string]bool
}

func (my *Engine) replaceMembers(ctx context.Context, src *model, field string, c collection, changes []any) (int, error) {
	sets := make(map[string]*memberSet, len(changes))
	ids := make([]string, 0, len(changes))
	total := 0
	for _, item := range changes {
		args := item.(map[string]any)
		id := loaderKey(args["id"])
		if sets[id] != nil {
			return 0, errors.New("duplicate membership parent")
		}
		raw := args["ids"].([]any)
		expected, check := args["expectedIds"].([]any)
		if len(raw) > 200 || len(expected) > 200 {
			return 0, errors.New("at most 200 memberships allowed")
		}
		set := &memberSet{old: make(map[string]bool), want: membershipIDs(raw)}
		if check {
			set.expected = membershipIDs(expected)
		}
		total += len(set.want)
		sets[id] = set
		ids = append(ids, id)
	}
	db := executionFrom(ctx).runner
	parent, target, scope, err := my.membershipGrants(ctx, src, field, c)
	if err != nil {
		return 0, err
	}
	if err = my.lockMembers(ctx, db, src, parent.Match, ids, "parent"); err != nil {
		return 0, err
	}
	if err = my.readMembers(ctx, db, c, scope, ids, sets); err != nil {
		return 0, err
	}

	// Validate visibility of all targets before reporting any stale membership.
	keys := map[string]bool{}
	for _, set := range sets {
		maps.Copy(keys, set.old)
		maps.Copy(keys, set.want)
	}
	for part := range slices.Chunk(slices.Sorted(maps.Keys(keys)), 400) {
		if err = my.lockMembers(ctx, db, c.target, target.Match, part, "target"); err != nil {
			return 0, err
		}
	}
	q := my.dialect.Quote
	table := catalog.TableSQL(my.dialect, c.pivot.Table)
	cols := []string{q(c.from), q(c.to)}
	if c.pivot.Tenant != "" {
		cols = append(cols, q(c.pivot.Tenant))
	}
	var remove, add []any
	var events []MembershipChange
	for _, id := range ids {
		set := sets[id]
		if set.expected != nil && !maps.Equal(set.old, set.expected) {
			return 0, errors.New("membership changed")
		}
		if maps.Equal(set.old, set.want) {
			continue
		}
		for k := range set.old {
			if !set.want[k] {
				remove = append(remove, id, k)
			}
		}
		after := slices.Sorted(maps.Keys(set.want))
		for _, k := range after {
			if set.old[k] {
				continue
			}
			add = append(add, id, k)
			if len(cols) == 3 {
				add = append(add, scope[c.pivot.Tenant])
			}
		}
		if c.afterSet != nil {
			events = append(events, MembershipChange{ID: id, Before: slices.Sorted(maps.Keys(set.old)), After: after})
		}
	}
	for part := range slices.Chunk(remove, 400) {
		s := statement{dialect: my.dialect}
		s.restrict(scope)
		pairs := catalog.BindRows(my.dialect, len(part)/2, 2, len(s.args))
		s.conditions = append(s.conditions, "("+cols[0]+","+cols[1]+") IN ("+pairs+")")
		if _, err = db.ExecContext(ctx, "DELETE FROM "+table+s.where(), append(s.args, part...)...); err != nil {
			return 0, my.failed(ctx, err)
		}
	}
	for part := range slices.Chunk(add, 200*len(cols)) {
		query := "INSERT INTO " + table + " (" + strings.Join(cols, ",") + ") VALUES " + catalog.BindRows(my.dialect, len(part)/len(cols), len(cols), 0)
		if _, err = db.ExecContext(ctx, query, part...); err != nil {
			return 0, my.failed(ctx, err)
		}
	}
	for _, event := range events {
		if err = c.afterSet(ctx, db, parent, event); err != nil {
			return 0, my.failed(ctx, err)
		}
	}
	return total, nil
}

func (my *Engine) lockMembers(ctx context.Context, db Runner, m *model, scope map[string]any, ids []string, kind string) error {
	s := statement{dialect: my.dialect}
	s.restrict(scope)
	matchIDs(&s, m.key, ids)
	col := my.dialect.Quote(m.key)
	query := "SELECT " + col + " FROM " + catalog.TableSQL(my.dialect, m.Table) + s.where() + " ORDER BY " + col + my.dialect.(lockingDialect).LockRows()
	raw, err := my.queryKeys(ctx, db, query, s.args, nil)
	if err != nil {
		return err
	}
	visible := membershipIDs(raw)
	for _, id := range ids {
		if !visible[id] {
			return fmt.Errorf("membership %s unavailable", kind)
		}
	}
	return nil
}

func (my *Engine) readMembers(ctx context.Context, db Runner, c collection, scope map[string]any, ids []string, sets map[string]*memberSet) error {
	s := statement{dialect: my.dialect}
	s.restrict(scope)
	matchIDs(&s, c.from, ids)
	q := my.dialect.Quote
	pair := q(c.from) + "," + q(c.to)
	query := "SELECT " + pair + " FROM " + catalog.TableSQL(my.dialect, c.pivot.Table) + s.where() + " ORDER BY " + pair + " LIMIT " + s.bind(200*len(ids)+1) + my.dialect.(lockingDialect).LockRows()
	rows, err := db.QueryContext(ctx, query, s.args...)
	if err != nil {
		return my.failed(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var from, to any
		if err := rows.Scan(&from, &to); err != nil {
			return my.failed(ctx, err)
		}
		set := sets[memberID(from)]
		if set == nil {
			return errors.New("membership parent unavailable")
		}
		set.old[memberID(to)] = true
		if len(set.old) > 200 {
			return errors.New("existing membership exceeds limit")
		}
	}
	if err := rows.Err(); err != nil {
		return my.failed(ctx, err)
	}
	return nil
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

func (my *Engine) membershipGrants(ctx context.Context, src *model, field string, c collection) (Grant, Grant, map[string]any, error) {
	parent, err := my.authorize(ctx, src, Access{Action: c.set, Custom: true, Fields: []string{src.key, field}, Filters: []string{src.key}, Inputs: []string{field}})
	if err != nil {
		return Grant{}, Grant{}, nil, err
	}
	target, err := my.targetGrant(ctx, c.target, c.target.key, nil)
	if err != nil {
		return Grant{}, Grant{}, nil, err
	}
	scope, err := my.membershipScope(ctx, c)
	if err != nil {
		return Grant{}, Grant{}, nil, err
	}
	return parent, target, scope, nil
}
