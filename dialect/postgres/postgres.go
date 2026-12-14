// Package postgres reads tables in the connection's current schema.
package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type Dialect struct {
	schemas    map[string]string
	namespaces string
}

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
	rows, err := db.QueryContext(ctx, `SELECT n.nspname,c.relname FROM pg_namespace n
 LEFT JOIN pg_class c ON c.relnamespace=n.oid AND c.relkind IN ('r','p') AND NOT c.relispartition
 WHERE n.nspname IN (SELECT json_array_elements_text($1::json)) ORDER BY 1,2`, d.namespaces)
	if err != nil {
		return Dialect{}, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var ns string
		var t sql.NullString
		if err := rows.Scan(&ns, &t); err != nil {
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
	}
	if err := rows.Err(); err != nil {
		return Dialect{}, err
	}
	for _, ns := range names {
		if !found[ns] {
			return Dialect{}, fmt.Errorf("unknown PostgreSQL schema %q", ns)
		}
	}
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
	if column.Type == "money" {
		return "(" + expr + ")::numeric"
	}
	return expr
}

func (my Dialect) Quote(s string) string {
	const quote = "\""
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}

// NullsHigh reports PostgreSQL's default null order for keyset pagination.
func (my Dialect) NullsHigh() bool   { return true }
func (my Dialect) Bind(n int) string { return "$" + strconv.Itoa(n) }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	if my.schemas != nil && my.schemas[table] == "" {
		return nil, fmt.Errorf("table %s is outside configured schemas", table)
	}
	oid, name := my.lookup(table)
	return catalog.Read(ctx, db, `WITH RECURSIVE base AS (
 SELECT t.oid, t.typname, t.typnotnull,t.typdefault IS NOT NULL AS hasdefault FROM pg_type t WHERE t.typbasetype=0
 UNION ALL SELECT t.oid,b.typname,t.typnotnull OR b.typnotnull,t.typdefault IS NOT NULL OR b.hasdefault FROM pg_type t JOIN base b ON t.typbasetype=b.oid
 ) SELECT a.attname,t.typname,a.attnotnull OR t.typnotnull,
 a.atthasdef OR t.hasdefault OR a.attidentity <> '', EXISTS(SELECT FROM pg_index i WHERE i.indrelid=c.oid AND i.indisprimary AND a.attnum=ANY((i.indkey::smallint[])[0:i.indnkeyatts-1])),
 a.attgenerated <> '' OR a.attidentity <> ''
 FROM pg_attribute a JOIN pg_class c ON c.oid=a.attrelid JOIN base t ON t.oid=a.atttypid
 WHERE c.oid=`+oid+` AND c.relkind IN ('r','p') AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`, name)
}

func (my Dialect) Triggers(table, clock, tenant string) []string {
	q := my.Quote
	fn := q(clock + "_advance")
	body := "BEGIN UPDATE " + q(clock) + " SET version=version+1 WHERE slot=''; RETURN NULL; END"
	events := "INSERT OR UPDATE OR DELETE OR TRUNCATE"
	each := "STATEMENT"
	if tenant != "" {
		bump := func(row string) string {
			return "INSERT INTO " + q(clock) + " AS c(slot,version) VALUES (CAST(" + row + "." + q(tenant) + " AS text),1) ON CONFLICT(slot) DO UPDATE SET version=c.version+1;"
		}
		body = "BEGIN IF TG_OP IN ('UPDATE','DELETE') THEN " + bump("OLD") + " END IF; IF TG_OP IN ('INSERT','UPDATE') THEN " + bump("NEW") + " END IF; RETURN NULL; END"
		events = "INSERT OR UPDATE OR DELETE"
		each = "ROW"
	}
	ddl := []string{"CREATE FUNCTION " + fn + "() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$ " + body + " $$", "CREATE TRIGGER " + q(clock+"_write") + " AFTER " + events + " ON " + my.QuoteTable(table) + " FOR EACH " + each + " EXECUTE FUNCTION " + fn + "()"}
	if tenant != "" {
		reset := q(clock + "_reset")
		ddl = append(ddl, "CREATE FUNCTION "+reset+"() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$ BEGIN UPDATE "+q(clock)+" SET version=version+1 WHERE slot=''; RETURN NULL; END $$", "CREATE TRIGGER "+q(clock+"_truncate")+" AFTER TRUNCATE ON "+my.QuoteTable(table)+" FOR EACH STATEMENT EXECUTE FUNCTION "+reset+"()")
	}
	return ddl
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, table string) ([]catalog.Relation, error) {
	groups, err := my.foreignKeys(ctx, db, table, false)
	if err != nil {
		return nil, err
	}
	refs := make([]catalog.Relation, 0, len(groups))
	for _, g := range groups {
		refs = append(refs, g[0])
	}
	return refs, nil
}

func (my Dialect) CompositeRelations(ctx context.Context, db *sql.DB, table string) ([][]catalog.Relation, error) {
	return my.foreignKeys(ctx, db, table, true)
}

func (my Dialect) foreignKeys(ctx context.Context, db *sql.DB, table string, composite bool) ([][]catalog.Relation, error) {
	oid, name := my.lookup(table)
	rows, err := db.QueryContext(ctx, `SELECT f.oid, a.attname, dst.relname, b.attname, ns.nspname
 FROM pg_constraint f JOIN pg_class src ON src.oid=f.conrelid JOIN pg_class dst ON dst.oid=f.confrelid
 JOIN pg_namespace ns ON ns.oid=dst.relnamespace
 CROSS JOIN LATERAL unnest(f.conkey,f.confkey) WITH ORDINALITY k(local,remote,pos)
 JOIN pg_attribute a ON a.attrelid=src.oid AND a.attnum=k.local
 JOIN pg_attribute b ON b.attrelid=dst.oid AND b.attnum=k.remote
 WHERE f.contype='f' AND (cardinality(f.conkey)>1)=$2 AND src.oid=`+oid+`
 AND ($3 OR src.relnamespace=dst.relnamespace) ORDER BY f.oid,k.pos`, name, composite, my.schemas != nil)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups [][]catalog.Relation
	var last int64
	for rows.Next() {
		var id int64
		var ns string
		var r catalog.Relation
		if err := rows.Scan(&id, &r.Column, &r.Table, &r.Target, &ns); err != nil {
			return nil, err
		}
		if my.schemas != nil && my.schemas[r.Table] != ns {
			continue
		}
		if len(groups) == 0 || id != last {
			groups = append(groups, nil)
			last = id
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], r)
	}
	return groups, rows.Err()
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	if my.schemas != nil {
		return slices.Sorted(maps.Keys(my.schemas)), nil
	}
	return catalog.ReadTables(ctx, db, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind IN ('r','p') AND NOT c.relispartition ORDER BY c.relname`)
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, table string) ([][]string, error) {
	oid, name := my.lookup(table)
	return catalog.ReadKeys(ctx, db, `SELECT i.indexrelid::text,a.attname FROM pg_index i JOIN pg_class t ON t.oid=i.indrelid
 JOIN pg_namespace ns ON ns.oid=t.relnamespace CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(n,pos)
 JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.n
 WHERE t.oid=`+oid+` AND i.indisunique AND i.indisvalid
 AND i.indpred IS NULL AND i.indexprs IS NULL AND k.pos<=i.indnkeyatts ORDER BY i.indexrelid,k.pos`, name)
}

// LockRows supplies the suffix for a transactional membership read.
func (my Dialect) LockRows() string { return " FOR UPDATE" }

func (my Dialect) ConfigText() string { return "TEXT" }
func (my Dialect) ConfigIndex(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT a.attname FROM pg_index i JOIN pg_class t ON i.indrelid=t.oid JOIN pg_class ix ON i.indexrelid=ix.oid JOIN pg_namespace ns ON t.relnamespace=ns.oid CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(n,pos) JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.n WHERE ns.nspname=current_schema() AND t.relname='__gql2sql_config' AND ix.relname='__gql2sql_config_kind' AND i.indisvalid AND i.indpred IS NULL ORDER BY k.pos`)
}

func (my Dialect) Comments(ctx context.Context, db *sql.DB) (catalog.Comments, error) {
	scope := "n.nspname=current_schema()"
	var args []any
	if my.schemas != nil {
		scope = "n.nspname IN (SELECT json_array_elements_text($1::json))"
		args = []any{my.namespaces}
	}
	return catalog.ReadComments(ctx, db, `SELECT c.relname, coalesce(a.attname, ''), d.description
 FROM pg_catalog.pg_description d
 JOIN pg_catalog.pg_class c ON c.oid=d.objoid
 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum=d.objsubid
 WHERE d.classoid='pg_catalog.pg_class'::regclass AND `+scope+`
 AND c.relkind IN ('r','p') AND (d.objsubid=0 OR (a.attnum>0 AND NOT a.attisdropped))`, args...)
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

func (my Dialect) DateProbe(string, catalog.Column) string { return "" }
func (my Dialect) DecodeDate(kind string, v, probe any) any {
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
