package gql2sql

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"

	gql "github.com/gql-go/graphql"
)

type rankedRow struct {
	key  []byte
	old  sql.NullInt64
	rank int64
}

type rankBuffer struct {
	rows []rankedRow
	keys []byte
}

var rankBuffers = sync.Pool{New: func() any { return new(rankBuffer) }}

func (my *rankBuffer) release() {
	if cap(my.rows) > 32768 || cap(my.keys) > 1<<20 {
		return
	}
	clear(my.rows)
	clear(my.keys)
	my.rows, my.keys = my.rows[:0], my.keys[:0]
	rankBuffers.Put(my)
}

// ManualOrder returns the readable sort field and whether the caller may move rows.
func (my *Table) ManualOrder(ctx context.Context) (field string, movable bool) {
	m := my.schema.model
	if m.SortField == "" {
		return "", false
	}
	if _, err := my.engine.readOrder(ctx, m); err != nil {
		return "", false
	}
	if !my.ReadOnly() {
		_, err := my.engine.writeOrder(ctx, m)
		movable = err == nil
	}
	return my.schema.names[m.SortField], movable
}

func (my *Engine) readOrder(ctx context.Context, m *model) (Grant, error) {
	fields := []string{m.key, m.SortField}
	return my.authorize(ctx, m, Access{Action: "list", Fields: fields, Reads: fields, Filters: fields})
}

func (my *Engine) writeOrder(ctx context.Context, m *model) (Grant, error) {
	fields := []string{m.key, m.SortField}
	return my.authorize(ctx, m, Access{Action: "update", Fields: fields, Inputs: fields[1:], Filters: fields})
}

// Lock in primary key order, then sort the locked values. A waiter may
// observe newer positions than those used for an SQL ORDER BY.
func (my *tableSchema) moveTo(e *Engine, p gql.ResolveParams, r Runner) ([]map[string]any, error) {
	m, ctx := my.model, p.Context
	from, to := p.Args["id"], p.Args["moveTo"]
	if from == nil || to == nil || p.Args["where"] != nil {
		return nil, errors.New("moveTo requires id and a target")
	}
	read, err := e.readOrder(ctx, m)
	if err != nil {
		return nil, err
	}
	write, err := e.writeOrder(ctx, m)
	if err != nil {
		return nil, err
	}
	s := statement{dialect: e.dialect}
	s.restrict(read.Match)
	s.restrict(write.Match)
	q := e.dialect.Quote
	key := q(m.key)
	query := my.lockQuery(&s, key+","+q(m.SortField), 0)
	rows, err := r.QueryContext(ctx, query, s.args...)
	if err != nil {
		return nil, e.failed(ctx, err)
	}
	defer rows.Close()
	buffer := rankBuffers.Get().(*rankBuffer)
	defer buffer.release()
	var item rankedRow
	var keyBytes sql.RawBytes
	for rows.Next() {
		if err := rows.Scan(&keyBytes, &item.old); err != nil {
			return nil, e.failed(ctx, err)
		}
		// RawBytes expires at Next. Only changed keys need owned strings.
		start := len(buffer.keys)
		buffer.keys = append(buffer.keys, keyBytes...)
		item.key = buffer.keys[start:]
		buffer.rows = append(buffer.rows, item)
	}
	if err := rows.Err(); err != nil {
		return nil, e.failed(ctx, err)
	}
	items := buffer.rows
	if err := moveRanks(items, fmt.Sprint(from), fmt.Sprint(to)); err != nil {
		return nil, err
	}
	// Only changed ranks need validation, derived columns and notifications.
	changed := items[:0]
	for _, v := range items {
		if !v.old.Valid || v.old.Int64 != v.rank {
			changed = append(changed, v)
		}
	}
	for chunk := range slices.Chunk(changed, 200) {
		batch := &changeSet{
			internal: true, inputs: []string{m.SortField},
			columns: map[string][]int{m.SortField: make([]int, 0, len(chunk))},
			ids:     make([]any, len(chunk)), patches: make([]map[string]any, len(chunk)),
		}
		for i, v := range chunk {
			batch.ids[i] = string(v.key)
			batch.patches[i] = map[string]any{m.SortField: int(v.rank)}
		}
		if err := batch.validate(my, write); err != nil {
			return nil, err
		}
		if err := my.applyChanges(ctx, e, r, batch, write, nil); err != nil {
			return nil, err
		}
	}
	return my.returnRows(e, p, r, []any{from}, write)
}

func moveRanks(items []rankedRow, from, to string) error {
	slices.SortStableFunc(items, func(a, b rankedRow) int {
		if a.old.Valid != b.old.Valid {
			if a.old.Valid {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.old.Int64, b.old.Int64)
	})
	start, end := -1, -1
	var prev int64
	reset := false
	for i, v := range items {
		if string(v.key) == from {
			start = i
		}
		if string(v.key) == to {
			end = i
		}
		n := v.old.Int64
		if !v.old.Valid {
			n = prev + 1
		}
		if i > 0 && n <= prev || n > math.MaxInt32 || n < math.MinInt32 {
			reset = true
		}
		items[i].rank, prev = n, n
	}
	if start < 0 || end < 0 {
		return errors.New("move target unavailable")
	}
	if reset {
		for i := range items {
			items[i].rank = int64(i + 1)
		}
	}
	target := items[end].rank
	for i := min(start, end); i <= max(start, end); i++ {
		if start < end {
			items[i].rank--
		} else {
			items[i].rank++
		}
	}
	items[start].rank = target
	return nil
}
