package gql2sql

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Only expose direct foreign keys between two readable, updatable tables.
// Resolve the next edge after every mutation has registered its inputs.
func (my *tableSchema) relatedUpdates() {
	root := my.write.Args
	if my.model.guard != nil || root["changes"] == nil || !my.model.allows("list") {
		return
	}
	var fields gql.InputObjectConfigFieldMap
	for name, rel := range my.relations {
		t := rel.target
		target := t.write.Args
		if t.model.guard != nil || t.embedded != nil || rel.array != noArray || rel.pivot != nil || len(rel.keys) == 0 || rel.walk != nil || target["changes"] == nil || !t.model.allows("list") {
			continue
		}
		args := gql.InputObjectConfigFieldMap{"update": {Type: target["update"].Type, Description: "修改已关联记录的指定列。不能变更当前连接键。"}}
		if rel.list {
			args["changes"] = inputField(target["changes"].Type, "按主键分别修改已有子项。每个主键必须仍属于上级并满足自身的 expected。与 where、update、expectedCount 互斥。有下层 related 且提供非空 expected 时，空 patch 只校验并锁定本项。")
			args["expectedCount"] = inputField(gql.Int, "要求此层匹配的可写记录总数与指定值相同（1 至 200），不符时整次突变失败。")
			args["where"] = inputField(t.where, "与 update 一起使用，仅修改已关联并满足条件的可见记录。")
		} else {
			args["update"].Type = required(args["update"].Type)
		}
		ensureMap(&fields)[name] = &gql.InputObjectFieldConfig{Description: "按已有外键更新 " + name + "，同时检查读取和修改权限。", Type: gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "Related" + strcase.ToPascal(name) + "Update", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
			if next := target["related"]; next != nil {
				args["related"] = inputField(next.Type, "以上一层命中的记录为范围，继续更新已有关系。最多八层。")
			}
			return args
		})})}
	}
	my.objectArg(root, "related", "RelatedUpdates", fields, "与 update 一起使用，按 id 或 where 加 expectedCount:1 选择源记录。按已有关系更新目标行，不能同时改绑。最多八层，每条关系须命中 1 至 200 条可写记录。")
}

type relatedKey struct {
	table *model
	id    any
}

type relationWrite struct {
	action        string
	expected      int
	changes       []any
	ids           []any
	filter, patch map[string]any
	next          map[string][]relationWrite
}

func relationWrites(op string, args map[string]any, depth int) (map[string][]relationWrite, error) {
	var writes map[string][]relationWrite
	for _, action := range []string{"attach", "detach", "related"} {
		values, ok := args[action].(map[string]any)
		if !ok {
			continue
		}
		if depth >= 8 {
			return nil, errors.New("related update depth exceeds 8")
		}
		if action == "attach" && op == "insert" {
			items, _ := args[op].([]any)
			if len(items) != 1 || args["onConflict"] != nil {
				return nil, errors.New("attach requires one insert without onConflict")
			}
		} else if depth == 0 && (op != "update" || args["id"] == nil) {
			if action != "related" {
				return nil, errors.New(action + " requires an update by id")
			}
			if op != "update" || args["expectedCount"] != 1 || args["where"] == nil {
				return nil, errors.New("related requires an update by id or where with expectedCount:1")
			}
		}
		if len(values) == 0 {
			return nil, errors.New(action + " requires at least one relation")
		}
		if writes == nil {
			writes = make(map[string][]relationWrite, len(values))
		}
		for name, raw := range values {
			input, _ := raw.(map[string]any)
			if len(input) == 0 {
				return nil, errors.New(action + " requires a nonempty relation input")
			}
			w := relationWrite{action: action}
			if value, exists := input["expectedCount"]; exists {
				n, _ := value.(int)
				if n < 1 || n > 200 {
					return nil, errors.New("related expectedCount requires 1 to 200 rows")
				}
				w.expected = n
			}
			w.filter, _ = input["where"].(map[string]any)
			if action == "related" {
				if len(writes[name]) != 0 {
					return nil, errors.New("cannot update and rebind the same relation")
				}
				w.patch, _ = input["update"].(map[string]any)
				if raw, exists := input["changes"]; exists {
					w.changes, _ = raw.([]any)
					if w.changes == nil || input["update"] != nil || input["where"] != nil || w.expected != 0 {
						return nil, errors.New("related changes cannot be null or combined with update, where or expectedCount")
					}
				}
				if nested, exists := input["related"]; exists {
					if nested == nil {
						return nil, errors.New("related requires a nonempty relation input")
					}
					var err error
					w.next, err = relationWrites("update", input, depth+1)
					if err != nil {
						return nil, err
					}
				}
			} else if _, ok := input["where"]; ok {
				_, hasIDs := input["ids"]
				_, guarded := input["expected"]
				if len(w.filter) == 0 || hasIDs || guarded {
					return nil, errors.New("attachment where requires a nonempty filter without ids or expected")
				}
			} else {
				w.ids, _ = input["ids"].([]any)
				if len(w.ids) == 0 || len(w.ids) > 200 || w.expected != 0 {
					return nil, errors.New(action + " requires 1 to 200 keys")
				}
				w.expected = len(w.ids)
				w.filter, _ = input["expected"].(map[string]any)
			}
			writes[name] = append(writes[name], w)
		}
	}
	return writes, nil
}

// A row between two edges is both a target and a source. Authorize its
// outgoing key columns before using them to select the next set.
func (my *tableSchema) linkFields(fields, names []string, patch map[string]any) ([]string, error) {
	for _, name := range names {
		for _, key := range my.relations[name].keys {
			if _, changed := patch[key.parent]; changed {
				return nil, errors.New("related update requires an unchanged link and a patch")
			}
			if !slices.Contains(fields, key.parent) {
				fields = append(fields, key.parent)
			}
		}
	}
	return fields, nil
}

// Lock the source under both scopes before resolving any staged input.
func (my *tableSchema) updateRelated(ctx context.Context, e *Engine, r Runner, s *statement, writes map[string][]relationWrite, patch map[string]any, tenant string) ([]any, error) {
	names := sortedKeys(writes)
	rebind := false
	fields := []string{my.model.key}
	for _, name := range names {
		rel := my.relations[name]
		// Check persisted parent keys, including defaults and presets. Attaching
		// a subtree to one of its own descendants would create a cycle.
		first := writes[name][0]
		rebind = rebind || first.action != "related"
		if first.action == "attach" && rel.target == my {
			fk := rel.keys[0].child
			if _, changed := patch[fk]; changed {
				return nil, errors.New("cannot move the attachment parent")
			}
			fields = append(fields, fk)
			s.match(fk, nil)
		}
	}
	fields, err := my.linkFields(fields, names, patch)
	if err != nil {
		return nil, err
	}
	read, err := e.authorize(ctx, my.model, Access{Action: "list", Reads: fields, Filters: fields})
	if err != nil {
		return nil, err
	}
	if err := my.requirePartition(read, nil, my.model.key == my.model.PartitionKey); err != nil {
		return nil, err
	}
	s.restrict(read.Match)
	ids, err := my.lockMatchingKeys(ctx, e, r, s, "", 2)
	if err == nil && len(ids) > 1 {
		return nil, errors.New("change target unavailable")
	}
	if rebind && err == nil {
		if len(ids) != 1 {
			return nil, errors.New("attachment parent unavailable")
		}
		if patch == nil {
			tenant = read.Tenant
		}
	}
	if err != nil || len(ids) == 0 {
		return ids, err
	}
	// A cycle or two different edges can select the same row. Never
	// let lexical field order decide which patch wins.
	var seen map[relatedKey]bool
	if len(writes) > 1 || my.relations[names[0]].target == my || writes[names[0]][0].next != nil {
		seen = map[relatedKey]bool{{my.model, ids[0]}: true}
	}
	for _, name := range names {
		rel := my.relations[name]
		if err := rel.updateLinked(ctx, e, r, my.model, ids, writes[name], tenant, seen); err != nil {
			return nil, relatedFailure(name, err)
		}
	}
	return ids, nil
}

// Only expose relation names supplied by the caller, never hidden row keys.
func relatedFailure(name string, err error) error {
	if issue, ok := err.(*inputError); ok {
		if issue.arg == "changes" {
			issue.tail = append([]any{name, issue.arg, issue.row}, issue.tail...)
			issue.arg, issue.row = "related", -1
		} else if issue.arg != "related" {
			return err
		} else if len(issue.tail) == 0 {
			issue.tail = []any{name}
		} else {
			issue.tail = append([]any{name, "related"}, issue.tail...)
		}
	}
	return err
}

func (my tableRelation) updateLinked(ctx context.Context, e *Engine, r Runner, source *model, parents []any, writes []relationWrite, tenant string, seen map[relatedKey]bool) error {
	t := my.target
	m := t.model
	rebind := writes[0].action != "related"
	var patch map[string]any
	var batch *changeSet
	if items := writes[0].changes; items != nil {
		var err error
		batch, err = t.parseChanges(items, false, len(writes[0].next) > 0)
		if err != nil {
			return err
		}
		patch = make(map[string]any, len(batch.inputs))
		for _, col := range batch.inputs {
			patch[col] = nil
		}
		filter, err := batch.targets(t.name(m.key), items)
		if err != nil {
			return err
		}
		writes[0].filter, writes[0].expected = filter, len(items)
	} else if rebind {
		patch = map[string]any{my.keys[0].child: parents[0]}
		if writes[0].action == "detach" {
			patch[my.keys[0].child] = nil
		}
	} else {
		patch, _ = t.inputRow(writes[0].patch)
	}
	if batch == nil && len(patch) == 0 {
		return errors.New("related update requires a nonempty patch without rebinding")
	}
	c := tableCompiler{engine: e, dialect: e.dialect}
	reads := []string{m.key}
	used := map[string]bool{m.key: true}
	partitionBound := false
	for _, key := range my.keys {
		partitionBound = partitionBound || key.child == m.PartitionKey
		if _, changed := patch[key.child]; !rebind && changed {
			return errors.New("related update cannot rebind the link")
		}
		if !used[key.child] {
			reads = append(reads, key.child)
			used[key.child] = true
		}
	}
	limit, err := my.relatedConditions(ctx, &c, source, parents, writes, used)
	if err != nil {
		return err
	}
	next := writes[0].next
	names := sortedKeys(next)
	linked, err := t.linkFields(reads, names, patch)
	if err != nil {
		return err
	}
	for _, f := range linked[len(reads):] {
		used[f] = true
	}
	filters := sortedKeys(used)
	read, err := e.authorize(ctx, m, Access{Action: "list", Filters: filters, Reads: linked})
	if err != nil {
		return err
	}
	for _, w := range writes {
		bound := (len(w.ids) > 0 || batch != nil) && m.key == m.PartitionKey || w.action != "attach" && partitionBound
		if err = t.requirePartition(read, w.filter, bound); err != nil {
			return err
		}
	}
	g, err := e.authorize(ctx, m, m.changeAccess("update", filters, patch, batch))
	if err != nil {
		return err
	}
	if tenant != "" && m.Tenant != "" && (tenant != g.Tenant || tenant != read.Tenant) {
		return errors.New("relation target unavailable")
	}
	if batch != nil {
		if err := batch.validate(t, g); err != nil {
			return err
		}
	}
	matches, err := t.lockMatches(ctx, e, r, &c.statement, limit, read, g)
	if err != nil {
		return err
	}
	if err := t.assignMatches(writes, matches, limit, batch, seen); err != nil {
		return err
	}
	if rebind {
		for _, w := range writes {
			if w.action == "detach" {
				patch = map[string]any{my.keys[0].child: nil}
			}
			if err = t.changeRows(ctx, e, r, "update", patch, w.ids, g); err != nil {
				return err
			}
		}
		return nil
	}
	ids := writes[0].ids
	rows := []map[string]any{patch}
	if batch == nil && len(t.selfKeys) > 0 {
		if _, err = t.dependencies(e, ctx, r, rows, g.Tenant); err != nil {
			return err
		}
	}
	if g.Tenant != "" {
		tenant = g.Tenant
	}
	for _, name := range names {
		if err := t.relations[name].updateLinked(ctx, e, r, m, ids, next[name], tenant, seen); err != nil {
			return relatedFailure(name, err)
		}
	}
	if batch != nil {
		if len(next) > 0 {
			batch.retain(func(i int) bool { return len(batch.patches[i]) > 0 })
		}
		return t.applyChanges(ctx, e, r, batch, g, writes[0].changes)
	}
	if err = t.bindRows(e, ctx, r, rows, 0, rowLocator{tenant: g.Tenant}); err != nil {
		return err
	}
	return t.changeRows(ctx, e, r, "update", patch, ids, g)
}

// Check every count before rejecting overlaps so a conflict never reveals
// the identity of a missing or inaccessible row.
func (my *tableSchema) assignMatches(writes []relationWrite, matches [][]any, limit int, batch *changeSet, seen map[relatedKey]bool) error {
	for i, ids := range matches {
		w := &writes[i]
		switch {
		case w.action != "related":
			if len(ids) == 0 || len(ids) > 200 || w.expected != 0 && len(ids) != w.expected {
				return errors.New("attachment target unavailable")
			}
		case batch != nil && len(ids) != limit:
			return batch.conflict(ids)
		case w.expected != 0 && len(ids) != limit:
			return &inputError{error: errors.New("change target unavailable"), arg: "related", row: -1}
		case len(ids) == 0 || len(ids) > limit:
			return errors.New("related update requires one matching record or 1 to 200 for lists")
		}
		w.ids = ids
	}
	if seen == nil && len(writes) == 2 {
		seen = map[relatedKey]bool{}
	}
	if seen != nil {
		for _, ids := range matches {
			for _, id := range ids {
				row := relatedKey{my.model, id}
				if seen[row] {
					return errors.New("related update selected the same record twice")
				}
				seen[row] = true
			}
		}
	}
	return nil
}

func (my tableRelation) relatedConditions(ctx context.Context, c *tableCompiler, source *model, parents []any, writes []relationWrite, used map[string]bool) (int, error) {
	m := my.target.model
	// Apply each direction's own predicate before locking their union in
	// primary key order. Only incoming rows may belong to another parent.
	limit := 0
	for _, w := range writes {
		start := len(c.conditions)
		if w.action != "related" {
			if len(w.ids) > 0 {
				c.matchIDs(m.key, w.ids)
			}
			limit += cmp.Or(w.expected, 200)
		} else if my.list {
			if len(w.filter) == 0 {
				return 0, errors.New("related list update requires where")
			}
			limit = cmp.Or(w.expected, 200)
		} else {
			limit = len(parents)
		}
		if w.filter != nil {
			if len(w.filter) == 0 {
				return 0, errors.New("empty relation filter")
			}
			cond, err := c.predicate(ctx, my.target, c.dialect.Quote(m.Table), w.filter, used, 0, nil)
			if err != nil {
				return 0, err
			}
			c.conditions = append(c.conditions, "("+cond+")")
		}
		if w.action != "attach" {
			my.matchParent(&c.statement, source, parents)
		}
		if len(c.conditions) > start+1 {
			c.conditions[start] = strings.Join(c.conditions[start:], " AND ")
			c.conditions = c.conditions[:start+1]
		}
	}
	return limit, nil
}

func (my tableRelation) matchParent(c *statement, source *model, parents []any) {
	q := c.dialect.Quote
	if len(my.keys) == 1 && my.keys[0].parent == source.key {
		c.matchIDs(my.keys[0].child, parents)
	} else {
		// An uncorrelated row-value subquery lets SQLite seek the target
		// index once, even when the source key spans multiple columns.
		local, remote := make([]string, len(my.keys)), make([]string, len(my.keys))
		for i, key := range my.keys {
			local[i], remote[i] = q(key.child), q(key.parent)
		}
		predicate := "(" + strings.Join(local, ",") + ") IN (SELECT " + strings.Join(remote, ",") + " FROM " + catalog.TableSQL(c.dialect, source.Table) + " WHERE " + c.inList(q(source.key), parents) + ")"
		c.conditions = append(c.conditions, predicate)
	}
}
