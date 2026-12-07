// Package sqlite reads ordinary SQLite tables.
package sqlite

import (
	"context"
	"database/sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string { return `"` + s + `"` }
func (my Dialect) Bind(int) string       { return "?" }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	return catalog.Read(ctx, db, `SELECT name,type,"notnull" OR pk>0,dflt_value IS NOT NULL,pk>0,hidden<>0 FROM pragma_table_xinfo(?, 'main') ORDER BY cid`, table)
}

func (my Dialect) Triggers(table, clock string) []string {
	var ddl []string
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		ddl = append(ddl, "CREATE TRIGGER "+my.Quote(clock+"_"+event)+" AFTER "+event+" ON "+my.Quote(table)+" BEGIN UPDATE "+my.Quote(clock)+" SET version=version+1 WHERE slot=1; END")
	}
	return ddl
}
