package gql2sql

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type statement struct {
	related    bool
	dialect    catalog.Dialect
	args       []any
	conditions []string
}

func (my *statement) bind(v any) string {
	my.args = append(my.args, v)
	return my.dialect.Bind(len(my.args))
}
func (my *statement) positional() bool {
	return my.dialect.Bind(1) == my.dialect.Bind(2)
}

func (my *statement) match(col string, value any) {
	expr := my.dialect.Quote(col)
	if value == nil {
		expr += " IS NULL"
	} else {
		expr += "=" + my.bind(value)
	}
	my.conditions = append(my.conditions, expr)
}
func (my *statement) matchIDs[T any](column string, ids []T) {
	my.conditions = append(my.conditions, my.inList(my.dialect.Quote(column), ids))
}
func (my *statement) inList[T any](expr string, ids []T) string {
	if len(ids) == 0 {
		return "1=0"
	}
	return expr + " IN " + my.bindList(ids)
}
func (my *statement) bindList[T any](ids []T) string {
	offset := len(my.args)
	my.args = slices.Grow(my.args, len(ids))
	for _, id := range ids {
		my.args = append(my.args, id)
	}
	return catalog.BindRows(my.dialect, 1, len(ids), offset)
}
func (my *statement) where() string {
	if len(my.conditions) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(my.conditions, " AND ")
}
func (my *Engine) failed(ctx context.Context, err error) error {
	if my.report != nil {
		my.report(ctx, err)
	}
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return errors.New("operation timed out")
	}
	return errors.New("operation failed")
}

func loaderKey(v any) string {
	if key, ok := v.(string); ok {
		return key
	}
	return fmt.Sprint(v)
}

func (my *Engine) loadFields(ctx context.Context, m *model, runner Runner, records []*resultRow, loaders []string) error {
	if len(records) == 0 {
		return nil
	}
	for _, f := range loaders {
		loader := m.Loaders[f]
		if loader.Load == nil {
			loader = Loader{Key: f, Load: m.TextInputs[f].Load}
		}
		keys := map[string]bool{}
		for _, row := range records {
			if v := row.get(loader.Key); v != nil {
				keys[loaderKey(v)] = true
			}
		}
		values, err := loader.Load(ctx, runner, sortedKeys(keys))
		if err != nil {
			return my.failed(ctx, err)
		}
		for _, row := range records {
			if v := row.get(loader.Key); v != nil {
				if value, ok := values[loaderKey(v)]; ok {
					row.set(f, value)
				} else if loader.Key == f {
					return fmt.Errorf("missing external text for %s", f)
				}
			}
		}
	}
	return nil
}

func scanDestinations[T any](n int, dest ...any) ([]T, []any) {
	values := make([]T, n)
	dest = slices.Grow(dest, n)
	for i := range values {
		dest = append(dest, &values[i])
	}
	return values, dest
}

// Close before running loaders, including when the runner is a transaction.
func scanOne(ctx context.Context, db Runner, query string, args []any, dest ...any) (bool, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return false, rows.Err()
	}
	if err := rows.Scan(dest...); err != nil {
		return false, err
	}
	return true, rows.Close()
}

// scanRows yields once per scanned row, or once with a terminal error.
// The iterator also closes the cursor on early return from a validation check.
func scanRows(ctx context.Context, db Runner, query string, args []any, dest ...any) iter.Seq[error] {
	return func(yield func(error) bool) {
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			yield(err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			err := rows.Scan(dest...)
			if !yield(err) || err != nil {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(err)
		}
	}
}

func databaseValue(v any) any {
	switch x := v.(type) {
	case []byte:
		return string(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	default:
		return v
	}
}

func (my *rowLayout) readRows(ctx context.Context, db Runner, query string, args []any) ([]*resultRow, error) {
	records := make([]*resultRow, 0)
	// A typename-only selection still scans a constant for each row.
	values, dest := scanDestinations[any](max(1, my.columns))
	for err := range scanRows(ctx, db, query, args, dest...) {
		if err != nil {
			return nil, err
		}
		row := my.row(make([]any, my.columns, my.width))
		for i, v := range values[:my.columns] {
			row.values[i] = databaseValue(v)
		}
		records = append(records, row)
	}
	return records, nil
}

// mapSlice preserves order and produces a non-nil list, including for empty inputs.
func mapSlice[T, R any](items []T, fn func(T) R) []R {
	out := make([]R, len(items))
	for i, item := range items {
		out[i] = fn(item)
	}
	return out
}

// sortedSet sorts and compacts a caller-owned slice in place.
func sortedSet[S ~[]E, E cmp.Ordered](values S) S {
	slices.Sort(values)
	return slices.Compact(values)
}

// Deterministic field order with one allocation for non-empty maps.
func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Optional field sets and schema maps stay nil until the first entry.
func ensureMap[M ~map[K]V, K comparable, V any](m *M) M {
	if *m == nil {
		*m = make(M)
	}
	return *m
}

func fieldSet[K comparable](sets map[K]map[string]bool, key K) map[string]bool {
	if sets[key] == nil {
		sets[key] = make(map[string]bool)
	}
	return sets[key]
}
