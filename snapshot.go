package gql2sql

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Restore adds a restore input to the target table's mutation. Each immutable
// snapshot has its own key and an owner column identifying the original row.
// Only the listed same-name columns can be copied, under both tables' policies.
func (my *Schema) Restore(table, history, owner string, columns ...string) error {
	t, h := my.Table(table), my.Table(history)
	if t == nil || t.schema.write.Args["changes"] == nil || t.schema.write.Args["restore"] != nil || len(columns) == 0 {
		return fmt.Errorf("invalid snapshot target %s", table)
	}
	if h == nil || !h.ReadOnly() || !h.Supports("list") || h.schema.model.analytics ||
		h.Field(h.Key()) == "" || h.Field(owner) == "" || owner == h.Key() {
		return fmt.Errorf("invalid snapshot source %s for %s", history, table)
	}
	m, source := t.schema.model, h.schema.model
	kind := unionKeyType(m.columns[m.key].Type)
	if kind == "" || kind != unionKeyType(source.columns[owner].Type) || (m.Tenant == "") != (source.Tenant == "") {
		return fmt.Errorf("incompatible snapshot owner %s.%s", history, owner)
	}
	e := my.engine
	d := e.dialect
	columns = slices.Clone(columns)
	slices.Sort(columns)
	names := make([]string, len(columns))
	selects := make([]string, len(columns))
	var links []string
	labels := make([]string, len(columns))
	for i, col := range columns {
		if _, custom := m.TextInputs[col]; custom || i > 0 && columns[i-1] == col || !m.exposed[col].writable || col == owner || col == source.key ||
			h.Field(col) == "" || t.Field(col) == "" || m.columns[col].Type != source.columns[col].Type ||
			m.Arrays[col].Type != nil || m.exposed[col].list || t.schema.objects[col].input != nil {
			return fmt.Errorf("invalid snapshot column %s.%s", table, col)
		}
		labels[i] = t.Field(col)
		names[i] = labels[i]
		if link := t.schema.bindings[col]; link != "" {
			names[i] = link
			links = append(links, link)
		}
		selects[i] = d.Quote(col)
	}
	filters := []string{source.key, owner}
	access := Access{Action: "list", Fields: slices.Concat(columns, filters), Reads: columns, Filters: filters}
	prefix := "SELECT " + strings.Join(selects, ",") + " FROM " + catalog.TableSQL(d, source.Table)
	description := "从 " + h.Name() + " 恢复 " + strings.Join(labels, "、") + "，原记录不可用或条件不匹配时回滚。"
	input := gql.NewInputObject(gql.InputObjectConfig{Name: m.typeName + "Restore", Fields: gql.InputObjectConfigFieldMap{
		"id":       {Type: required(gql.ID), Description: "目标记录主键。"},
		"revision": {Type: required(gql.ID), Description: "所属历史记录的主键。"},
		"expected": {Type: required(t.schema.where), Description: "当前记录必须满足的条件。"},
	}})
	field := &t.schema.write
	field.Args["restore"] = inputArg(input, description)
	run := field.Resolve
	field.Resolve = func(p gql.ResolveParams) (any, error) {
		raw, ok := p.Args["restore"]
		if !ok {
			return run(p)
		}
		values, _ := raw.(map[string]any)
		for arg := range p.Args {
			if arg != "restore" && arg != "returnRows" {
				return nil, errors.New("restore only accepts returnRows")
			}
		}
		if values["id"] == nil || values["revision"] == nil || values["expected"] == nil {
			return nil, errors.New("restore requires id, revision and expected only")
		}
		g, err := e.authorize(p.Context, source, access)
		if err != nil {
			return nil, err
		}
		s := statement{dialect: d}
		s.match(source.key, values["revision"])
		s.match(owner, values["id"])
		s.restrict(g.Match)
		r := executionFrom(p.Context).runner
		rows, err := newRowLayout(names).readRows(p.Context, r, prefix+s.where(), s.args)
		if err != nil {
			return nil, e.failed(p.Context, err)
		}
		if len(rows) != 1 {
			return nil, errors.New("snapshot unavailable")
		}
		patch := rows[0].asMap()
		for _, link := range links {
			if v := patch[link]; v != nil {
				patch[link] = map[string]any{"connect": v}
			}
		}
		// Keep the public mutation's validation, locking, relationship checks
		// and result projection identical to an ordinary conditional change.
		p.Args = map[string]any{"returnRows": p.Args["returnRows"], "changes": []any{map[string]any{"id": values["id"], "expected": values["expected"], "patch": patch}}}
		return t.schema.changeBatch(e, p, r, nil, &g)
	}
	return nil
}
