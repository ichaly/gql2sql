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
	"sync"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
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
	layout           *rowLayout
	cursor           *pageCursor
	slots            []querySlot
	*tableSchema
	selected selection
	loaders  []string
	rows     []*resultRow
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
	probe       []string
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
	rebind   func(string, int) string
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
			pos.advance(rows[len(rows)-1].get("cursor").(string))
		}
		return rows, nil
	}, nil
}

// Key readers and mutation readbacks each run exactly one root on their caller's runner.
func (my *readBatch) read(t *tableSchema, p gql.ResolveParams, runner Runner, args map[string]any, where joinCondition) ([]*resultRow, error) {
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
	if !cache.eligible(c.engine) || c.probe != nil || c.unsafeCache || single && r.point && !c.related && len(cache.deps) == 1 {
		cache = nil
	}
	group := my.rebind != nil && len(my.roots) == 1 && c.probe == nil && !c.unsafeCache
	if single && cache == nil && !group {
		query := r.render(true)
		if my.rebind != nil {
			query = my.rebind(query, 0)
		}
		rows, err := r.projection.rowLayout().readRows(ctx, runner, query, c.args)
		if err != nil {
			return c.engine.failed(ctx, err)
		}
		if r.backward {
			slices.Reverse(rows)
		}
		r.projection.rows = rows
		return r.projection.complete(c.engine, ctx, runner)
	}
	var probe []any
	var raw []string
	var err error
	if group {
		raw, err = c.engine.polls.read(ctx, c.engine, r.render(false), c.args, my.rebind)
	} else {
		expressions := mapSlice(my.roots, func(root rootSelection) string { return root.render(false) })
		var dest []any
		if c.probe != nil {
			probe, dest = scanDestinations[any](len(c.probe))
			expressions = append(expressions, c.probe...)
		}
		query := "SELECT " + strings.Join(expressions, ",")
		if my.rebind != nil {
			query = my.rebind(query, 0)
		}
		load := func() ([]string, error) { return readResults(ctx, runner, query, c.args, len(my.roots), dest) }
		if cache != nil {
			raw, err = cache.read(ctx, c, runner, query, len(my.roots), load)
		} else {
			raw, err = load()
		}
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
		projection.rows = make([]*resultRow, 0, len(values))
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

func readResults(ctx context.Context, runner Runner, query string, args []any, width int, probe []any) ([]string, error) {
	raw, dest := scanDestinations[string](width)
	dest = append(dest, probe...)
	found, err := scanOne(ctx, runner, query, args, dest...)
	if err == nil && !found {
		return nil, errors.New("missing compiled result")
	}
	return raw, err
}

func (my *tableProjection) unpack(c *tableCompiler, row, probe []any) (*resultRow, error) {
	if len(row) != len(my.slots) {
		return nil, errors.New("invalid compiled row")
	}
	out := my.rowLayout().row(row)
	for i, s := range my.slots {
		v := row[i]
		if s.child != nil {
			if s.kind == "union" && v == nil {
				out.values[i] = absentSlot{}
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
						child.set("\x00type", s.child.row)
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
		if s.kind == "union" {
			out.set(s.name, v)
		} else {
			out.values[i] = v
		}
	}
	// Parent collections already own child rows. A second slice only
	// serves roots, cursor filling and batch loaders.
	if my.rows != nil || my.cursor != nil || len(my.loaders) > 0 {
		my.rows = append(my.rows, out)
	}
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
		if my.model.exposed[field].groupable {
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
	return sortedSet(keys)
}

func (my *rowPlan) timeBuckets(args, where map[string]any) error {
	input, ok := args["bucket"].(map[string]any)
	if !ok {
		if args["timeZone"] == nil {
			return nil
		}
		return errors.New("timeZone requires bucket")
	}
	calendar, ok := my.dialect.(catalog.Calendar)
	if !ok || !my.grouped || len(input) == 0 {
		return errors.New("bucket requires a temporal group and an aggregate")
	}
	for name, raw := range input {
		f := my.physical[name]
		pattern, ok := raw.(catalog.CalendarUnit)
		if !ok || my.selected[f] == nil || !slices.Contains(my.groups, f) {
			return fmt.Errorf("bucket requires a selected time group and unit for %s", name)
		}
		value := my.col(f)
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
		my.columns[f] = orderColumn{sql: calendar.TimeBucket(my.model.columns[f], value, pattern, offset), bucket: true}
	}
	return nil
}

// A path contributes to the cursor scope only when it changes membership or ordering.
func (my *rowPlan) columnJoins(ctx context.Context, withCursor bool) (string, map[string]Grant, error) {
	var joins string
	var cursorScopes map[string]Grant
	for _, name := range sortedKeys(my.links) {
		// Sorting by path places each shared prefix before its children.
		src, from, edge := my.tableSchema, my.alias, name
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			parent := my.links[name[:i]]
			src, from, edge = parent.target, parent.alias, name[i+1:]
		}
		rel := src.relations[edge]
		access := my.links[name]
		access.target = rel.target
		if len(access.Filters) > 0 {
			for _, k := range rel.keys {
				my.filters[k.parent] = true
			}
		}
		target := rel.target.model
		grant, err := rel.joinGrant(ctx, my.engine, access.Access)
		if err != nil {
			return "", nil, err
		}
		bindMeasures := my.formulaOrder >= 0 && len(access.measures) > 0 && withCursor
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
			stats, err := my.engine.authorize(ctx, target, Access{Action: "stats", Measures: access.measures})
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

func (my *tableCompiler) dateProbe(m *model, def catalog.Column) {
	if my.probe == nil && temporalColumn(def.Type) {
		if d, ok := my.json.(catalog.JSONDates); ok {
			my.probe = d.DateProbe(m.Table, def)
		}
	}
}

// Only temporary indexes are reusable. Discard wide selections and clear
// all names and SQL before another request can borrow them.
type fieldIndexes struct {
	filters, reads, metrics map[string]bool
	columns                 map[string]orderColumn
	fields                  selection
}

var selectionIndexes = sync.Pool{New: func() any {
	return &fieldIndexes{filters: map[string]bool{}, reads: map[string]bool{}, metrics: map[string]bool{}, columns: map[string]orderColumn{}, fields: selection{}}
}}

func (my *rowPlan) release() {
	if my.observer == nil {
		my.selected = nil
	}
	idx := my.fieldIndexes
	if max(len(idx.filters), len(idx.reads), len(idx.metrics), len(idx.columns), len(idx.fields)) > 64 {
		return
	}
	clear(idx.filters)
	clear(idx.reads)
	clear(idx.metrics)
	clear(idx.columns)
	clear(idx.fields)
	selectionIndexes.Put(idx)
}

// rowPlan belongs to a single SELECT. Recursive plans share bindings and
// limits through tableCompiler, but never share permissions or sort keys.
type rowPlan struct {
	depth                             int
	byID, lookup, returning, backward bool

	*tableCompiler
	*tableProjection
	alias string
	links map[string]*columnJoin
	*fieldIndexes
	groups, ties, orders, directions, scan []string
	grouped, windowed, formula, countOnly  bool
	formulaOrder                           int
	formulaKey                             string
	formulaScope                           any
	priority                               []any
	priorityColumn                         string
	grants                                 *cursorGrants
	cursorSelected, flat                   bool
	projections                            []string
	native                                 map[int]string
}

// Internal sort keys cannot collide with column names or dotted JSON members.
const ordinal = "\x01"

func (my *rowPlan) link(name string) *columnJoin {
	if my.links[name] == nil {
		ensureMap(&my.links)[name] = &columnJoin{alias: "_j" + strconv.Itoa(len(my.links))}
	}
	return my.links[name]
}

func (my *rowPlan) col(f string) string { return my.value(my.dialect, my.alias, f) }

func (my *rowPlan) expression(f string) string {
	if key, ok := my.columns[f]; ok {
		return key.sql
	}
	if x, ok := my.measures[f]; ok {
		if x.column == "*" {
			return "COUNT(*)"
		}
		return x.expression(my.dialect, my.col(x.column))
	}
	return my.col(f)
}

func (my *rowPlan) add(s querySlot, expr string) {
	// A derived date loses the driver type on SQLite. Decode it like a nested date.
	if s.child != nil || temporalColumn(s.kind) && my.model.columns[s.name].Name == "" {
		my.flat = false
	}
	name := "_v" + strconv.Itoa(len(my.projections))
	if key, ok := my.columns[s.name]; ok {
		key.kind = s.kind
		if key.sql == expr {
			key.alias = name
		}
		my.columns[s.name] = key
	}
	my.projections = append(my.projections, expr+" AS "+name)
	my.slots = append(my.slots, s)
}

// Only drivers that encode a column differently in JSON need an override.
func (my *rowPlan) addColumn(f string) {
	def, raw := my.model.columns[f], my.expression(f)
	encoded := my.json.JSONScalar(def, raw)
	if my.flat && encoded != raw {
		i := len(my.projections)
		ensureMap(&my.native)[i] = raw + " AS _v" + strconv.Itoa(i)
	}
	my.add(querySlot{name: f, kind: def.Type}, encoded)
}

func (my *rowPlan) addOrder(f, direction string) {
	dir := orderDirections[direction]
	my.orders = append(my.orders, f)
	my.directions = append(my.directions, dir.sql)
	if my.backward {
		my.scan = append(my.scan, dir.reverse)
	}
}

func (my *rowPlan) parseOrder(args map[string]any, list []any) error {
	t, m := my.tableSchema, my.model
	distinct, _ := args["distinct"].([]any)
	for _, v := range distinct {
		f, ok := v.(string)
		if !ok || !m.exposed[f].groupable || slices.Contains(my.groups, f) {
			return errors.New("invalid distinct column")
		}
		my.groups = append(my.groups, f)
	}
	my.formula = t.expr != nil && my.selected["aggregate"] != nil
	my.grouped = my.formula
	my.formulaOrder = -1
	my.windowed = t.window != nil && my.selected["window"] != nil
	// Reserve a primary-key tie breaker and cap the two slices separately.
	n := len(list) + 1
	buf := make([]string, 2*n)
	my.orders, my.directions = buf[:0:n], buf[n:n]
	for _, item := range list {
		name, v := singleOperand(item)
		if name == "" {
			return errors.New("each orderBy entry requires one field")
		}
		if column := t.listOrder[name]; column != "" {
			values, _ := v.([]any)
			if my.priority != nil || len(values) == 0 || len(values) > 200 {
				return errors.New("list ordering requires one list of 1 to 200 values")
			}
			my.priority, my.priorityColumn = values, column
			my.filters[column] = true
			my.columns[ordinal] = orderColumn{sql: my.alias + "." + t.positionColumn, kind: "integer"}
			my.addOrder(ordinal, "asc")
			continue
		}
		f := t.column(name)
		rel := t.relations[name]
		if rel.target != nil {
			column, value := singleOperand(v)
			if column == "" || rel.list {
				return errors.New("orderBy requires one related column")
			}
			access := my.link(name)
			physical := rel.target.physical[column]
			if physical == "" {
				return errors.New("invalid related sort column")
			}
			access.Filters = append(access.Filters, physical)
			f, v = name+"\x00"+physical, value
			my.columns[f] = orderColumn{sql: rel.target.value(my.dialect, access.alias, physical)}
		}
		direction, _ := v.(string)
		if orderDirections[direction].sql == "" {
			return errors.New("invalid sort direction")
		}
		if x, ok := t.measures[f]; ok {
			my.grouped = true
			my.metrics[x.column] = true
		} else if rel.target != nil {
			my.filters[name] = true
		} else if m.exposed[f].scalar != nil {
			my.filters[f] = true
		} else if my.formula && f == "aggregate" {
			if my.formulaOrder >= 0 {
				continue
			}
			my.formulaOrder = len(my.orders)
		} else if f != "searchRank" || m.fullText == nil {
			return errors.New("invalid sort field")
		}
		my.addOrder(f, direction)
	}
	return nil
}

func (my *rowPlan) groupRows(info gql.ResolveInfo, args, where map[string]any) error {
	t, m := my.tableSchema, my.model
	for f := range my.selected {
		if x, ok := t.measures[f]; ok {
			my.grouped = true
			my.metrics[x.column] = true
		} else if calc := t.computed[f]; calc != nil && calc.Window != nil {
			my.windowed = true
			my.grouped = my.grouped || calc.grouped
		}
	}
	if my.grouped && args["distinct"] == nil {
		my.groups = my.dimensions()
	}
	if err := my.timeBuckets(args, where); err != nil {
		return err
	}
	for _, f := range my.groups {
		my.metrics[f] = true
	}
	if _, union := info.ReturnType.(*gql.Union); union && my.grouped {
		return errors.New("a polymorphic target requires row fields")
	}
	my.countOnly = !my.formula && my.grouped && len(my.groups) == 0 && len(my.metrics) == 1 && my.metrics["*"]
	delete(my.metrics, "*")

	if !my.returning {
		if err := checkSelector(info, args, false); err != nil {
			return err
		}
	}
	if (my.grouped || len(my.groups) > 0) && (my.byID || my.lookup || my.returning) {
		return errors.New("primary-key lookups and mutation results require row fields")
	}
	if my.grouped && !m.allows("stats") && !(my.countOnly && m.allows("count")) ||
		!my.grouped && !m.allows("list") && !(my.byID && m.allows("get")) && !my.returning {
		return errors.New("operation not enabled")
	}
	for _, f := range my.orders {
		if my.grouped && f == ordinal {
			return errors.New("list ordering requires ungrouped rows")
		}
		if my.grouped && !(my.formula && f == "aggregate") && t.measures[f].column == "" && !slices.Contains(my.groups, f) {
			return fmt.Errorf("%s must appear in distinct", f)
		}
	}
	my.ties = m.keys
	if my.grouped || len(my.ties) == 0 {
		my.ties = my.groups
	}
	for _, key := range my.ties {
		if !slices.Contains(my.orders, key) {
			if !my.grouped && len(m.keys) > 1 {
				my.filters[key] = true
			}
			my.addOrder(key, "asc")
		}
	}
	if !my.backward {
		my.scan = my.directions
	}
	return nil
}

func (my *rowPlan) projectOrder(withCursor bool, search indexedSearch) {
	for i, f := range my.orders {
		if i == my.formulaOrder {
			continue
		}
		// A hidden, single-use sort key only needs SQL at rendering time.
		if _, compiled := my.columns[f]; !compiled && (withCursor || my.grouped || my.windowed || my.selected[f] != nil) {
			my.columns[f] = orderColumn{sql: my.expression(f)}
		}
		if !withCursor {
			continue
		}
		if f == ordinal {
			my.reads[my.priorityColumn] = true
		} else if name, column, ok := strings.Cut(f, "\x00"); ok {
			my.links[name].Reads = append(my.links[name].Reads, column)
			my.reads[name] = true
		} else if my.measures[f].column == "" && (f != "searchRank" || search.Rank == "") {
			my.reads[f] = true
		}
		if my.cursorSelected && my.selected[f] == nil {
			my.selected[f] = nil
		}
	}
}

func (my *rowPlan) computedColumn(p gql.ResolveParams, f string, calc *computedField, conditional bool) (bool, error) {
	t, m := my.tableSchema, my.model
	var source string
	if calc != nil {
		if my.grouped != calc.grouped {
			return false, errors.New("computed field does not match grouping")
		}
		for _, field := range calc.reads {
			my.reads[field] = true
		}
		if calc.Window != nil {
			if !my.grouped && len(my.groups) > 0 || my.affected {
				return false, errors.New("windows cannot use distinct rows or mutation results")
			}
			if calc.measure != "" && calc.measure != "*" {
				my.metrics[calc.measure] = true
			}
			var err error
			source, err = calc.windowSQL(my.expression, my.ties)
			if err != nil {
				return false, err
			}
		} else if calc.Relation == "" {
			source = my.col(calc.Column)
		} else {
			src := t.relations[calc.Relation].target
			link := my.link(calc.Relation)
			link.Reads = append(link.Reads, calc.Column)
			source = src.value(my.dialect, link.alias, calc.Column)
		}
	}
	if calc != nil && calc.timeKind != "" {
		source = my.json.JSONScalar(m.columns[calc.Column], source)
	}

	raw := conditional && my.cursorSelected && slices.Contains(my.orders, f)
	for _, fields := range fieldAliases(my.selected[f]) {
		field := fields[0]
		name := responseName(field)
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
			term, err = my.predicate(p.Context, t, my.alias, input, my.filters, 0, nil)
			if err != nil {
				return false, err
			}
		}
		slot := querySlot{name: "\x00" + name}
		var expr string
		if calc == nil {
			def := m.columns[f]
			slot.kind, expr = def.Type, my.json.JSONScalar(def, my.col(f))
		} else {
			var err error
			slot.kind = calc.timeKind
			if calc.Type == gql.Boolean {
				slot.kind = "boolean"
			}
			expr, err = calc.project(my.tableCompiler, source, field.Name.Value, args)
			if err != nil {
				return false, err
			}
			if calc.Relation != "" && calc.SQL != nil {
				k := t.relations[calc.Relation].keys[0]
				expr = "CASE WHEN " + my.links[calc.Relation].alias + "." + my.dialect.Quote(k.child) + " IS NOT NULL THEN " + expr + " END"
			}
		}
		if term != "" {
			expr = "CASE WHEN " + term + " THEN " + expr + " END"
		}
		my.add(slot, expr)
	}
	return raw, nil
}

func (my *rowPlan) rawKey(f string) bool {
	return !my.grouped || !my.columns[f].bucket && slices.Contains(my.groups, f)
}

func (my *rowPlan) selectRelated(p gql.ResolveParams, f string, rel tableRelation, union unionField) error {
	polymorphic := union.typ != nil
	if !polymorphic && rel.target.embedded != nil {
		if my.grouped {
			return errors.New("JSON rows require an ungrouped parent")
		}
		my.reads[rel.target.embedded.column] = true
	}
	if polymorphic {
		if my.grouped {
			return errors.New("polymorphic fields require ungrouped records")
		}
		my.reads[union.id], my.reads[union.kind] = true, true
	}
	for _, key := range rel.keys {
		if !my.rawKey(key.parent) {
			return fmt.Errorf("relationship %s requires %s in distinct", f, key.parent)
		}
		my.reads[key.parent] = true
	}

	my.reads[f] = true
	for _, fields := range fieldAliases(my.selected[f]) {
		field := fields[0]
		name := responseName(field)
		childParams := p
		childParams.Info.FieldASTs = fields
		if polymorphic {
			if err := my.selectUnion(union, name, childParams, my.depth); err != nil {
				return err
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
		child, err := my.selectRows(rel.target, childParams, childArgs, my.depth+1, rel.cursorScope, func(child string, filters map[string]bool, grants *cursorGrants) (string, error) {
			for _, key := range rel.keys {
				filters[key.child] = true
			}
			return my.join(p.Context, rel, my.alias, child, grants)
		})
		if err != nil {
			return err
		}
		my.add(querySlot{name: "\x00" + name, child: child.projection, list: rel.list}, child.render(false))
	}
	return nil
}

func (my *rowPlan) selectAggregate(p gql.ResolveParams, f string) error {
	aliases := fieldAliases(my.selected[f])
	if len(aliases) > 1 && my.formulaOrder >= 0 {
		return errors.New("aggregate ordering requires a single expression")
	}
	for _, fields := range aliases {
		field := fields[0]
		arg := nestedArguments(field, p.Info.VariableValues, my.expr)
		sql, err := my.aggregate(p.Context, arg["expr"])
		if err != nil {
			return err
		}
		if my.formulaOrder >= 0 {
			name := "_v" + strconv.Itoa(len(my.projections))
			my.columns[f] = orderColumn{sql: name, alias: name}
		}
		my.formulaKey = "\x00" + responseName(field)
		my.formulaScope = arg["expr"]
		my.add(querySlot{name: my.formulaKey, kind: "real"}, sql)
	}
	return nil
}

func (my *rowPlan) selectFields(p gql.ResolveParams, search indexedSearch) error {
	t, m := my.tableSchema, my.model
	my.flat = my.depth == 0 && (my.grouped || len(my.groups) == 0)
	my.projections = make([]string, 0, len(my.selected)+len(my.orders))
	my.slots = make([]querySlot, 0, len(my.selected))
	var texts []string
	for _, f := range sortedKeys(my.selected) {
		if f == "__typename" {
			continue
		}
		if f == ordinal || f == "searchRank" && search.Rank != "" {
			key := my.columns[f]
			my.add(querySlot{name: f, kind: key.kind}, key.sql)
			continue
		}
		if expr := search.headlines[f]; expr != "" {
			my.add(querySlot{name: f, kind: "text"}, expr)
			continue
		}
		if f == "window" && t.window != nil {
			if my.grouped || len(my.groups) != 0 || my.affected {
				return errors.New("window requires ungrouped rows")
			}
			for _, fields := range fieldAliases(my.selected[f]) {
				if err := my.selectWindow(p.Info, fields); err != nil {
					return err
				}
			}
			continue
		}
		rel, relation := t.relations[f]
		union, polymorphic := t.unions[f]
		calc := t.computed[f]
		dateColumn := f
		metric, isMeasure := t.measures[f]
		if metric.timeKind != "" {
			dateColumn = metric.column
		} else if calc != nil && calc.timeKind != "" {
			dateColumn = calc.Column
		}
		my.dateProbe(m, m.columns[dateColumn])
		conditional := t.conditional(f, my.selected[f])
		if conditional && my.grouped {
			return errors.New("conditional columns require ungrouped rows")
		}
		if calc != nil || conditional {
			my.reads[f] = true
			raw, err := my.computedColumn(p, f, calc, conditional)
			if err != nil {
				return err
			}
			if !raw {
				continue
			}
		} else if my.formula && f == "aggregate" {
			if err := my.selectAggregate(p, f); err != nil {
				return err
			}
			continue
		} else if relation || polymorphic {
			if err := my.selectRelated(p, f, rel, union); err != nil {
				return err
			}
			continue
		}
		if isMeasure {
			sql := my.expression(f)
			if metric.timeKind != "" {
				sql = my.json.JSONScalar(m.columns[metric.column], sql)
			}
			my.add(querySlot{name: f, kind: metric.timeKind}, sql)
			continue
		}
		if loader := m.Loaders[f]; loader.Load != nil {
			if my.grouped {
				return errors.New("a loader requires an ungrouped record")
			}
			my.reads[f] = true
			my.reads[loader.Key] = true
			my.loaders = append(my.loaders, f)
			continue
		}
		if name, k := m.reference(f); k != "" {
			if !my.rawKey(k) {
				return fmt.Errorf("%s must appear in distinct", k)
			}
			my.reads[f] = true
			my.reads[name] = true
			my.reads[k] = true
			my.add(querySlot{name: f, kind: m.columns[k].Type}, my.col(k))
			continue
		}
		if name, column, ok := strings.Cut(f, "\x00"); ok {
			def := t.relations[name].target.model.columns[column]
			my.add(querySlot{name: f, kind: def.Type}, my.json.JSONScalar(def, my.expression(f)))
			continue
		}
		if m.exposed[f].scalar == nil {
			return fmt.Errorf("unknown column %s", f)
		}
		if my.grouped && !slices.Contains(my.groups, f) {
			return fmt.Errorf("%s must appear in distinct", f)
		}
		my.reads[f] = true
		if m.TextInputs[f].Load != nil {
			texts = append(texts, f)
		}
		if key := my.columns[f]; key.bucket {
			my.add(querySlot{name: f}, key.sql)
		} else {
			my.addColumn(f)
		}
	}
	// Aliased guards do not supply the unguarded key. Check the finished
	// projection so several loaders and a keyed read can reuse one slot.
	require := func(key string) {
		if !slices.ContainsFunc(my.slots, func(s querySlot) bool { return s.name == key }) {
			my.addColumn(key)
		}
	}
	if my.keyed != "" && my.depth == 0 {
		require(my.keyed)
	}
	for _, name := range my.loaders {
		require(m.Loaders[name].Key)
	}
	// Loaders see stored keys before external text replaces those keys.
	my.loaders = append(my.loaders, texts...)
	return nil
}

func (my *tableCompiler) selectRows(t *tableSchema, p gql.ResolveParams, args map[string]any, depth int, edge string, join joinCondition) (rootSelection, error) {
	projection := &tableProjection{tableSchema: t}
	root := rootSelection{projection: projection}
	m := t.model
	plan := rowPlan{
		tableCompiler: my, tableProjection: projection, fieldIndexes: selectionIndexes.Get().(*fieldIndexes),
		alias: "_t" + strconv.Itoa(depth), depth: depth, byID: args["id"] != nil,
		returning: my.affected && depth == 0, lookup: my.keyed != "" && depth == 0 && !my.affected,
	}
	defer plan.release()
	if my.targets == nil {
		// Only diagnostics need the selection after SQL compilation.
		fields := plan.fieldIndexes.fields
		if my.observer != nil {
			fields = selection{}
		}
		projection.selected = fields.collect(p.Info, t)
		if plan.lookup {
			plan.reads[my.keyed] = true
		}
	} else {
		plan.reads[m.key] = true
		for _, f := range my.targetFields {
			plan.reads[f.column] = true
		}
	}
	boundary := args["after"]
	if before := args["before"]; before != nil {
		if boundary != nil || args["follow"] == true {
			return root, errors.New("before cannot be combined with after or follow")
		}
		boundary, plan.backward = before, true
	}
	list, _ := args["orderBy"].([]any)
	where, _ := args["where"].(map[string]any)
	if err := plan.parseOrder(args, list); err != nil {
		return root, err
	}
	if err := plan.groupRows(p.Info, args, where); err != nil {
		return root, err
	}
	var search indexedSearch
	if m.fullText != nil {
		var err error
		search, err = my.compileSearch(t, plan.alias, args, plan.selected, plan.orders, plan.grouped)
		if err != nil {
			return root, err
		}
		if search.Rank != "" {
			plan.columns["searchRank"] = orderColumn{sql: search.Rank, kind: "real"}
		}
	}
	_, showCursor := plan.selected["cursor"]
	plan.cursorSelected = (showCursor || args["follow"] == true) && m.allows("list") && m.hasSingleID()
	positionID, _ := boundary.(string)
	token, signed := strings.CutPrefix(positionID, cursorPrefix)
	withCursor := plan.cursorSelected || signed
	if withCursor {
		if depth != 0 && edge == "" || my.affected || plan.byID || len(plan.orders) > 12 || len(token) > 11000 || !plan.grouped && len(plan.groups) > 0 {
			return root, errors.New("cursor requires a root or relation list ordered by up to 12 readable sort keys")
		}
		if plan.grouped && (len(plan.groups) == 0 || args["follow"] == true || args["direction"] != nil) {
			return root, errors.New("group cursors require dimensions without traversal or follow")
		}
		delete(plan.selected, "cursor")
	}

	if withCursor && (join != nil || where != nil || plan.formulaOrder >= 0) {
		plan.grants = new(cursorGrants)
	}

	plan.projectOrder(withCursor, search)
	if err := plan.selectFields(p, search); err != nil {
		return root, err
	}
	root.flat, root.backward, root.point = plan.flat, plan.backward, plan.byID || plan.lookup

	page := rowPage{args: args, where: where, ordered: len(list) > 0, boundary: boundary, signed: signed, showCursor: showCursor, withCursor: withCursor}
	page.offset, _ = args["offset"].(int)
	if err := plan.bindSource(p.Context, search, &page); err != nil {
		return root, err
	}
	if err := plan.predicates(p.Context, join, search, &page); err != nil {
		return root, err
	}
	if err := plan.authorizePage(p.Context, edge, &page); err != nil {
		return root, err
	}
	return plan.finish(root, &page, p.Info)
}

// Bound inputs and SQL for one page. No page state is shared with child rows.
type rowPage struct {
	args, where                               map[string]any
	ordered, partitioned                      bool
	from, function                            string
	inputs                                    []any
	scopes                                    map[string]Grant
	boundary                                  any
	signed, showCursor, withCursor, outerSeek bool
	seekValues                                []any
	offset                                    int
	conditions                                []string
	access                                    Access
}

func (my *rowPlan) bindSource(ctx context.Context, search indexedSearch, page *rowPage) error {
	t, m := my.tableSchema, my.model
	// Project the position once so ORDER BY, cursor comparisons and windows
	// share the same bindings even with positional drivers.
	var position string
	if my.priority != nil {
		var sql strings.Builder
		sql.WriteString("CAST(CASE " + t.value(my.dialect, "_src", my.priorityColumn))
		for i, value := range my.priority {
			sql.WriteString(" WHEN " + my.bind(value) + " THEN " + strconv.Itoa(i))
		}
		sql.WriteString(" ELSE " + strconv.Itoa(len(my.priority)) + " END AS DECIMAL(10,0))")
		position = sql.String()
	}
	// Positional placeholders in FROM precede join scopes and predicates.
	var params []string
	if fn := t.function; fn != nil {
		my.unsafeCache = true
		page.function = fn.name
		for _, f := range fn.filters {
			my.filters[f] = true
		}
		var err error
		page.inputs, err = fn.values(page.args)
		if err != nil {
			return err
		}
		params = mapSlice(page.inputs, my.bind)
	}
	// Bind join scopes after projection arguments and before WHERE, including
	// for positional placeholders. Keep hidden targets out of the join only.
	if search.Source != "" {
		my.tableCompiler.args = append(my.tableCompiler.args, search.Args...)
	}
	joins, cursorScopes, err := my.columnJoins(ctx, page.withCursor)
	if err != nil {
		return err
	}
	parent := ""
	if t.embedded != nil {
		parent = "_t" + strconv.Itoa(my.depth-1)
	}
	source := search.Source
	if search.joinAlias != "" {
		key := my.dialect.Quote(m.key)
		joins = " JOIN " + source + " " + search.joinAlias + " ON " + my.alias + "." + key + "=" + search.joinAlias + "." + key + joins
		source = ""
	}
	if fn := t.function; fn != nil {
		source = fn.call(params)
	} else if source == "" {
		source = t.source(my.dialect, parent)
	}
	if my.priority != nil {
		source = "(SELECT _src.*," + position + " AS " + t.positionColumn + " FROM " + source + " _src)"
	}
	page.from = " FROM " + source + " " + my.alias + joins
	page.scopes = cursorScopes
	return nil
}

func (my *rowPlan) bindCursor(page *rowPage, edge string, grant Grant) (*pageCursor, error) {
	m, args := my.model, page.args
	scope := args["where"]
	if my.priority != nil {
		scope = []any{scope, my.priorityColumn, my.priority}
	}
	if args["direction"] != nil {
		scope = []any{scope, args["direction"], args["depth"]}
	}
	if my.grants != nil && len(*my.grants) > 0 {
		scope = []any{scope, my.grants}
	}
	if page.scopes != nil {
		scope = []any{scope, page.scopes}
	}
	if term := args["search"]; term != nil {
		scope = []any{scope, term, m.Search}
	}
	if page.function != "" {
		scope = []any{scope, page.function, page.inputs}
	}
	// A relation uses a shared position across parents, but never shares
	// tokens with a different relationship or the target's root list.
	source := m.Table
	if my.grouped {
		scope = []any{scope, my.groups, args["bucket"], args["timeZone"]}
		if my.formulaOrder >= 0 {
			scope = []any{scope, my.formulaScope}
		}
		source += "\x00group"
	}
	if edge != "" {
		source += "\x00" + edge
	}
	cursor, err := my.engine.pageCursor(source, my.orders, my.directions, scope, grant)
	if err != nil {
		return nil, err
	}
	if my.cursorSelected {
		// Bind public order names, but encode the actual projected values.
		// A normalized GraphQL date can compare differently from stored SQL text.
		dates, _ := my.dialect.(catalog.CursorDate)
		cloned := false
		for i, f := range my.orders {
			key := my.formulaKey
			if i != my.formulaOrder {
				column := my.columns[f]
				if dates == nil || !temporalColumn(column.kind) {
					continue
				}
				key = "\x00date\x00" + f
				my.add(querySlot{name: key}, dates.CursorDate(column.sql))
			}
			if !cloned {
				cursor.fields = slices.Clone(my.orders)
				cloned = true
			}
			cursor.fields[i] = key
		}
		cursor.lastOnly = !page.showCursor
		my.cursor = cursor
	}
	return cursor, nil
}

func (my *rowPlan) predicates(ctx context.Context, join joinCondition, search indexedSearch, page *rowPage) error {
	args, where := page.args, page.where
	t, m := my.tableSchema, my.model
	if my.byID {
		id := args["id"]
		for _, key := range m.keys {
			value := id
			if len(m.keys) > 1 {
				value = id.(map[string]any)[t.name(key)]
			}
			my.filters[key] = true
			page.conditions = append(page.conditions, my.col(key)+"="+my.bind(value))
		}
	}
	// A seek on input rows would change ranks, frames and aggregate values.
	// Bind the outer predicate after the complete inner query on positional drivers.
	page.outerSeek = page.boundary != nil && (my.windowed || my.grouped)

	if page.boundary != nil && !page.signed {
		if my.grouped || len(my.groups) > 0 || page.offset != 0 || len(my.orders) != 1 || my.orders[0] != m.key || my.directions[0] != "ASC" {
			return errors.New("a raw cursor requires ascending primary-key order without offset")
		}
		// Drivers disagree on non-numeric ID comparisons. Check decimal syntax
		// without narrowing unsigned or lossless integer keys.
		if catalog.KeyType(m.columns[m.key].Type) == "int" {
			var err error
			positionID, _ := page.boundary.(string)
			if strings.HasPrefix(positionID, "-") {
				_, err = strconv.ParseInt(positionID, 10, 64)
			} else {
				_, err = strconv.ParseUint(strings.TrimPrefix(positionID, "+"), 10, 64)
			}
			if err != nil {
				return errors.New("invalid or out-of-scope cursor")
			}
		}
		my.filters[m.key] = true
		if !page.outerSeek {
			page.conditions = append(page.conditions, my.keyBoundary(my.col(m.key), page.boundary, my.backward))
		}
	}

	partitioned := my.byID && slices.Contains(m.keys, m.PartitionKey) || my.returning
	if args["direction"] != nil {
		my.filters[m.key] = true
		my.filters[t.relations["walk"].keys[1].child] = true
	} else if join != nil {
		keys := my.filters
		if m.PartitionKey != "" {
			keys = map[string]bool{}
		}
		cond, err := join(my.alias, keys, my.grants)
		if m.PartitionKey != "" {
			partitioned = partitioned || keys[m.PartitionKey]
			maps.Copy(my.filters, keys)
		}
		if err != nil {
			return err
		}
		page.conditions = append(page.conditions, cond)
	}
	if value, ok := args["search"]; ok && t.args["search"] != nil {
		text, _ := value.(string)
		if strings.TrimSpace(text) == "" {
			return errors.New("search requires non-empty text")
		}
		if m.fullText != nil {
			for _, name := range m.Search.Columns {
				my.filters[name] = true
				my.reads[name] = true
			}
		}
		if search.Match != "" {
			page.conditions = append(page.conditions, search.Match)
		}
	}
	if where != nil {
		term, err := my.predicate(ctx, t, my.alias, where, my.filters, 0, my.grants)
		if err != nil {
			return err
		}
		page.conditions = append(page.conditions, term)
	}
	page.partitioned = partitioned
	return nil
}

func (my *rowPlan) authorizePage(ctx context.Context, edge string, page *rowPage) error {
	args, where := page.args, page.where
	t, m := my.tableSchema, my.model
	action := "list"
	if my.grouped {
		action = "stats"
	}
	if my.countOnly {
		action = "count"
	}
	if my.byID {
		action = "get"
	}
	access := Access{Unrestricted: args["unrestricted"] == true, Action: action, Function: page.function, Reads: sortedKeys(my.reads), Measures: sortedKeys(my.metrics), Filters: sortedKeys(my.filters)}
	grant, err := my.engine.authorize(ctx, m, access)
	if err != nil {
		return err
	}
	if err := t.requirePartition(grant, where, page.partitioned); err != nil {
		return err
	}

	if m.Search.CrossField && args["search"] != nil {
		if page.withCursor {
			ensureMap(&page.scopes)
		}
		checks := []Access{access}
		if my.grouped {
			checks = append(checks, Access{Action: "list", Function: access.Function, Unrestricted: access.Unrestricted})
		} else if len(my.groups) > 0 {
			stats := access
			stats.Action = "stats"
			checks = append(checks, stats)
		}
		predicate, err := my.crossFieldMatch(ctx, t, my.alias, args["search"].(string), checks, grant, page.scopes)
		if err != nil {
			return err
		}
		page.conditions = append(page.conditions, predicate)
	}

	if page.withCursor {
		cursor, err := my.bindCursor(page, edge, grant)
		if err != nil {
			return err
		}
		if page.signed {
			if page.offset != 0 {
				return errors.New("cursor cannot be combined with offset")
			}
			page.seekValues, err = cursor.Decode(page.boundary.(string), len(cursor.fields))
			if err != nil {
				return err
			}
			n := len(my.orders)
			if page.outerSeek {
				n = my.seekPrefix()
				page.outerSeek = n < len(my.orders)
			}
			if n > 0 {
				page.conditions = append(page.conditions, my.seek(page.seekValues[:n], my.scan, func(i int) (string, bool) {
					return my.columns[my.orders[i]].sql, m.columns[my.orders[i]].Required
				}, page.outerSeek))
			}
		}
	}
	if args["direction"] != nil {
		scope := grant
		if my.grouped {
			scope, err = my.engine.authorize(ctx, m, Access{Action: "list", Filters: access.Filters})
			if err != nil {
				return err
			}
		}
		predicate, err := my.walk(t, args, "_t"+strconv.Itoa(my.depth-1), my.alias, "", scope)
		if err != nil {
			return err
		}
		page.conditions = append(page.conditions, predicate)
	}
	page.conditions = my.appendScope(page.conditions, my.alias+".", grant.Match)
	if target := my.targets; target != nil {
		if m.Tenant != "" && grant.Tenant != target.Tenant {
			return errors.New("access denied")
		}
		if !reflect.DeepEqual(grant.Match, target.Match) {
			page.conditions = my.appendScope(page.conditions, my.alias+".", target.Match)
		}
	}
	// Representative rows also require grouping access. Key batches must
	// satisfy the same column and row policies as individual lookups.
	if !my.grouped && len(my.groups) > 0 || my.lookup && m.allows("get") {
		access.Action = "stats"
		if my.lookup {
			access.Action = "get"
		}
		extra, err := my.engine.authorize(ctx, m, access)
		if err != nil {
			return err
		}
		if err := t.requirePartition(extra, where, page.partitioned); err != nil {
			return err
		}
		if !reflect.DeepEqual(grant.Match, extra.Match) {
			page.conditions = my.appendScope(page.conditions, my.alias+".", extra.Match)
		}
	}
	page.access = access
	return nil
}

func (my *rowPlan) bounds(info gql.ResolveInfo, bound *rowPage) (string, error) {
	offset, where := bound.offset, bound.where
	t, m := my.tableSchema, my.model
	limit, limited := bound.args["limit"].(int)
	if !limited {
		limit, limited = t.args["limit"].DefaultValue.(int)
	}
	if limit < 0 || limit > 200 || offset < 0 {
		return "", errors.New("limit must be 0 to 200 and offset nonnegative")
	}
	requested := limit
	limit = min(limit, t.maxLimit)
	if my.observer != nil {
		field := info.FieldASTs[0]
		page := &observedPage{Path: responseName(field), Limit: limit, NoLimit: !limited, Aggregate: my.grouped, Singular: my.byID,
			TopN: bound.ordered && limit == requested && explicitLimit(field, info.VariableValues)}
		if my.grouped && len(my.groups) == 0 && limit != 0 {
			page.NoLimit = true
			page.Limit = 0
		}
		my.page = page
		if my.observer.MissingName != nil && (t.display != "" || len(t.displayLinks) > 0) {
			page.label = &nameCheck{access: bound.access, field: field.Name.Value, lookup: t.display != "" && where != nil && filtersBy(where, t.name(t.display))}
		}
	}
	if my.byID && my.depth == 0 && m.View != nil {
		// A view has no physical uniqueness constraint. Detect a broken key
		// declaration in the same query, even with a default page size of one.
		my.uniqueViewLookup = true
		limit, limited = 2, true
	}
	bounds := ""
	if limited && !my.returning {
		bounds = " LIMIT " + my.bind(limit)
	}
	if offset > 0 {
		if d, ok := my.dialect.(interface{ OffsetOnlyLimit() string }); ok && bounds == "" {
			bounds = d.OffsetOnlyLimit()
		}
		bounds += " OFFSET " + my.bind(offset)
	}
	return bounds, nil
}

func (my *rowPlan) finish(root rootSelection, page *rowPage, info gql.ResolveInfo) (rootSelection, error) {
	from := page.from
	t, m := my.tableSchema, my.model
	// Only unprojected keys need a separate slot for JSON pages or outer seeks.
	terms := make([]string, len(my.orders), 2*len(my.orders))
	aliases := terms[len(my.orders):cap(terms)]
	nulls, _ := my.dialect.(catalog.NullOrdering)
	for i, f := range my.orders {
		key := my.columns[f]
		aliases[i] = key.alias
		if key.alias == "" {
			key.sql = my.expression(f)
			aliases[i] = "_o" + strconv.Itoa(i)
			my.projections = append(my.projections, key.sql+" AS "+aliases[i])
		}
		if my.flat && !page.outerSeek {
			terms[i] = orderTerm(nulls, cmp.Or(key.alias, key.sql), my.scan[i])
		} else if my.targets != nil || !my.grouped && len(my.groups) > 0 {
			// ROW_NUMBER and action targets cannot reference output aliases.
			terms[i] = orderTerm(nulls, key.sql, my.scan[i])
		}
	}
	if len(page.conditions) > 0 {
		from += " WHERE " + strings.Join(page.conditions, " AND ")
	}
	if my.targets != nil {
		var err error
		root.target, err = my.targetSQL(t, my.alias, from, terms, page.args)
		return root, err
	}
	if len(my.groups) > 0 {
		// Missing dimensions were appended to orders. With no extra sort
		// fields, GROUP BY can share the page order without changing window ties.
		if my.grouped && len(my.groups) == len(my.orders) {
			my.groups = my.orders
		}
		keys := mapSlice(my.groups, my.expression)
		if my.grouped {
			from += " GROUP BY " + strings.Join(keys, ",")
		} else {
			my.projections = append(my.projections, "ROW_NUMBER() OVER (PARTITION BY "+strings.Join(keys, ",")+" ORDER BY "+strings.Join(terms, ",")+") AS _rank")
			from = " FROM (SELECT " + strings.Join(my.projections, ",") + from + ") _ranked WHERE _rank=1"
			my.projections = []string{"_ranked.*"}
		}
	}

	var seek string
	if page.outerSeek {
		if page.seekValues != nil {
			if d, ok := my.dialect.(catalog.AggregateCursor); ok {
				for i, key := range my.orders {
					if value, ok := page.seekValues[i].(string); ok && (i == my.formulaOrder || t.measures[key].column != "") {
						page.seekValues[i] = d.AggregateCursor(value)
					}
				}
			}
			seek = my.seek(page.seekValues, my.scan, func(i int) (string, bool) {
				return aliases[i], !my.columns[my.orders[i]].bucket && m.columns[my.orders[i]].Required
			}, false)
		} else {
			seek = my.keyBoundary(aliases[0], page.boundary, my.backward)
		}
	}

	bounds, err := my.bounds(info, page)
	if err != nil {
		return root, err
	}
	// Delay rendering until the batch knows whether it needs a JSON envelope.
	nested, slots, outerSeek := my.json, my.slots, page.outerSeek
	projections, native, directions, scan := my.projections, my.native, my.directions, my.scan
	root.render = func(direct bool) string {
		fields, output := projections, "*"
		if direct {
			for i, expr := range native {
				fields[i] = expr
			}
			n := len(slots)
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
		// Each root is rendered once. Reuse the order buffer after its last consumer.
		byAlias := func(prefix string, dirs []string) {
			for i, dir := range dirs {
				terms[i] = orderTerm(nulls, prefix+aliases[i], dir)
			}
		}
		if !direct || outerSeek {
			byAlias("", scan)
		}
		order := ""
		if len(terms) > 0 {
			order = " ORDER BY " + strings.Join(terms, ",")
		}
		cols, source := cmp.Or(strings.Join(fields, ","), "1"), from
		if outerSeek {
			source = " FROM (SELECT " + cols + from + ") _visible WHERE " + seek
			cols = output
		}
		page := "SELECT " + cols + source + order + bounds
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
		values := make([]string, len(slots))
		for i, slot := range slots {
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
	return e.loadFields(ctx, my.model, r, my.rows, my.loaders)
}

func (my tableRelation) pivotGrant(ctx context.Context, e *Engine) (Grant, error) {
	keys := []string{my.from, my.to}
	return e.authorize(ctx, my.pivot, Access{Action: "list", Reads: keys, Filters: keys[:1:1]})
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
func (my *rowPlan) seekPrefix() int {
	if my.window != nil && my.selected["window"] != nil {
		return 0
	}
	n := len(my.orders)
	for i, key := range my.orders {
		if my.columns[key].bucket || len(my.groups) > 0 && !slices.Contains(my.groups, key) {
			n = i
			break
		}
	}
	for f := range my.selected {
		if n == 0 {
			break
		}
		if calc := my.computed[f]; calc != nil && calc.Window != nil {
			for i, key := range my.orders[:n] {
				if !slices.Contains(calc.Window.PartitionBy, key) {
					n = i
					break
				}
			}
		}
	}
	return n
}
