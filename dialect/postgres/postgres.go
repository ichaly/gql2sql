// Package postgres reads tables in the connection's current schema.
package postgres

import (
	"context"
	"database/sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"strconv"
)

type Dialect struct{}

func (my Dialect) Quote(s string) string { return `"` + s + `"` }
func (my Dialect) Bind(n int) string     { return "$" + strconv.Itoa(n) }
func (my Dialect) Columns(ctx context.Context, db *sql.DB, table string) ([]catalog.Column, error) {
	return catalog.Read(ctx, db, `SELECT a.attname,t.typname,a.attnotnull,
 a.atthasdef OR a.attidentity <> '', EXISTS(SELECT FROM pg_index i WHERE i.indrelid=c.oid AND i.indisprimary AND a.attnum=ANY(i.indkey::smallint[])),
 a.attgenerated <> '' OR a.attidentity <> ''
 FROM pg_attribute a JOIN pg_class c ON c.oid=a.attrelid JOIN pg_type t ON t.oid=a.atttypid
 JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=current_schema() AND c.relname=$1 AND c.relkind IN ('r','p') AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`, table)
}

func (my Dialect) Triggers(table, clock string) []string {
	fn := my.Quote(clock + "_advance")
	return []string{"CREATE FUNCTION " + fn + "() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$ BEGIN UPDATE " + my.Quote(clock) + " SET version=version+1 WHERE slot=1; RETURN NULL; END $$",
		"CREATE TRIGGER " + my.Quote(clock+"_write") + " AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON " + my.Quote(table) + " FOR EACH STATEMENT EXECUTE FUNCTION " + fn + "()"}
}
