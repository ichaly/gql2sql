package gql2sql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/graphql-go/graphql"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type statement struct {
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
	return errors.New("operation failed")
}

func (my *Engine) read(p gql.ResolveParams, m *model, run execution, s *statement, op, tenant string, filter map[string]any, projection map[string]bool, selected []string) (any, error) {
	q := my.dialect.Quote
	if m.Tenant != "" {
		s.match(m.Tenant, "=", tenant)
	}
	for _, f := range slices.Sorted(maps.Keys(filter)) {
		s.match(f, "=", filter[f])
	}
	table := " FROM " + q(m.Table)
	if op == "count" {
		rows, err := run.runner.QueryContext(p.Context, "SELECT COUNT(*)"+table+s.where(), s.args...)
		if err != nil {
			return nil, my.failed(p.Context, err)
		}
		defer rows.Close()
		var n int64
		if !rows.Next() {
			return nil, my.failed(p.Context, errors.New("missing count row"))
		}
		if err = rows.Scan(&n); err != nil {
			return nil, my.failed(p.Context, err)
		}
		return strconv.FormatInt(n, 10), nil
	}
	first, _ := p.Args["first"].(int)
	if first < 0 || first > 200 {
		return nil, errors.New("first must be between 0 and 200")
	}
	if after := p.Args["after"]; after != nil {
		s.match(m.key, ">", after)
	}
	if len(projection) == 0 {
		projection[m.key] = true
	}
	columns := slices.Sorted(maps.Keys(projection))
	quoted := make([]string, len(columns))
	for i, f := range columns {
		quoted[i] = q(f)
	}
	query := "SELECT " + strings.Join(quoted, ",") + table + s.where() + " ORDER BY " + q(m.key) + " LIMIT " + s.bind(first)
	cacheKey := ""
	if run.pooled && my.revision != nil {
		revision, err := my.revision(p.Context, run.runner, m.Name, tenant)
		if err == nil && revision != "" {
			key, err := json.Marshal([]any{m.Name, tenant, revision, query, s.args})
			if err != nil {
				return nil, my.failed(p.Context, err)
			}
			cacheKey = string(key)
		} else if err != nil && my.report != nil {
			my.report(p.Context, err)
		}
	}
	var records []map[string]any
	hit := false
	if cacheKey != "" {
		records, hit = my.results.Get(cacheKey)
	}
	if !hit {
		var err error
		records, err = readRows(p.Context, run.runner, query, s.args, columns)
		if err != nil {
			return nil, my.failed(p.Context, err)
		}
		if cacheKey != "" {
			my.results.Add(cacheKey, records)
		}
	}
	// Cached SQL rows stay immutable. External fields always load fresh.
	copied := false
	for _, f := range selected {
		loader, ok := m.Loaders[f]
		if !ok || len(records) == 0 {
			continue
		}
		if !copied {
			records = slices.Clone(records)
			for i, row := range records {
				records[i] = maps.Clone(row)
			}
			copied = true
		}
		keys := map[string]bool{}
		for _, row := range records {
			if v := row[loader.Key]; v != nil {
				keys[fmt.Sprint(v)] = true
			}
		}
		values, err := loader.Load(p.Context, slices.Sorted(maps.Keys(keys)))
		if err != nil {
			return nil, my.failed(p.Context, err)
		}
		for _, row := range records {
			if v := row[loader.Key]; v != nil {
				if value, ok := values[fmt.Sprint(v)]; ok {
					row[f] = value
				}
			}
		}
	}
	return records, nil
}
func readRows(ctx context.Context, db Runner, query string, args []any, columns []string) ([]map[string]any, error) {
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
			row[f] = v
		}
		records = append(records, row)
	}
	return records, rows.Err()
}
func (my *Engine) write(p gql.ResolveParams, m *model, run execution, s *statement, op, tenant string, input map[string]any) (any, error) {
	q := my.dialect.Quote
	keys := slices.Sorted(maps.Keys(input))
	names, values, assignments := []string{}, []string{}, []string{}
	for _, f := range keys {
		if input[f] == nil && m.columns[f].Required {
			return nil, fmt.Errorf("%s is required", f)
		}
		names = append(names, q(f))
		b := s.bind(input[f])
		values = append(values, b)
		assignments = append(assignments, q(f)+"="+b)
	}
	table := q(m.Table)
	var query string
	if op == "create" {
		if m.Tenant != "" {
			names = append(names, q(m.Tenant))
			values = append(values, s.bind(tenant))
		}
		if len(names) == 0 {
			return nil, errors.New("empty input")
		}
		query = "INSERT INTO " + table + " (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(values, ",") + ")"
	} else {
		s.match(m.key, "=", p.Args["id"])
		if m.Tenant != "" {
			s.match(m.Tenant, "=", tenant)
		}
		if op == "delete" {
			query = "DELETE FROM " + table + s.where()
		} else {
			if len(keys) == 0 {
				return nil, errors.New("empty patch")
			}
			query = "UPDATE " + table + " SET " + strings.Join(assignments, ",") + s.where()
		}
	}
	res, err := run.runner.ExecContext(p.Context, query, s.args...)
	if err != nil {
		return nil, my.failed(p.Context, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, my.failed(p.Context, err)
	}
	return strconv.FormatInt(n, 10), nil
}
