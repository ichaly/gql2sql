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
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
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
func matchIDs[T any](stmt *statement, column string, ids []T) {
	if len(ids) == 0 {
		stmt.conditions = append(stmt.conditions, "1=0")
		return
	}
	params := make([]string, len(ids))
	for i, id := range ids {
		params[i] = stmt.bind(id)
	}
	stmt.conditions = append(stmt.conditions, stmt.dialect.Quote(column)+" IN ("+strings.Join(params, ",")+")")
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

func (my *Engine) read(p gql.ResolveParams, m *model, run execution, s *statement, op string, grant Grant, filter map[string]any, projection map[string]bool, selected map[string][]*ast.Field) (any, error) {
	q := my.dialect.Quote
	s.restrict(grant.Match)
	for _, f := range slices.Sorted(maps.Keys(filter)) {
		s.match(f, "=", filter[f])
	}
	table := " FROM " + q(m.Table)
	if op == "count" {
		rows, err := my.fetch(p.Context, run, m, grant, "SELECT COUNT(*)"+table+s.where(), s.args, []string{"count"})
		if err != nil {
			return nil, err
		}
		return fmt.Sprint(rows[0]["count"]), nil
	}
	first, _ := p.Args["first"].(int)
	if first < 0 || first > 200 {
		return nil, errors.New("first must be between 0 and 200")
	}
	orderBy := q(m.key)
	order, _ := p.Args["order"].(string)
	offset, _ := p.Args["offset"].(int)
	if offset < 0 {
		return nil, errors.New("offset must be nonnegative")
	}
	if order != "" {
		orderBy = q(order[1:])
		if order[0] == '-' {
			orderBy += " DESC"
		}
		if order[1:] != m.key {
			orderBy += "," + q(m.key)
		}
	}
	if after := p.Args["after"]; after != nil {
		if offset != 0 || order != "" && order != "+"+m.key {
			return nil, errors.New("after requires ascending primary key order without offset")
		}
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
	query := "SELECT " + strings.Join(quoted, ",") + table + s.where() + " ORDER BY " + orderBy + " LIMIT " + s.bind(first)
	if offset > 0 {
		query += " OFFSET " + s.bind(offset)
	}
	records, err := my.fetch(p.Context, run, m, grant, query, s.args, columns)
	if err != nil {
		return nil, err
	}
	return my.expand(p, m, run, records, selected)
}
func (my *Engine) expand(p gql.ResolveParams, m *model, run execution, records []map[string]any, selected map[string][]*ast.Field) ([]map[string]any, error) {
	// Attach fields to private copies, preserving immutable cached rows.
	copied := false
	for f, nodes := range selected {
		loader, custom := m.Loaders[f]
		rel, related := m.links[f]
		many, collection := m.many[f]
		if len(records) == 0 || (!custom && !related && !collection) {
			continue
		}
		if !copied {
			records = slices.Clone(records)
			for i, row := range records {
				records[i] = maps.Clone(row)
			}
			copied = true
		}
		if related || collection {
			child := p
			child.Info.FieldASTs = nodes
			var err error
			if collection {
				err = my.loadMany(child, run, records, m, f, many)
			} else {
				err = my.join(child, run, records, f, rel)
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		keys := map[string]bool{}
		for _, row := range records {
			if v := row[loader.Key]; v != nil {
				keys[fmt.Sprint(v)] = true
			}
		}
		values, err := loader.Load(p.Context, run.runner, slices.Sorted(maps.Keys(keys)))
		if err != nil {
			return nil, my.failed(p.Context, err)
		}
		for _, row := range records {
			if v := row[loader.Key]; v != nil {
				if value, ok := values[fmt.Sprint(v)]; ok {
					if ts, ok := v.(time.Time); ok {
						v = ts.Format(time.RFC3339Nano)
					}
					row[f] = value
				}
			}
		}
	}
	return records, nil
}

// fetch shares raw projections only; relations and external fields are completed
// after a cache hit, using their own current permissions and dependencies.
func (my *Engine) fetch(ctx context.Context, run execution, m *model, grant Grant, query string, args []any, columns []string) ([]map[string]any, error) {
	var key [sha256.Size]byte
	cache := false
	if run.pooled && my.revision != nil {
		rev, err := my.revision(ctx, run.runner, m.Name, grant.Tenant)
		if err != nil && my.report != nil {
			my.report(ctx, err)
		}
		if err == nil && rev != "" {
			data, err := json.Marshal([]any{m.Name, grant.Tenant, grant.Partition, rev, query, args, columns})
			if err != nil {
				return nil, my.failed(ctx, err)
			}
			key = sha256.Sum256(data)
			cache = true
			if rows, ok := my.results.Get(key); ok {
				return rows, nil
			}
		}
	}
	rows, err := readRows(ctx, run.runner, query, args, columns)
	if err != nil {
		return nil, my.failed(ctx, err)
	}
	if cache && cacheable(rows) {
		my.results.Add(key, rows)
	}
	return rows, nil
}

// Bound the amount retained per entry independently of the database column widths.
func cacheable(rows []map[string]any) bool {
	size := 0
	for _, row := range rows {
		size += 64
		for k, v := range row {
			size += len(k) + 48
			if s, ok := v.(string); ok {
				size += len(s)
			}
		}
		if size > 1<<20 {
			return false
		}
	}
	return true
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
			if ts, ok := v.(time.Time); ok {
				v = ts.Format(time.RFC3339Nano)
			}
			row[f] = v
		}
		records = append(records, row)
	}
	return records, rows.Err()
}
func (my *Engine) write(p gql.ResolveParams, m *model, run execution, s *statement, op string, grant Grant, input map[string]any) (any, error) {
	q := my.dialect.Quote
	input = maps.Clone(input)
	if op == "create" && input == nil {
		input = map[string]any{}
	}
	for col, value := range grant.Match {
		if _, ok := input[col]; ok {
			return nil, errors.New("scoped field cannot be assigned")
		}
		if op == "create" {
			input[col] = value
		}
	}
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
		query = "INSERT INTO " + table + " (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(values, ",") + ")"
		if len(names) == 0 {
			if !m.discovered {
				return nil, errors.New("empty input")
			}
			query = "INSERT INTO " + table + " DEFAULT VALUES"
			if d, ok := my.dialect.(interface{ DefaultInsert(string) string }); ok {
				query = d.DefaultInsert(m.Table)
			}
		}
	} else {
		s.match(m.key, "=", p.Args["id"])
		s.restrict(grant.Match)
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
