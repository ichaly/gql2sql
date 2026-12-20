// Package sqlite reads ordinary SQLite tables.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string {
	const quote = "\""
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}

// ASCIIBytes lets substr seek to a byte offset without scanning all prior
// UTF-8 characters. SQLite casts to the database encoding, so keep text
// semantics in UTF-16 databases.
func (my Dialect) ASCIIBytes(expr string) string {
	return "CASE WHEN length(CAST('x' AS BLOB))=1 THEN CAST(" + expr + " AS BLOB) ELSE " + expr + " END"
}

// SQLite gives aggregates no affinity. Bind the boundary using its storage
// class, leaving mixed ISO text and Unix timestamps in native sort order.
func (my Dialect) AggregateCursor(value string) any {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return n
	}
	if n, err := strconv.ParseFloat(value, 64); err == nil {
		return n
	}
	return value
}
func (my Dialect) Distinct(left, right string) string { return left + " IS NOT " + right }
func (my Dialect) Bind(int) string                    { return "?" }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, tables []string) (catalog.ColumnSets, error) {
	return catalog.ReadColumns(ctx, db, `SELECT t.value, c.name, CASE WHEN lower(c.type) IN ('integer','int') THEN 'bigint' ELSE c.type END,
 c."notnull" OR c.pk>0,c.dflt_value IS NOT NULL OR (c.pk>0 AND lower(c.type)='integer' AND NOT EXISTS (SELECT 1 FROM pragma_index_list(t.value,'main') WHERE origin='pk')),
 c.pk>0,c.hidden<>0,(SELECT type='view' FROM main.sqlite_schema WHERE name=t.value AND type IN ('table','view'))
 FROM json_each(?) t CROSS JOIN pragma_table_xinfo(t.value, 'main') c ORDER BY t.key,c.cid`, tables)
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, tables []string) (catalog.RelationSets, error) {
	return catalog.ReadRelations(ctx, db, nil, `SELECT t.value,f.id,f."from",f."table",coalesce(f."to",(SELECT name FROM pragma_table_info(f."table",'main') WHERE pk=f.seq+1),''),''
 FROM json_each(?) t CROSS JOIN pragma_foreign_key_list(t.value, 'main') f ORDER BY t.key,f.id,f.seq`, tables)
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT name FROM pragma_table_list WHERE schema='main' AND type='table' AND name NOT GLOB 'sqlite_*' ORDER BY name`)
}

func (my Dialect) RowEstimates(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	// sqlite_stat1 only exists after ANALYZE. Partial indexes describe a subset.
	var available bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name='sqlite_stat1')`).Scan(&available); err != nil || !available {
		return nil, err
	}
	return catalog.ReadEstimates(ctx, db, `SELECT s.tbl,MAX(CAST(s.stat AS INTEGER)) FROM main.sqlite_stat1 s
 WHERE s.idx IS NULL OR s.idx=s.tbl OR EXISTS (SELECT 1 FROM pragma_index_list(s.tbl,'main') i WHERE i.name=s.idx AND i.partial=0)
 GROUP BY s.tbl`)
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, tables []string) (catalog.KeySets, error) {
	return catalog.ReadKeys(ctx, db, `SELECT t.value,i.name,coalesce(c.name,'') FROM json_each(?) t
 CROSS JOIN pragma_index_list(t.value,'main') i CROSS JOIN pragma_index_xinfo(i.name,'main') c
 WHERE i."unique"=1 AND i.partial=0 AND c."key"=1 ORDER BY t.key,i.name,c.seqno`, tables)
}

// LockRows supplies the suffix for a transactional membership read.
func (my Dialect) LockRows() string { return "" }

func (my Dialect) ConfigText() string { return "TEXT" }
func (my Dialect) ConfigIndex(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT name FROM pragma_index_info('__gql2sql_config_kind') WHERE EXISTS(SELECT 1 FROM pragma_index_list('__gql2sql_config') WHERE name='__gql2sql_config_kind') ORDER BY seqno`)
}

func (my Dialect) JSONScalar(column catalog.Column, expr string) string { return expr }
func (my Dialect) Discriminator(column string) string                   { return column + " COLLATE BINARY" }

func (my Dialect) JSONRow(values []string) string {
	return "json_array(" + strings.Join(values, ",") + ")"
}
func (my Dialect) JSONValue(expr string) string { return "json(" + expr + ")" }

// OFFSET requires LIMIT even when the caller requests all remaining rows.
func (my Dialect) OffsetOnlyLimit() string { return " LIMIT -1" }

func (my Dialect) JSONList(page string) string {
	return "(SELECT json_group_array(json(_value) ORDER BY _key) FROM (" + page + ") _page)"
}

// The driver independently configures time zones and integer timestamps.
// Use typed constants so a single statement detects both without reading a row.
func (my Dialect) DateProbe(table string, column catalog.Column) []string {
	suffix := " AS x UNION ALL SELECT " + my.Quote(column.Name) + " FROM " + my.Quote(table) + " WHERE 0))"
	return []string{"(SELECT x FROM (SELECT '2001-01-01T00:00:00+02:34'" + suffix, "(SELECT x FROM (SELECT 1234567890123" + suffix}
}

func (my Dialect) DecodeDate(kind string, v any, probe []any) any {
	if len(probe) != 2 || v == nil || (kind != "date" && kind != "datetime" && kind != "timestamp") {
		return v
	}
	var loc *time.Location
	if marker, ok := probe[0].(time.Time); ok && marker.Location().String() != "" {
		loc = marker.Location()
	}
	var t time.Time
	switch value := v.(type) {
	case json.Number:
		marker, ok := probe[1].(time.Time)
		n, err := value.Int64()
		if !ok || err != nil {
			return v
		}
		switch {
		case marker.UnixNano() == 1234567890123:
			t = time.Unix(0, n)
		case marker.UnixMicro() == 1234567890123:
			t = time.UnixMicro(n)
		case n > 1e12 || n < -1e12:
			t = time.UnixMilli(n)
		default:
			t = time.Unix(n, 0)
		}
		t = t.UTC()
	case string:
		// The default time.Time.String encoding may include a monotonic suffix.
		if len(value) > 24 && strings.Contains(value, " ") {
			text, _, _ := strings.Cut(value, " m=")
			parsed, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", text)
			if err == nil {
				t = parsed
				break
			}
		}
		s, zulu := strings.CutSuffix(value, "Z")
		zone := loc
		if zone == nil || zulu {
			zone = time.UTC
		}
		s = strings.Replace(s, " ", "T", 1)
		var err error
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
			if t, err = time.ParseInLocation(layout, s, zone); err == nil {
				break
			}
		}
		if err != nil {
			return v
		}
	default:
		return v
	}
	if loc != nil {
		t = t.In(loc)
	}
	return t.Format(time.RFC3339Nano)
}

func (my Dialect) ReturningKey(key string) string { return " RETURNING " + my.Quote(key) }

func (my Dialect) ConflictGet(_ string, key catalog.UniqueKey) (string, func(error) bool) {
	return catalog.IgnoreConflict(my, key.Columns), nil
}

func (my Dialect) TextParameter(placeholder string) string { return placeholder }

func (my Dialect) ScalarCasts() (string, map[string]string) {
	return "SQLiteCastType", map[string]string{"integer": "INTEGER", "decimal": "NUMERIC", "double": "REAL", "text": "TEXT"}
}

func (my Dialect) JSONHas(column, key string) string {
	return "json_type(" + column + ",'$." + key + "') IS NOT NULL"
}
func (my Dialect) JSONMember(column, key, kind string) string {
	args := column + ",'$." + key + "')"
	v := "json_extract(" + args
	if kind == "boolean" {
		return "CAST(CASE WHEN json_type(" + args + " IN ('true','false') THEN " + v + " END AS INTEGER)"
	}
	if kind == "double" {
		return "CAST(CASE WHEN json_type(" + args + " IN ('integer','real') THEN " + v + " END AS REAL)"
	}
	if kind == "text" {
		return "CASE WHEN json_type(" + args + "='text' THEN " + v + " END"
	}
	// CAST gives the expression numeric affinity for signed cursor values.
	return "CAST(CASE WHEN json_type(" + args + " IN ('integer','real') AND " + v + " BETWEEN -2147483648 AND 2147483647 AND " + v + "=CAST(" + v + " AS INTEGER) THEN " + v + " END AS INTEGER)"
}
func (my Dialect) JSONRemove(def catalog.Column, column string, keys []string) string {
	return "JSON_REMOVE(" + column + ",'$." + strings.Join(keys, "','$.") + "')"
}
func (my Dialect) JSONMerge(def catalog.Column, column string, keys, values []string) string {
	for i, k := range keys {
		values[i] = "'$." + k + "',json(" + values[i] + ")"
	}
	return "json_set(COALESCE(" + column + ",'{}')," + strings.Join(values, ",") + ")"
}

func (my Dialect) ArrayStorage(kind string) bool { return kind == "json" }
func (my Dialect) ArrayOverlap(column, param string) string {
	return "CASE WHEN " + column + " IS NOT NULL THEN EXISTS(SELECT 1 FROM json_each(" + column + ") a JOIN json_each(" + param + ") b ON a.type=b.type AND a.value=b.value) END"
}
func (my Dialect) ArrayContains(column, param string, inverse bool) string {
	// EXCEPT deduplicates values and preserves the distinction between numbers and strings.
	left, right := param, column
	if inverse {
		left, right = right, left
	}
	return "CASE WHEN " + column + " IS NOT NULL THEN NOT EXISTS(SELECT type,value FROM json_each(" + left + ") EXCEPT SELECT type,value FROM json_each(" + right + ")) END"
}
func (my Dialect) ArrayMember(column, key string) string {
	return key + " IN (SELECT value FROM json_each(" + column + "))"
}

func (my Dialect) TimeBucket(column catalog.Column, expr string, unit catalog.CalendarUnit, offset string) string {
	if offset != "" {
		expr += ",(" + offset + ") || ' seconds'"
	}
	switch unit {
	case catalog.Week:
		expr += ",'-6 days','weekday 1'"
	case catalog.Quarter:
		return "(strftime('%Y-Q'," + expr + ") || ((strftime('%m'," + expr + ")-1)/3+1))"
	}
	return "strftime('" + unit.Pattern() + "'," + expr + ")"
}

func (my Dialect) JSONRows(column string, text bool) (string, string) {
	array := "CASE WHEN json_type(" + column + ")='array' THEN " + column + " END"
	if text {
		array = "CASE WHEN json_valid(" + column + ") THEN " + array + " END"
	}
	return "(SELECT value AS _item,key AS _position FROM json_each(" + array + ") WHERE type='object') AS _entries", "1=1"
}

func (my Dialect) CatalogID() string { return "sqlite" }

func (my Dialect) CursorDate(expr string) string { return "CAST(" + expr + " AS TEXT)" }
