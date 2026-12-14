package gql2sql

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

type querySlot struct {
	name, kind string
	child      *tableProjection
	list       bool
}
type tableProjection struct {
	cursor   *pageCursor
	slots    []querySlot
	model    *model
	selected map[string][]*ast.Field
	rows     []map[string]any
}
type tableCompiler struct {
	affected bool
	related  bool
	engine   *Engine
	statement
	json  catalog.NestedSQL
	probe string
}
type rootSelection struct {
	direct     string
	sql        string
	projection *tableProjection
	grant      Grant
}
type readBatch struct {
	compiler *tableCompiler
	roots    []rootSelection
	values   []any
	done     bool
	err      error
}
type batchKey struct{}

func (my *Engine) readContext(ctx context.Context) context.Context {
	d, _ := my.dialect.(catalog.NestedSQL)
	return context.WithValue(ctx, batchKey{}, &readBatch{compiler: &tableCompiler{engine: my, statement: statement{dialect: my.dialect}, json: d}})
}

func (my *readBatch) resolve(t *tableSchema, p gql.ResolveParams) (any, error) {
	c := my.compiler
	before, probe, related := len(c.args), c.probe, c.related
	root, err := c.selectRows(t, p, p.Args, 0, nil)
	if err != nil {
		c.args, c.probe, c.related = c.args[:before], probe, related
		return nil, err
	}
	i := len(my.roots)
	my.roots = append(my.roots, root)
	return func() (any, error) {
		if !my.done {
			my.done = true
			my.err = my.fetch(p.Context, p.Context.Value(executionKey{}).(execution).runner)
		}
		if my.err != nil {
			return nil, my.err
		}
		return my.values[i], nil
	}, nil
}

func (my *readBatch) fetch(ctx context.Context, runner Runner) error {
	c := my.compiler
	scope := ctx.Value(executionKey{}).(execution)
	if len(my.roots) == 1 {
		r := my.roots[0]
		if r.direct != "" && (!scope.pooled || c.engine.revision == nil || c.affected) {
			keys := make([]string, 0, len(r.projection.slots))
			for _, slot := range r.projection.slots {
				keys = append(keys, slot.name)
			}
			if len(keys) == 0 {
				keys = append(keys, "_unit")
			}
			rows, err := readRows(ctx, runner, r.direct, c.args, keys)
			if err != nil {
				return c.engine.failed(ctx, err)
			}
			r.projection.rows = rows
			if err := r.projection.complete(c.engine, ctx, runner); err != nil {
				return err
			}
			my.values = []any{rows}
			return nil
		}
	}
	expressions := make([]string, len(my.roots))
	raw := make([]string, len(my.roots))
	dest := make([]any, len(my.roots))
	for i, root := range my.roots {
		expressions[i] = root.sql
		dest[i] = &raw[i]
	}
	var probe any
	if c.probe != "" {
		expressions = append(expressions, c.probe)
		dest = append(dest, &probe)
	}
	query := "SELECT " + strings.Join(expressions, ",")
	// Only cache a single flat result. Nested tables have independent revisions.
	var key [sha256.Size]byte
	cache := false
	if scope.pooled && len(my.roots) == 1 && my.roots[0].direct != "" && c.probe == "" && c.engine.revision != nil && !c.affected && !c.related {
		r := my.roots[0]
		if !slices.ContainsFunc(r.projection.slots, func(s querySlot) bool { return s.child != nil }) {
			rev, e := c.engine.revision(ctx, runner, r.projection.model.Name, r.grant.Tenant)
			if e != nil && c.engine.report != nil {
				c.engine.report(ctx, e)
			}
			if e == nil && rev != "" {
				b, err := json.Marshal([]any{query, c.args, r.grant, rev})
				if err != nil {
					return c.engine.failed(ctx, err)
				}
				key = sha256.Sum256(b)
				raw[0], _ = c.engine.results.Get(key)
				cache = true
			}
		}
	}
	if raw[0] == "" {
		rows, err := runner.QueryContext(ctx, query, c.args...)
		if err != nil {
			return c.engine.failed(ctx, err)
		}
		defer rows.Close()
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return c.engine.failed(ctx, err)
			}
			return errors.New("missing compiled result")
		}
		if err := rows.Scan(dest...); err != nil {
			return c.engine.failed(ctx, err)
		}
		if err := rows.Close(); err != nil {
			return c.engine.failed(ctx, err)
		}
		if cache && len(raw[0]) <= 1<<20 {
			c.engine.results.Add(key, raw[0])
		}
	}
	my.values = make([]any, len(raw))
	for i, data := range raw {
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		var values [][]any
		if err := dec.Decode(&values); err != nil {
			return c.engine.failed(ctx, err)
		}
		items := make([]map[string]any, len(values))
		for j, v := range values {
			var err error
			items[j], err = my.roots[i].projection.unpack(c, v, probe)
			if err != nil {
				return c.engine.failed(ctx, err)
			}
		}
		if err := my.roots[i].projection.complete(c.engine, ctx, runner); err != nil {
			return err
		}
		my.values[i] = items
	}
	return nil
}

func (my *tableProjection) unpack(c *tableCompiler, row []any, probe any) (map[string]any, error) {
	out := make(map[string]any, len(my.slots))
	if len(row) != len(my.slots) {
		return nil, errors.New("invalid compiled row")
	}
	for i, s := range my.slots {
		v := row[i]
		if s.child != nil {
			collection, ok := v.([]any)
			if !ok {
				return nil, errors.New("invalid compiled relation")
			}
			items := make([]map[string]any, len(collection))
			for j, item := range collection {
				values, ok := item.([]any)
				if !ok {
					return nil, errors.New("invalid compiled child row")
				}
				child, err := s.child.unpack(c, values, probe)
				if err != nil {
					return nil, err
				}
				items[j] = child
			}
			if s.list {
				v = items
			} else if len(items) > 0 {
				v = items[0]
			} else {
				v = nil
			}
		} else {
			if d, ok := c.json.(catalog.JSONDates); ok {
				v = d.DecodeDate(s.kind, v, probe)
			}
			if n, ok := v.(json.Number); ok {
				if scalar(s.kind) == gql.Boolean {
					v = n.String() != "0"
				} else {
					v = n.String()
				}
			}
		}
		out[s.name] = v
	}
	my.rows = append(my.rows, out)
	return out, nil
}

func (my *tableCompiler) selectRows(t *tableSchema, p gql.ResolveParams, args map[string]any, depth int, join func(string, map[string]bool) (string, error)) (rootSelection, error) {
	var root rootSelection
	root.projection = &tableProjection{model: t.model}
	m := t.model
	alias := "_t" + strconv.Itoa(depth)
	q := my.dialect.Quote
	col := func(f string) string { return catalog.ValueSQL(my.dialect, m.columns[f], alias+"."+q(f)) }
	var sortLinks map[string][]string
	expression := func(f string) string {
		if len(sortLinks) > 0 {
			if name, column, ok := strings.Cut(f, "."); ok {
				return catalog.ValueSQL(my.dialect, t.relations[name].target.model.columns[column], "_sort_"+name+"."+q(column))
			}
		}
		if x, ok := t.measures[f]; ok {
			if x.column == "*" {
				return "COUNT(*)"
			}
			return x.function + "(" + col(x.column) + ")"
		}
		return col(f)
	}
	selected := t.selected(p.Info)
	root.projection.selected = selected
	groups := []string{}
	if values, ok := args["distinct"].([]any); ok {
		for _, v := range values {
			f, ok := v.(string)
			if !ok || !slices.Contains(m.Groups, f) || slices.Contains(groups, f) {
				return root, errors.New("invalid distinct column")
			}
			groups = append(groups, f)
		}
	}
	filters, reads, measures := map[string]bool{}, map[string]bool{}, map[string]bool{}
	grouped := false
	for _, f := range groups {
		measures[f] = true
	}
	orders := []string{}
	directions := []string{}
	addOrder := func(f, dir string) { orders = append(orders, f); directions = append(directions, dir) }
	if list, ok := args["orderBy"].([]any); ok {
		for _, item := range list {
			sort, ok := item.(map[string]any)
			if !ok || len(sort) != 1 {
				return root, errors.New("each orderBy entry requires one field")
			}
			for name, v := range sort {
				f := t.column(name)
				rel := t.relations[name]
				if rel.target != nil {
					columns, ok := v.(map[string]any)
					if !ok || len(columns) != 1 || rel.list {
						return root, errors.New("orderBy requires one related column")
					}
					if sortLinks == nil {
						sortLinks = map[string][]string{}
					}
					for column, value := range columns {
						physical := rel.target.physical[column]
						if physical == "" {
							return root, errors.New("invalid related sort column")
						}
						sortLinks[name] = append(sortLinks[name], physical)
						f, v = name+"."+physical, value
					}
				}
				dir, _ := v.(string)
				dir = strings.ToUpper(dir)
				if dir != "ASC" && dir != "DESC" {
					return root, errors.New("invalid sort direction")
				}
				if x, ok := t.measures[f]; ok {
					grouped = true
					measures[x.column] = true
				} else if rel.target != nil {
					filters[name] = true
				} else if m.types[f] != nil {
					filters[f] = true
				} else {
					return root, errors.New("invalid sort field")
				}
				addOrder(f, dir)
			}
		}
	}
	for f := range selected {
		if x, ok := t.measures[f]; ok {
			grouped = true
			measures[x.column] = true
		}
	}
	countOnly := grouped && len(groups) == 0 && len(measures) == 1 && measures["*"]
	delete(measures, "*")
	byID := args["id"] != nil
	if !my.affected || depth > 0 {
		if err := checkID(p.Info, args, false); err != nil {
			return root, err
		}
	}
	if (grouped || len(groups) > 0) && (byID || my.affected && depth == 0) {
		return root, errors.New("primary-key lookups and mutation results require row fields")
	}
	if grouped && !m.allows("stats") && !(countOnly && m.allows("count")) || !grouped && !m.allows("list") && !(byID && m.allows("get")) && !(my.affected && depth == 0) {
		return root, errors.New("operation not enabled")
	}
	for _, f := range orders {
		if grouped && t.measures[f].column == "" && !slices.Contains(groups, f) {
			return root, fmt.Errorf("%s must appear in distinct", f)
		}
	}
	if grouped {
		for _, f := range groups {
			if !slices.Contains(orders, f) {
				addOrder(f, "ASC")
			}
		}
	} else {
		for _, key := range m.keys {
			if !slices.Contains(orders, key) {
				if len(m.keys) > 1 {
					filters[key] = true
				}
				addOrder(key, "ASC")
			}
		}
	}
	_, cursorSelected := selected["cursor"]
	cursorSelected = cursorSelected && m.allows("list") && m.types[m.key] != nil
	after, _ := args["after"].(string)
	token, signed := strings.CutPrefix(after, cursorPrefix)
	if cursorSelected || signed {
		if depth != 0 || my.affected || byID || grouped || len(groups) > 0 || len(sortLinks) > 0 || len(orders) > 12 || len(token) > 11000 {
			return root, errors.New("cursor requires an ungrouped root list ordered by up to 12 local columns")
		}
		delete(selected, "cursor")
		for _, f := range orders {
			reads[f] = true
			if cursorSelected {
				selected[f] = nil
			}
		}
	}
	var projections, values, plain []string
	add := func(s querySlot, expr string, nested bool) {
		name := "_v" + strconv.Itoa(len(values))
		projections = append(projections, expr+" AS "+name)
		direct := expr
		if !nested && m.columns[s.name].Name != "" {
			direct = col(s.name)
		}
		plain = append(plain, direct+" AS "+name)
		value := "_pageRows." + name
		if nested {
			value = my.json.JSONValue(value)
		}
		values = append(values, value)
		root.projection.slots = append(root.projection.slots, s)
	}
	for _, f := range slices.Sorted(maps.Keys(selected)) {
		if f == "__typename" {
			continue
		}
		if rel, ok := t.relations[f]; ok {
			for _, key := range rel.keys {
				if grouped && !slices.Contains(groups, key.parent) {
					return root, fmt.Errorf("relationship %s requires %s in distinct", f, key.parent)
				}
				reads[key.parent] = true
			}
			reads[f] = true
			byAlias := map[string][]*ast.Field{}
			for _, field := range selected[f] {
				name := f
				if field.Alias != nil {
					name = field.Alias.Value
				}
				byAlias[name] = append(byAlias[name], field)
			}
			for _, name := range slices.Sorted(maps.Keys(byAlias)) {
				childParams := p
				childParams.Info.FieldASTs = byAlias[name]
				childArgs := nestedArguments(byAlias[name][0], p.Info.VariableValues, rel.target.args)
				if !rel.list {
					childArgs["limit"] = 1
				}
				child, err := my.selectRows(rel.target, childParams, childArgs, depth+1, func(child string, filters map[string]bool) (string, error) {
					for _, key := range rel.keys {
						filters[key.child] = true
					}
					return my.join(p.Context, rel, alias, child)
				})
				if err != nil {
					return root, err
				}
				add(querySlot{name: "\x00" + name, child: child.projection, list: rel.list}, child.sql, true)
			}
			continue
		}
		if _, ok := t.measures[f]; ok {
			add(querySlot{name: f}, expression(f), false)
			continue
		}
		if loader := m.Loaders[f]; loader.Load != nil {
			if grouped {
				return root, errors.New("a loader requires an ungrouped record")
			}
			reads[f] = true
			reads[loader.Key] = true
			add(querySlot{name: loader.Key, kind: m.columns[loader.Key].Type}, my.json.JSONScalar(m.columns[loader.Key], col(loader.Key)), false)
			continue
		}
		if name, ok := strings.CutSuffix(f, "Key"); ok && m.References[name] != "" {
			k := m.References[name]
			if grouped && !slices.Contains(groups, k) {
				return root, fmt.Errorf("%s must appear in distinct", k)
			}
			reads[f] = true
			reads[name] = true
			reads[k] = true
			add(querySlot{name: f, kind: m.columns[k].Type}, col(k), false)
			continue
		}
		if m.types[f] == nil {
			return root, fmt.Errorf("unknown column %s", f)
		}
		if grouped && !slices.Contains(groups, f) {
			return root, fmt.Errorf("%s must appear in distinct", f)
		}
		reads[f] = true
		def := m.columns[f]
		if my.probe == "" && strings.Contains("|date|timestamp|datetime|timestamptz|", "|"+def.Type+"|") {
			if d, ok := my.json.(catalog.JSONDates); ok {
				my.probe = d.DateProbe(m.Table, def)
			}
		}
		add(querySlot{name: f, kind: def.Type}, my.json.JSONScalar(def, col(f)), false)
	}
	// Bind join scopes after projection arguments and before WHERE, including
	// for positional placeholders. Keep hidden targets out of the join only.
	var joins string
	if len(sortLinks) > 0 {
		for _, name := range slices.Sorted(maps.Keys(sortLinks)) {
			rel := t.relations[name]
			fields := sortLinks[name]
			for _, k := range rel.keys {
				filters[k.parent] = true
				fields = append(fields, k.child)
			}
			target := rel.target.model
			grant, err := my.engine.authorize(p.Context, target, Access{Action: "list", Fields: fields, Filters: fields})
			if err != nil {
				return root, err
			}
			child := "_sort_" + name
			link, err := my.join(p.Context, rel, alias, child)
			if err != nil {
				return root, err
			}
			conditions := append([]string{link}, my.scope(child, grant)...)
			joins += " LEFT JOIN " + catalog.TableSQL(my.dialect, target.Table) + " " + child + " ON " + strings.Join(conditions, " AND ")
		}
	}
	var conditions []string
	if byID {
		conditions = append(conditions, col(m.key)+"="+my.bind(args["id"]))
	}
	if after := args["after"]; after != nil && !signed {
		offset, _ := args["offset"].(int)
		if grouped || len(groups) > 0 || offset != 0 || len(orders) != 1 || orders[0] != m.key || directions[0] != "ASC" {
			return root, errors.New("after requires ascending primary-key order without offset")
		}
		filters[m.key] = true
		conditions = append(conditions, col(m.key)+">"+my.bind(after))
	}

	if join != nil {
		cond, err := join(alias, filters)
		if err != nil {
			return root, err
		}
		conditions = append(conditions, cond)
	}
	if where, ok := args["where"].(map[string]any); ok {
		term, err := my.predicate(p.Context, t, alias, where, filters, 0)
		if err != nil {
			return root, err
		}
		conditions = append(conditions, term)
	}
	action := "list"
	if grouped {
		action = "stats"
	}
	if countOnly {
		action = "count"
	}
	if byID {
		action = "get"
		filters[m.key] = true
	}
	access := Access{Action: action, Reads: slices.Sorted(maps.Keys(reads)), Measures: slices.Sorted(maps.Keys(measures)), Filters: slices.Sorted(maps.Keys(filters))}
	access.Fields = slices.Concat(access.Reads, access.Measures, access.Filters)
	grant, err := my.engine.authorize(p.Context, m, access)
	if err != nil {
		return root, err
	}
	root.grant = grant
	if cursorSelected || signed {
		cursor, err := my.engine.pageCursor(m.Table, orders, directions, args["where"], grant)
		if err != nil {
			return root, err
		}
		if cursorSelected {
			root.projection.cursor = cursor
		}
		if signed {
			if offset, _ := args["offset"].(int); offset != 0 {
				return root, errors.New("after cannot be combined with offset")
			}
			clause, err := cursor.seek(my, token, directions, col)
			if err != nil {
				return root, err
			}
			conditions = append(conditions, clause)
		}
	}
	conditions = append(conditions, my.scope(alias, grant)...)
	if !grouped && len(groups) > 0 {
		// Selecting a representative row requires both list and grouping access.
		access.Action = "stats"
		stats, err := my.engine.authorize(p.Context, m, access)
		if err != nil {
			return root, err
		}
		conditions = append(conditions, my.scope(alias, stats)...)
	}
	if len(plain) == 0 {
		plain = []string{"1"}
	}
	var ordering, window, directOrder []string
	for i, f := range orders {
		name := "_o" + strconv.Itoa(i)
		projections = append(projections, expression(f)+" AS "+name)
		ordering = append(ordering, name+" "+directions[i])
		directOrder = append(directOrder, expression(f)+" "+directions[i])
		window = append(window, "_pageRows."+name+" "+directions[i])
	}
	if len(projections) == 0 {
		projections = append(projections, "1 AS _unit")
	}
	from := " FROM " + catalog.TableSQL(my.dialect, m.Table) + " " + alias + joins
	if len(conditions) > 0 {
		from += " WHERE " + strings.Join(conditions, " AND ")
	}
	if len(groups) > 0 {
		keys := make([]string, len(groups))
		for i, f := range groups {
			keys[i] = col(f)
		}
		if grouped {
			from += " GROUP BY " + strings.Join(keys, ",")
		} else {
			projections = append(projections, "ROW_NUMBER() OVER (PARTITION BY "+strings.Join(keys, ",")+" ORDER BY "+strings.Join(directOrder, ",")+") AS _rank")
			from = " FROM (SELECT " + strings.Join(projections, ",") + from + ") _ranked WHERE _rank=1"
			projections = []string{"_ranked.*"}
		}
	}

	limit := t.args["limit"].DefaultValue.(int)
	if n, ok := args["limit"].(int); ok {
		limit = n
	}
	offset, _ := args["offset"].(int)
	if limit < 0 || limit > 200 || offset < 0 {
		return root, errors.New("limit must be 0 to 200 and offset nonnegative")
	}
	bounds := ""
	if !my.affected || depth > 0 {
		bounds = " LIMIT " + my.bind(limit)
	}
	if offset > 0 {
		bounds += " OFFSET " + my.bind(offset)
	}
	sqlPage := func(fields, order []string) string {
		sql := "SELECT " + strings.Join(fields, ",") + from
		if len(order) > 0 {
			sql += " ORDER BY " + strings.Join(order, ",")
		}
		return sql + bounds
	}
	if (grouped || len(groups) == 0) && depth == 0 && !slices.ContainsFunc(root.projection.slots, func(s querySlot) bool { return s.child != nil }) {
		root.direct = sqlPage(plain, directOrder)
	}
	page := sqlPage(projections, ordering)
	key := "1"
	if len(window) == 1 && directions[0] == "ASC" {
		key = "_pageRows._o0"
	} else if len(window) > 0 {
		key = "ROW_NUMBER() OVER (ORDER BY " + strings.Join(window, ",") + ")"
	}
	row := my.json.JSONRow(values)

	root.sql = my.json.JSONList("SELECT " + row + " AS _value," + key + " AS _key FROM (" + page + ") _pageRows")
	return root, nil
}

func (my *tableCompiler) scope(alias string, g Grant) []string {
	var out []string
	for _, f := range slices.Sorted(maps.Keys(g.Match)) {
		col := alias + "." + my.dialect.Quote(f)
		if g.Match[f] == nil {
			out = append(out, col+" IS NULL")
		} else {
			out = append(out, col+"="+my.bind(g.Match[f]))
		}
	}
	return out
}

func (my *tableProjection) complete(e *Engine, ctx context.Context, r Runner) error {
	if my.cursor != nil {
		if err := my.cursor.fill(my.rows); err != nil {
			return err
		}
	}
	for _, slot := range my.slots {
		if slot.child != nil {
			if err := slot.child.complete(e, ctx, r); err != nil {
				return err
			}
		}
	}
	return e.loadFields(ctx, my.model, r, my.rows, my.selected)
}

func (my *tableCompiler) join(ctx context.Context, rel tableRelation, parent, child string) (string, error) {
	my.related = true
	q := my.dialect.Quote
	if rel.pivot == nil {
		terms := make([]string, len(rel.keys))
		for i, key := range rel.keys {
			terms[i] = child + "." + q(key.child) + "=" + parent + "." + q(key.parent)
		}
		return strings.Join(terms, " AND "), nil
	}
	source := parent + "." + q(rel.keys[0].parent)
	target := child + "." + q(rel.keys[0].child)
	keys := []string{rel.from, rel.to}
	grant, err := my.engine.authorize(ctx, rel.pivot, Access{Action: "list", Reads: keys, Fields: keys, Filters: []string{rel.from}})
	if err != nil {
		return "", err
	}
	conditions := append(my.scope("_bridge", grant), "_bridge."+q(rel.from)+"="+source)
	return target + " IN (SELECT _bridge." + q(rel.to) + " FROM " + catalog.TableSQL(my.dialect, rel.pivot.Table) + " _bridge WHERE " + strings.Join(conditions, " AND ") + ")", nil
}
