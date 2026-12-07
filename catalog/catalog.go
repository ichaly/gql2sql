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
