// Package postgres reads tables in the connection's current schema.
package postgres

import (
	"context"
	"database/sql"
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
func (my Dialect) Bind(n int) string { return "$" + strconv.Itoa(n) }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	return catalog.Read(ctx, db, `SELECT a.attname,t.typname,a.attnotnull,
 a.atthasdef OR a.attidentity <> '', EXISTS(SELECT FROM pg_index i WHERE i.indrelid=c.oid AND i.indisprimary AND a.attnum=ANY(i.indkey::smallint[])),
 a.attgenerated <> '' OR a.attidentity <> ''
 FROM pg_attribute a JOIN pg_class c ON c.oid=a.attrelid JOIN pg_type t ON t.oid=a.atttypid
 JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=current_schema() AND c.relname=$1 AND c.relkind IN ('r','p') AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`, table)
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
	ddl := []string{"CREATE FUNCTION " + fn + "() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$ " + body + " $$", "CREATE TRIGGER " + q(clock+"_write") + " AFTER " + events + " ON " + q(table) + " FOR EACH " + each + " EXECUTE FUNCTION " + fn + "()"}
	if tenant != "" {
		reset := q(clock + "_reset")
		ddl = append(ddl, "CREATE FUNCTION "+reset+"() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$ BEGIN UPDATE "+q(clock)+" SET version=version+1 WHERE slot=''; RETURN NULL; END $$", "CREATE TRIGGER "+q(clock+"_truncate")+" AFTER TRUNCATE ON "+q(table)+" FOR EACH STATEMENT EXECUTE FUNCTION "+reset+"()")
	}
	return ddl
}

func (my Dialect) Relations(ctx context.Context, db *sql.DB, table string) ([]catalog.Relation, error) {
	return catalog.ReadRelations(ctx, db, `SELECT a.attname, dst.relname, b.attname
 FROM pg_constraint f JOIN pg_class src ON src.oid=f.conrelid JOIN pg_class dst ON dst.oid=f.confrelid
 JOIN pg_namespace ns ON ns.oid=src.relnamespace
 JOIN pg_attribute a ON a.attrelid=src.oid AND a.attnum=f.conkey[1]
 JOIN pg_attribute b ON b.attrelid=dst.oid AND b.attnum=f.confkey[1]
 WHERE f.contype='f' AND cardinality(f.conkey)=1 AND src.relnamespace=dst.relnamespace
 AND ns.nspname=current_schema() AND src.relname=$1`, table)
}

func (my Dialect) Tables(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind IN ('r','p') AND NOT c.relispartition ORDER BY c.relname`)
}

func (my Dialect) UniqueKeys(ctx context.Context, db *sql.DB, table string) ([][]string, error) {
	return catalog.ReadKeys(ctx, db, `SELECT i.indexrelid::text,a.attname FROM pg_index i JOIN pg_class t ON t.oid=i.indrelid
 JOIN pg_namespace ns ON ns.oid=t.relnamespace CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(n,pos)
 JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.n
 WHERE ns.nspname=current_schema() AND t.relname=$1 AND i.indisunique AND i.indisvalid
 AND i.indpred IS NULL AND i.indexprs IS NULL AND k.pos<=i.indnkeyatts ORDER BY i.indexrelid,k.pos`, table)
}

// LockRows supplies the suffix for a transactional membership read.
func (my Dialect) LockRows() string { return " FOR UPDATE" }

func (my Dialect) ConfigText() string { return "TEXT" }
func (my Dialect) ConfigIndex(ctx context.Context, db *sql.DB) ([]string, error) {
	return catalog.ReadTables(ctx, db, `SELECT a.attname FROM pg_index i JOIN pg_class t ON i.indrelid=t.oid JOIN pg_class ix ON i.indexrelid=ix.oid JOIN pg_namespace ns ON t.relnamespace=ns.oid CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(n,pos) JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.n WHERE ns.nspname=current_schema() AND t.relname='__gql2sql_config' AND ix.relname='__gql2sql_config_kind' AND i.indisvalid AND i.indpred IS NULL ORDER BY k.pos`)
}

func (my Dialect) Comments(ctx context.Context, db *sql.DB) (catalog.Comments, error) {
	return catalog.ReadComments(ctx, db, `SELECT c.relname, coalesce(a.attname, ''), d.description
 FROM pg_catalog.pg_description d
 JOIN pg_catalog.pg_class c ON c.oid=d.objoid
 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum=d.objsubid
 WHERE d.classoid='pg_catalog.pg_class'::regclass AND n.nspname=current_schema()
 AND c.relkind IN ('r','p') AND (d.objsubid=0 OR (a.attnum>0 AND NOT a.attisdropped))`)
}

func (my Dialect) JSONScalar(column catalog.Column, expr string) string {
	switch column.Type {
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
