// Package sqlite reads ordinary SQLite tables.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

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

func (my Dialect) JSONScalar(column catalog.Column, expr string) string { return expr }
func (my Dialect) JSONRow(values []string) string {
	return "json_array(" + strings.Join(values, ",") + ")"
}
func (my Dialect) JSONValue(expr string) string { return "json(" + expr + ")" }
func (my Dialect) JSONList(page string) string {
	return "(SELECT json_group_array(json(_value) ORDER BY _key) FROM (" + page + ") _page)"
}

// Tag a constant with the declared date type without reading a business row.
// Its distinctive fixed offset distinguishes the default from a DSN location.
func (my Dialect) DateProbe(table string, column catalog.Column) string {
	return "(SELECT x FROM (SELECT '2001-01-01T00:00:00+02:34' AS x UNION ALL SELECT " + my.Quote(column.Name) + " FROM " + my.Quote(table) + " WHERE 0))"
}

// DecodeDate mirrors the SQLite driver's handling of DATE,
// DATETIME and TIMESTAMP stored as ISO text or Unix seconds/milliseconds.
func (my Dialect) DecodeDate(kind string, v, probe any) any {
	if v == nil || (kind != "date" && kind != "datetime" && kind != "timestamp") {
		return v
	}
	var t time.Time
	switch value := v.(type) {
	case json.Number:
		n, err := value.Int64()
		if err != nil {
			return v
		}
		if n > 1e12 || n < -1e12 {
			t = time.UnixMilli(n)
		} else {
			t = time.Unix(n, 0)
		}
		t = t.UTC()
	case string:
		s := strings.Replace(strings.TrimSuffix(value, "Z"), " ", "T", 1)
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
			if parsed, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
				t = parsed
				break
			}
		}
	}
	if marker, ok := probe.(time.Time); ok && marker.Location().String() != "" {
		t = t.In(marker.Location())
	}
	return t.Format(time.RFC3339Nano)
}

func (my Dialect) ReturningKey(key string) string { return " RETURNING " + my.Quote(key) }
