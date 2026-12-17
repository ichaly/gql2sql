package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/gql-go/graphql/language/ast"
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
func (my *statement) match(col, op string, value any) {
	expr := my.dialect.Quote(col)
	if value == nil {
		expr += " IS NULL"
	} else {
		expr += op + my.bind(value)
	}
	my.conditions = append(my.conditions, expr)
}
func matchIDs[T any](stmt *statement, column string, ids []T) {
	stmt.conditions = append(stmt.conditions, inList(stmt, stmt.dialect.Quote(column), ids))
}
func inList[T any](stmt *statement, expr string, ids []T) string {
	if len(ids) == 0 {
		return "1=0"
	}
	return expr + " IN " + bindList(stmt, ids)
}
func bindList[T any](stmt *statement, ids []T) string {
	offset := len(stmt.args)
	stmt.args = slices.Grow(stmt.args, len(ids))
	for _, id := range ids {
		stmt.args = append(stmt.args, id)
	}
	return catalog.BindRows(stmt.dialect, 1, len(ids), offset)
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

func (my *Engine) loadFields(ctx context.Context, m *model, runner Runner, records []map[string]any, selected map[string][]*ast.Field) error {
	for f := range selected {
		loader := m.Loaders[f]
		if load := m.TextInputs[f].Load; load != nil {
			loader = Loader{Key: f, Load: load}
		}
		if loader.Load == nil || len(records) == 0 {
			continue
		}
		keys := map[string]bool{}
		for _, row := range records {
			if v := row[loader.Key]; v != nil {
				keys[loaderKey(v)] = true
			}
		}
		values, err := loader.Load(ctx, runner, slices.Sorted(maps.Keys(keys)))
		if err != nil {
			return my.failed(ctx, err)
		}
		for _, row := range records {
			if v := row[loader.Key]; v != nil {
				if value, ok := values[loaderKey(v)]; ok {
					row[f] = value
				} else if loader.Key == f {
					return fmt.Errorf("missing external text for %s", f)
				}
			}
		}
	}
	return nil
}

func readRows(ctx context.Context, db Runner, query string, args []any, columns []string, extraDest ...any) ([]map[string]any, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]map[string]any, 0)
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	dest = append(dest, extraDest...)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, f := range columns {
			v := values[i]
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			if ts, ok := v.(time.Time); ok {
				v = ts.Format(time.RFC3339Nano)
			}
			row[f] = v
		}
		records = append(records, row)
	}
	return records, rows.Err()
}
