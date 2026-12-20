package gql2sql

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Window evaluates a computed field over visible rows before offset and limit.
// Computed.Column names a physical column or a published measure for a
// grouped window. PartitionBy and explicit OrderBy name physical columns.
// Without a frame, aggregates accumulate through the current row and
// first/last use the entire partition.
type Window struct {
	Function    string // rowNumber, rank, denseRank, previous, next, first, last, sum, avg, min, max, count
	PartitionBy []string
	OrderBy     []WindowOrder
	Frame       *WindowFrame
}

// WindowOrder is one term in window order. Nulls sort last unless NullsFirst is set.
type WindowOrder struct {
	Column     string
	Descending bool
	NullsFirst bool
	required   bool // computed on the private copy of the specification
}

func ordersBy(terms []WindowOrder, key string) bool {
	return slices.ContainsFunc(terms, func(v WindowOrder) bool { return v.Column == key })
}

// WindowFrame bounds are relative to the current row in window order.
// Nil means unbounded on that side. Use new(0) for the current row.
// Range compares order values instead of counting individual rows.
type WindowFrame struct {
	Start, End *int
	Range      bool
}

func windowBound(n *int, side string) string {
	switch {
	case n == nil:
		return "UNBOUNDED " + side
	case *n < 0:
		return strconv.Itoa(-*n) + " PRECEDING"
	case *n > 0:
		return strconv.Itoa(*n) + " FOLLOWING"
	default:
		return "CURRENT ROW"
	}
}

type windowKind uint8

const (
	windowPosition windowKind = iota
	windowRank
	windowNeighbor
	windowEdge
	windowAggregate
)

var windowFunctions = map[string]struct {
	sql  string
	kind windowKind
}{
	"rowNumber": {"ROW_NUMBER", windowPosition}, "rank": {"RANK", windowRank}, "denseRank": {"DENSE_RANK", windowRank},
	"previous": {"LAG", windowNeighbor}, "next": {"LEAD", windowNeighbor}, "first": {"FIRST_VALUE", windowEdge}, "last": {"LAST_VALUE", windowEdge},
	"sum": {"SUM", windowAggregate}, "avg": {"AVG", windowAggregate}, "min": {"MIN", windowAggregate}, "max": {"MAX", windowAggregate}, "count": {"COUNT", windowAggregate},
}

func (my *computedField) linkWindow(t *tableSchema, name string) error {
	m := t.model
	w := *my.Window
	fn := windowFunctions[w.Function]
	invalid := func() error { return fmt.Errorf("%s.%s: invalid window definition", m.Table, name) }
	if slices.Contains(m.Conditional, name) || my.Relation != "" || my.SQL != nil || my.Type != nil || len(my.Args) != 0 || fn.sql == "" {
		return invalid()
	}
	w.PartitionBy = slices.Clone(w.PartitionBy)
	my.Window = &w
	my.Type = t.numberOutput
	// Resolve a measure through the same allowlist used by the projection.
	if metric, ok := t.measures[my.Column]; ok {
		if m.columns[my.Column].Name != "" || metric.timeKind != "" && fn.kind != windowRank && fn.kind != windowPosition {
			return invalid()
		}
		my.grouped = true
		my.measure = metric.column
		my.reads = my.reads[:1]
	} else if !identifier.MatchString(my.Column) {
		return invalid()
	}
	switch fn.kind {
	case windowNeighbor, windowEdge:
		if !my.grouped {
			my.Type = m.exposed[my.Column].scalar
			if kind := m.columns[my.Column].Type; temporalColumn(kind) {
				my.timeKind = kind
			}
		}
	case windowAggregate:
		if !my.grouped {
			if !m.allows("stats") || w.Function != "count" && !m.exposed[my.Column].summable {
				return invalid()
			}
			my.measure = my.Column
		}
	}
	if !my.grouped && fn.kind != windowRank && len(m.keys) == 0 {
		return invalid()
	}
	add := func(key string) {
		if !(my.grouped && key == my.Column) && !slices.Contains(my.reads[1:], key) {
			my.reads = append(my.reads, key)
		}
	}
	w.OrderBy = slices.Clone(w.OrderBy)
	if len(w.OrderBy) == 0 {
		w.OrderBy = []WindowOrder{{Column: my.Column}}
	}
	if !w.bindOrder(m, my.grouped, add) {
		return invalid()
	}
	my.peers = fn.kind == windowRank
	if w.Frame != nil && !my.bindFrame(m, fn.kind) {
		return invalid()
	}
	if !my.grouped && !my.peers {
		for _, key := range m.keys {
			add(key)
		}
	}
	for _, key := range my.reads[1:] {
		if m.exposed[key].scalar == nil || m.exposed[key].scalar == jsonColumn || m.exposed[key].list || m.Arrays[key].Type != nil || !identifier.MatchString(key) || my.grouped && !m.exposed[key].groupable {
			return invalid()
		}
	}
	return nil
}

func (my *computedField) bindFrame(m *model, kind windowKind) bool {
	w, f := my.Window, my.Window.Frame
	if kind != windowAggregate && kind != windowEdge || f.Start != nil && f.End != nil && *f.Start > *f.End {
		return false
	}
	mode := " ROWS"
	if f.Range {
		// A secondary key would split equal values into different ranges.
		if kind == windowEdge && !ordersBy(w.OrderBy, my.Column) {
			return false
		}
		mode, my.peers = " RANGE", true
	}
	order := m.columns[w.OrderBy[0].Column]
	for _, n := range []*int{f.Start, f.End} {
		if n == nil || *n == 0 {
			continue
		}
		if *n < -2147483647 || *n > 2147483647 {
			return false
		}
		if f.Range && (len(w.OrderBy) != 1 || !order.Required || !numeric(order)) {
			return false
		}
	}
	my.frame = mode + " BETWEEN " + windowBound(f.Start, "PRECEDING") + " AND " + windowBound(f.End, "FOLLOWING")
	return true
}

func (my *computedField) windowSQL(col func(string) string, keys []string) (string, error) {
	w := my.Window
	if my.grouped {
		if len(keys) == 0 {
			return "", fmt.Errorf("%s requires grouped rows", my.Column)
		}
		for _, key := range my.reads[1:] {
			if !slices.Contains(keys, key) {
				return "", fmt.Errorf("window requires group key %s", key)
			}
		}
	}
	if my.peers {
		keys = nil
	}
	_, order := w.orderSQL(col, keys)
	return renderWindow(w.Function, my.Column, col, order, my.frame), nil
}

// Fixed and per-query windows share ordering, tie breaking and frame defaults.
func (my *Window) bindOrder(m *model, grouped bool, use func(string)) bool {
	for i, key := range my.PartitionBy {
		if key == "" || slices.Contains(my.PartitionBy[:i], key) {
			return false
		}
		use(key)
	}
	for i := range my.OrderBy {
		term := &my.OrderBy[i]
		key := term.Column
		if key == "" || ordersBy(my.OrderBy[:i], key) {
			return false
		}
		use(key)
		// A synthetic null key can defeat an otherwise matching index.
		// A time bucket may be null even for a required source.
		c := m.columns[key]
		term.required = c.Required && (!grouped || !temporalColumn(c.Type))
	}
	return true
}

func renderWindow(fn, source string, col func(string) string, order, frame string) string {
	op := windowFunctions[fn]
	value := ""
	if op.kind != windowPosition && op.kind != windowRank {
		value = col(source)
	}
	if frame == "" {
		switch op.kind {
		case windowEdge:
			frame = " ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING"
		case windowAggregate:
			frame = " ROWS UNBOUNDED PRECEDING"
		}
	}
	return op.sql + "(" + value + ") OVER (" + order + frame + ")"
}

func (my *Window) orderSQL(col func(string) string, keys []string) (peers, rows string) {
	var b strings.Builder
	if len(my.PartitionBy) > 0 {
		b.WriteString("PARTITION BY ")
		for i, key := range my.PartitionBy {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(col(key))
		}
		b.WriteByte(' ')
	}
	b.WriteString("ORDER BY ")
	for i, term := range my.OrderBy {
		if i > 0 {
			b.WriteByte(',')
		}
		order := col(term.Column)
		if !term.required {
			b.WriteString("(" + order + " IS NULL)")
			if term.NullsFirst {
				b.WriteString(" DESC")
			}
			b.WriteByte(',')
		}
		b.WriteString(order)
		if term.Descending {
			b.WriteString(" DESC")
		}
	}
	// The prefix alone keeps peers tied for ranking and RANGE frames.
	peers = b.String()
	for _, k := range keys {
		if !ordersBy(my.OrderBy, k) && !slices.Contains(my.PartitionBy, k) {
			b.WriteString("," + col(k))
		}
	}
	return peers, b.String()
}
