// Package mysql reads tables in the current MySQL database.
package mysql

import (
	"context"
	"database/sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string { return string(rune(96)) + s + string(rune(96)) }
func (my Dialect) Bind(int) string       { return "?" }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	return catalog.Read(ctx, db, `SELECT column_name, data_type,is_nullable='NO',column_default IS NOT NULL OR extra LIKE '%auto_increment%',column_key='PRI',generation_expression<>'' OR extra LIKE '%auto_increment%'
FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ordinal_position`, table)
}

func (my Dialect) Triggers(table, clock string) []string {
	var ddl []string
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		ddl = append(ddl, "CREATE TRIGGER "+my.Quote(clock+"_"+event)+" AFTER "+event+" ON "+my.Quote(table)+" FOR EACH ROW UPDATE "+my.Quote(clock)+" SET version=version+1 WHERE slot=1")
	}
	return ddl
}
