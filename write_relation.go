package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	gql "github.com/gql-go/graphql"
)

// Each writable relation replaces its raw foreign key in mutation inputs.
// Resolve the insert type lazily so schema construction is order independent.
func (my *tableSchema) writeInput(column string, create bool) (string, gql.Input) {
	if obj, ok := my.objects[column]; ok {
		if create {
			return my.names[column], obj.input
		}
		return obj.merge, obj.input
	}
	name := my.bindings[column]
	if a := my.model.Arrays[column]; a.Type != nil {
		if name == "" {
			name = my.names[column]
		}
		return name, gql.NewList(required(a.Type))
	}
	if name == "" {
		return my.names[column], my.model.types[column]
	}
	target := my.relations[name].target
	if !create {
		if target.connect == nil {
			target.connect = gql.NewInputObject(gql.InputObjectConfig{Name: target.model.typeName + "Connect", Fields: gql.InputObjectConfigFieldMap{"connect": {Type: required(gql.ID), Description: "已有关联记录的可见主键。"}}})
		}
		return name, target.connect
	}
	if target.link == nil {
		target.link = gql.NewInputObject(gql.InputObjectConfig{Name: target.model.typeName + "Link", Description: "选择 connect 绑定可见主键，或 insert 创建后绑定。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
			fields := gql.InputObjectConfigFieldMap{"connect": {Type: gql.ID, Description: "绑定已存在且可见的目标主键。"}}
			if target.insert != nil {
				fields["insert"] = &gql.InputObjectFieldConfig{Type: target.insert, Description: "在同一事务中新增目标记录并绑定。"}
			}
			return fields
		})})
	}
	return name, target.link
}

// Resolve all rows for one relation in a batch on the caller's transaction.
func (my *tableSchema) bindRows(e *Engine, ctx context.Context, r Runner, rows []map[string]any, depth int) error {
	if depth > 8 {
		return errors.New("nested insert depth exceeds 8")
	}
	for col := range my.objects {
		for _, row := range rows {
			if patch, ok := row[col].(jsonPatch); ok && len(patch) == 0 {
				return errors.New("JSON input requires at least one key")
			}
		}
	}
	for name, input := range my.model.TextInputs {
		for _, row := range rows {
			if row[name] == nil {
				continue
			}
			text, ok := row[name].(string)
			if !ok {
				return fmt.Errorf("invalid value for %s", name)
			}
			value, err := input.Resolve(ctx, r, text)
			if err != nil {
				return fmt.Errorf("invalid value for %s", name)
			}
			row[name] = value
		}
	}
	for _, column := range my.writeKeys {
		target := my.relations[my.bindings[column]].target
		m := target.model
		ids := map[string]bool{}
		var inserts []any
		var parents []int
		for i, row := range rows {
			value := row[column]
			if value == nil {
				continue
			}
			if my.model.Arrays[column].Table != "" {
				list, ok := value.([]any)
				if !ok {
					return errors.New("expected relation keys")
				}
				for _, key := range list {
					ids[fmt.Sprint(key)] = true
				}
				continue
			}
			input, ok := value.(map[string]any)
			if !ok || len(input) != 1 {
				return errors.New("choose exactly one relation operation")
			}
			switch {
			case input["connect"] != nil:
				row[column] = input["connect"]
				ids[fmt.Sprint(row[column])] = true
			case input["insert"] != nil:
				inserts = append(inserts, input["insert"])
				parents = append(parents, i)
			default:
				return errors.New("relation value required")
			}
		}
		if len(ids) == 0 && len(inserts) == 0 {
			continue
		}
		g, err := e.targetGrant(ctx, m)
		if err != nil {
			return err
		}
		if len(inserts) > 0 {
			created, err := target.insertRows(e, ctx, r, inserts, "insert", depth+1)
			if err != nil {
				return err
			}
			for i, id := range created {
				rows[parents[i]][column] = id
				ids[fmt.Sprint(id)] = true
			}
		}
		if err := target.checkTargets(e, ctx, r, g, ids); err != nil {
			return err
		}
	}
	return nil
}

func (my *tableSchema) checkTargets(e *Engine, ctx context.Context, r Runner, g Grant, ids map[string]bool) error {
	m := my.model
	s := statement{dialect: e.dialect}
	s.restrict(g.Match)
	matchIDs(&s, m.key, slices.Sorted(maps.Keys(ids)))
	found, err := my.lockKeys(ctx, e, r, &s)
	if err != nil {
		return err
	}
	for _, id := range found {
		delete(ids, fmt.Sprint(id))
	}
	if len(ids) > 0 {
		return errors.New("relation target unavailable")
	}
	return nil
}

// A self-referencing batch is a dependency graph. Emit parents before
// children, preserving the original key order for callers of nested writes.
func (my *tableSchema) dependencies(e *Engine, ctx context.Context, r Runner, rows []map[string]any) ([]int, error) {
	m := my.model
	indices := map[string]int{}
	for i, row := range rows {
		if id := row[m.key]; id != nil {
			indices[fmt.Sprint(id)] = i
		}
	}
	degree := make([]int, len(rows))
	children := make([][]int, len(rows))
	external := map[string]bool{}
	order := make([]int, 0, len(rows))
	for i, row := range rows {
		for _, key := range my.selfKeys {
			if row[key] == nil {
				continue
			}
			id := fmt.Sprint(row[key])
			if parent, ok := indices[id]; ok {
				degree[i]++
				children[parent] = append(children[parent], i)
			} else {
				external[id] = true
			}
		}
		if degree[i] == 0 {
			order = append(order, i)
		}
	}
	for head := 0; head < len(order); head++ {
		for _, child := range children[order[head]] {
			degree[child]--
			if degree[child] == 0 {
				order = append(order, child)
			}
		}
	}
	if len(order) != len(rows) {
		return nil, errors.New("cyclic insert dependencies")
	}
	if len(external) > 0 {
		grant, err := e.targetGrant(ctx, m)
		if err != nil {
			return nil, err
		}
		return order, my.checkTargets(e, ctx, r, grant, external)
	}
	return order, nil
}

func (my *Engine) targetGrant(ctx context.Context, m *model) (Grant, error) {
	key := []string{m.key}
	return my.authorize(ctx, m, Access{Action: "list", Fields: key, Reads: key, Filters: key})
}
