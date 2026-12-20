// Package mysql reads tables in the current MySQL database.
package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	driver "github.com/go-sql-driver/mysql"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string {
	const quote = "`"
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}
func (my Dialect) Distinct(left, right string) string { return "NOT (" + left + " <=> " + right + ")" }
func (my Dialect) Bind(int) string                    { return "?" }

const requestedTables = `(SELECT n FROM JSON_TABLE(?, '$[*]' COLUMNS (n VARCHAR(64) PATH '$')) AS requested)`

func (my Dialect) Columns(ctx context.Context, db *sql.DB, tables []string) (catalog.ColumnSets, error) {
	// MySQL reports BOOL and BOOLEAN as signed tinyint(1). Keep other
	// tinyints numeric, including unsigned flags and counters.
	return catalog.ReadColumns(ctx, db, `SELECT c.table_name, column_name, CASE
 WHEN column_type='tinyint(1)' THEN 'boolean'
 WHEN data_type='int' AND column_type LIKE '%unsigned%' THEN 'bigint'
 ELSE data_type END,is_nullable='NO',column_default IS NOT NULL OR extra LIKE '%auto_increment%',column_key='PRI',generation_expression<>'' OR extra LIKE '%auto_increment%',t.table_type='VIEW'
FROM information_schema.columns c JOIN information_schema.tables t USING(table_schema,table_name) WHERE c.table_schema=DATABASE() AND c.table_name IN `+requestedTables+` ORDER BY c.table_name, ordinal_position`, tables)
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, tables []string) (catalog.RelationSets, error) {
	return catalog.ReadRelations(ctx, db, nil, `SELECT table_name,constraint_name,column_name,referenced_table_name,referenced_column_name,''
 FROM information_schema.key_column_usage WHERE table_schema=DATABASE() AND table_name IN `+requestedTables+`
 AND referenced_table_schema=table_schema ORDER BY table_name,constraint_name,ordinal_position`, tables)
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' ORDER BY table_name`)
}

func (my Dialect) RowEstimates(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	return catalog.ReadEstimates(ctx, db, `SELECT table_name,table_rows FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE'`)
}

func (my Dialect) DefaultInsert(table string) string {
	return "INSERT INTO " + my.Quote(table) + " () VALUES ()"
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, tables []string) (catalog.KeySets, error) {
	return catalog.ReadKeys(ctx, db, `SELECT table_name,index_name,IF(sub_part IS NULL,coalesce(column_name,''),'') FROM information_schema.statistics
 WHERE table_schema=DATABASE() AND non_unique=0 AND table_name IN `+requestedTables+`
 ORDER BY table_name,index_name,seq_in_index`, tables)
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

// MySQL JSON encodes temporal values differently from the text protocol and
// can strip the declared scale from DECIMAL. Preserve their textual forms.
func (my Dialect) JSONScalar(column catalog.Column, expr string) string {
	switch column.Type {
	case "date", "time", "datetime", "timestamp", "decimal", "numeric", "json":
		return "CAST(" + expr + " AS CHAR)"
	}
	return expr
}
func (my Dialect) Discriminator(column string) string { return "CAST(" + column + " AS BINARY)" }

func (my Dialect) JSONRow(values []string) string {
	return "JSON_ARRAY(" + strings.Join(values, ",") + ")"
}
func (my Dialect) JSONValue(expr string) string { return "CAST(" + expr + " AS JSON)" }

// OFFSET requires LIMIT even when the caller requests all remaining rows.
func (my Dialect) OffsetOnlyLimit() string { return " LIMIT 18446744073709551615" }

func (my Dialect) JSONList(page string) string {
	// Plain JSON_ARRAYAGG does not guarantee element order.
	return "COALESCE((SELECT JSON_ARRAYAGG(CAST(_value AS JSON)) OVER (ORDER BY _key ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) FROM (" + page + ") _page LIMIT 1),JSON_ARRAY())"
}

func (my Dialect) DateProbe(string, catalog.Column) []string {
	return []string{"CAST('2001-01-01 00:00:00' AS DATETIME)"}
}
func (my Dialect) DecodeDate(kind string, v any, probe []any) any {
	if len(probe) == 0 {
		return v
	}
	s, ok := v.(string)
	t, parseTime := probe[0].(time.Time)
	if !ok || !parseTime {
		return v
	}
	layout := "2006-01-02 15:04:05"
	switch kind {
	case "date":
		layout = "2006-01-02"
	case "datetime", "timestamp":
	default:
		return v
	}
	if parsed, err := time.ParseInLocation(layout, s, t.Location()); err == nil {
		return parsed.Format(time.RFC3339Nano)
	}
	if strings.HasPrefix(s, "0000-00-00") {
		return time.Time{}.Format(time.RFC3339Nano)
	}
	return v
}

// INSERT IGNORE would suppress unrelated constraints. ON DUPLICATE KEY
// UPDATE could fire update triggers or affect a different unique index.
func (my Dialect) ConflictGet(table string, key catalog.UniqueKey) (string, func(error) bool) {
	index := key.Name
	if index == "" {
		index = "PRIMARY"
	}
	suffix := "'" + table + "." + index + "'"
	return "", func(err error) bool {
		duplicate, ok := errors.AsType[*driver.MySQLError](err)
		return ok && duplicate.Number == 1062 && (strings.HasSuffix(duplicate.Message, suffix) || index == "PRIMARY" && strings.HasSuffix(duplicate.Message, "'PRIMARY'"))
	}
}

// CAST AS CHAR would give a bound literal the connection collation and conflict with the column.
func (my Dialect) TextParameter(placeholder string) string { return placeholder }

func (my Dialect) ScalarCasts() (string, map[string]string) {
	return "MySQLCastType", map[string]string{"integer": "SIGNED", "decimal": "DECIMAL(65,30)", "real": "FLOAT", "double": "DOUBLE", "text": "CHAR", "date": "DATE", "timestamp": "DATETIME"}
}

func (my Dialect) JSONHas(column, key string) string {
	return "COALESCE(JSON_CONTAINS_PATH(" + column + ",'one','$." + key + "'),0)=1"
}

// MySQL 8.4 cannot infer a primary key range from tuple IN when
// another tuple component is a JSON extraction expression.
func (my Dialect) NeedsJSONKeyRange() bool { return true }

func (my Dialect) JSONMember(column, key, kind string) string {
	v := "JSON_EXTRACT(" + column + ",'$." + key + "')"
	if kind == "boolean" {
		return "CASE WHEN JSON_TYPE(" + v + ")='BOOLEAN' THEN JSON_UNQUOTE(" + v + ")='true' END"
	}
	if kind == "double" {
		return "CASE WHEN JSON_TYPE(" + v + ") IN ('INTEGER','DOUBLE','DECIMAL') THEN CAST(" + v + " AS DOUBLE) END"
	}
	if kind == "text" {
		return "CASE WHEN JSON_TYPE(" + v + ")='STRING' THEN JSON_UNQUOTE(" + v + ") END"
	}
	n := "CAST(" + v + " AS DOUBLE)"
	return "CASE WHEN JSON_TYPE(" + v + ") IN ('INTEGER','DOUBLE','DECIMAL') THEN CASE WHEN " + n + " BETWEEN -2147483648 AND 2147483647 AND FLOOR(" + n + ")=" + n + " THEN CAST(" + n + " AS SIGNED) END END"
}
func (my Dialect) JSONRemove(def catalog.Column, column string, keys []string) string {
	return "JSON_REMOVE(" + column + ",'$." + strings.Join(keys, "','$.") + "')"
}
func (my Dialect) JSONMerge(def catalog.Column, column string, keys, values []string) string {
	for i, k := range keys {
		values[i] = "'$." + k + "',CAST(" + values[i] + " AS JSON)"
	}
	return "JSON_SET(COALESCE(" + column + ",JSON_OBJECT())," + strings.Join(values, ",") + ")"
}

func (my Dialect) ArrayStorage(kind string) bool { return kind == "json" }
func (my Dialect) ArrayOverlap(column, param string) string {
	return "JSON_OVERLAPS(" + column + ",CAST(" + param + " AS JSON))"
}
func (my Dialect) ArrayContains(column, param string, inverse bool) string {
	param = "CAST(" + param + " AS JSON)"
	if inverse {
		column, param = param, column
	}
	return "JSON_CONTAINS(" + column + "," + param + ")"
}
func (my Dialect) OrderNulls(expr, dir string, first bool) string {
	nullOrder := "ASC"
	if first {
		nullOrder = "DESC"
	}
	return "(" + expr + " IS NULL) " + nullOrder + "," + expr + " " + dir
}
func (my Dialect) Regexp(column, param string, fold bool) string {
	mode := "c"
	if fold {
		mode = "i"
	}
	return "REGEXP_LIKE(" + column + "," + param + ",'" + mode + "')"
}
func (my Dialect) ArrayMember(column, key string) string { return key + " MEMBER OF (" + column + ")" }

func (my Dialect) TimeBucket(column catalog.Column, expr string, unit catalog.CalendarUnit, offset string) string {
	if offset != "" {
		expr = "TIMESTAMPADD(SECOND," + offset + "," + expr + ")"
	}
	switch unit {
	case catalog.Week:
		expr = "DATE_SUB(" + expr + ",INTERVAL WEEKDAY(" + expr + ") DAY)"
	case catalog.Quarter:
		return "CONCAT(DATE_FORMAT(" + expr + ",'%Y-Q'),QUARTER(" + expr + "))"
	case catalog.Minute:
		return "DATE_FORMAT(" + expr + ",'%Y-%m-%dT%H:%i')"
	}
	return "DATE_FORMAT(" + expr + ",'" + unit.Pattern() + "')"
}

func (my Dialect) JSONRows(column string, text bool) (string, string) {
	array := "IF(JSON_TYPE(" + column + ")='ARRAY'," + column + ",JSON_ARRAY())"
	if text {
		array = "IF(JSON_VALID(" + column + ")," + array + ",JSON_ARRAY())"
	}
	return "JSON_TABLE(" + array + ",'$[*]' COLUMNS(_position FOR ORDINALITY,_item JSON PATH '$')) AS _entries", "JSON_TYPE(_item)='OBJECT'"
}

func (my Dialect) CatalogID() string { return "mysql" }

func (my Dialect) CursorDate(expr string) string { return "CAST(" + expr + " AS CHAR)" }

func (my Dialect) Statistic(function, operand string) (string, int) {
	return function + "(" + operand + ")", 1
}

// IgnoreDuplicateKey is for dedicated receipt tables with one unique key.
// Unlike INSERT IGNORE it preserves other errors.
func (my Dialect) IgnoreDuplicateKey(column string) string {
	key := my.Quote(column)
	return " ON DUPLICATE KEY UPDATE " + key + "=" + key
}
