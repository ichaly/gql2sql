// Package postgres reads tables in the connection's current schema.
package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type Dialect struct {
	schemas    map[string]string
	tables     []string
	namespaces string
	scope      string
}

// Extension-owned relations (for example spatial_ref_sys) are not business tables.
const applicationRelation = `NOT c.relispartition AND NOT EXISTS (
 SELECT FROM pg_depend dep WHERE dep.classid='pg_class'::regclass
 AND dep.objid=c.oid AND dep.deptype='e')`

// WithSchemas binds distinct physical table names to the specified PostgreSQL schemas.
// Ambiguous names fail discovery. Data queries use qualified identifiers on every connection.
func WithSchemas(ctx context.Context, db *sql.DB, names ...string) (Dialect, error) {
	if len(names) == 0 {
		return Dialect{}, fmt.Errorf("at least one PostgreSQL schema is required")
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return Dialect{}, err
	}
	d := Dialect{schemas: map[string]string{}, namespaces: string(encoded)}
	rows, err := db.QueryContext(ctx, `SELECT n.nspname,c.relname,coalesce(c.relkind IN ('v','m'),false) FROM pg_namespace n
 LEFT JOIN pg_class c ON c.relnamespace=n.oid AND c.relkind IN ('r','p','v','m') AND `+applicationRelation+`
 WHERE n.nspname IN (SELECT json_array_elements_text($1::json)) ORDER BY 1,2`, d.namespaces)
	if err != nil {
		return Dialect{}, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var ns string
		var t sql.NullString
		var view bool
		if err := rows.Scan(&ns, &t, &view); err != nil {
			return Dialect{}, err
		}
		found[ns] = true
		if !t.Valid {
			continue
		}
		if prior, ok := d.schemas[t.String]; ok {
			return Dialect{}, fmt.Errorf("ambiguous PostgreSQL table %s in %s and %s", t.String, prior, ns)
		}
		d.schemas[t.String] = ns
		if !view {
			d.tables = append(d.tables, t.String)
		}
	}
	if err := rows.Err(); err != nil {
		return Dialect{}, err
	}
	for _, ns := range names {
		if !found[ns] {
			return Dialect{}, fmt.Errorf("unknown PostgreSQL schema %q", ns)
		}
	}
	bindings, err := json.Marshal(d.schemas)
	if err != nil {
		return Dialect{}, err
	}
	d.scope = fmt.Sprintf("%s:%x", d.namespaces, sha256.Sum256(bindings))
	slices.Sort(d.tables)
	return d, nil
}

func (my Dialect) QuoteTable(name string) string {
	if ns := my.schemas[name]; ns != "" {
		return my.Quote(ns) + "." + my.Quote(name)
	}
	return my.Quote(name)
}

func (my Dialect) lookup(table string) (string, string) {
	if my.schemas != nil {
		return "to_regclass($1)", my.QuoteTable(table)
	}
	return "to_regclass(format('%I.%I',current_schema(),$1::text))", table
}

func (my Dialect) ValueSQL(column catalog.Column, expr string) string {
	if my.ArrayStorage(column.Type) {
		return "to_json(" + expr + ")::text"
	}
	if column.Type == "money" {
		return "(" + expr + ")::numeric"
	}
	return expr
}

func (my Dialect) Quote(s string) string {
	const quote = "\""
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}

// PartitionSeek lets PostgreSQL use a single multicolumn index condition.
func (my Dialect) PartitionSeek(columns, params []string, descending bool) string {
	op := ">="
	if descending {
		op = "<="
	}
	return "(" + strings.Join(columns, ",") + ")" + op + "(" + strings.Join(params, ",") + ")"
}

// NullsHigh reports PostgreSQL's default null order for keyset pagination.
func (my Dialect) NullsHigh() bool { return true }

type batchDialect struct{ Dialect }

// NUL cannot occur in PostgreSQL text. Mark only placeholders we generated,
// leaving dollar signs in quoted literals, identifiers and comments intact.
func (my batchDialect) Bind(n int) string { return "\x00" + strconv.Itoa(n) + "\x00" }
func (my Dialect) BatchBindings() (catalog.Dialect, func(string, int) string) {
	return batchDialect{my}, func(expr string, offset int) string {
		if !strings.Contains(expr, "\x00") {
			return expr
		}
		var b strings.Builder
		b.Grow(len(expr))
		for {
			prefix, tail, found := strings.Cut(expr, "\x00")
			b.WriteString(prefix)
			if !found {
				return b.String()
			}
			key, rest, _ := strings.Cut(tail, "\x00")
			n, _ := strconv.Atoi(key)
			b.WriteString(my.Bind(n + offset))
			expr = rest
		}
	}
}

func (my Dialect) Distinct(left, right string) string { return left + " IS DISTINCT FROM " + right }
func (my Dialect) Bind(n int) string                  { return "$" + strconv.Itoa(n) }

// Resolve exactly the same schema-qualified table set for all catalog projections.
func (my Dialect) requested(tables []string) (string, []string, error) {
	if my.schemas == nil {
		return "to_regclass(format('%I.%I',current_schema(),src.name))", tables, nil
	}
	names := make([]string, len(tables))
	for i, table := range tables {
		if my.schemas[table] == "" {
			return "", nil, fmt.Errorf("table %s is outside configured schemas", table)
		}
		names[i] = my.QuoteTable(table)
	}
	return "to_regclass(src.name)", names, nil
}

func (my Dialect) Columns(ctx context.Context, db *sql.DB, tables []string) (catalog.ColumnSets, error) {
	oid, names, err := my.requested(tables)
	if err != nil {
		return nil, err
	}
	// Follow domains from the requested columns only, inheriting defaults and NOT NULL.
	return catalog.ReadColumns(ctx, db, `WITH RECURSIVE fields AS (
 SELECT c.relname,a.attname,a.attnum,t.typname,t.typbasetype,a.attnotnull OR t.typnotnull AS required,
 a.atthasdef OR t.typdefault IS NOT NULL OR a.attidentity <> '' AS hasdefault, i.indrelid IS NOT NULL AS pk,
 a.attgenerated <> '' OR a.attidentity <> '' AS generated, c.relkind IN ('v','m') AS isview
 FROM json_array_elements_text($1::json) src(name) JOIN pg_class c ON c.oid=`+oid+`
 JOIN pg_attribute a ON a.attrelid=c.oid JOIN pg_type t ON t.oid=a.atttypid
 LEFT JOIN pg_index i ON i.indrelid=c.oid AND i.indisprimary AND a.attnum=ANY((i.indkey::smallint[])[0:i.indnkeyatts-1])
 WHERE c.relkind IN ('r','p','v','m') AND a.attnum>0 AND NOT a.attisdropped
 UNION ALL
 SELECT f.relname,f.attname,f.attnum,t.typname,t.typbasetype,f.required OR t.typnotnull,f.hasdefault OR t.typdefault IS NOT NULL,f.pk,f.generated,f.isview
 FROM fields f JOIN pg_type t ON t.oid=f.typbasetype WHERE f.typbasetype<>0
 ) SELECT relname,attname,typname,required,hasdefault,pk,generated,isview FROM fields WHERE typbasetype=0 ORDER BY relname,attnum`, names)
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, tables []string) (catalog.RelationSets, error) {
	oid, names, err := my.requested(tables)
	if err != nil {
		return nil, err
	}
	scope := " AND c.relnamespace=dst.relnamespace"
	if my.schemas != nil {
		scope = ""
	}
	return catalog.ReadRelations(ctx, db, my.schemas, `SELECT c.relname,f.oid,a.attname,dst.relname,b.attname,ns.nspname
 FROM json_array_elements_text($1::json) src(name) JOIN pg_class c ON c.oid=`+oid+`
 JOIN pg_constraint f ON c.oid=f.conrelid JOIN pg_class dst ON dst.oid=f.confrelid
 JOIN pg_namespace ns ON ns.oid=dst.relnamespace
 CROSS JOIN LATERAL unnest(f.conkey,f.confkey) WITH ORDINALITY k(local,remote,pos)
 JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=k.local
 JOIN pg_attribute b ON b.attrelid=dst.oid AND b.attnum=k.remote
 WHERE f.contype='f'`+scope+` ORDER BY c.relname,f.oid,k.pos`, names)
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	if my.schemas != nil {
		return slices.Clone(my.tables), nil
	}
	return catalog.ReadTables(ctx, db, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind IN ('r','p') AND `+applicationRelation+` ORDER BY c.relname`)
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, tables []string) (catalog.KeySets, error) {
	oid, tables, err := my.requested(tables)
	if err != nil {
		return nil, err
	}
	return catalog.ReadKeys(ctx, db, `SELECT t.relname,i.indexrelid::text,a.attname FROM json_array_elements_text($1::json) src(name)
 JOIN pg_class t ON t.oid=`+oid+` JOIN pg_index i ON i.indrelid=t.oid
 CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(n,pos)
 JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.n
 WHERE i.indisunique AND i.indisvalid AND i.indpred IS NULL AND i.indexprs IS NULL
 AND k.pos<=i.indnkeyatts ORDER BY t.relname,i.indexrelid,k.pos`, tables)
}

// LockRows supplies the suffix for a transactional membership read.
func (my Dialect) LockRows() string { return " FOR UPDATE" }

func (my Dialect) ConfigText() string { return "TEXT" }
func (my Dialect) ConfigIndex(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT a.attname FROM pg_index i JOIN pg_class t ON i.indrelid=t.oid JOIN pg_class ix ON i.indexrelid=ix.oid JOIN pg_namespace ns ON t.relnamespace=ns.oid CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(n,pos) JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.n WHERE ns.nspname=current_schema() AND t.relname='__gql2sql_config' AND ix.relname='__gql2sql_config_kind' AND i.indisvalid AND i.indpred IS NULL ORDER BY k.pos`)
}

func (my Dialect) Comments(ctx context.Context, db *sql.DB) (catalog.Comments, error) {
	scope, args := my.namespaceScope()
	return catalog.ReadComments(ctx, db, `SELECT c.relname, coalesce(a.attname, ''), d.description
 FROM pg_catalog.pg_description d
 JOIN pg_catalog.pg_class c ON c.oid=d.objoid
 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum=d.objsubid
 WHERE d.classoid='pg_catalog.pg_class'::regclass AND `+scope+`
 AND c.relkind IN ('r','p','v','m') AND (d.objsubid=0 OR (a.attnum>0 AND NOT a.attisdropped))`, args...)
}

func (my Dialect) JSONScalar(column catalog.Column, expr string) string {
	switch column.Type {
	case "json", "jsonb":
		return expr + "::text"
	case "date", "timestamp":
		return "(" + expr + "::timestamp AT TIME ZONE 'UTC')"
	}
	return expr
}
func (my Dialect) Discriminator(column string) string { return column + ` COLLATE "C"` }

func (my Dialect) JSONRow(values []string) string {
	if len(values) == 0 {
		return "'[]'::json"
	}
	for i, value := range values {
		values[i] = "to_json(" + value + ")"
	}
	return "array_to_json(ARRAY[" + strings.Join(values, ",") + "])"
}
func (my Dialect) JSONValue(expr string) string { return expr }
func (my Dialect) JSONList(page string) string {
	return "(SELECT COALESCE(json_agg(_value ORDER BY _key),'[]') FROM (" + page + ") _page)"
}

func (my Dialect) DateProbe(string, catalog.Column) []string { return nil }
func (my Dialect) DecodeDate(kind string, v any, _ []any) any {
	if kind == "date" || kind == "timestamp" || kind == "timestamptz" {
		if text, ok := v.(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, text); err == nil {
				if kind == "timestamptz" {
					t = t.In(time.Local)
				} else {
					t = t.UTC()
				}
				return t.Format(time.RFC3339Nano)
			}
		}
	}
	return v
}

func (my Dialect) ReturningKey(key string) string { return " RETURNING " + my.Quote(key) }

func (my Dialect) ConflictGet(_ string, key catalog.UniqueKey) (string, func(error) bool) {
	return catalog.IgnoreConflict(my, key.Columns), nil
}

func (my Dialect) TextParameter(placeholder string) string { return placeholder + "::text" }

func (my Dialect) ScalarCasts() (string, map[string]string) {
	return "PostgresCastType", map[string]string{"integer": "INTEGER", "smallint": "SMALLINT", "bigint": "BIGINT", "decimal": "NUMERIC", "real": "REAL", "double": "DOUBLE PRECISION", "text": "TEXT", "char": "CHAR", "boolean": "BOOLEAN", "date": "DATE", "timestamp": "TIMESTAMP", "timestamptz": "TIMESTAMPTZ"}
}

func jsonMember(column, key, suffix string) string {
	if strings.Contains(key, ".") {
		return column + "#>" + suffix + "'{" + strings.ReplaceAll(key, ".", ",") + "}'"
	}
	return column + "->" + suffix + "'" + key + "'"
}

func (my Dialect) JSONHas(column, key string) string {
	return "(" + jsonMember(column, key, "") + ") IS NOT NULL"
}
func (my Dialect) JSONMember(column, key, kind string) string {
	member := "(" + jsonMember(column, key, "") + ")::jsonb"
	if kind == "boolean" {
		return "CASE WHEN jsonb_typeof(" + member + ")='boolean' THEN (" + member + ")::boolean END"
	}
	if kind == "double" {
		return "CASE WHEN jsonb_typeof(" + member + ")='number' THEN (" + member + ")::double precision END"
	}
	if kind == "text" {
		return "CASE WHEN jsonb_typeof(" + member + ")='string' THEN " + jsonMember(column, key, ">") + " END"
	}
	n := "(" + member + ")::numeric"
	return "CASE WHEN jsonb_typeof(" + member + ")='number' THEN CASE WHEN " + n + " BETWEEN -2147483648 AND 2147483647 AND trunc(" + n + ")=" + n + " THEN " + n + "::integer END END"
}
func (my Dialect) JSONRemove(def catalog.Column, column string, keys []string) string {
	expr := "(" + column + "::jsonb - ARRAY['" + strings.Join(keys, "','") + "']::text[])"
	if def.Type == "json" {
		return expr + "::json"
	}
	return expr
}
func (my Dialect) JSONMerge(def catalog.Column, column string, keys, values []string) string {
	for i, k := range keys {
		values[i] = "'" + k + "'," + values[i] + "::jsonb"
	}
	expr := "COALESCE(" + column + "::jsonb,'{}'::jsonb) || jsonb_build_object(" + strings.Join(values, ",") + ")"
	if def.Type == "json" {
		return "(" + expr + ")::json"
	}
	return expr
}

func (my Dialect) ArrayStorage(kind string) bool {
	return kind == "_text" || kind == "_int4" || kind == "_int8" || kind == "_varchar"
}
func (my Dialect) ArrayOverlap(column, param string) string { return column + " && " + param }
func (my Dialect) ArrayContains(column, param string, inverse bool) string {
	if inverse {
		return column + " <@ " + param
	}
	return column + " @> " + param
}
func (my Dialect) Similar(value, pattern string) string { return value + " SIMILAR TO " + pattern }
func (my Dialect) Regexp(column, param string, fold bool) string {
	if fold {
		return column + " ~* " + param
	}
	return column + " ~ " + param
}
func (my Dialect) ArrayMember(column, key string) string { return key + "=ANY(" + column + ")" }

func (my Dialect) FullText(ctx context.Context, db *sql.DB, _ string, _ catalog.Column, sources []catalog.Column, config string) (*catalog.TextSearch, error) {
	stored := len(sources) == 1 && sources[0].Type == "tsvector"
	columns := make([]string, len(sources))
	for i, source := range sources {
		if !stored && source.Type != "text" && source.Type != "varchar" {
			return nil, fmt.Errorf("unsupported full-text column %s", source.Name)
		}
		columns[i] = "." + my.Quote(source.Name)
	}
	var literal string
	err := db.QueryRowContext(ctx, `SELECT quote_literal('pg_catalog.' || quote_ident(cfgname))
 FROM pg_catalog.pg_ts_config WHERE cfgnamespace='pg_catalog'::regnamespace AND cfgname::text=$1`, config).Scan(&literal)
	if err != nil {
		return nil, fmt.Errorf("text search configuration %q: %w", config, err)
	}
	queryFor := func(param string) string { return "plainto_tsquery(" + literal + "::regconfig," + param + ")" }
	search := &catalog.TextSearch{Description: "按配置的全文索引匹配全部搜索词", Compile: func(alias, param, text string, ranked bool, _ string) catalog.SearchSQL {
		vector := alias + columns[0]
		if !stored {
			var b strings.Builder
			b.WriteString("to_tsvector(" + literal + "::regconfig,")
			for i, col := range columns {
				if i > 0 {
					b.WriteString("||' '||")
				}
				b.WriteString("coalesce(" + alias + col + ",'')")
			}
			b.WriteByte(')')
			vector = b.String()
		}
		query := queryFor(param)
		result := catalog.SearchSQL{Match: vector + " @@ " + query, Args: []any{text}}
		if ranked {
			result.Rank = "ts_rank(" + vector + "," + query + ")"
		}
		return result
	}}
	if !stored {
		search.Headline = func(alias, param string, i int) string {
			return "ts_headline(" + literal + "::regconfig," + alias + columns[i] + "," + queryFor(param) + ")"
		}
	}
	return search, nil
}

func (my Dialect) TimeBucket(column catalog.Column, expr string, unit catalog.CalendarUnit, offset string) string {
	if column.Type == "timestamptz" {
		expr = "(" + expr + " AT TIME ZONE 'UTC')"
	}
	if offset != "" {
		expr = "(" + expr + "+(" + offset + ")*interval '1 second')"
	}
	if unit == catalog.Week {
		expr = "date_trunc('week'," + expr + ")"
	}
	pattern := [...]string{"YYYY", "YYYY-MM", "YYYY-MM-DD", `YYYY-"Q"Q`, "YYYY-MM-DD", `YYYY-MM-DD"T"HH24:00`, `YYYY-MM-DD"T"HH24:MI`}[unit]
	return "to_char(" + expr + ",'" + pattern + "')"
}

func (my Dialect) JSONRows(column string, text bool) (string, string) {
	v := "(" + column + ")::jsonb"
	array := "CASE WHEN jsonb_typeof(" + v + ")='array' THEN " + v + " END"
	if text {
		array = "CASE WHEN pg_input_is_valid(" + column + ",'jsonb') THEN " + array + " END"
	}
	return "jsonb_array_elements(" + array + ") WITH ORDINALITY AS _entries(_item,_position)", "jsonb_typeof(_item)='object'"
}

func (my Dialect) CatalogID() string { return "postgres" + my.scope }

// LockRowsOf leaves the nullable side of outer joins unlocked.
func (my Dialect) LockRowsOf(alias string) string { return my.LockRows() + " OF " + my.Quote(alias) }

func (my Dialect) Statistic(function, operand string) (string, int) {
	return function + "(" + operand + ")", 1
}

func (my Dialect) namespaceScope() (string, []any) {
	scope := "n.nspname=current_schema()"
	var args []any
	if my.schemas != nil {
		scope = "n.nspname IN (SELECT json_array_elements_text($1::json))"
		args = []any{my.namespaces}
	}

	return scope, args
}

func (my Dialect) RowEstimates(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	scope, args := my.namespaceScope()
	return catalog.ReadEstimates(ctx, db, `SELECT c.relname,c.reltuples::bigint FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE c.relkind IN ('r','p') AND `+scope, args...)
}
