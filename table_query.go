package gql2sql

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// A sort key keeps the SQL value separate from its optional output alias.
// A JSON conversion or a guarded projection must not change ordering.
type orderColumn struct {
	sql, alias, kind string
	bucket           bool
}

type querySlot struct {
	name, kind string
	child      *tableProjection
	list       bool
}
type tableProjection struct {
	page             *observedPage
	uniqueViewLookup bool
	extraBranches    int16
	cursor           *pageCursor
	slots            []querySlot
	*tableSchema
	selected map[string][]*ast.Field
	rows     []map[string]any
}
type tableCompiler struct {
	targets      *Grant
	targetFields []actionField
	observer     *queryReport
	branches     int
	affected     bool
	keyed        string
	engine       *Engine
	statement
	json        catalog.NestedSQL
	probe       string
	unsafeCache bool
}
type rootSelection struct {
	target     string
	backward   bool
	flat       bool
	render     func(bool) string
	projection *tableProjection
	point      bool
}
type readBatch struct {
	compiler tableCompiler
	roots    []rootSelection
	cache    *resultPlan
	done     bool
	err      error
}

func (my *Engine) newReadBatch() *readBatch {
	d, _ := my.dialect.(catalog.NestedSQL)
	return &readBatch{compiler: tableCompiler{engine: my, dialect: my.dialect, json: d}}
}

func (my *readBatch) resolve(t *tableSchema, p gql.ResolveParams) (any, error) {
	c := &my.compiler
	pos, err := followPosition(p)
	if err != nil {
		return nil, err
	}
	ctx := p.Context
	if t.model.directRead {
		my.cache = nil
	}
	if my.cache != nil {
		p.Context = context.WithValue(p.Context, resultKey{}, my.cache)
	}
	before, probe, related := len(c.args), c.probe, c.related
	root, err := c.selectRows(t, p, p.Args, 0, "", nil)
	if err != nil {
		c.args, c.probe, c.related = c.args[:before], probe, related
		my.cache = nil
		return nil, err
	}
	my.roots = append(my.roots, root)
	projection := root.projection
	return func() (any, error) {
		if !my.done {
			my.done = true
			my.err = my.fetch(ctx, executionFrom(ctx).runner)
		}
		if my.err != nil {
			return nil, my.err
		}
		rows := projection.rows
		if pos != nil && len(rows) > 0 {
			pos.advance(rows[len(rows)-1]["cursor"].(string))
		}
		return rows, nil
	}, nil
}

// Key readers and mutation readbacks each run exactly one root on their caller's runner.
func (my *readBatch) read(t *tableSchema, p gql.ResolveParams, runner Runner, args map[string]any, where joinCondition) ([]map[string]any, error) {
	root, err := my.compiler.selectRows(t, p, args, 0, "", where)
	if err != nil {
		return nil, err
	}
	my.roots = []rootSelection{root}
	if err := my.fetch(p.Context, runner); err != nil {
		return nil, err
	}
	return root.projection.rows, nil
}

func (my *readBatch) fetch(ctx context.Context, runner Runner) error {
	c := &my.compiler
	r := my.roots[0]
	single := len(my.roots) == 1 && r.flat
	cache := my.cache
	if !cache.eligible(c.engine) || c.probe != "" || c.unsafeCache || single && r.point && !c.related && len(cache.deps) == 1 {
		cache = nil
	}
	if single && cache == nil {
		keys := mapSlice(r.projection.slots, func(slot querySlot) string { return slot.name })
		if len(keys) == 0 {
			keys = []string{"_unit"}
		}
		rows, err := readRows(ctx, runner, r.render(true), c.args, keys)
		if err != nil {
			return c.engine.failed(ctx, err)
		}
		if r.backward {
			slices.Reverse(rows)
		}
		r.projection.rows = rows
		return r.projection.complete(c.engine, ctx, runner)
	}
	expressions := mapSlice(my.roots, func(root rootSelection) string { return root.render(false) })
	var probe any
	if c.probe != "" {
		expressions = append(expressions, c.probe)
	}
	query := "SELECT " + strings.Join(expressions, ",")
	load := func() ([]string, error) {
		raw, dest := scanDestinations[string](len(my.roots))
		if c.probe != "" {
			dest = append(dest, &probe)
		}
		found, err := scanOne(ctx, runner, query, c.args, dest...)
		if err == nil && !found {
			err = errors.New("missing compiled result")
		}
		return raw, err
	}
	var raw []string
	var err error
	if cache != nil {
		raw, err = cache.read(ctx, c, runner, query, len(my.roots), load)
	} else {
		raw, err = load()
	}
	if err != nil {
		return c.engine.failed(ctx, err)
	}
	for i, data := range raw {
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		var values [][]any
		if err := dec.Decode(&values); err != nil {
			return c.engine.failed(ctx, err)
		}
		projection := my.roots[i].projection
		projection.rows = make([]map[string]any, 0, len(values))
		for _, v := range values {
			if _, err := projection.unpack(c, v, probe); err != nil {
				return c.engine.failed(ctx, err)
			}
		}
		if err := projection.complete(c.engine, ctx, runner); err != nil {
			return err
		}
	}
	return nil
}

func (my *tableProjection) unpack(c *tableCompiler, row []any, probe any) (map[string]any, error) {
	out := make(map[string]any, len(my.slots)-int(my.extraBranches))
	if len(row) != len(my.slots) {
		return nil, errors.New("invalid compiled row")
	}
	for i, s := range my.slots {
		v := row[i]
		if s.child != nil {
			if s.kind == "union" && v == nil {
				continue
			}
			collection, ok := v.([]any)
			if !ok {
				return nil, errors.New("invalid compiled relation")
			}
			if page := s.child.page; page != nil {
				page.Rows = max(page.Rows, len(collection))
			}
			if !s.list {
				v = nil
			}
			for j, item := range collection {
				values, ok := item.([]any)
				if !ok {
					return nil, errors.New("invalid compiled child row")
				}
				child, err := s.child.unpack(c, values, probe)
				if err != nil {
					return nil, err
				}
				if s.list {
					// The decoded array belongs to this response. Keep its existing slice header in v.
					collection[j] = child
				} else {
					if s.kind == "union" {
						child["\x00type"] = s.child.row
					}
					v = child
				}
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

func (my *model) reference(field string) (string, string) {
	if len(my.References) > 0 {
		if name, ok := strings.CutSuffix(field, "Key"); ok {
			return name, my.References[name]
		}
	}
	return "", ""
}

type joinCondition func(string, map[string]bool, *cursorGrants) (string, error)

// Dimensions reflect the selected foreign keys as well as ordinary columns.
// An explicit distinct list bypasses inference.
func (my *tableProjection) dimensions() []string {
	var keys []string
	add := func(field string) {
		if slices.Contains(my.model.Groups, field) {
			keys = append(keys, field)
		}
	}
	for f := range my.selected {
		if rel, ok := my.relations[f]; ok {
			for _, key := range rel.keys {
				add(key.parent)
			}
		} else {
			_, key := my.model.reference(f)
			add(cmp.Or(key, f))
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (my *tableProjection) timeBuckets(d catalog.Dialect, col func(string) string, args, where map[string]any, groups []string, grouped bool, columns map[string]orderColumn) error {
	input, ok := args["bucket"].(map[string]any)
	if !ok {
		if args["timeZone"] == nil {
			return nil
		}
		return errors.New("timeZone requires bucket")
	}
	calendar, ok := d.(catalog.Calendar)
	if !ok || !grouped || len(input) == 0 {
		return errors.New("bucket requires a temporal group and an aggregate")
	}
	for name, raw := range input {
		f := my.physical[name]
		pattern, ok := raw.(catalog.CalendarUnit)
		if !ok || my.selected[f] == nil || !slices.Contains(groups, f) {
			return fmt.Errorf("bucket requires a selected time group and unit for %s", name)
		}
		value := col(f)
		var offset string
		if zone, ok := args["timeZone"].(string); ok {
			if my.model.columns[f].Type == "date" {
				return errors.New("timeZone requires a timestamp column")
			}
			var err error
			offset, err = calendarOffset(value, zone, where[name])
			if err != nil {
				return err
			}
		}
		columns[f] = orderColumn{sql: calendar.TimeBucket(my.model.columns[f], value, pattern, offset), bucket: true}
	}
	return nil
}

// A path contributes to the cursor scope only when it changes membership or ordering.
func (my *tableCompiler) columnJoins(ctx context.Context, t *tableSchema, alias string, links map[string]*columnJoin, filters map[string]bool, withCursor, orderByFormula bool) (string, map[string]Grant, error) {
	var joins string
	var cursorScopes map[string]Grant
	for _, name := range sortedKeys(links) {
		// Sorting by path places each shared prefix before its children.
		src, from, edge := t, alias, name
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			parent := links[name[:i]]
			src, from, edge = parent.target, parent.alias, name[i+1:]
		}
		rel := src.relations[edge]
		access := links[name]
		access.target = rel.target
		if len(access.Filters) > 0 {
			for _, k := range rel.keys {
				filters[k.parent] = true
			}
		}
		target := rel.target.model
		grant, err := rel.joinGrant(ctx, my.engine, access.Access)
		if err != nil {
			return "", nil, err
		}
		bindMeasures := orderByFormula && len(access.measures) > 0 && withCursor
		if bindMeasures || withCursor && len(access.Filters) > 0 {
			ensureMap(&cursorScopes)[name] = grant
		}
		child := access.alias
		link, err := my.join(ctx, rel, from, child, nil)
		if err != nil {
			return "", nil, err
		}
		conditions := my.appendScope([]string{link}, child+".", grant.Match)
		if len(access.measures) > 0 {
			stats, err := my.engine.authorize(ctx, target, Access{Action: "stats", Measures: access.measures, Fields: access.measures})
			if err != nil {
				return "", nil, err
			}
			if err = rel.checkPartition(stats, nil); err != nil {
				return "", nil, err
			}
			if bindMeasures {
				cursorScopes[name+"\x00stats"] = stats
			}
			conditions = my.appendScope(conditions, child+".", stats.Match)
		}
		joins += " LEFT JOIN " + catalog.TableSQL(my.dialect, target.Table) + " " + child + " ON " + strings.Join(conditions, " AND ")
	}
	return joins, cursorScopes, nil
}

func (my *tableCompiler) selectRows(t *tableSchema, p gql.ResolveParams, args map[string]any, depth int, edge string, join joinCondition) (rootSelection, error) {
	projection := &tableProjection{tableSchema: t}
	root := rootSelection{projection: projection}
	m := t.model
	alias := "_t" + strconv.Itoa(depth)
	col := func(f string) string { return t.value(my.dialect, alias, f) }
	var links map[string]*columnJoin
	useLink := func(name string) *columnJoin {
		if links[name] == nil {
			ensureMap(&links)[name] = &columnJoin{alias: "_j" + strconv.Itoa(len(links))}
		}
		return links[name]
	}
	// A physical JSON member already uses a dot. NUL cannot occur in identifiers.
	relatedColumn := func(f string) (string, string, bool) {
		return strings.Cut(f, "\x00")
	}
	var priority []any
	var priorityColumn string
	const ordinal = "\x01"
	var selected map[string][]*ast.Field
	if my.targets == nil {
		selected = fieldsFor(p.Info, t)
	}
	projection.selected = selected
	var groups []string
	distinct, _ := args["distinct"].([]any)
	for _, v := range distinct {
		f, ok := v.(string)
		if !ok || !slices.Contains(m.Groups, f) || slices.Contains(groups, f) {
			return root, errors.New("invalid distinct column")
		}
		groups = append(groups, f)
	}
	filters, reads, measures := map[string]bool{}, map[string]bool{}, map[string]bool{}
	lookup := my.keyed != "" && depth == 0 && !my.affected
	if lookup {
		reads[my.keyed] = true
	}
	if my.targets != nil {
		reads[m.key] = true
		for _, f := range my.targetFields {
			reads[f.column] = true
		}
	}
	formula := t.expr != nil && selected["aggregate"] != nil
	grouped := formula
	formulaOrder := -1
	windowed := false
	boundary := args["after"]
	if before := args["before"]; before != nil {
		if boundary != nil || args["follow"] == true {
			return root, errors.New("before cannot be combined with after or follow")
		}
		boundary, root.backward = before, true
	}
	list, _ := args["orderBy"].([]any)
	// Reserve a primary-key tie breaker and cap the two slices separately.
	n := len(list) + 1
	columns := make(map[string]orderColumn, min(n, len(selected)))
	buf := make([]string, 2*n)
	orders, directions := buf[:0:n], buf[n:n]
	var scan []string
	addOrder := func(f, direction string) {
		dir := orderDirections[direction]
		orders = append(orders, f)
		directions = append(directions, dir.sql)
		if root.backward {
			scan = append(scan, dir.reverse)
		}
	}
	for _, item := range list {
		name, v := singleOperand(item)
		if name == "" {
			return root, errors.New("each orderBy entry requires one field")
		}
		if column := t.listOrder[name]; column != "" {
			values, _ := v.([]any)
			if priority != nil || len(values) == 0 || len(values) > 200 {
				return root, errors.New("list ordering requires one list of 1 to 200 values")
			}
			priority, priorityColumn = values, column
			filters[column] = true
			columns[ordinal] = orderColumn{sql: alias + "." + t.positionColumn, kind: "integer"}
			addOrder(ordinal, "asc")
			continue
		}
		f := t.column(name)
		rel := t.relations[name]
		if rel.target != nil {
			column, value := singleOperand(v)
			if column == "" || rel.list {
				return root, errors.New("orderBy requires one related column")
			}
			access := useLink(name)
			physical := rel.target.physical[column]
			if physical == "" {
				return root, errors.New("invalid related sort column")
			}
			access.Filters = append(access.Filters, physical)
			f, v = name+"\x00"+physical, value
			columns[f] = orderColumn{sql: rel.target.value(my.dialect, access.alias, physical)}
		}
		direction, _ := v.(string)
		if orderDirections[direction].sql == "" {
			return root, errors.New("invalid sort direction")
		}
		if x, ok := t.measures[f]; ok {
			grouped = true
			measures[x.column] = true
		} else if rel.target != nil {
			filters[name] = true
		} else if m.types[f] != nil {
			filters[f] = true
		} else if formula && f == "aggregate" {
			if formulaOrder >= 0 {
				continue
			}
			formulaOrder = len(orders)
		} else if f != "searchRank" || m.fullText == nil {
			return root, errors.New("invalid sort field")
		}
		addOrder(f, direction)
	}
	for f := range selected {
		if x, ok := t.measures[f]; ok {
			grouped = true
			measures[x.column] = true
		} else if calc := t.computed[f]; calc != nil && calc.Window != nil {
			windowed = true
			grouped = grouped || calc.grouped
		}
	}
	if grouped && args["distinct"] == nil {
		groups = projection.dimensions()
	}
	where, _ := args["where"].(map[string]any)
	if err := projection.timeBuckets(my.dialect, col, args, where, groups, grouped, columns); err != nil {
		return root, err
	}
	for _, f := range groups {
		measures[f] = true
	}
	if _, union := p.Info.ReturnType.(*gql.Union); union && grouped {
		return root, errors.New("a polymorphic target requires row fields")
	}
	countOnly := !formula && grouped && len(groups) == 0 && len(measures) == 1 && measures["*"]
	delete(measures, "*")
	byID := args["id"] != nil
	returning := my.affected && depth == 0
	if !returning {
		if err := checkSelector(p.Info, args, false); err != nil {
			return root, err
		}
	}
	if (grouped || len(groups) > 0) && (byID || lookup || returning) {
		return root, errors.New("primary-key lookups and mutation results require row fields")
	}
	if grouped && !m.allows("stats") && !(countOnly && m.allows("count")) || !grouped && !m.allows("list") && !(byID && m.allows("get")) && !returning {
		return root, errors.New("operation not enabled")
	}
	for _, f := range orders {
		if grouped && f == ordinal {
			return root, errors.New("list ordering requires ungrouped rows")
		}
		if grouped && !(formula && f == "aggregate") && t.measures[f].column == "" && !slices.Contains(groups, f) {
			return root, fmt.Errorf("%s must appear in distinct", f)
		}
	}
	ties := m.keys
	if grouped || len(ties) == 0 {
		ties = groups
	}
	for _, key := range ties {
		if !slices.Contains(orders, key) {
			if !grouped && len(m.keys) > 1 {
				filters[key] = true
			}
			addOrder(key, "asc")
		}
	}
	if !root.backward {
		scan = directions
	}
	var search indexedSearch
	if m.fullText != nil {
		var err error
		search, err = my.compileSearch(t, alias, args, selected, orders, grouped)
		if err != nil {
			return root, err
		}
		if search.Rank != "" {
			columns["searchRank"] = orderColumn{sql: search.Rank, kind: "real"}
		}
	}
	_, showCursor := selected["cursor"]
	cursorSelected := (showCursor || args["follow"] == true) && m.allows("list") && m.types[m.key] != nil
	positionID, _ := boundary.(string)
	token, signed := strings.CutPrefix(positionID, cursorPrefix)
	withCursor := cursorSelected || signed
	if withCursor {
		if depth != 0 && edge == "" || my.affected || byID || len(orders) > 12 || len(token) > 11000 || !grouped && len(groups) > 0 {
			return root, errors.New("cursor requires a root or relation list ordered by up to 12 readable sort keys")
		}
		if grouped && (len(groups) == 0 || args["follow"] == true || args["direction"] != nil) {
			return root, errors.New("group cursors require dimensions without traversal or follow")
		}
		delete(selected, "cursor")
	}
	var grants *cursorGrants
	if withCursor && (join != nil || where != nil || formulaOrder >= 0) {
		grants = new(cursorGrants)
	}
	expression := func(f string) string {
		if key, ok := columns[f]; ok {
			return key.sql
		}
		if x, ok := t.measures[f]; ok {
			if x.column == "*" {
				return "COUNT(*)"
			}
			return x.expression(col(x.column))
		}
		return col(f)
	}
	for i, f := range orders {
		if i == formulaOrder {
			continue
		}
		// A hidden, single-use sort key only needs SQL at rendering time.
		if _, compiled := columns[f]; !compiled && (withCursor || grouped || windowed || selected[f] != nil) {
			columns[f] = orderColumn{sql: expression(f)}
		}
		if !withCursor {
			continue
		}
		if f == ordinal {
			reads[priorityColumn] = true
		} else if name, column, ok := relatedColumn(f); ok {
			links[name].Reads = append(links[name].Reads, column)
			reads[name] = true
		} else if t.measures[f].column == "" && (f != "searchRank" || search.Rank == "") {
			reads[f] = true
		}
		if cursorSelected && selected[f] == nil {
			selected[f] = nil
		}
	}
	var formulaKey string
	var formulaScope any
	root.flat = depth == 0 && (grouped || len(groups) == 0)
	projections := make([]string, 0, len(selected)+len(orders))
	projection.slots = make([]querySlot, 0, len(selected))
	add := func(s querySlot, expr string) {
		root.flat = root.flat && s.child == nil
		name := "_v" + strconv.Itoa(len(projections))
		if key, ok := columns[s.name]; ok {
			key.kind = s.kind
			if key.sql == expr {
				key.alias = name
			}
			columns[s.name] = key
		}
		projections = append(projections, expr+" AS "+name)
		projection.slots = append(projection.slots, s)
	}
	// Only drivers that encode a column differently in JSON need an override.
	var native map[int]string
	addColumn := func(f string) {
		def, raw := m.columns[f], expression(f)
		encoded := my.json.JSONScalar(def, raw)
		if root.flat && encoded != raw {
			i := len(projections)
			ensureMap(&native)[i] = raw + " AS _v" + strconv.Itoa(i)
		}
		add(querySlot{name: f, kind: def.Type}, encoded)
	}
	rawKey := func(f string) bool { return !grouped || !columns[f].bucket && slices.Contains(groups, f) }
	for _, f := range sortedKeys(selected) {
		if f == "__typename" {
			continue
		}
		if f == ordinal || f == "searchRank" && search.Rank != "" {
			key := columns[f]
			add(querySlot{name: f, kind: key.kind}, key.sql)
			continue
		}
		if expr := search.headlines[f]; expr != "" {
			add(querySlot{name: f, kind: "text"}, expr)
			continue
		}
		rel, relation := t.relations[f]
		union, polymorphic := t.unions[f]
		calc := t.computed[f]
		var source string
		if calc != nil {
			if grouped != calc.grouped {
				return root, errors.New("computed field does not match grouping")
			}
			for _, field := range calc.reads {
				reads[field] = true
			}
			if calc.Window != nil {
				if !grouped && len(groups) > 0 || my.affected {
					return root, errors.New("windows cannot use distinct rows or mutation results")
				}
				if calc.measure != "" && calc.measure != "*" {
					measures[calc.measure] = true
				}
				var err error
				source, err = calc.windowSQL(expression, ties)
				if err != nil {
					return root, err
				}
			} else if calc.Relation == "" {
				source = col(calc.Column)
			} else {
				src := t.relations[calc.Relation].target
				link := useLink(calc.Relation)
				link.Reads = append(link.Reads, calc.Column)
				source = src.value(my.dialect, link.alias, calc.Column)
			}
		}
		dateColumn := f
		metric, isMeasure := t.measures[f]
		if metric.timeKind != "" {
			dateColumn = metric.column
		}
		if my.probe == "" && temporalColumn(m.columns[dateColumn].Type) {
			if d, ok := my.json.(catalog.JSONDates); ok {
				my.probe = d.DateProbe(m.Table, m.columns[dateColumn])
			}
		}
		conditional := t.conditional(f, selected[f])
		if conditional && grouped {
			return root, errors.New("conditional columns require ungrouped rows")
		}
		if relation || polymorphic || calc != nil || formula && f == "aggregate" || conditional {
			if relation && rel.target.embedded != nil {
				if grouped {
					return root, errors.New("JSON rows require an ungrouped parent")
				}
				reads[rel.target.embedded.column] = true
			}
			if polymorphic {
				if grouped {
					return root, errors.New("polymorphic fields require ungrouped records")
				}
				reads[union.id], reads[union.kind] = true, true
			}
			for _, key := range rel.keys {
				if !rawKey(key.parent) {
					return root, fmt.Errorf("relationship %s requires %s in distinct", f, key.parent)
				}
				reads[key.parent] = true
			}
			if !(formula && f == "aggregate") {
				reads[f] = true
			}
			aliases := fieldAliases(selected[f])
			raw := conditional && cursorSelected && slices.Contains(orders, f)
			for _, fields := range aliases {
				field := fields[0]
				name := responseName(field)
				if conditional || calc != nil {
					defs := t.args
					if calc != nil {
						defs = calc.args
					} else if len(field.Arguments) == 0 {
						raw = true
						continue
					}
					var args map[string]any
					if len(field.Arguments) > 0 {
						args = nestedArguments(field, p.Info.VariableValues, defs)
					}
					// Bind the guard before the expression for positional placeholders.
					var term string
					if conditional && argument(field.Arguments, "where") != nil {
						input, _ := args["where"].(map[string]any)
						var err error
						term, err = my.predicate(p.Context, t, alias, input, filters, 0, nil)
						if err != nil {
							return root, err
						}
					}
					slot := querySlot{name: "\x00" + name}
					var expr string
					if calc == nil {
						def := m.columns[f]
						slot.kind, expr = def.Type, my.json.JSONScalar(def, col(f))
					} else {
						var err error
						if calc.Type == gql.Boolean {
							slot.kind = "boolean"
						}
						expr, err = calc.project(my, source, field.Name.Value, args)
						if err != nil {
							return root, err
						}
						if calc.Relation != "" && calc.SQL != nil {
							k := t.relations[calc.Relation].keys[0]
							expr = "CASE WHEN " + links[calc.Relation].alias + "." + my.dialect.Quote(k.child) + " IS NOT NULL THEN " + expr + " END"
						}
					}
					if term != "" {
						expr = "CASE WHEN " + term + " THEN " + expr + " END"
					}
					add(slot, expr)
					continue
				}
				if formula && f == "aggregate" {
					if len(aliases) > 1 && formulaOrder >= 0 {
						return root, errors.New("aggregate ordering requires a single expression")
					}
					arg := nestedArguments(field, p.Info.VariableValues, t.expr)
					sql, err := my.aggregate(t, alias, arg["expr"], measures, useLink, func(input map[string]any) (string, error) {
						return my.predicate(p.Context, t, alias, input, filters, 0, grants)
					})
					if err != nil {
						return root, err
					}
					if formulaOrder >= 0 {
						name := "_v" + strconv.Itoa(len(projections))
						columns[f] = orderColumn{sql: name, alias: name}
					}
					formulaKey = "\x00" + name
					formulaScope = arg["expr"]
					add(querySlot{name: formulaKey, kind: "real"}, sql)
					continue
				}
				childParams := p
				childParams.Info.FieldASTs = fields
				if polymorphic {
					projection.extraBranches += int16(len(union.branches) - 1)
					if err := my.selectUnion(union, name, alias, childParams, depth, add); err != nil {
						return root, err
					}
					continue
				}
				childParams.Info.ReturnType = rel.target.row
				defs := rel.target.args
				if rel.walk != nil {
					defs = rel.walk
				}
				childArgs := nestedArguments(field, p.Info.VariableValues, defs)
				if !rel.list {
					childArgs["limit"] = 1
				}
				child, err := my.selectRows(rel.target, childParams, childArgs, depth+1, rel.cursorScope, func(child string, filters map[string]bool, grants *cursorGrants) (string, error) {
					for _, key := range rel.keys {
						filters[key.child] = true
					}
					return my.join(p.Context, rel, alias, child, grants)
				})
				if err != nil {
					return root, err
				}
				add(querySlot{name: "\x00" + name, child: child.projection, list: rel.list}, child.render(false))
			}
			// A cursor or an unconditional alias still needs the original value.
			if !raw {
				continue
			}
		}
		if isMeasure {
			sql := expression(f)
			if metric.timeKind != "" {
				// Aggregates can lose the source column's driver type (notably SQLite).
				// Use the same typed JSON decoder as batched and nested date reads.
				root.flat = false
				sql = my.json.JSONScalar(m.columns[metric.column], sql)
			}
			add(querySlot{name: f, kind: metric.timeKind}, sql)
			continue
		}
		if loader := m.Loaders[f]; loader.Load != nil {
			if grouped {
				return root, errors.New("a loader requires an ungrouped record")
			}
			reads[f] = true
			reads[loader.Key] = true
			addColumn(loader.Key)
			continue
		}
		if name, k := m.reference(f); k != "" {
			if !rawKey(k) {
				return root, fmt.Errorf("%s must appear in distinct", k)
			}
			reads[f] = true
			reads[name] = true
			reads[k] = true
			add(querySlot{name: f, kind: m.columns[k].Type}, col(k))
			continue
		}
		if name, column, ok := relatedColumn(f); ok {
			def := t.relations[name].target.model.columns[column]
			add(querySlot{name: f, kind: def.Type}, my.json.JSONScalar(def, expression(f)))
			continue
		}
		if m.types[f] == nil {
			return root, fmt.Errorf("unknown column %s", f)
		}
		if grouped && !slices.Contains(groups, f) {
			return root, fmt.Errorf("%s must appear in distinct", f)
		}
		reads[f] = true
		if key := columns[f]; key.bucket {
			add(querySlot{name: f}, key.sql)
		} else {
			addColumn(f)
		}
	}
	// A keyed projection needs the unaliased key even for a relation-only selection.
	// The affected-key predicate authorizes it as a filter.
	if key := my.keyed; key != "" && depth == 0 && !slices.ContainsFunc(projection.slots, func(s querySlot) bool { return s.name == key }) {
		addColumn(key)
	}
	// Project the position once so ORDER BY, cursor comparisons and windows
	// share the same bindings even with positional drivers.
	var position string
	if priority != nil {
		var sql strings.Builder
		sql.WriteString("CAST(CASE " + t.value(my.dialect, "_src", priorityColumn))
		for i, value := range priority {
			sql.WriteString(" WHEN " + my.bind(value) + " THEN " + strconv.Itoa(i))
		}
		sql.WriteString(" ELSE " + strconv.Itoa(len(priority)) + " END AS DECIMAL(10,0))")
		position = sql.String()
	}
	// Positional placeholders in FROM precede join scopes and predicates.
	var function string
	var params []string
	var inputs []any
	if fn := t.function; fn != nil {
		my.unsafeCache = true
		function = fn.name
		for _, f := range fn.filters {
			filters[f] = true
		}
		var err error
		inputs, err = fn.values(args)
		if err != nil {
			return root, err
		}
		params = mapSlice(inputs, my.bind)
	}
	// Bind join scopes after projection arguments and before WHERE, including
	// for positional placeholders. Keep hidden targets out of the join only.
	if search.Source != "" {
		my.args = append(my.args, search.Args...)
	}
	joins, cursorScopes, err := my.columnJoins(p.Context, t, alias, links, filters, withCursor, formulaOrder >= 0)
	if err != nil {
		return root, err
	}
	var conditions []string
	if byID {
		id := args["id"]
		for _, key := range m.keys {
			value := id
			if len(m.keys) > 1 {
				value = id.(map[string]any)[t.names[key]]
			}
			filters[key] = true
			conditions = append(conditions, col(key)+"="+my.bind(value))
		}
	}
	// A seek on input rows would change ranks, frames and aggregate values.
	// Bind the outer predicate after the complete inner query on positional drivers.
	outerSeek := boundary != nil && (windowed || grouped)
	var seekValues []any
	offset, _ := args["offset"].(int)
	if boundary != nil && !signed {
		if grouped || len(groups) > 0 || offset != 0 || len(orders) != 1 || orders[0] != m.key || directions[0] != "ASC" {
			return root, errors.New("a raw cursor requires ascending primary-key order without offset")
		}
		// Drivers disagree on non-numeric ID comparisons. Check decimal syntax
		// without narrowing unsigned or lossless integer keys.
		if unionKeyType(m.columns[m.key].Type) == "int" {
			var err error
			if strings.HasPrefix(positionID, "-") {
				_, err = strconv.ParseInt(positionID, 10, 64)
			} else {
				_, err = strconv.ParseUint(strings.TrimPrefix(positionID, "+"), 10, 64)
			}
			if err != nil {
				return root, errors.New("invalid or out-of-scope cursor")
			}
		}
		filters[m.key] = true
		if !outerSeek {
			conditions = append(conditions, my.keyBoundary(col(m.key), boundary, root.backward))
		}
	}

	partitioned := byID && slices.Contains(m.keys, m.PartitionKey) || returning
	walking := args["direction"] != nil
	if walking {
		filters[m.key] = true
		filters[t.relations["walk"].keys[1].child] = true
	} else if join != nil {
		keys := filters
		if m.PartitionKey != "" {
			keys = map[string]bool{}
		}
		cond, err := join(alias, keys, grants)
		if m.PartitionKey != "" {
			partitioned = partitioned || keys[m.PartitionKey]
			maps.Copy(filters, keys)
		}
		if err != nil {
			return root, err
		}
		conditions = append(conditions, cond)
	}
	if value, ok := args["search"]; ok && t.args["search"] != nil {
		text, _ := value.(string)
		if strings.TrimSpace(text) == "" {
			return root, errors.New("search requires non-empty text")
		}
		if m.fullText != nil {
			for _, name := range m.Search.Columns {
				filters[name] = true
				reads[name] = true
			}
		}
		if search.Match != "" {
			conditions = append(conditions, search.Match)
		}
	}
	if where != nil {
		term, err := my.predicate(p.Context, t, alias, where, filters, 0, grants)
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
	}
	access := Access{Unrestricted: args["unrestricted"] == true, Action: action, Function: function, Reads: sortedKeys(reads), Measures: sortedKeys(measures), Filters: sortedKeys(filters)}
	access.Fields = slices.Concat(access.Reads, access.Measures, access.Filters)
	grant, err := my.engine.authorize(p.Context, m, access)
	if err != nil {
		return root, err
	}
	if err := t.requirePartition(grant, where, partitioned); err != nil {
		return root, err
	}
	root.point = byID || lookup
	if m.Search.CrossField && args["search"] != nil {
		if withCursor {
			ensureMap(&cursorScopes)
		}
		checks := []Access{access}
		if grouped {
			checks = append(checks, Access{Action: "list", Function: access.Function, Unrestricted: access.Unrestricted})
		} else if len(groups) > 0 {
			stats := access
			stats.Action = "stats"
			checks = append(checks, stats)
		}
		predicate, err := my.crossFieldMatch(p.Context, t, alias, args["search"].(string), checks, grant, cursorScopes)
		if err != nil {
			return root, err
		}
		conditions = append(conditions, predicate)
	}
	if withCursor {
		scope := args["where"]
		if priority != nil {
			scope = []any{scope, priorityColumn, priority}
		}
		if walking {
			scope = []any{scope, args["direction"], args["depth"]}
		}
		if grants != nil && len(*grants) > 0 {
			scope = []any{scope, grants}
		}
		if cursorScopes != nil {
			scope = []any{scope, cursorScopes}
		}
		if term := args["search"]; term != nil {
			scope = []any{scope, term, m.Search}
		}
		if function != "" {
			scope = []any{scope, function, inputs}
		}
		// A relation uses a shared position across parents, but never shares
		// tokens with a different relationship or the target's root list.
		source := m.Table
		if grouped {
			scope = []any{scope, groups, args["bucket"], args["timeZone"]}
			if formulaOrder >= 0 {
				scope = []any{scope, formulaScope}
			}
			source += "\x00group"
		}
		if edge != "" {
			source += "\x00" + edge
		}
		cursor, err := my.engine.pageCursor(source, orders, directions, scope, grant)
		if err != nil {
			return root, err
		}
		if cursorSelected {
			// Bind public order names, but encode the actual projected values.
			// A normalized GraphQL date can compare differently from stored SQL text.
			dates, _ := my.dialect.(catalog.CursorDate)
			cloned := false
			for i, f := range orders {
				key := formulaKey
				if i != formulaOrder {
					column := columns[f]
					if dates == nil || !temporalColumn(column.kind) {
						continue
					}
					key = "\x00date\x00" + f
					add(querySlot{name: key}, dates.CursorDate(column.sql))
				}
				if !cloned {
					cursor.fields = slices.Clone(orders)
					cloned = true
				}
				cursor.fields[i] = key
			}
			cursor.lastOnly = !showCursor
			projection.cursor = cursor
		}
		if signed {
			if offset != 0 {
				return root, errors.New("cursor cannot be combined with offset")
			}
			seekValues, err = cursor.Decode(positionID, len(cursor.fields))
			if err != nil {
				return root, err
			}
			n := len(orders)
			if outerSeek {
				n = t.seekPrefix(orders, groups, columns, selected)
				outerSeek = n < len(orders)
			}
			if n > 0 {
				conditions = append(conditions, my.seek(seekValues[:n], scan, func(i int) (string, bool) { return columns[orders[i]].sql, m.columns[orders[i]].Required }, outerSeek))
			}
		}
	}
	if walking {
		scope := grant
		if grouped {
			scope, err = my.engine.authorize(p.Context, m, Access{Action: "list", Filters: access.Filters, Fields: access.Filters})
			if err != nil {
				return root, err
			}
		}
		predicate, err := my.walk(t, args, "_t"+strconv.Itoa(depth-1), alias, "", scope)
		if err != nil {
			return root, err
		}
		conditions = append(conditions, predicate)
	}
	conditions = my.appendScope(conditions, alias+".", grant.Match)
	if target := my.targets; target != nil {
		if m.Tenant != "" && grant.Tenant != target.Tenant {
			return root, errors.New("access denied")
		}
		if !reflect.DeepEqual(grant.Match, target.Match) {
			conditions = my.appendScope(conditions, alias+".", target.Match)
		}
	}
	// Representative rows also require grouping access. Key batches must
	// satisfy the same column and row policies as individual lookups.
	if !grouped && len(groups) > 0 || lookup && m.allows("get") {
		access.Action = "stats"
		if lookup {
			access.Action = "get"
		}
		extra, err := my.engine.authorize(p.Context, m, access)
		if err != nil {
			return root, err
		}
		if err := t.requirePartition(extra, where, partitioned); err != nil {
			return root, err
		}
		if !reflect.DeepEqual(grant.Match, extra.Match) {
			conditions = my.appendScope(conditions, alias+".", extra.Match)
		}
	}
	// Only unprojected keys need a separate slot for JSON pages or outer seeks.
	terms := make([]string, len(orders), 2*len(orders))
	aliases := terms[len(orders):cap(terms)]
	nulls, _ := my.dialect.(catalog.NullOrdering)
	for i, f := range orders {
		key := columns[f]
		aliases[i] = key.alias
		if key.alias == "" {
			key.sql = expression(f)
			aliases[i] = "_o" + strconv.Itoa(i)
			projections = append(projections, key.sql+" AS "+aliases[i])
		}
		if root.flat && !outerSeek {
			terms[i] = orderTerm(nulls, cmp.Or(key.alias, key.sql), scan[i])
		} else if my.targets != nil || !grouped && len(groups) > 0 {
			// ROW_NUMBER and action targets cannot reference output aliases.
			terms[i] = orderTerm(nulls, key.sql, scan[i])
		}
	}
	parent := ""
	if t.embedded != nil {
		parent = "_t" + strconv.Itoa(depth-1)
	}
	source := search.Source
	if search.joinAlias != "" {
		key := my.dialect.Quote(m.key)
		joins = " JOIN " + source + " " + search.joinAlias + " ON " + alias + "." + key + "=" + search.joinAlias + "." + key + joins
		source = ""
	}
	if fn := t.function; fn != nil {
		source = fn.call(params)
	} else if source == "" {
		source = t.source(my.dialect, parent)
	}
	if priority != nil {
		source = "(SELECT _src.*," + position + " AS " + t.positionColumn + " FROM " + source + " _src)"
	}
	from := " FROM " + source + " " + alias + joins
	if len(conditions) > 0 {
		from += " WHERE " + strings.Join(conditions, " AND ")
	}
	if my.targets != nil {
		root.target, err = my.targetSQL(t, alias, from, terms, args)
		return root, err
	}
	if len(groups) > 0 {
		// Missing dimensions were appended to orders. With no extra sort
		// fields, GROUP BY can share the page order without changing window ties.
		if grouped && len(groups) == len(orders) {
			groups = orders
		}
		keys := mapSlice(groups, expression)
		if grouped {
			from += " GROUP BY " + strings.Join(keys, ",")
		} else {
			projections = append(projections, "ROW_NUMBER() OVER (PARTITION BY "+strings.Join(keys, ",")+" ORDER BY "+strings.Join(terms, ",")+") AS _rank")
			from = " FROM (SELECT " + strings.Join(projections, ",") + from + ") _ranked WHERE _rank=1"
			projections = []string{"_ranked.*"}
		}
	}

	var seek string
	if outerSeek {
		if seekValues != nil {
			if d, ok := my.dialect.(catalog.AggregateCursor); ok {
				for i, key := range orders {
					if value, ok := seekValues[i].(string); ok && (i == formulaOrder || t.measures[key].column != "") {
						seekValues[i] = d.AggregateCursor(value)
					}
				}
			}
			seek = my.seek(seekValues, scan, func(i int) (string, bool) {
				return aliases[i], !columns[orders[i]].bucket && m.columns[orders[i]].Required
			}, false)
		} else {
			seek = my.keyBoundary(aliases[0], boundary, root.backward)
		}
	}

	limit, limited := args["limit"].(int)
	if !limited {
		limit, limited = t.args["limit"].DefaultValue.(int)
	}
	if limit < 0 || limit > 200 || offset < 0 {
		return root, errors.New("limit must be 0 to 200 and offset nonnegative")
	}
	requested := limit
	limit = min(limit, t.maxLimit)
	if my.observer != nil {
		field := p.Info.FieldASTs[0]
		page := &observedPage{Path: responseName(field), Limit: limit, NoLimit: !limited, Aggregate: grouped, Singular: byID,
			TopN: len(list) > 0 && limit == requested && explicitLimit(field, p.Info.VariableValues)}
		if grouped && len(groups) == 0 && limit != 0 {
			page.NoLimit = true
			page.Limit = 0
		}
		projection.page = page
		if my.observer.MissingName != nil && (t.display != "" || len(t.displayLinks) > 0) {
			page.label = &nameCheck{access: access, field: field.Name.Value, lookup: t.display != "" && where != nil && filtersBy(where, t.names[t.display])}
		}
	}
	if byID && depth == 0 && m.View != nil {
		// A view has no physical uniqueness constraint. Detect a broken key
		// declaration in the same query, even with a default page size of one.
		projection.uniqueViewLookup = true
		limit, limited = 2, true
	}
	bounds := ""
	if limited && !returning {
		bounds = " LIMIT " + my.bind(limit)
	}
	if offset > 0 {
		if d, ok := my.dialect.(interface{ OffsetOnlyLimit() string }); ok && bounds == "" {
			bounds = d.OffsetOnlyLimit()
		}
		bounds += " OFFSET " + my.bind(offset)
	}
	// Delay rendering until the batch knows whether it needs a JSON envelope.
	nested := my.json
	root.render = func(direct bool) string {
		fields, output := projections, "*"
		if direct {
			for i, expr := range native {
				fields[i] = expr
			}
			n := len(projection.slots)
			if !outerSeek {
				fields = fields[:n]
			} else if n < len(fields) {
				// Keep native types and only return the data slots to readRows.
				names := make([]string, n)
				for i := range names {
					names[i] = "_v" + strconv.Itoa(i)
				}
				output = cmp.Or(strings.Join(names, ","), "1")
			}
		}
		page := "SELECT " + cmp.Or(strings.Join(fields, ","), "1") + from
		if outerSeek {
			page = "SELECT " + output + " FROM (" + page + ") _visible WHERE " + seek
		}
		// Each root is rendered once. Reuse the order buffer after its last consumer.
		byAlias := func(prefix string, dirs []string) {
			for i, dir := range dirs {
				terms[i] = orderTerm(nulls, prefix+aliases[i], dir)
			}
		}
		if !direct || outerSeek {
			byAlias("", scan)
		}
		if len(terms) > 0 {
			page += " ORDER BY " + strings.Join(terms, ",")
		}
		page += bounds
		if direct {
			return page
		}
		key := "1"
		if len(terms) == 1 && directions[0] == "ASC" {
			key = "_pageRows." + aliases[0]
		} else if len(terms) > 0 {
			byAlias("_pageRows.", directions)
			key = "ROW_NUMBER() OVER (ORDER BY " + strings.Join(terms, ",") + ")"
		}
		values := make([]string, len(projection.slots))
		for i, slot := range projection.slots {
			values[i] = "_pageRows._v" + strconv.Itoa(i)
			if slot.child != nil {
				values[i] = nested.JSONValue(values[i])
			}
		}
		row := nested.JSONRow(values)
		return nested.JSONList("SELECT " + row + " AS _value," + key + " AS _key FROM (" + page + ") _pageRows")
	}
	return root, nil
}

func (my *tableProjection) complete(e *Engine, ctx context.Context, r Runner) error {
	if my.uniqueViewLookup && len(my.rows) > 1 {
		return fmt.Errorf("non-unique view key on %s", my.model.PublicName)
	}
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

func (my tableRelation) pivotGrant(ctx context.Context, e *Engine) (Grant, error) {
	keys := []string{my.from, my.to}
	return e.authorize(ctx, my.pivot, Access{Action: "list", Reads: keys, Fields: keys, Filters: keys[:1:1]})
}

func (my *tableCompiler) join(ctx context.Context, rel tableRelation, parent, child string, grants *cursorGrants) (string, error) {
	my.related = true
	if rel.target.embedded != nil {
		return "1=1", nil
	}
	q := my.dialect.Quote
	if rel.array != noArray {
		k := rel.keys[0]
		column, key := parent+"."+q(k.parent), child+"."+q(k.child)
		if rel.array == arrayChild {
			column, key = key, column
		}
		return my.dialect.(catalog.Arrays).ArrayMember(column, key), nil
	}
	if rel.pivot == nil {
		terms := make([]string, len(rel.keys))
		for i, key := range rel.keys {
			terms[i] = child + "." + q(key.child) + "=" + parent + "." + q(key.parent)
		}
		return strings.Join(terms, " AND "), nil
	}
	source := parent + "." + q(rel.keys[0].parent)
	target := child + "." + q(rel.keys[0].child)
	grant, err := rel.pivotGrant(ctx, my.engine)
	if err != nil {
		return "", err
	}
	grants.add(grant)
	conditions := append(my.appendScope(nil, "_bridge.", grant.Match), "_bridge."+q(rel.from)+"="+source)
	return target + " IN (SELECT _bridge." + q(rel.to) + " FROM " + catalog.TableSQL(my.dialect, rel.pivot.Table) + " _bridge WHERE " + strings.Join(conditions, " AND ") + ")", nil
}

func orderTerm(nulls catalog.NullOrdering, value, direction string) string {
	dir, position, explicit := strings.Cut(direction, " NULLS ")
	if explicit && nulls != nil {
		return nulls.OrderNulls(value, dir, position == "FIRST")
	}
	return value + " " + direction
}

// seekPrefix returns the leading keys that are constant throughout each
// group and every selected window partition. Time buckets are expressions,
// so comparing the unbucketed column would split a group.
func (my *tableSchema) seekPrefix(orders, groups []string, columns map[string]orderColumn, selected map[string][]*ast.Field) int {
	n := len(orders)
	for i, key := range orders {
		if columns[key].bucket || len(groups) > 0 && !slices.Contains(groups, key) {
			n = i
			break
		}
	}
	for f := range selected {
		if n == 0 {
			break
		}
		if calc := my.computed[f]; calc != nil && calc.Window != nil {
			for i, key := range orders[:n] {
				if !slices.Contains(calc.Window.PartitionBy, key) {
					n = i
					break
				}
			}
		}
	}
	return n
}
