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
	OrderBy     string
	Descending  bool
	Frame       *WindowFrame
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
			my.Type = m.types[my.Column]
		}
	case windowAggregate:
		if !my.grouped {
			if !m.allows("stats") || w.Function != "count" && !slices.Contains(m.Sums, my.Column) {
				return invalid()
			}
			my.measure = my.Column
		}
	}
	if !my.grouped && fn.kind != windowRank && len(m.keys) == 0 {
		return invalid()
	}
	for i, key := range w.PartitionBy {
		if key == "" || slices.Contains(w.PartitionBy[:i], key) {
			return invalid()
		}
	}
	add := func(key string) {
		if !slices.Contains(my.reads[1:], key) {
			my.reads = append(my.reads, key)
		}
	}
	for _, key := range w.PartitionBy {
		add(key)
	}
	if w.OrderBy != "" {
		add(w.OrderBy)
	} else {
		w.OrderBy = my.Column
	}
	// A synthetic null sort key can force a second sort even with a covering
	// index matching the partition, window order and outer page order.
	// A time bucket can be nullable even on a required source column.
	order := m.columns[w.OrderBy]
	my.orderRequired = order.Required && (!my.grouped || !temporalColumn(order.Type))
	my.peers = fn.kind == windowRank
	switch f := w.Frame; {
	case f != nil:
		if fn.kind != windowAggregate && fn.kind != windowEdge || f.Start != nil && f.End != nil && *f.Start > *f.End {
			return invalid()
		}
		mode := " ROWS"
		if f.Range {
			// A secondary key would split equal values into different ranges.
			if fn.kind == windowEdge && my.Column != w.OrderBy {
				return invalid()
			}
			mode, my.peers = " RANGE", true
		}
		for _, n := range []*int{f.Start, f.End} {
			if n == nil || *n == 0 {
				continue
			}
			if *n < -2147483647 || *n > 2147483647 {
				return invalid()
			}
			if f.Range && (!order.Required || !numeric(order)) {
				return invalid()
			}
		}
		my.frame = mode + " BETWEEN " + windowBound(f.Start, "PRECEDING") + " AND " + windowBound(f.End, "FOLLOWING")
	case fn.kind == windowEdge:
		my.frame = " ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING"
	case fn.kind == windowAggregate:
		my.frame = " ROWS UNBOUNDED PRECEDING"
	}
	if !my.grouped && !my.peers {
		for _, key := range m.keys {
			add(key)
		}
	}
	for _, key := range my.reads[1:] {
		if m.types[key] == nil || m.types[key] == jsonColumn || m.listColumn(key) || m.Arrays[key].Type != nil || !identifier.MatchString(key) || my.grouped && !slices.Contains(m.Groups, key) {
			return invalid()
		}
	}
	return nil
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
	var b strings.Builder
	fn := windowFunctions[w.Function]
	b.WriteString(fn.sql)
	b.WriteByte('(')
	if fn.kind != windowPosition && fn.kind != windowRank {
		b.WriteString(col(my.Column))
	}
	b.WriteString(") OVER (")
	if len(w.PartitionBy) > 0 {
		b.WriteString("PARTITION BY ")
		for i, key := range w.PartitionBy {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(col(key))
		}
		b.WriteByte(' ')
	}
	order := col(w.OrderBy)
	b.WriteString("ORDER BY ")
	if !my.orderRequired {
		b.WriteString("(" + order + " IS NULL),")
	}
	b.WriteString(order)
	if w.Descending {
		b.WriteString(" DESC")
	}
	// Keep peers tied for ranking and RANGE frames.
	if !my.peers {
		for _, k := range keys {
			if k != w.OrderBy && !slices.Contains(w.PartitionBy, k) {
				b.WriteString("," + col(k))
			}
		}
	}
	b.WriteString(my.frame)
	b.WriteByte(')')
	return b.String(), nil
}
