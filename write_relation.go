package gql2sql

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/gqlerrors"
)

// Each writable relation replaces its raw foreign key in mutation inputs.
// Resolve the insert type lazily so schema construction is order independent.
func (my *tableSchema) writeInput(column string, create bool) (string, gql.Input) {
	if my.model.jsonRowInputs[column] != nil {
		name := my.name(column)
		return name, my.relations[name].target.embedded.input
	}
	if typ := my.model.TextInputs[column].Type; typ != nil {
		return my.name(column), typ
	}
	if obj, ok := my.objects[column]; ok {
		if create {
			return my.name(column), obj.input
		}
		return obj.merge, obj.update
	}
	name := my.bindings[column]
	if a := my.model.Arrays[column]; a.Type != nil {
		name = cmp.Or(name, my.name(column))
		return name, listOf(a.Type)
	}
	if name == "" {
		return my.name(column), my.model.exposed[column].scalar
	}
	target := my.relations[name].target
	slot, suffix := &target.connect, "Connect"
	if create {
		slot, suffix = &target.link, "Link"
	}
	if *slot == nil {
		*slot = gql.NewInputObject(gql.InputObjectConfig{Name: target.model.typeName + suffix, Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
			fields := gql.InputObjectConfigFieldMap{
				"connect":  {Type: gql.ID, Description: "绑定已存在且可见的目标主键。"},
				"where":    {Type: target.where, Description: "按条件绑定唯一可见目标，不能同时传入其他操作。"},
				"expected": {Type: target.where, Description: "仅用于 connect。目标行必须同时满足此条件和服务端授权。"},
			}
			if create && target.insert != nil {
				fields["insert"] = &gql.InputObjectFieldConfig{Type: target.insert, Description: "在同一事务中新增目标记录并绑定，与 connect 和 expected 互斥。"}
			}
			return fields
		})})
	}
	return name, *slot
}

// Build one input per reverse edge. Each level references the same edge
// types, even when a path returns to a previously visited table.
func (my *tableSchema) addChildren() {
	parent := my.write.Args
	if parent == nil || my.insertFields == nil && parent["changes"] == nil {
		return
	}
	var attach, detach gql.InputObjectConfigFieldMap
	for name, rel := range my.relations {
		if !rel.list || rel.array != noArray || rel.pivot != nil || len(rel.keys) != 1 || rel.keys[0].parent != my.model.key {
			continue
		}
		target := rel.target
		fk := rel.keys[0].child
		back := target.bindings[fk]
		if target.write.Args["changes"] != nil && my.model.allows("list") && my.model.hasSingleID() && (back != "" || target == my && slices.Contains(my.selfKeys, fk)) {
			ensureMap(&attach)[name] = &gql.InputObjectFieldConfig{Type: target.attachment(), Description: "将已有记录绑定至父记录，任一不可用时回滚。"}
			if target == my {
				parent["returning"] = inputArg(my.where, "自关联 attach 或 detach 后，从本次写入的父行及移入、移出的子行中筛选回读结果。省略时只返回父行。")
			}
			if parent["changes"] != nil && !target.model.columns[fk].Required {
				ensureMap(&detach)[name] = &gql.InputObjectFieldConfig{Type: target.attachment(), Description: "仅清空当前父记录下指定子记录的外键。"}
			}
		}
		if my.insertFields == nil || back == "" || target.relations[back].reverse != name || len(target.insertFields) < 2 {
			continue
		}
		typ := gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "Nested" + strcase.ToPascal(name) + "Row", Fields: target.withChildren(back)})
		ensureMap(&my.children)[name] = &gql.InputObjectFieldConfig{Type: listOf(typ), Description: "同一事务批量新增子记录，自动绑定父键。每个关联最多 200 条，可逐行省略可选字段。"}
	}
	if len(attach) > 0 {
		parent["attach"] = inputArg(gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "Attachments", Fields: attach}), "配合单条 insert 或按 id 更新，移入已有子记录。不能与 onConflict 同用，自关联要求父记录保持为根节点。")
	}
	if len(detach) > 0 {
		parent["detach"] = inputArg(gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "Detachments", Fields: detach}), "配合按 id 更新，移出当前子记录。与 attach 同用时主键不得重叠。")
	}
}

func (my *tableSchema) attachment() *gql.InputObject {
	if my.attachInput == nil {
		my.attachInput = gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "Attach", Fields: gql.InputObjectConfigFieldMap{
			"ids":           {Type: listOf(gql.ID), Description: "已有记录的主键，1 至 200 个，不可重复。"},
			"where":         {Type: my.where, Description: "按条件选取 1 至 200 条可写记录，与 ids、expected 互斥。"},
			"expectedCount": {Type: gql.Int, Description: "要求 where 匹配的数量与此值相同，否则整次回滚。"},
			"expected":      {Type: my.where, Description: "每条记录在换绑前都必须满足的条件。"},
		}})
	}
	return my.attachInput
}

func (my *tableSchema) withChildren(back string) gql.InputObjectConfigFieldMapThunk {
	return func() gql.InputObjectConfigFieldMap {
		if back == "" && len(my.children) == 0 {
			return my.insertFields
		}
		fields := maps.Clone(my.insertFields)
		delete(fields, back)
		maps.Copy(fields, my.children)
		return fields
	}
}

// The response path still names the mutation. Keep the input location
// separate and translate flattened indexes only when a write fails.
type inputError struct {
	error
	arg  string
	row  int
	tail []any
}

func (my *inputError) Unwrap() error { return my.error }

func (my *inputError) Extensions() map[string]any {
	fields := map[string]any{}
	maps.Copy(fields, gqlerrors.FormatError(my.error).Extensions)
	path := []any{my.arg}
	if my.row >= 0 {
		path = append(path, my.row)
	}
	fields["inputPath"] = append(path, my.tail...)
	return fields
}

func (my *insertBatch) at(row int, err error) error {
	if my.upsert {
		return err
	}
	return &inputError{error: err, arg: "insert", row: row}
}

func (my *tableSchema) insertChildren(e *Engine, ctx context.Context, r Runner, items, ids []any, depth int) error {
	if len(my.children) == 0 {
		return nil
	}
	var batches map[string]*insertBatch
	for i, item := range items {
		for name, v := range item.(map[string]any) {
			children, _ := v.([]any)
			if len(children) == 0 || my.children[name] == nil {
				continue
			}
			batch := batches[name]
			if batch == nil {
				batch = &insertBatch{parent: my.relations[name].keys[0].child}
				ensureMap(&batches)[name] = batch
			}
			if len(batch.items)+len(children) > 200 {
				return errors.New("at most 200 children per relation")
			}
			batch.items = append(batch.items, children...)
			link := map[string]any{"connect": ids[i]}
			for range children {
				batch.links = append(batch.links, link)
			}
		}
	}
	for _, name := range sortedKeys(batches) {
		if _, err := my.relations[name].target.insertRows(e, ctx, r, batches[name], depth+1); err != nil {
			if failure, ok := err.(*inputError); ok {
				offset := failure.row
				for i, item := range items {
					children, _ := item.(map[string]any)[name].([]any)
					if offset < len(children) {
						failure.row = i
						failure.tail = append([]any{name, offset}, failure.tail...)
						return failure
					}
					offset -= len(children)
				}
				return failure.error
			}
			return err
		}
	}
	return nil
}

// Only local input failures have a row. Shared authorization and target
// checks must never single out an item in a batch.
type rowLocator struct {
	table  *tableSchema
	tenant string
	at     func(int, error) error
}

func (my rowLocator) field(i int, column string, err error) error {
	if my.at == nil {
		return err
	}
	located := my.at(i, err)
	if issue, ok := located.(*inputError); ok {
		name, _ := my.table.writeInput(column, issue.arg == "insert")
		issue.tail = append(issue.tail, name)
	}
	return located
}

// Resolve all rows for one relation in a batch on the caller's transaction.
func (my *tableSchema) bindRows(e *Engine, ctx context.Context, r Runner, rows []map[string]any, depth int, tenant string, at func(int, error) error) error {
	locate := rowLocator{my, tenant, at}
	if depth > 8 {
		return errors.New("nested insert depth exceeds 8")
	}
	for col := range my.objects {
		for i, row := range rows {
			if patch, ok := row[col].(jsonPatch); ok && len(patch) == 0 {
				if patch == nil {
					return locate.field(i, col, errors.New("removeKeys requires a nonempty list disjoint from assigned keys"))
				}
				return locate.field(i, col, errors.New("JSON input requires at least one key"))
			}
		}
	}
	for _, child := range my.rowWrites {
		if err := child.bindJSONRows(ctx, e, r, rows, locate); err != nil {
			return err
		}
	}
	for name, input := range my.model.TextInputs {
		if input.Resolve == nil {
			continue
		}
		for i, row := range rows {
			if row[name] == nil {
				continue
			}
			text, ok := row[name].(string)
			if _, object := input.Type.(*gql.InputObject); object {
				raw, err := json.Marshal(row[name])
				if err != nil {
					return locate.field(i, name, err)
				}
				text = string(raw)
			} else if !ok {
				return locate.field(i, name, fmt.Errorf("invalid value for %s", name))
			}
			value, err := input.Resolve(ctx, r, text)
			if err != nil {
				return locate.field(i, name, fmt.Errorf("invalid value for %s", name))
			}
			row[name] = value
		}
	}
	for _, column := range my.writeKeys {
		rel := my.relations[my.bindings[column]]
		target, key := rel.target, rel.keys[0].child
		ids := map[string]bool{}
		guards := tableCompiler{engine: e, dialect: e.dialect}
		var filters map[string]bool
		var indexes []int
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
					return locate.field(i, column, errors.New("expected relation keys"))
				}
				for _, key := range list {
					ids[fmt.Sprint(key)] = true
				}
				continue
			}
			input, ok := value.(map[string]any)
			_, guarded := input["expected"]
			if !ok || len(input) != 1 && !(guarded && len(input) == 2 && input["connect"] != nil) {
				return locate.field(i, column, errors.New("choose exactly one relation operation"))
			}
			switch {
			case input["where"] != nil:
				indexes = append(indexes, i)
			case input["connect"] != nil:
				if expected, ok := input["expected"].(map[string]any); ok {
					if filters == nil {
						filters = map[string]bool{key: true}
					}
					q := e.dialect.Quote
					id := guards.bind(input["connect"])
					match, err := guards.predicate(ctx, target, q(target.model.Table), expected, filters, 0, nil)
					if err != nil {
						return locate.field(i, column, err)
					}
					// Repeated references to a key must satisfy every expectation.
					guards.conditions = append(guards.conditions, "("+q(key)+"<>"+id+" OR "+match+")")
				}
				row[column] = input["connect"]
				ids[fmt.Sprint(row[column])] = true
			case input["insert"] != nil:
				inserts = append(inserts, input["insert"])
				parents = append(parents, i)
			default:
				return locate.field(i, column, errors.New("relation value required"))
			}
		}
		for batch := range slices.Chunk(indexes, 200) {
			if err := target.matchRows(ctx, e, r, locate, column, rows, batch); err != nil {
				return err
			}
		}
		if len(ids) == 0 && len(inserts) == 0 {
			continue
		}
		g, err := e.targetGrant(ctx, target.model, key, tenant, filters)
		if err != nil {
			return err
		}
		if len(inserts) > 0 {
			created, err := target.insertRows(e, ctx, r, &insertBatch{items: inserts}, depth+1)
			if err != nil {
				if failure, ok := err.(*inputError); ok {
					failure.row = parents[failure.row]
					failure.tail = append([]any{my.bindings[column], "insert"}, failure.tail...)
				}
				return err
			}
			for i, id := range created {
				rows[parents[i]][column] = id
				ids[fmt.Sprint(id)] = true
			}
		}
		if err := target.checkTargets(e, ctx, r, g, key, ids, guards.statement); err != nil {
			return err
		}
	}
	return nil
}

func (my *tableSchema) matchRows(ctx context.Context, e *Engine, r Runner, locate rowLocator, column string, rows []map[string]any, indexes []int) error {
	m := my.model
	c := tableCompiler{engine: e, dialect: e.dialect}
	filters := map[string]bool{m.key: true}
	input := func(i int) map[string]any { return rows[i][column].(map[string]any)["where"].(map[string]any) }
	for _, i := range indexes {
		term, err := c.predicate(ctx, my, e.dialect.Quote(m.Table), input(i), filters, 0, nil)
		if err != nil {
			return locate.field(i, column, err)
		}
		c.conditions = append(c.conditions, "("+term+")")
	}
	g, err := e.targetGrant(ctx, m, m.key, locate.tenant, filters)
	if err != nil {
		return err
	}
	if m.PartitionKey != "" {
		for _, i := range indexes {
			if err := my.requirePartition(g, input(i), false); err != nil {
				return locate.field(i, column, err)
			}
		}
	}
	matches, err := my.lockMatches(ctx, e, r, &c.statement, len(indexes), g)
	if err != nil {
		return err
	}
	for j, i := range indexes {
		if len(matches[j]) != 1 {
			return errors.New("relation target unavailable")
		}
		rows[i][column] = matches[j][0]
	}
	return nil
}

// Lock the union in primary-key order. A row can satisfy several inputs,
// so preserve each match instead of assigning it to the first branch.
func (my *tableSchema) lockMatches(ctx context.Context, e *Engine, r Runner, s *statement, limit int, grants ...Grant) ([][]any, error) {
	terms := s.conditions
	s.conditions = []string{"(" + strings.Join(terms, " OR ") + ")"}
	key := e.dialect.Quote(my.model.key)
	var id any
	var flags []bool
	var dest []any
	if len(terms) > 1 {
		key += ",CASE WHEN " + strings.Join(terms, " THEN 1 ELSE 0 END,CASE WHEN ") + " THEN 1 ELSE 0 END"
		// Positional placeholders consume the arguments again in WHERE.
		if s.positional() {
			s.args = append(s.args, s.args...)
		}
		flags, dest = scanDestinations[bool](len(terms), &id)
	}
	for _, g := range grants {
		s.restrict(g.Match)
	}
	query := my.model.lockQuery(s, key, limit+1)
	if len(terms) == 1 {
		ids, err := e.queryKeys(ctx, r, query, s.args, nil)
		return [][]any{ids}, err
	}
	matches := make([][]any, len(terms))
	for err := range scanRows(ctx, r, query, s.args, dest...) {
		if err != nil {
			return nil, e.failed(ctx, err)
		}
		v := databaseValue(id)
		for j, hit := range flags {
			if hit {
				matches[j] = append(matches[j], v)
			}
		}
	}
	return matches, nil
}

func (my *tableSchema) checkTargets(e *Engine, ctx context.Context, r Runner, g Grant, key string, ids map[string]bool, s statement) error {
	s.dialect = e.dialect
	s.restrict(g.Match)
	matchIDs(&s, key, sortedKeys(ids))
	found, err := e.queryKeys(ctx, r, my.model.lockQuery(&s, e.dialect.Quote(key), 0), s.args, nil)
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
func (my *tableSchema) dependencies(e *Engine, ctx context.Context, r Runner, rows []map[string]any, tenant string) ([]int, error) {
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
		grant, err := e.targetGrant(ctx, m, m.key, tenant, nil)
		if err != nil {
			return nil, err
		}
		return order, my.checkTargets(e, ctx, r, grant, m.key, external, statement{})
	}
	return order, nil
}

func (my *Engine) targetGrant(ctx context.Context, m *model, column, tenant string, used map[string]bool) (Grant, error) {
	key := []string{column}
	filters := key
	if used != nil {
		filters = sortedKeys(used)
	}
	g, err := my.authorize(ctx, m, Access{Action: "list", Fields: filters, Reads: key, Filters: filters})
	if err == nil && tenant != "" && m.Tenant != "" && g.Tenant != tenant {
		return Grant{}, errors.New("relation target unavailable")
	}
	return g, err
}
