package gql2sql

import (
	"database/sql"
	"errors"
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"

	gql "github.com/gql-go/graphql"
)

type actionField struct {
	name, column string
	required     bool
}

func (my Action) batchArgument() string {
	if my.TargetFields != nil {
		return "items"
	}
	if my.Rows != nil {
		return "changes"
	}
	return "ids"
}

// The resolver always receives its original business argument. Only the
// public field exposes the query selector and an optional exact target count.
func (my *tableSchema) queryActionArgs(a *Action) gql.FieldConfigArgument {
	m, key := my.model, a.batchArgument()
	arg := a.Args[key]
	if key != "items" && len(a.Args) != 1 || arg == nil || arg.Type == nil || arg.DefaultValue != nil || my.where == nil || m.key == "" || m.types[m.key] == nil || !m.allows("list") {
		return nil
	}
	elem, _ := gql.GetNamed(arg.Type).(gql.Type)
	if elem == nil || arg.Type.String() != "["+elem.Name()+"!]!" {
		return nil
	}
	args := gql.FieldConfigArgument{
		key:             inputArg(gql.NewList(required(elem)), arg.Description),
		"where":         inputArg(my.where, "按条件选择，超过 200 行须指定 expectedCount 或 limit，与显式主键列表互斥。默认按主键升序处理。"),
		"expectedCount": inputArg(gql.Int, "要求目标页的行数恰好为指定正整数，超过 200 行时分批执行。"),
	}
	args["limit"] = inputArg(gql.Int, "正整数，限制目标页长。未指定页长和预期数量时最多匹配 200 行。")
	args["offset"] = inputArg(gql.Int, "从排序结果跳过指定行数，须同时指定 limit。")
	if search := my.args["search"]; search != nil {
		args["search"] = search
	}
	if my.relatedOrder != nil {
		if my.targetOrder == nil {
			my.targetOrder = gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "TargetOrder", Fields: gql.InputObjectConfigFieldMapThunk(my.targetOrders)})
		}
		args["orderBy"] = inputArg(gql.NewList(required(my.targetOrder)), "按列表行排序，自动追加主键保证顺序稳定。")
	}
	if key == "items" {
		obj, ok := elem.(*gql.InputObject)
		if !ok || a.Rows != nil || a.Type.String() != "Boolean!" || len(a.TargetFields) == 0 || m.View != nil {
			return nil
		}
		fields := obj.Fields()
		if len(fields) != len(a.TargetFields)+1 || fields["id"] == nil || fields["id"].Type.String() != "ID!" {
			return nil
		}
		for _, name := range slices.Sorted(maps.Keys(a.TargetFields)) {
			column := a.TargetFields[name]
			field := fields[name]
			if name == "id" || field == nil || m.types[column] == nil || my.names[column] == "" || m.Loaders[column].Load != nil || m.TextInputs[column].Resolve != nil {
				return nil
			}
			_, required := field.Type.(*gql.NonNull)
			switch field.Type.String() {
			case "ID", "ID!":
				if m.types[column] != gql.ID {
					return nil
				}
			case "String", "String!":
				if m.types[column] != gql.String {
					return nil
				}
			default:
				return nil
			}
			a.targets = append(a.targets, actionField{name, column, required})
		}
		a.options = maps.Clone(a.Args)
		delete(a.options, key)
		for k, v := range a.options {
			switch k {
			case "where", "search", "expectedCount", "limit", "offset", "orderBy", "returnRows", "patch":
				return nil
			}
			args[k] = v
		}
		args["expectedCount"] = inputArg(gql.Int, "目标数必须与指定正整数一致，所有目标在同一事务中一起处理。")
		return args
	}
	if a.Rows == nil {
		if elem != gql.ID || a.Type.String() != "Boolean!" {
			return nil
		}
		return args
	}
	change, ok := elem.(*gql.InputObject)
	if !ok {
		return nil
	}
	fields := change.Fields()
	if fields["id"] == nil || fields["id"].Type.String() != "ID!" || fields["patch"] == nil {
		return nil
	}
	patch, ok := fields["patch"].Type.(*gql.NonNull)
	if !ok {
		return nil
	}
	object, ok := patch.OfType.(*gql.InputObject)
	if !ok {
		return nil
	}
	for name, f := range fields {
		if _, mandatory := f.Type.(*gql.NonNull); mandatory && name != "id" && name != "patch" {
			return nil
		}
	}
	args["patch"] = inputArg(object, "按查询更新时应用到每个目标的修改内容。")
	return args
}

func (my *tableSchema) selectActionKeys(e *Engine, p gql.ResolveParams, runner Runner, grant Grant, a Action) (iter.Seq[map[string]any], error) {
	key := a.batchArgument()
	changes := key == "changes"
	for _, field := range p.Info.FieldASTs {
		for _, arg := range field.Arguments {
			if name := arg.Name.Value; name != "returnRows" && a.options[name] == nil && p.Args[name] == nil {
				return nil, errors.New("missing action argument: " + name)
			}
		}
	}
	query := p.Args["where"] != nil || p.Args["search"] != nil
	selected, explicit := p.Args[key].([]any)
	patch, _ := p.Args["patch"].(map[string]any)
	count, checked := p.Args["expectedCount"].(int)
	if query == explicit || checked && (!query || count < 1) || changes && query != (patch != nil) {
		return nil, errors.New("choose explicit targets or a query selector")
	}
	if explicit {
		for k := range p.Args {
			if k != key && a.options[k] == nil {
				return nil, errors.New("explicit targets cannot have query arguments")
			}
		}
		if len(selected) < 1 || len(selected) > actionBatch {
			return nil, errors.New("action requires 1 to 200 targets")
		}
		return slices.Values([]map[string]any{p.Args}), nil
	}
	if a.UpdateTargets && patch != nil && (!checked || len(patch) == 0) {
		return nil, errors.New("target patch requires fields and expectedCount")
	}
	if changes && len(patch) == 0 {
		return nil, errors.New("empty action patch")
	}
	c := e.newReadBatch().compiler
	c.targets = &grant
	c.targetFields = a.targets
	root, err := c.selectRows(my, p, p.Args, 0, "", nil)
	if err != nil {
		return nil, err
	}
	if len(a.targets) > 0 {
		selected, err = a.selectedItems(e, p, runner, root.direct, c.args)
	} else {
		selected, err = e.queryKeys(p.Context, runner, root.direct, c.args, nil)
	}
	if err != nil {
		return nil, err
	}
	if checked && len(selected) != count || !checked && p.Args["limit"] == nil && len(selected) > actionBatch {
		return nil, errors.New("change target unavailable")
	}
	if len(a.targets) > 0 {
		if len(selected) == 0 {
			return slices.Values([]map[string]any{}), nil
		}
		if patch != nil {
			// Reuse normal update authorization, bindings and validation. Never
			// re-evaluate a selector that the patch itself may invalidate.
			for batch := range slices.Chunk(selected, actionBatch) {
				ids := make([]any, len(batch))
				for i, item := range batch {
					ids[i] = item.(map[string]any)["id"]
				}
				where := map[string]any{my.names[my.model.key]: map[string]any{"in": ids}}
				update := p
				update.Args = map[string]any{"where": where, "update": patch, "expectedCount": len(ids), "returnRows": false}
				if _, err := my.writeTable(e, update); err != nil {
					return nil, err
				}
			}
		}
		args := map[string]any{key: selected}
		for k := range a.options {
			if v, ok := p.Args[k]; ok {
				args[k] = v
			}
		}
		return slices.Values([]map[string]any{args}), nil
	}
	positions, err := actionPositions(selected)
	if err != nil {
		return nil, err
	}
	for id, i := range positions {
		selected[i] = id
	}
	// Build patches only for the active chunk, even when the selector spans
	// many pages. Each callback gets an independent argument map.
	return func(yield func(map[string]any) bool) {
		for batch := range slices.Chunk(selected, actionBatch) {
			if changes {
				items := make([]any, len(batch))
				for i, id := range batch {
					items[i] = map[string]any{"id": id, "patch": maps.Clone(patch)}
				}
				batch = items
			}
			if !yield(map[string]any{key: batch}) {
				return
			}
		}
	}, nil
}

// Only row-level ordering is meaningful for a distinct set of action keys.
func (my *tableSchema) targetOrders() gql.InputObjectConfigFieldMap {
	fields := gql.InputObjectConfigFieldMap{}
	order := gql.GetNamed(my.args["orderBy"].Type).(*gql.InputObject)
	for name, f := range order.Fields() {
		if my.relatedOrder.Fields()[name] != nil || my.relations[name].target != nil || name == "searchRank" && my.model.fullText != nil {
			fields[name] = &gql.InputObjectFieldConfig{Type: f.Type, Description: f.Description()}
		}
	}
	return fields
}

func (my *tableCompiler) targetSQL(t *tableSchema, alias, from string, order []string, args map[string]any) (string, error) {
	limit, limited := args["limit"].(int)
	offset, _ := args["offset"].(int)
	if limited && limit < 1 || offset < 0 || !limited && args["offset"] != nil {
		return "", errors.New("action limit must be positive and offset requires a limit")
	}
	// Fetch one extra key to detect a stale count before the first write.
	count, checked := args["expectedCount"].(int)
	if !checked {
		count = actionBatch
	}
	bound := int64(limit)
	if !limited || checked && count < limit {
		bound = int64(count) + 1
	}
	columns := alias + "." + my.dialect.Quote(t.model.key)
	for _, f := range my.targetFields {
		columns += "," + alias + "." + my.dialect.Quote(f.column)
	}
	query := "SELECT " + columns + from + " ORDER BY " + strings.Join(order, ",") + " LIMIT " + strconv.FormatInt(bound, 10)
	if offset > 0 {
		query += " OFFSET " + strconv.Itoa(offset)
	}
	// Union views delegate locking to the action's physical writes.
	if t.model.View == nil {
		query += my.targetLock(alias)
	}
	return query, nil
}

func (my *tableCompiler) targetLock(alias string) string {
	switch d := my.dialect.(type) {
	case interface{ LockRowsOf(string) string }:
		return d.LockRowsOf(alias)
	case lockingDialect:
		return d.LockRows()
	}
	return ""
}

func (my Action) selectedItems(e *Engine, p gql.ResolveParams, r Runner, q string, args []any) ([]any, error) {
	rows, err := r.QueryContext(p.Context, q, args...)
	if err != nil {
		return nil, e.failed(p.Context, err)
	}
	defer rows.Close()
	var items []any
	seen := map[string]bool{}
	var id string
	dest := make([]any, len(my.targets)+1)
	dest[0] = &id
	values := make([]sql.NullString, len(my.targets))
	for i := range values {
		dest[i+1] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, e.failed(p.Context, err)
		}
		if seen[id] {
			return nil, errors.New("action returned duplicate keys")
		}
		seen[id] = true
		item := map[string]any{"id": id}
		for i, f := range my.targets {
			if v := values[i]; v.Valid {
				item[f.name] = v.String
			} else if f.required {
				return nil, errors.New("change target unavailable")
			} else {
				item[f.name] = nil
			}
		}

		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, e.failed(p.Context, err)
	}
	return items, nil
}
