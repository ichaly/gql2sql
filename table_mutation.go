package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

var conflictMode = gql.NewEnum(gql.EnumConfig{Name: "Conflict", Values: gql.EnumValueConfigMap{
	"get": {Value: "get", Description: "主键冲突时保留已有行，按读取权限返回。"},
}})

func (my *tableSchema) mutation(e *Engine) *gql.Field {
	m := my.model
	if m.View != nil || m.key == "" {
		return nil
	}
	args := gql.FieldConfigArgument{}
	key := m.columns[m.key]
	_, returnsKey := e.dialect.(interface{ ReturningKey(string) string })
	canGenerateKey := key.Generated || key.Default && returnsKey
	create := m.allows("create") && (m.discovered || len(m.Writable) > 0) && (canGenerateKey || m.types[m.key] != nil)
	for name, c := range m.columns {
		if c.Required && !c.Default && !c.Generated && name != m.key && name != m.Tenant && !slices.Contains(m.Writable, name) && !slices.Contains(m.Presets, name) && m.derivedSource(name) == "" {
			create = false
		}
	}
	update := m.allows("update") && len(m.Writable) > 0
	if create {
		row := gql.InputObjectConfigFieldMap{}
		mandatory := func(name string) bool { c := m.columns[name]; return c.Required && !c.Default }
		for _, f := range m.Writable {
			name, typ := my.writeInput(f, true)
			if mandatory(f) || slices.ContainsFunc(m.Derived[f].Columns, mandatory) {
				typ = required(typ)
			}
			row[name] = &gql.InputObjectFieldConfig{Type: typ, Description: "写入 " + f + "。" + m.TextInputs[f].Description}
		}
		if m.types[m.key] != nil {
			var typ gql.Input = gql.ID
			if !canGenerateKey {
				typ = required(typ)
			}
			row[my.names[m.key]] = &gql.InputObjectFieldConfig{Type: typ, Description: "新记录的主键。标为可选时可由数据库生成，批量插入须逐行提供。"}
		}
		if len(row) > 0 {
			typ := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "InsertRow", Description: "新增记录。租户及行策略的固定值由服务端填写。", Fields: row})
			my.insert = typ
			if _, ok := e.dialect.(catalog.ConflictGetter); ok && m.types[m.key] != nil && m.allows("list") {
				args["onConflict"] = inputArg(conflictMode, "仅用于提供显式主键的单行 insert。其他约束错误仍会中止事务。")
			}
			args["insert"] = inputArg(gql.NewList(required(typ)), "新增一条或多条记录并返回可见结果。批量插入须统一提供列并为每行提供主键，以便三库均能精确回读。")
			if update && m.types[m.key] != nil {
				upsertFields := maps.Clone(row)
				for _, f := range my.writeKeys {
					name, typ := my.writeInput(f, false)
					if _, mandatory := row[name].Type.(*gql.NonNull); mandatory {
						typ = required(typ)
					}
					upsertFields[name] = &gql.InputObjectFieldConfig{Type: typ, Description: "绑定可见的关联记录。"}
				}
				upsertFields[my.names[m.key]] = &gql.InputObjectFieldConfig{Type: required(gql.ID), Description: "冲突目标，必须显式提供主键。"}
				upsert := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "UpsertRow", Description: "按主键写入一条记录。", Fields: upsertFields})
				args["upsert"] = inputArg(upsert, "按显式主键新增或更新记录，需要同时拥有创建和更新权限。")
			}
		}
	}
	if update {
		fields := gql.InputObjectConfigFieldMap{}
		for _, f := range m.Writable {
			name, typ := my.writeInput(f, false)
			fields[name] = &gql.InputObjectFieldConfig{Type: typ, Description: "指定 " + f + " 的新值。" + m.TextInputs[f].Description}
		}
		patch := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Patch", Description: "只更新提供的列。可空列可显式传 null 清空。", Fields: fields})
		args["update"] = inputArg(patch, "修改匹配记录并返回可读结果。")
		if m.types[m.key] != nil {
			change := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Change", Fields: gql.InputObjectConfigFieldMap{
				"id":    {Type: required(gql.ID), Description: "待更新的记录主键。"},
				"patch": {Type: required(patch), Description: "当前记录需要更新的列。"},
			}})
			args["changes"] = inputArg(gql.NewList(required(change)), "按主键批量设置不同的值，最多 200 项。重复或不可用的主键使整批失败。")
		}

	}
	if m.Delete && m.allows("delete") {
		args["delete"] = inputArg(gql.Boolean, "传 true 删除符合 where 的行；返回删除前可读的快照。")
	}
	if len(args) == 0 {
		return nil
	}
	if args["update"] != nil || args["delete"] != nil {
		args["where"] = inputArg(my.where, "更新、删除时与 id 二选一。")
		if m.types[m.key] != nil {
			args["id"] = inputArg(gql.ID, "按主键更新或删除，与 where 二选一。")
		}
	}
	return &gql.Field{Type: required(gql.NewList(required(my.row))), Args: args, Description: "选择一种写操作并返回可读行，支持选择普通字段和关联。多个 mutation 根字段按文档顺序执行，失败一起回滚。", Resolve: func(p gql.ResolveParams) (any, error) {
		return my.writeTable(e, p)
	}}
}

func (my *tableSchema) writeTable(e *Engine, p gql.ResolveParams) ([]map[string]any, error) {
	m := my.model
	runner := p.Context.Value(executionKey{}).(execution).runner
	var op string
	for _, key := range []string{"insert", "upsert", "update", "changes", "delete"} {
		if _, ok := p.Args[key]; ok {
			if op != "" {
				return nil, errors.New("choose exactly one mutation operation")
			}
			op = key
		}
	}
	if op == "" {
		return nil, errors.New("choose exactly one mutation operation")
	}
	filter, hasWhere := p.Args["where"].(map[string]any)
	if err := checkID(p.Info, p.Args, true); err != nil {
		return nil, err
	}
	if id := p.Args["id"]; id != nil {
		filter = map[string]any{my.names[m.key]: map[string]any{"eq": id}}
		hasWhere = true
	}
	if (op == "update" || op == "delete") != hasWhere {
		return nil, errors.New("where is required only for update and delete")
	}
	if op == "changes" {
		return my.changeBatch(e, p, runner)
	}
	if p.Args["onConflict"] != nil && op != "insert" {
		return nil, errors.New("onConflict requires insert")
	}
	var ids []any
	if op == "insert" || op == "upsert" {
		items, _ := p.Args[op].([]any)
		if op == "upsert" {
			items = []any{p.Args[op]}
		}
		if p.Args["onConflict"] == "get" {
			if len(items) != 1 {
				return nil, errors.New("onConflict requires one row")
			}
			op = "get"
		}
		var err error
		ids, err = my.insertRows(e, p.Context, runner, items, op, 0)
		if err != nil {
			return nil, err
		}
	} else {
		if op == "delete" && p.Args["delete"] != true {
			return nil, errors.New("delete must be true")
		}
		patch, _ := p.Args["update"].(map[string]any)
		patch = my.inputRow(patch)
		if op == "update" && len(patch) == 0 {
			return nil, errors.New("empty update")
		}
		c := tableCompiler{engine: e, statement: statement{dialect: e.dialect}}
		s := &c.statement
		used := map[string]bool{}
		cond, err := c.predicate(p.Context, my, e.dialect.Quote(m.Table), filter, used, 0)
		if err != nil {
			return nil, err
		}
		inputs, filters := m.inputNames(slices.Sorted(maps.Keys(patch)), patch), slices.Sorted(maps.Keys(used))
		g, err := e.authorize(p.Context, m, Access{Action: op, Inputs: inputs, Filters: filters, Fields: slices.Concat(inputs, filters)})
		if err != nil {
			return nil, err
		}
		if op == "update" && len(my.selfKeys) > 0 {
			if _, err := my.dependencies(e, p.Context, runner, []map[string]any{patch}); err != nil {
				return nil, err
			}
		}
		s.conditions = []string{cond}
		s.restrict(g.Match)
		// A stale update must not consume a staged input or publish an object.
		if op == "update" && len(m.TextInputs) > 0 && my.bindWrites(patch) {
			ids, err = my.lockKeys(p.Context, e, runner, s)
			if err != nil {
				return nil, err
			}
			if len(ids) == 0 {
				return []map[string]any{}, nil
			}
		}
		if op == "update" && (len(my.objects) > 0 || len(my.writeKeys) > 0 || len(m.TextInputs) > 0) {
			if err := my.bindRows(e, p.Context, runner, []map[string]any{patch}, 0); err != nil {
				return nil, err
			}
		}
		if data, used, err := my.directChange(e, p, runner, op, patch, g, filter, ids); used || err != nil {
			return data, err
		}
		if len(ids) == 0 {
			if op == "update" && len(filter) == 1 {
				if k, ok := filter[my.names[m.key]].(map[string]any); ok && len(k) == 1 && k["eq"] != nil {
					ids := []any{k["eq"]}
					if err := my.changeRows(p.Context, e, runner, op, patch, ids, g); err != nil {
						return nil, err
					}
					return my.returnRows(e, p, runner, ids, g)
				}
			}
			ids, err = my.lockKeys(p.Context, e, runner, s)
			if err != nil {
				return nil, err
			}
			if len(ids) == 0 {
				return []map[string]any{}, nil
			}
		}
		var before []map[string]any
		if op == "delete" {
			before, err = my.returnRows(e, p, runner, ids)
			if err != nil {
				return nil, err
			}
		}
		if err := my.changeRows(p.Context, e, runner, op, patch, ids, g); err != nil {
			return nil, err
		}
		if op == "delete" {
			return before, nil
		}
	}
	return my.returnRows(e, p, runner, ids)
}

// bindWrites reports whether binding may change state before the main write.
func (my *tableSchema) bindWrites(row map[string]any) bool {
	for col, v := range row {
		link, _ := v.(map[string]any)
		if v != nil && (my.model.TextInputs[col].Resolve != nil || my.bindings[col] != "" && link["insert"] != nil) {
			return true
		}
	}
	return false
}

func (my *tableSchema) lockKeys(ctx context.Context, e *Engine, runner Runner, s *statement) ([]any, error) {
	q := s.dialect.Quote
	query := "SELECT " + q(my.model.key) + " FROM " + catalog.TableSQL(e.dialect, my.model.Table) + s.where() + " ORDER BY " + q(my.model.key)
	if lock, ok := s.dialect.(interface{ LockRows() string }); ok {
		query += lock.LockRows()
	}
	rows, err := runner.QueryContext(ctx, query, s.args...)
	if err != nil {
		return nil, e.failed(ctx, err)
	}
	defer rows.Close()
	var ids []any
	for rows.Next() {
		var id any
		if err := rows.Scan(&id); err != nil {
			return nil, e.failed(ctx, err)
		}
		if b, ok := id.([]byte); ok {
			id = string(b)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (my *tableSchema) changeRows(ctx context.Context, e *Engine, runner Runner, op string, patch map[string]any, ids []any, g Grant) error {
	s := statement{dialect: e.dialect}
	query := "DELETE FROM " + catalog.TableSQL(e.dialect, my.model.Table)
	if op == "update" {
		sets, err := my.assign(&s, patch, g)
		if err != nil {
			return err
		}
		query = "UPDATE " + catalog.TableSQL(e.dialect, my.model.Table) + " SET " + sets
	}
	matchIDs(&s, my.model.key, ids)
	s.restrict(g.Match)
	if _, err := runner.ExecContext(ctx, query+s.where(), s.args...); err != nil {
		return e.failed(ctx, err)
	}
	return nil
}

// Lock an existing, writable key before choosing the single write statement.
func (my *tableSchema) updateExisting(e *Engine, ctx context.Context, runner Runner, input map[string]any) ([]any, error) {
	m := my.model
	patch := maps.Clone(input)
	delete(patch, m.key)
	fields := m.inputNames(slices.Sorted(maps.Keys(patch)), patch)
	grant, err := e.authorize(ctx, m, Access{Action: "update", Inputs: fields, Filters: []string{m.key}, Fields: append(slices.Clone(fields), m.key)})
	if err != nil {
		return nil, err
	}
	s := statement{dialect: e.dialect}
	s.match(m.key, "=", input[m.key])
	s.restrict(grant.Match)
	ids, err := my.lockKeys(ctx, e, runner, &s)
	if err == nil && len(ids) > 0 && len(patch) > 0 {
		err = my.changeRows(ctx, e, runner, "update", patch, ids, grant)
	}
	return ids, err
}

func (my *tableSchema) returnRows(e *Engine, p gql.ResolveParams, r Runner, ids []any, scopes ...Grant) ([]map[string]any, error) {
	b := e.readContext(p.Context).Value(batchKey{}).(*readBatch)
	c := b.compiler
	c.affected = true
	root, err := c.selectRows(my, p, nil, 0, func(alias string, filters map[string]bool) (string, error) {
		filters[my.model.key] = true
		params := make([]string, len(ids))
		for i, id := range ids {
			params[i] = c.bind(id)
		}
		where := []string{alias + "." + e.dialect.Quote(my.model.key) + " IN (" + strings.Join(params, ",") + ")"}
		for _, scope := range scopes {
			where = append(where, c.scope(alias, scope)...)
		}
		return strings.Join(where, " AND "), nil
	})
	if err != nil {
		return nil, err
	}
	b.roots = []rootSelection{root}
	if err := b.fetch(p.Context, r); err != nil {
		return nil, err
	}
	return b.values[0].([]map[string]any), nil
}

func (my *model) derive(row, scope map[string]any) error {
	for source, d := range my.Derived {
		value, ok := row[source]
		if !ok {
			continue
		}
		for _, name := range d.Columns {
			if _, fixed := scope[name]; fixed {
				return errors.New("derived column conflicts with scope")
			}
		}
		values, err := d.Compute(value)
		if err != nil || len(values) != len(d.Columns) {
			return fmt.Errorf("invalid value for %s", source)
		}
		for _, name := range d.Columns {
			value, ok := values[name]
			if !ok || value == nil && my.columns[name].Required {
				return fmt.Errorf("invalid derived column %s", name)
			}
			row[name] = value
		}
	}
	for f, input := range my.TextInputs {
		if input.Key != nil && row[f] != nil {
			row[f] = input.Key(row[f].(string))
		}
	}
	return nil
}

func (my *tableSchema) validatePatch(rows []map[string]any, g Grant) error {
	for _, patch := range rows {
		for f := range patch {
			if _, scoped := g.Match[f]; scoped {
				return fmt.Errorf("cannot assign scoped field %s", f)
			}
			if !slices.Contains(my.model.Writable, f) {
				return fmt.Errorf("field %s is not writable", f)
			}
			if patch[f] == nil && my.model.columns[f].Required {
				return fmt.Errorf("field %s cannot be null", f)
			}
		}
	}
	return nil
}

func (my *tableSchema) assign(s *statement, patch map[string]any, g Grant) (string, error) {
	if err := my.validatePatch([]map[string]any{patch}, g); err != nil {
		return "", err
	}

	if err := my.model.derive(patch, g.Match); err != nil {
		return "", err
	}
	var sets []string
	for _, f := range slices.Sorted(maps.Keys(patch)) {
		sets = append(sets, s.dialect.Quote(f)+"="+s.assignment(my.model, f, patch[f]))
	}
	return strings.Join(sets, ","), nil
}

// A native RETURNING can deliver scalar rows directly if the write already
// enforces the read scope. Otherwise perform the authorized transactional read.
func (my *tableSchema) directChange(e *Engine, p gql.ResolveParams, r Runner, op string, patch map[string]any, grant Grant, filter map[string]any, locked []any) ([]map[string]any, bool, error) {
	if _, ok := e.dialect.(interface{ ReturningKey(string) string }); !ok {
		return nil, false, nil
	}
	m := my.model
	selected := my.selected(p.Info)
	delete(selected, "__typename")
	keys := slices.Sorted(maps.Keys(selected))
	for _, f := range keys {
		if m.types[f] == nil {
			return nil, false, nil
		}
	}
	read, err := e.authorize(p.Context, m, Access{Action: "list", Fields: keys, Reads: keys})
	if err != nil {
		return nil, true, err
	}
	if !reflect.DeepEqual(grant.Match, read.Match) {
		return nil, false, nil
	}
	c := tableCompiler{engine: e, statement: statement{dialect: e.dialect}}
	table := catalog.TableSQL(e.dialect, m.Table)
	query := "DELETE FROM " + table
	if op == "update" {
		sets, err := my.assign(&c.statement, patch, grant)
		if err != nil {
			return nil, true, err
		}
		query = "UPDATE " + table + " SET " + sets
	}
	if len(locked) > 0 {
		matchIDs(&c.statement, m.key, locked)
	} else {
		term, err := c.predicate(p.Context, my, table, filter, map[string]bool{}, 0)
		if err != nil {
			return nil, true, err
		}
		c.conditions = []string{term}
	}
	c.restrict(grant.Match)
	names := make([]string, len(keys))
	for i, f := range keys {
		names[i] = my.value(e.dialect, "", f)
	}
	if len(names) == 0 {
		names = []string{"1"}
		keys = []string{"_unit"}
	}
	rows, err := readRows(p.Context, r, query+c.where()+" RETURNING "+strings.Join(names, ","), c.args, keys)
	if err != nil {
		return nil, true, e.failed(p.Context, err)
	}
	return rows, true, e.loadFields(p.Context, m, r, rows, selected)
}

// Re-identify bulk inserts by supplied keys, including on databases whose
// driver only returns the first generated ID. Never infer consecutive IDs.
func (my *tableSchema) insertRows(e *Engine, ctx context.Context, r Runner, items []any, op string, depth int) ([]any, error) {
	if len(items) == 0 {
		return nil, errors.New("empty insert input")
	}
	m := my.model
	var cols, tuples []string
	ids := make([]any, len(items))
	s := statement{dialect: e.dialect}
	q := s.dialect.Quote
	rows := make([]map[string]any, len(items))
	presets := make([]map[string]any, len(items))
	for i, item := range items {
		input, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("expected an input object")
		}
		input = my.inputRow(input)
		if input[m.key] == nil && len(items) > 1 {
			return nil, errors.New("each bulk insert row requires an explicit primary key")
		}
		keys := m.inputNames(slices.Sorted(maps.Keys(input)), input)
		g, err := e.authorize(ctx, m, Access{Action: "create", Fields: keys, Inputs: keys})
		if err != nil {
			return nil, err
		}
		for k := range g.Match {
			if _, ok := input[k]; ok {
				return nil, fmt.Errorf("cannot assign scoped field %s", k)
			}
		}
		presets[i] = g.Match
		rows[i] = input
	}
	var order []int
	if len(my.selfKeys) > 0 {
		var err error
		order, err = my.dependencies(e, ctx, r, rows)
		if err != nil {
			return nil, err
		}
	}
	// A losing insert must not leave nested records or consume an upload.
	savepoint := false
	if op == "get" {
		if rows[0][m.key] == nil {
			return nil, errors.New("onConflict requires an explicit primary key")
		}
		savepoint = my.bindWrites(rows[0])
		if savepoint {
			if _, err := r.ExecContext(ctx, "SAVEPOINT gql_insert"); err != nil {
				return nil, e.failed(ctx, err)
			}
		}
	}
	if err := my.bindRows(e, ctx, r, rows, depth); err != nil {
		return nil, err
	}
	if op == "upsert" {
		existing, err := my.updateExisting(e, ctx, r, rows[0])
		if err != nil || len(existing) > 0 {
			return existing, err
		}
	}
	for i := range rows {
		if order != nil {
			i = order[i]
		}
		row := rows[i]
		if err := m.derive(row, presets[i]); err != nil {
			return nil, err
		}
		maps.Copy(row, presets[i])
		ids[i] = row[m.key]

		keys := slices.Sorted(maps.Keys(row))
		if cols == nil {
			cols = keys
		} else if !slices.Equal(cols, keys) {
			return nil, errors.New("bulk insert rows must supply the same columns")
		}
		params := make([]string, len(cols))
		for i, f := range cols {
			value := row[f]
			if patch, ok := value.(jsonPatch); ok {
				value = jsonParameter(patch)
			}
			params[i] = s.bindColumn(m, f, value)
		}
		tuples = append(tuples, "("+strings.Join(params, ",")+")")
	}
	for i, f := range cols {
		cols[i] = q(f)
	}
	sql := "INSERT INTO " + catalog.TableSQL(e.dialect, m.Table) + " (" + strings.Join(cols, ",") + ") VALUES " + strings.Join(tuples, ",")
	if len(cols) == 0 {
		sql = "INSERT INTO " + catalog.TableSQL(e.dialect, m.Table) + " DEFAULT VALUES"
		if d, ok := e.dialect.(interface{ DefaultInsert(string) string }); ok {
			sql = d.DefaultInsert(m.Table)
		}
	}
	if d, ok := e.dialect.(interface{ ReturningKey(string) string }); ok && ids[0] == nil {
		rows, err := readRows(ctx, r, sql+d.ReturningKey(m.key), s.args, []string{m.key})
		if err != nil {
			return nil, e.failed(ctx, err)
		}
		if len(rows) != 1 {
			return nil, errors.New("insert did not return one primary key")
		}
		ids[0] = rows[0][m.key]
		return ids, nil
	}
	var duplicate func(error) bool
	if op == "get" {
		var suffix string
		suffix, duplicate = e.dialect.(catalog.ConflictGetter).ConflictGet(m.Table, m.key)
		sql += suffix
	}
	result, err := r.ExecContext(ctx, sql, s.args...)
	if err != nil && duplicate != nil && duplicate(err) {
		result, err = nil, nil
	}
	if err == nil && savepoint {
		var inserted int64
		if result != nil {
			inserted, err = result.RowsAffected()
		}
		if err == nil && inserted == 0 {
			_, err = r.ExecContext(ctx, "ROLLBACK TO SAVEPOINT gql_insert")
		}
		if err == nil {
			_, err = r.ExecContext(ctx, "RELEASE SAVEPOINT gql_insert")
		}
	}
	if err == nil && ids[0] == nil {
		ids[0], err = result.LastInsertId()
	}
	if err != nil {
		return nil, e.failed(ctx, err)
	}
	return ids, nil
}
