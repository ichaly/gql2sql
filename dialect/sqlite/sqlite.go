// Package sqlite reads ordinary SQLite tables.
package sqlite

import (
	"context"
	"database/sql"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/internal/journal"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string {
	const quote = "\""
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}
func (my Dialect) Bind(int) string { return "?" }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	return catalog.Read(ctx, db, `SELECT name,CASE WHEN lower(type) IN ('integer','int') THEN 'bigint' ELSE type END,"notnull" OR pk>0,dflt_value IS NOT NULL OR (pk>0 AND lower(type)='integer'),pk>0,hidden<>0 FROM pragma_table_xinfo(?, 'main') ORDER BY cid`, table)
}

func (my Dialect) Triggers(table, clock, tenant string) []string {
	return journal.Rows(my.Quote, table, clock, tenant, "ON CONFLICT(slot) DO UPDATE SET version=version+1")
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, table string) ([]catalog.Relation, error) {
	return catalog.ReadRelations(ctx, db, `SELECT "from","table",coalesce("to",'') FROM pragma_foreign_key_list(?, 'main') GROUP BY id HAVING count(*)=1`, table)
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT name FROM pragma_table_list WHERE schema='main' AND type='table' AND name NOT GLOB 'sqlite_*' ORDER BY name`)
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, table string) ([][]string, error) {
	return catalog.ReadKeys(ctx, db, `SELECT i.name,coalesce(c.name,'') FROM pragma_index_list(?, 'main') i JOIN pragma_index_xinfo(i.name,'main') c
 WHERE i."unique"=1 AND i.partial=0 AND c."key"=1 ORDER BY i.name,c.seqno`, table)
}

// LockRows supplies the suffix for a transactional membership read.
func (my Dialect) LockRows() string { return "" }

func (my Dialect) ConfigText() string { return "TEXT" }
func (my Dialect) ConfigIndex(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT name FROM pragma_index_info('__gql2sql_config_kind') WHERE EXISTS(SELECT 1 FROM pragma_index_list('__gql2sql_config') WHERE name='__gql2sql_config_kind') ORDER BY seqno`)
}
