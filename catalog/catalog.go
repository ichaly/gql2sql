// Package catalog describes the physical columns used to build a GraphQL schema.
package catalog

import (
	"context"
	"database/sql"
	"strings"
)

type Column struct {
	Name, Type                            string
	Required, Default, Primary, Generated bool
}

type Dialect interface {
	Columns(context.Context, *sql.DB, string) ([]Column, error)
	Quote(string) string
	Bind(int) string
}

func Read(ctx context.Context, db *sql.DB, query, table string) ([]Column, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []Column
	for rows.Next() {
		var c Column
		if err := rows.Scan(&c.Name, &c.Type, &c.Required, &c.Default, &c.Primary, &c.Generated); err != nil {
			return nil, err
		}
		c.Type = strings.ToLower(c.Type)
		columns = append(columns, c)
	}
	return columns, rows.Err()
}

// Relation identifies a single-column foreign key in the same schema.
type Relation struct{ Column, Table, Target string }
type Relations interface {
	Relations(context.Context, *sql.DB, string) ([]Relation, error)
}

func ReadRelations(ctx context.Context, db *sql.DB, query, table string) ([]Relation, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Relation
	for rows.Next() {
		var r Relation
		if err := rows.Scan(&r.Column, &r.Table, &r.Target); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Tables lists ordinary tables in the connection's current schema.
type Tables interface {
	Tables(context.Context, *sql.DB) ([]string, error)
}

func ReadTables(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// UniqueKeys returns the complete column sets of unconditional unique indexes.
type UniqueKeys interface {
	UniqueKeys(context.Context, *sql.DB, string) ([][]string, error)
}

func ReadKeys(ctx context.Context, db *sql.DB, query, table string) ([][]string, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys [][]string
	var previous string
	for rows.Next() {
		var index, column string
		if err := rows.Scan(&index, &column); err != nil {
			return nil, err
		}
		if len(keys) == 0 || previous != index {
			keys = append(keys, nil)
			previous = index
		}
		keys[len(keys)-1] = append(keys[len(keys)-1], column)
	}
	return keys, rows.Err()
}

// Internal tables are never business resources.
func Internal(table string) bool {
	return strings.HasPrefix(strings.ToLower(table), "__gql2sql_") || strings.HasPrefix(table, "gql_clock_")
}
