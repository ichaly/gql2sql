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
	"get": {Value: "get", Description: "目标键冲突时保留已有行，按读取权限返回。"},
}})

// A declared insert preset is required by authorize before any row is written.
// Keep physical columns for SQL and publish only the corresponding input names.
func (my *tableSchema) conflictDescription() string {
	m := my.model
	keys := map[string]catalog.UniqueKey{}
	for _, index := range m.conflictKeys {
		key := index.Columns
		fields := make([]string, 0, len(key))
		for _, f := range key {
			if f == m.Tenant {
				// Keep the physical key intact without publishing the tenant column.
				fields = append(fields, "租户（服务端）")
				continue
			}
			preset := slices.Contains(m.Presets, f)
			if m.exposed[f].scalar == nil || (!preset && !m.exposed[f].writable) || my.bindings[f] != "" || m.TextInputs[f].Resolve != nil || m.Arrays[f].Type != nil || m.exposed[f].scalar == jsonColumn {
				break
			}
			name := my.name(f)
			if preset {
				name += "（服务端）"
			}
			fields = append(fields, name)
		}
		if len(fields) == len(key) && len(fields) > 0 {
			slices.Sort(fields)
			keys[strings.Join(fields, " + ")] = index
		}
	}
	m.conflictKeys = nil
	if len(keys) == 0 {
		return "仅用于提供显式主键的单行 insert。其他约束错误仍会中止事务。"
	}
	names := sortedKeys(keys)
	for _, name := range names {
		m.conflictKeys = append(m.conflictKeys, keys[name])
	}
	return "仅单行 insert。显式主键优先。省略主键时必须完整提供且仅匹配一组非空唯一键：" + strings.Join(names, "、") + "。其他约束错误仍会中止事务。"
}

func (my *tableSchema) conflictTarget(items []any) (*catalog.UniqueKey, error) {
	if len(items) != 1 {
		return nil, errors.New("onConflict requires one row")
	}
	input, _ := items[0].(map[string]any)
	m := my.model
	if input[my.name(m.key)] != nil {
		return &catalog.UniqueKey{Columns: m.keys}, nil
	}
	var target *catalog.UniqueKey
	for i := range m.conflictKeys {
		index := &m.conflictKeys[i]
		if slices.ContainsFunc(index.Columns, func(f string) bool {
			return f != m.Tenant && input[my.name(f)] == nil && !slices.Contains(m.Presets, f)
		}) {
			continue
		}
		if target != nil {
			return nil, errors.New("ambiguous onConflict target")
		}
		target = index
	}
	if target == nil {
		return nil, errors.New("onConflict requires a primary or unique key")
	}
	return target, nil
}

func (my *tableSchema) mutation(e *Engine) gql.Field {
	m := my.model
	if e.readOnly || m.View != nil || m.key == "" {
		return gql.Field{}
	}
	args := gql.FieldConfigArgument{}
	key := m.columns[m.key]
	_, returnsKey := e.dialect.(interface{ ReturningKey(string) string })
	canGenerateKey := key.Generated || key.Default && returnsKey
	create := m.allows("create") && (m.discovered || len(m.Writable) > 0) && (canGenerateKey || m.hasSingleID())
	for name, c := range m.columns {
		if c.Required && !c.Default && !c.Generated && name != m.key && name != m.Tenant && !m.exposed[name].writable && !slices.Contains(m.Presets, name) && m.derivedSource(name) == "" {
			create = false
		}
	}
	update := m.allows("update") && len(m.Writable) > 0
	describe := func(f, description string) string {
		if a := m.Arrays[f]; a.Column != "" {
			target := my.relations[my.bindings[f]].target
			return "用可见记录的 " + target.model.typeName + "." + target.name(a.Column) + " 列表整体替换关联。"
		}
		return description
	}
	if create {
		row := gql.InputObjectConfigFieldMap{}
		mandatory := func(name string) bool { c := m.columns[name]; return c.Required && !c.Default }
		for _, f := range m.Writable {
			name, typ := my.writeInput(f, true)
			if mandatory(f) || slices.ContainsFunc(m.Derived[f].Columns, mandatory) {
				typ = required(typ)
			}
			row[name] = &gql.InputObjectFieldConfig{Type: typ, Description: describe(f, "写入 "+f+"。"+m.TextInputs[f].Description)}
		}
		if m.hasSingleID() {
			var typ gql.Input = gql.ID
			if !canGenerateKey {
				typ = required(typ)
			}
			row[my.name(m.key)] = &gql.InputObjectFieldConfig{Type: typ, Description: "新记录的主键。标为可选时可由数据库生成。"}
		}
		if len(row) > 0 {
			my.insertFields = row
			typ := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "InsertRow", Description: "新增记录。租户及行策略的固定值由服务端填写。", Fields: my.withChildren("")})
			my.insert = typ
			if _, ok := e.dialect.(catalog.ConflictGetter); ok && m.hasSingleID() && m.allows("list") {
				args["onConflict"] = inputArg(conflictMode, my.conflictDescription())
			}
			args["insert"] = inputArg(listOf(typ), "新增一条或多条记录并返回可见结果。批量新增可逐行省略可选字段，主键应全部显式提供或全部由数据库生成。")
			if update && m.hasSingleID() {
				upsertFields := maps.Clone(row)
				for _, f := range my.writeKeys {
					name, typ := my.writeInput(f, false)
					if _, mandatory := row[name].Type.(*gql.NonNull); mandatory {
						typ = required(typ)
					}
					upsertFields[name] = &gql.InputObjectFieldConfig{Type: typ, Description: describe(f, "绑定可见的关联记录。")}
				}
				upsertFields[my.name(m.key)] = &gql.InputObjectFieldConfig{Type: required(gql.ID), Description: "冲突目标，必须显式提供主键。"}
				upsert := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "UpsertRow", Description: "按主键写入一条记录。", Fields: upsertFields})
				args["upsert"] = inputArg(upsert, "按显式主键新增或更新记录，需要同时拥有创建和更新权限。")
			}
		}
	}
	if update {
		fields := gql.InputObjectConfigFieldMap{}
		for _, f := range m.Writable {
			name, typ := my.writeInput(f, false)
			fields[name] = &gql.InputObjectFieldConfig{Type: typ, Description: describe(f, "指定 "+f+" 的新值。"+m.TextInputs[f].Description)}
		}
		patch := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Patch", Description: "只更新提供的列。可空列可显式传 null 清空。", Fields: fields})
		args["update"] = inputArg(patch, "修改匹配记录并返回可读结果。")
		if m.hasSingleID() {
			if m.SortField != "" {
				args["moveTo"] = inputArg(gql.ID, "将 id 指定的记录移到目标记录的位置，按 "+my.name(m.SortField)+" 升序调整可读且可修改的记录。仅回读移动的记录。")
			}
			change := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Change", Fields: gql.InputObjectConfigFieldMap{
				"id":       {Type: required(gql.ID), Description: "待更新的记录主键。"},
				"patch":    {Type: required(patch), Description: "当前记录需要更新的列。"},
				"expected": {Type: my.where, Description: "该主键在更新前须满足的条件。任意一项不匹配时整批失败，检查先于根 where 筛选。"},
			}})
			args["changes"] = inputArg(listOf(change), "按主键批量设置不同的值，最多 200 项。可用 where 进一步筛选。重复或不可用的主键使整批失败。")
		}

	}
	if m.Delete && m.allows("delete") {
		args["delete"] = inputArg(gql.Boolean, "传 true 删除符合 where 的行；返回删除前可读的快照。")
	}
	if len(args) == 0 {
		return gql.Field{}
	}
	args["returnRows"] = &gql.ArgumentConfig{Type: gql.Boolean, DefaultValue: true, Description: "设为 false 时不回读记录，成功后返回空列表。不能与 orderBy、returning 或 onConflict 合用。"}
	if order := my.args["orderBy"]; order != nil {
		args["orderBy"] = inputArg(order.Type, "仅对返回的可见行排序，不影响写入范围和顺序。")
	}
	if args["update"] != nil || args["delete"] != nil {
		args["expectedCount"] = inputArg(gql.Int, "按 where 更新或删除时核对可写目标总数。须为正整数，超过 200 行仅允许 returnRows:false 且不含关联操作。")
		args["where"] = inputArg(my.where, "更新、删除时与 id 二选一。")
		if m.hasSingleID() {
			args["id"] = inputArg(gql.ID, "按主键更新或删除，与 where 二选一。")
		}
	}
	return gql.Field{Type: my.resultList, Args: args, Description: "选择一种写操作并返回可读行，支持选择普通字段和关联。多个 mutation 根字段按文档顺序执行，失败一起回滚。", Resolve: func(p gql.ResolveParams) (any, error) {
		return my.writeTable(e, p)
	}}
}

func (my *tableSchema) writeTable(e *Engine, p gql.ResolveParams) ([]map[string]any, error) {
	m := my.model
	runner := executionFrom(p.Context).runner
	var op string
	for _, key := range []string{"insert", "upsert", "update", "changes", "moveTo", "delete"} {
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
	discard := p.Args["returnRows"] == false
	if discard && (p.Args["orderBy"] != nil || p.Args["returning"] != nil || p.Args["onConflict"] != nil) {
		return nil, errors.New("returnRows:false conflicts with orderBy, returning or onConflict")
	}
	filter, hasWhere := p.Args["where"].(map[string]any)
	if err := checkSelector(p.Info, p.Args, true); err != nil {
		return nil, err
	}
	if p.Args["onConflict"] != nil && op != "insert" {
		return nil, errors.New("onConflict requires insert")
	}
	links, err := relationWrites(op, p.Args, 0)
	if err != nil {
		return nil, err
	}
	// Validate the input before writing. Resolve the child keys only after locking.
	var children []*relationWrite
	if returning, ok := p.Args["returning"].(map[string]any); ok {
		for name, writes := range links {
			if my.relations[name].target == my && writes[0].action != "related" {
				for i := range writes {
					children = append(children, &writes[i])
				}
			}
		}
		if len(children) == 0 || len(returning) == 0 {
			return nil, errors.New("returning requires a self attachment or detachment and a nonempty filter")
		}
	}
	expected, checked := p.Args["expectedCount"].(int)
	switch {
	case checked && (expected < 1 || !hasWhere || op != "update" && op != "delete"):
		return nil, errors.New("expectedCount requires a positive count and an update or delete with where")
	case expected > 200 && (!discard || len(links) > 0):
		return nil, errors.New("expectedCount above 200 requires returnRows:false without related writes")
	case op == "moveTo":
		return my.moveTo(e, p, runner)
	case op == "changes":
		return my.changeBatch(e, p, runner, filter, nil)
	}
	if id := p.Args["id"]; id != nil {
		filter = map[string]any{my.name(m.key): map[string]any{"eq": id}}
		hasWhere = true
	}
	if (op == "update" || op == "delete") != hasWhere {
		return nil, errors.New("update and delete require a selector, insert and upsert forbid one")
	}
	var ids []any
	var scopes []Grant
	if op == "insert" || op == "upsert" {
		items, _ := p.Args[op].([]any)
		if op == "upsert" {
			items = []any{p.Args[op]}
		}
		var target *catalog.UniqueKey
		var err error
		if p.Args["onConflict"] == "get" {
			target, err = my.conflictTarget(items)
			if err != nil {
				return nil, err
			}
		}
		batch := insertBatch{items: items, upsert: op == "upsert", target: target, discard: discard && len(links) == 0}
		ids, err = my.insertRows(e, p.Context, runner, &batch, 0)
		if err != nil {
			return nil, err
		}
		if len(links) > 0 {
			s := statement{dialect: e.dialect}
			s.match(m.key, ids[0])
			if _, err := my.updateRelated(p.Context, e, runner, &s, links, nil, ""); err != nil {
				return nil, err
			}
		}
		if target != nil && target.Columns[0] != m.key {
			return my.returnSelection(e, p, runner, ids, &batch, false)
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
		c := tableCompiler{engine: e, dialect: e.dialect}
		s := &c.statement
		used := map[string]bool{}
		cond, err := c.predicate(p.Context, my, e.dialect.Quote(m.Table), filter, used, 0, nil)
		if err != nil {
			return nil, err
		}
		g, err := e.authorize(p.Context, m, m.changeAccess(op, sortedKeys(used), patch, nil))
		if err != nil {
			return nil, err
		}
		if op == "update" && len(my.selfKeys) > 0 {
			if _, err := my.dependencies(e, p.Context, runner, []map[string]any{patch}, g.Tenant); err != nil {
				return nil, err
			}
		}
		s.conditions = []string{cond}
		s.restrict(g.Match)
		// A stale update must not consume a staged input or publish an object.
		if checked || len(links) > 0 || op == "update" && len(m.TextInputs) > 0 && my.bindWrites(patch) {
			if len(links) > 0 {
				ids, err = my.updateRelated(p.Context, e, runner, s, links, patch, g.Tenant)
			} else {
				limit := 0
				if checked {
					limit = expected + 1
				}
				ids, err = my.lockMatchingKeys(p.Context, e, runner, s, "", limit)
			}
			if err != nil {
				return nil, err
			}
			if checked && len(ids) != expected {
				return nil, errors.New("change target unavailable")
			}
			if len(ids) == 0 {
				return []map[string]any{}, nil
			}
		}
		if op == "update" && (len(my.objects) > 0 || len(my.rowWrites) > 0 || len(my.writeKeys) > 0 || len(m.TextInputs) > 0) {
			if err := my.bindRows(e, p.Context, runner, []map[string]any{patch}, 0, g.Tenant, nil); err != nil {
				return nil, err
			}
		}
		// Checked writes without a result already hold the complete target set.
		if !checked || !discard {
			if data, used, err := my.directChange(e, p, runner, op, patch, g, *s, ids); used || err != nil {
				return data, err
			}
		}
		if len(ids) == 0 {
			id := equalValue(filter[my.name(m.key)])
			if op == "update" && len(filter) == 1 && id != nil && !m.checksPatch(patch) {
				// No pre-read: restrict the returned key to the update grant as well.
				ids, scopes = []any{id}, []Grant{g}
			} else {
				ids, err = my.lockMatchingKeys(p.Context, e, runner, s, "", 0)
				if err != nil {
					return nil, err
				}
				if len(ids) == 0 {
					return []map[string]any{}, nil
				}
			}
		}
		var before []map[string]any
		if op == "delete" && !discard {
			before, err = my.returnRows(e, p, runner, ids)
			if err != nil {
				return nil, err
			}
		}
		if err := my.changeRows(p.Context, e, runner, op, patch, ids, g); err != nil {
			return nil, err
		}
		if op == "delete" && !discard {
			return before, nil
		}
	}
	for _, w := range children {
		ids = append(ids, w.ids...)
	}
	return my.returnRows(e, p, runner, ids, scopes...)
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

// Preserve a row for every authorized key, including those excluded by a batch filter.
func (my *tableSchema) lockMatchingKeys(ctx context.Context, e *Engine, runner Runner, s *statement, condition string, limit int) ([]any, error) {
	q := s.dialect.Quote
	key := q(my.model.key)
	if condition != "" {
		key = "CASE WHEN " + condition + " THEN " + key + " END"
	}
	return e.queryKeys(ctx, runner, my.model.lockQuery(s, key, limit), s.args, nil)
}

func (my *model) lockQuery(s *statement, projection string, limit int) string {
	query := "SELECT " + projection + " FROM " + catalog.TableSQL(s.dialect, my.Table) + s.where() + " ORDER BY " + s.dialect.Quote(my.key)
	if limit > 0 {
		query += " LIMIT " + fmt.Sprint(limit)
	}
	if lock, ok := s.dialect.(lockingDialect); ok && my.View == nil {
		query += lock.LockRows()
	}
	return query
}

func (my *Engine) queryKeys(ctx context.Context, runner Runner, query string, args, ids []any) ([]any, error) {
	var id any
	for err := range scanRows(ctx, runner, query, args, &id) {
		if err != nil {
			return nil, my.failed(ctx, err)
		}
		if b, ok := id.([]byte); ok {
			id = string(b)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (my *tableSchema) changeRows(ctx context.Context, e *Engine, runner Runner, op string, patch map[string]any, ids []any, g Grant) error {
	s := statement{dialect: e.dialect}
	query, err := my.changeSQL(ctx, &s, op, patch, g)
	if err != nil {
		return err
	}
	// Bind the patch once. Each chunk starts at the same placeholder offset.
	for part := range slices.Chunk(ids, 200) {
		batch := s
		matchIDs(&batch, my.model.key, part)
		batch.restrict(g.Match)
		if _, err := runner.ExecContext(ctx, query+batch.where(), batch.args...); err != nil {
			return e.failed(ctx, err)
		}
	}
	if op == "update" {
		trackWrites(ctx, my.model, ids, patch)
	}
	return nil
}

// Lock an existing, writable key before choosing the single write statement.
func (my *tableSchema) updateExisting(e *Engine, ctx context.Context, runner Runner, input map[string]any, defaulted []string) ([]any, error) {
	m := my.model
	patch := maps.Clone(input)
	for _, col := range defaulted {
		delete(patch, col)
	}
	delete(patch, m.key)
	grant, err := e.authorize(ctx, m, m.changeAccess("update", []string{m.key}, patch, nil))
	if err != nil {
		return nil, err
	}
	s := statement{dialect: e.dialect}
	s.match(m.key, input[m.key])
	s.restrict(grant.Match)
	ids, err := my.lockMatchingKeys(ctx, e, runner, &s, "", 0)
	if err == nil && len(ids) > 0 && len(patch) > 0 {
		err = my.changeRows(ctx, e, runner, "update", patch, ids, grant)
	}
	return ids, err
}

func (my *tableSchema) returnRows(e *Engine, p gql.ResolveParams, r Runner, ids []any, scopes ...Grant) ([]map[string]any, error) {
	return my.returnSelection(e, p, r, ids, nil, false, scopes...)
}

func (my *tableSchema) returnSelection(e *Engine, p gql.ResolveParams, r Runner, ids []any, conflict *insertBatch, keyed bool, scopes ...Grant) ([]map[string]any, error) {
	if p.Args["returnRows"] == false {
		return []map[string]any{}, nil
	}
	b := e.newReadBatch()
	c := &b.compiler
	c.affected = true
	if keyed {
		c.keyed = my.model.key
	}
	var args map[string]any
	if order, where := p.Args["orderBy"], p.Args["returning"]; order != nil || where != nil {
		args = map[string]any{"orderBy": order, "where": where}
	}
	return b.read(my, p, r, args, func(alias string, filters map[string]bool, _ *cursorGrants) (string, error) {
		// Authorize identical filter columns for a new row and a conflict.
		filters[my.model.key] = true
		var target []string
		if conflict != nil {
			target = conflict.target.Columns
		}
		for _, f := range target {
			if f != my.model.Tenant {
				filters[f] = true
			}
		}
		if len(ids) == 0 && len(target) > 0 {
			input := conflict.existing
			terms := make([]string, len(target))
			for i, f := range target {
				terms[i] = alias + "." + e.dialect.Quote(f) + "=" + c.bind(input[f])
			}
			return strings.Join(terms, " AND "), nil
		}
		where := []string{inList(&c.statement, alias+"."+e.dialect.Quote(my.model.key), ids)}
		for _, scope := range scopes {
			where = c.appendScope(where, alias+".", scope.Match)
		}
		return strings.Join(where, " AND "), nil
	})
}

func (my *model) prepareWrite(ctx context.Context, row, scope map[string]any, creating bool) error {
	if my.validateInput != nil {
		if err := my.validateInput(ctx, WriteInput{Creating: creating, values: row}); err != nil {
			return err
		}
	}
	for source, d := range my.Derived {
		value, ok := row[source]
		if !ok {
			continue
		}
		if fixesDerived(scope, d.Columns) {
			return errors.New("derived column conflicts with scope")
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

func (my *tableSchema) validatePatch(patch map[string]any, g Grant) error {
	for f := range patch {
		switch {
		case fixedColumn(g.Match, f):
			return fmt.Errorf("cannot assign scoped field %s", f)
		case !my.model.exposed[f].writable:
			return fmt.Errorf("field %s is not writable", f)
		case patch[f] == nil && my.model.columns[f].Required:
			return fmt.Errorf("field %s cannot be null", f)
		}
	}
	return nil
}

func (my *tableSchema) changeSQL(ctx context.Context, s *statement, op string, patch map[string]any, g Grant) (string, error) {
	table := catalog.TableSQL(s.dialect, my.model.Table)
	if op == "delete" {
		return "DELETE FROM " + table, nil
	}
	if err := my.validatePatch(patch, g); err != nil {
		return "", err
	}

	if err := my.model.prepareWrite(ctx, patch, g.Match, false); err != nil {
		return "", err
	}
	sets := sortedKeys(patch)
	for i, f := range sets {
		sets[i] = s.dialect.Quote(f) + "=" + s.assignment(my.model, f, patch[f])
	}
	return "UPDATE " + table + " SET " + strings.Join(sets, ","), nil
}

// A native RETURNING can deliver scalar rows directly if the write already
// enforces the read scope. Otherwise perform the authorized transactional read.
func (my *tableSchema) directChange(e *Engine, p gql.ResolveParams, r Runner, op string, patch map[string]any, grant Grant, s statement, locked []any) ([]map[string]any, bool, error) {
	m := my.model
	if op == "update" && m.checksPatch(patch) {
		return nil, false, nil
	}
	var keys, loaders []string
	discard := p.Args["returnRows"] == false
	if !discard {
		if _, ok := e.dialect.(interface{ ReturningKey(string) string }); !ok || p.Args["orderBy"] != nil || p.Args["returning"] != nil {
			return nil, false, nil
		}
		selected := fieldsFor(p.Info, my)
		delete(selected, "__typename")
		keys = sortedKeys(selected)
		for _, f := range keys {
			if m.exposed[f].scalar == nil || m.exposed[f].list || my.conditional(f, selected[f]) {
				return nil, false, nil
			}
			if m.TextInputs[f].Load != nil {
				loaders = append(loaders, f)
			}
		}
		read, err := e.authorize(p.Context, m, Access{Action: "list", Fields: keys, Reads: keys})
		if err != nil {
			return nil, true, err
		}
		if !reflect.DeepEqual(grant.Match, read.Match) {
			return nil, false, nil
		}
	}
	// Reuse the authorized predicate. Numbered binds retain their indexes.
	// Positional drivers need patch arguments before the WHERE arguments.
	var whereArgs []any
	if len(locked) > 0 {
		s = statement{dialect: e.dialect}
	} else if op == "update" && s.positional() {
		whereArgs, s.args = s.args, nil
	}
	query, err := my.changeSQL(p.Context, &s, op, patch, grant)
	if err != nil {
		return nil, true, err
	}
	if len(locked) > 0 {
		matchIDs(&s, m.key, locked)
		s.restrict(grant.Match)
	}
	s.args = append(s.args, whereArgs...)
	if discard {
		if _, err := r.ExecContext(p.Context, query+s.where(), s.args...); err != nil {
			return nil, true, e.failed(p.Context, err)
		}
		return []map[string]any{}, true, nil
	}
	names := mapSlice(keys, func(f string) string { return my.value(e.dialect, "", f) })
	if len(names) == 0 {
		names = []string{"1"}
		keys = []string{"_unit"}
	}
	rows, err := readRows(p.Context, r, query+s.where()+" RETURNING "+strings.Join(names, ","), s.args, keys)
	if err != nil {
		return nil, true, e.failed(p.Context, err)
	}
	return rows, true, e.loadFields(p.Context, m, r, rows, loaders)
}

// Parent links travel alongside the input so binding never mutates or
// copies a caller's nested input object.
type insertBatch struct {
	items    []any
	discard  bool
	upsert   bool
	target   *catalog.UniqueKey
	existing map[string]any // actual bound row on unique conflict, including presets
	parent   string
	links    []map[string]any
}

// A set of generated keys suffices for a root read. Nested inserts need
// exact per-input keys, since RETURNING does not promise input order.
func (my *tableSchema) insertRows(e *Engine, ctx context.Context, r Runner, batch *insertBatch, depth int) ([]any, error) {
	items, target := batch.items, batch.target
	if len(items) == 0 {
		return nil, errors.New("empty insert input")
	}
	m := my.model
	ids := make([]any, len(items))
	rows := make([]map[string]any, len(items))
	presets := make([]map[string]any, len(items))
	var tenant string
	hasChildren := false
	defaults, err := my.defaults(ctx)
	if err != nil {
		return nil, err
	}
	var defaulted []string
	for i, item := range items {
		input, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("expected an input object")
		}
		if !hasChildren && len(my.children) > 0 {
			for name, value := range input {
				if children, ok := value.([]any); ok && len(children) > 0 && my.children[name] != nil {
					hasChildren = true
					break
				}
			}
		}
		input = my.inputRow(input)
		if batch.parent != "" {
			input[batch.parent] = batch.links[i]
		}
		for col, value := range defaults {
			if _, supplied := input[col]; supplied {
				continue
			}
			if value == nil {
				return nil, batch.at(i, fmt.Errorf("invalid insert default for %s", my.name(col)))
			}
			input[col] = value
			if batch.upsert {
				defaulted = append(defaulted, col)
			}
		}
		if i > 0 && (input[m.key] == nil) != (rows[0][m.key] == nil) {
			return nil, batch.at(i, errors.New("bulk insert cannot mix supplied and generated keys"))
		}
		keys := m.inputNames(sortedKeys(input), input)
		g, err := e.authorize(ctx, m, Access{Action: "create", Fields: keys, Inputs: keys})
		if err != nil {
			return nil, batch.at(i, err)
		}
		if m.Tenant != "" {
			if i > 0 && tenant != g.Tenant {
				return nil, errors.New("inconsistent insert tenant")
			}
			tenant = g.Tenant
		}
		presets[i] = g.Match
		rows[i] = input
	}
	var order []int
	if len(my.selfKeys) > 0 {
		var err error
		order, err = my.dependencies(e, ctx, r, rows, tenant)
		if err != nil {
			return nil, err
		}
	}
	// A losing insert must not leave nested records or consume an upload.
	savepoint := false
	if target != nil {
		savepoint = my.bindWrites(rows[0])
		if savepoint {
			if _, err := r.ExecContext(ctx, "SAVEPOINT gql_insert"); err != nil {
				return nil, e.failed(ctx, err)
			}
		}
	}
	if err := my.bindRows(e, ctx, r, rows, depth, tenant, batch.at); err != nil {
		if _, located := err.(*inputError); !located && len(rows) == 1 {
			return nil, batch.at(0, err)
		}
		return nil, err
	}
	if batch.upsert {
		existing, err := my.updateExisting(e, ctx, r, rows[0], defaulted)
		if err != nil || len(existing) > 0 {
			return existing, err
		}
	}
	validate := m.validateRows != nil || len(m.Acyclic) > 0
	leaf := m.afterInsert == nil && !validate && !hasChildren && (batch.parent != "" || batch.discard)
	for i := range rows {
		if order != nil {
			i = order[i]
		}
		row := rows[i]
		if err := m.prepareWrite(ctx, row, presets[i], true); err != nil {
			return nil, batch.at(i, err)
		}
		maps.Copy(row, presets[i])
		ids[i] = row[m.key]
	}
	if order != nil {
		// Reuse the presets slice for dependency order. Keep explicit IDs
		// in input order for the next level of children.
		for i, index := range order {
			presets[i] = rows[index]
		}
		rows = presets
	}
	plan := insertPlan{model: m, target: target, savepoint: savepoint, leaf: leaf, paired: depth > 0 || hasChildren}
	// Only merge adjacent rows. Regrouping by shape would reorder generated
	// keys and self-references. Missing columns retain database defaults.
	for start := 0; start < len(rows); {
		cols := sortedKeys(rows[start])
		end := start + 1
		for end < len(rows) && sameInsertColumns(rows[end], cols) {
			end++
		}
		inserted, err := plan.write(e, ctx, r, rows[start:end], cols, ids[start:end:end])
		if err != nil {
			// A multi-row statement cannot identify the offending input.
			index := start
			if failure, ok := err.(*inputError); ok {
				index += failure.row
				err = failure.error
			} else if end != start+1 {
				return nil, err
			}
			if order != nil {
				index = order[index]
			}
			return nil, batch.at(index, err)
		}
		if !inserted {
			// A conflict reads the original row and skips all children.
			if target.Columns[0] != m.key {
				batch.existing = rows[0]
				return nil, nil
			}
			return ids, nil
		}
		start = end
	}
	if leaf {
		return nil, nil
	}
	trackWrites[any](ctx, m, ids, nil)
	if err := my.insertChildren(e, ctx, r, items, ids, depth); err != nil {
		return nil, err
	}
	if m.afterInsert != nil {
		if err := m.afterInsert(ctx, r, ids); err != nil {
			return nil, e.failed(ctx, err)
		}
	}
	return ids, nil
}

func sameInsertColumns(row map[string]any, cols []string) bool {
	return len(row) == len(cols) && !slices.ContainsFunc(cols, func(col string) bool {
		_, ok := row[col]
		return !ok
	})
}

type insertPlan struct {
	model     *model
	target    *catalog.UniqueKey
	savepoint bool
	leaf      bool // no key needed
	paired    bool // each generated key must match its input
}

// Reuse one statement shape for each contiguous group. When generated
// keys must be paired with inputs, issue the same single-row statement in order.
func (my insertPlan) write(e *Engine, ctx context.Context, r Runner, rows []map[string]any, cols []string, ids []any) (bool, error) {
	m, d := my.model, e.dialect
	returning, canReturn := d.(interface{ ReturningKey(string) string })
	generate := !my.leaf && ids[0] == nil
	size := len(rows)
	if len(cols) == 0 || generate && (!canReturn || my.paired) {
		size = 1
	}
	// Build the arguments once, independently of placeholder numbering.
	s := statement{dialect: d, args: make([]any, 0, len(rows)*len(cols))}
	for _, row := range rows {
		for _, col := range cols {
			s.args = append(s.args, s.columnArg(m, col, row[col]))
		}
	}
	sql := "INSERT INTO " + catalog.TableSQL(d, m.Table)
	if len(cols) > 0 {
		for i, f := range cols {
			cols[i] = d.Quote(f)
		}
		sql += " (" + strings.Join(cols, ",") + ") VALUES " + catalog.BindRows(d, size, len(cols), 0)
	} else if defaults, ok := d.(interface{ DefaultInsert(string) string }); ok {
		sql = defaults.DefaultInsert(m.Table)
	} else {
		sql += " DEFAULT VALUES"
	}
	var duplicate func(error) bool
	if my.target != nil {
		suffix, check := d.(catalog.ConflictGetter).ConflictGet(m.Table, *my.target)
		sql += suffix
		duplicate = check
	}
	if generate && canReturn {
		sql += returning.ReturningKey(m.key)
	}
	inserted := true
	for start := 0; start < len(rows); start += size {
		end := start + size
		args := s.args[start*len(cols) : end*len(cols)]
		var err error
		if generate && canReturn {
			var keys []any
			keys, err = e.queryKeys(ctx, r, sql, args, ids[:start])
			if err == nil && len(keys) != end {
				if my.target == nil || len(keys) != 0 {
					return false, errors.New("unexpected number of generated keys")
				}
				inserted = false
			}
		} else {
			result, failure := r.ExecContext(ctx, sql, args...)
			err = failure
			if err != nil && duplicate != nil && duplicate(err) {
				inserted, err = false, nil
			} else if err == nil && my.target != nil {
				var n int64
				n, err = result.RowsAffected()
				inserted = n > 0
			}
			if err == nil && inserted && generate {
				ids[start], err = result.LastInsertId()
			}
			if err != nil {
				err = e.failed(ctx, err)
			}
		}
		if err != nil {
			if size == 1 {
				err = &inputError{error: err, arg: "insert", row: start}
			}
			return false, err
		}
	}
	if my.savepoint {
		if !inserted {
			if _, err := r.ExecContext(ctx, "ROLLBACK TO SAVEPOINT gql_insert"); err != nil {
				return false, e.failed(ctx, err)
			}
		}
		if _, err := r.ExecContext(ctx, "RELEASE SAVEPOINT gql_insert"); err != nil {
			return false, e.failed(ctx, err)
		}
	}
	return inserted, nil
}
