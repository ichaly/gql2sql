package main

import (
	"context"
	"database/sql"
	"maps"
	"strconv"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/google/uuid"
	gql "github.com/gql-go/graphql"
)

const (
	roleRule = iota
	accountRule
	publicRule
)

var ruleSources = [...]struct{ table, column string }{
	roleRule:    {"app_role_policies", "role_id"},
	accountRule: {"app_account_policies", "account_id"},
	publicRule:  {"app_public_policies", ""},
}

func registerRuleActions(cfg *engine.Config, d catalog.Dialect) {
	fields := gql.InputObjectConfigFieldMap{"roleId": {Type: gql.ID}, "accountId": {Type: gql.ID}, "policyId": {Type: gql.ID}, "sort": {Type: gql.Int}}
	patch := gql.NewInputObject(gql.InputObjectConfig{Name: "AccessRulePatch", Fields: maps.Clone(fields), Description: "省略字段保留原值，sort 传 null 清空。更换主体时传入新的账号或角色。公开访问须显式将 roleId 和 accountId 都设为 null。"})
	fields["policyId"] = &gql.InputObjectFieldConfig{Type: gql.NewNonNull(gql.ID)}
	item := gql.NewInputObject(gql.InputObjectConfig{Name: "AccessRuleInput", Fields: fields, Description: "指定一个账号或角色及其策略。公开访问须显式将 roleId 和 accountId 都设为 null。"})
	list := func(t gql.Type) *gql.List { return gql.NewList(gql.NewNonNull(t)) }
	ids := &gql.ArgumentConfig{Type: gql.NewNonNull(list(gql.ID))}
	batch := func(ctx context.Context, r engine.Runner, g engine.Grant) *ruleBatch {
		return &ruleBatch{ctx: ctx, db: r, d: d, tenant: g.Tenant}
	}
	cfg.Actions["createAccessRules"] = engine.Action{Resource: "AppAccessRules", Description: "创建 1 至 200 条规则，按输入顺序返回。", Args: gql.FieldConfigArgument{"items": {Type: gql.NewNonNull(list(item))}},
		Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) ([]any, error) {
			return batch(ctx, r, g).create(args["items"].([]any))
		}}
	change := gql.NewInputObject(gql.InputObjectConfig{Name: "AccessRuleChange", Fields: gql.InputObjectConfigFieldMap{
		"id": {Type: gql.NewNonNull(gql.ID)}, "patch": {Type: gql.NewNonNull(patch)}, "expected": {Type: item, Description: "可选，校验原主体、策略和排序。"},
	}})
	cfg.Actions["updateAccessRules"] = engine.Action{ByQuery: true, Resource: "AppAccessRules", Description: "按 changes 逐条修改，或按 where、search 选中记录并统一应用 patch。显式 changes 最多 200 条，按条件自动分批，转移主体保留主键。",
		Args: gql.FieldConfigArgument{"changes": {Type: gql.NewNonNull(list(change))}},
		Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) ([]any, error) {
			changes := args["changes"].([]any)
			if len(changes) > 200 {
				return nil, unavailable
			}
			keys := make([]any, len(changes))
			for i, raw := range changes {
				row := raw.(map[string]any)
				if len(row["patch"].(map[string]any)) == 0 {
					return nil, unavailable
				}
				keys[i] = row["id"]
			}
			return keys, batch(ctx, r, g).change(keys, changes)
		}}
	cfg.Actions["deleteAccessRules"] = engine.Action{ByQuery: true, Resource: "AppAccessRules", Description: "按 ids 或查询条件撤销账号、角色或公开访问规则，显式 ids 最多 200 条，按条件自动分批。", Type: gql.NewNonNull(gql.Boolean), Args: gql.FieldConfigArgument{"ids": ids},
		Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
			err := batch(ctx, r, g).change(args["ids"].([]any), nil)
			return err == nil, err
		}}
}

type ruleBatch struct {
	ctx     context.Context
	db      engine.Runner
	d       catalog.Dialect
	tenant  string
	inserts [len(ruleSources)][]any
}

type ruleValue struct {
	source int
	owner  string
	policy string
	sort   sql.NullInt32
}

func (my *ruleValue) apply(input map[string]any) error {
	role, hasRole := input["roleId"]
	account, hasAccount := input["accountId"]
	if role != nil && account != nil {
		return unavailable
	}
	switch {
	case role != nil:
		my.source, my.owner = roleRule, role.(string)
	case account != nil:
		my.source, my.owner = accountRule, account.(string)
	case hasRole && hasAccount:
		my.source, my.owner = publicRule, ""
	case hasRole && my.source == roleRule || hasAccount && my.source == accountRule:
		return unavailable
	}
	if v, ok := input["policyId"]; ok {
		my.policy, _ = v.(string)
	}
	if v, ok := input["sort"]; ok {
		my.sort = sql.NullInt32{}
		if v != nil {
			if err := my.sort.Scan(v); err != nil {
				return err
			}
		}
	}
	if my.source != publicRule && my.owner == "" {
		return unavailable
	}
	if my.source == roleRule && !ruleNumber(my.owner) || !ruleNumber(my.policy) {
		return unavailable
	}
	return nil
}

func ruleNumber(id string) bool {
	n, err := strconv.ParseInt(id, 10, 32)
	return err == nil && strconv.FormatInt(n, 10) == id
}

func (my *ruleBatch) add(id string, v ruleValue) {
	args := append(my.inserts[v.source], id, my.tenant, v.policy, v.sort)
	if ruleSources[v.source].column != "" {
		args = append(args, v.owner)
	}
	my.inserts[v.source] = args
}

func (my *ruleBatch) flush() error {
	for i, args := range my.inserts {
		if len(args) == 0 {
			continue
		}
		s := ruleSources[i]
		cols, width := "id,tenant_id,policy_id,sort", 4
		if s.column != "" {
			cols += "," + s.column
			width++
		}
		q := "INSERT INTO " + s.table + "(" + cols + ") VALUES " + catalog.BindRows(my.d, len(args)/width, width, 0)
		if _, err := my.db.ExecContext(my.ctx, q, args...); err != nil {
			return err
		}
	}
	return nil
}

func (my *ruleBatch) create(items []any) ([]any, error) {
	if len(items) == 0 || len(items) > 200 {
		return nil, unavailable
	}
	ids := make([]any, len(items))
	for i, raw := range items {
		var v ruleValue
		if err := v.apply(raw.(map[string]any)); err != nil {
			return nil, err
		}
		id := uuid.NewString()
		ids[i] = id
		my.add(id, v)
	}
	return ids, my.flush()
}

func (my *ruleBatch) scope(n, offset int) string {
	return " WHERE tenant_id=" + my.d.Bind(offset+1) + " AND id IN " + catalog.BindRows(my.d, 1, n, offset+1)
}

// Lock physical tables in a fixed order. A UUID must match exactly once
// across the tables, including when another requested UUID is missing.
func (my *ruleBatch) change(ids, changes []any) error {
	if len(ids) == 0 || len(ids) > 200 {
		return unavailable
	}
	pending := make(map[string]int, len(ids))
	for i, id := range ids {
		pending[id.(string)] = i
	}
	if len(pending) != len(ids) {
		return unavailable
	}
	var updates [len(ruleSources)]ruleUpdates
	var removals [len(ruleSources)][]any
	params := append([]any{my.tenant}, ids...)
	for i, s := range ruleSources {
		column := s.column
		if column == "" {
			column = "''"
		}
		q := "SELECT id," + column + ",policy_id,sort FROM " + s.table + my.scope(len(ids), 0) + " ORDER BY id" + rowLock(my.d)
		rows, err := my.db.QueryContext(my.ctx, q, params...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			old := ruleValue{source: i}
			if err := rows.Scan(&id, &old.owner, &old.policy, &old.sort); err != nil {
				return err
			}
			index, ok := pending[id]
			if !ok {
				return unavailable
			}
			delete(pending, id)
			if changes != nil {
				row := changes[index].(map[string]any)
				if expected, ok := row["expected"].(map[string]any); ok {
					var before ruleValue
					if before.apply(expected) != nil || before != old {
						return unavailable
					}
				}
				next := old
				if err := next.apply(row["patch"].(map[string]any)); err != nil {
					return err
				}
				if next == old {
					continue
				}
				if next.source == i {
					u := &updates[i]
					u.ids = append(u.ids, id)
					u.rows = append(u.rows, next)
					u.owner = u.owner || old.owner != next.owner
					u.policy = u.policy || old.policy != next.policy
					u.sort = u.sort || old.sort != next.sort
					continue
				}
				my.add(id, next)
			}
			removals[i] = append(removals[i], id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if len(pending) != 0 {
		return unavailable
	}
	for i, s := range ruleSources {
		if keys := removals[i]; len(keys) > 0 {
			if err := my.write("DELETE FROM "+s.table, nil, keys); err != nil {
				return err
			}
		}
		if len(updates[i].ids) > 0 {
			if err := my.update(i, &updates[i]); err != nil {
				return err
			}
		}
	}
	return my.flush()
}

func (my *ruleBatch) write(q string, values, keys []any) error {
	result, err := my.db.ExecContext(my.ctx, q+my.scope(len(keys), len(values)), append(append(values, my.tenant), keys...)...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(keys)) {
		return unavailable
	}
	return nil
}

type ruleUpdates struct {
	ids                 []any
	rows                []ruleValue
	owner, policy, sort bool
}

// The rows were locked and checked together. Bind a shared value just once.
func (my *ruleBatch) update(source int, u *ruleUpdates) error {
	ids, rows := u.ids, u.rows
	s := ruleSources[source]
	var sets []string
	var values []any
	assign := func(column string, get func(ruleValue) any) {
		sets = append(sets, catalog.BindAssignment(my.d, "id", column, len(ids), &values, func(i int) (any, any) { return ids[i], get(rows[i]) }))
	}
	if u.policy {
		assign("policy_id", func(v ruleValue) any { return v.policy })
	}
	if u.sort {
		assign("sort", func(v ruleValue) any { return v.sort })
	}
	if u.owner {
		assign(s.column, func(v ruleValue) any { return v.owner })
	}
	return my.write("UPDATE "+s.table+" SET "+strings.Join(sets, ","), values, ids)
}
