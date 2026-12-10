// Package mysql reads tables in the current MySQL database.
package mysql

import (
	"context"
	"database/sql"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/internal/journal"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string {
	const quote = "`"
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}
func (my Dialect) Bind(int) string { return "?" }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	return catalog.Read(ctx, db, `SELECT column_name, CASE WHEN data_type='int' AND column_type LIKE '%unsigned%' THEN 'bigint' ELSE data_type END,is_nullable='NO',column_default IS NOT NULL OR extra LIKE '%auto_increment%',column_key='PRI',generation_expression<>'' OR extra LIKE '%auto_increment%'
FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ordinal_position`, table)
}

func (my Dialect) Triggers(table, clock, tenant string) []string {
	return journal.Rows(my.Quote, table, clock, tenant, "ON DUPLICATE KEY UPDATE version=version+1")
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, table string) ([]catalog.Relation, error) {
	return catalog.ReadRelations(ctx, db, `SELECT min(column_name),referenced_table_name,min(referenced_column_name)
 FROM information_schema.key_column_usage WHERE table_schema=DATABASE() AND table_name=?
 AND referenced_table_schema=table_schema GROUP BY constraint_name,referenced_table_name HAVING count(*)=1`, table)
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' ORDER BY table_name`)
}

func (my Dialect) DefaultInsert(table string) string {
	return "INSERT INTO " + my.Quote(table) + " () VALUES ()"
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, table string) ([][]string, error) {
	return catalog.ReadKeys(ctx, db, `SELECT index_name,coalesce(column_name,'') FROM information_schema.statistics
 WHERE table_schema=DATABASE() AND table_name=? AND non_unique=0 ORDER BY index_name,seq_in_index`, table)
}

// LockRows supplies the suffix for a transactional membership read.
func (my Dialect) LockRows() string { return " FOR UPDATE" }

func (my Dialect) ConfigText() string { return "MEDIUMTEXT" }
func (my Dialect) ConfigIndex(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT column_name FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='__gql2sql_config' AND index_name='__gql2sql_config_kind' ORDER BY seq_in_index`)
}

func (my Dialect) Comments(ctx context.Context, db *sql.DB) (catalog.Comments, error) {
	return catalog.ReadComments(ctx, db, `SELECT table_name, '', table_comment FROM information_schema.tables
 WHERE table_schema=DATABASE() AND table_type='BASE TABLE' AND table_comment<>''
 UNION ALL SELECT table_name, column_name, column_comment FROM information_schema.columns
 WHERE table_schema=DATABASE() AND column_comment<>''`)
}
