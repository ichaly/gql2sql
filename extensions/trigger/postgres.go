package trigger

import (
	"context"
	"database/sql"
	"strings"
)

func (my *plan) postgres(ctx context.Context, db *sql.DB) error {
	my.lock = func(ctx context.Context, c *sql.Conn) (func(bool) error, error) {
		finish, err := transaction(ctx, c, "BEGIN")
		if err != nil {
			return nil, err
		}
		if _, err = c.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('"+table+"'))"); err != nil {
			_ = finish(false)
			return nil, err
		}
		return finish, nil
	}
	my.clock = "public." + table
	my.exists = "SELECT to_regclass('" + my.clock + "') IS NOT NULL"
	my.create = "CREATE TABLE " + my.clock + "(resource TEXT NOT NULL,scope TEXT NOT NULL,epoch TEXT NOT NULL DEFAULT '',version BIGINT NOT NULL,PRIMARY KEY(resource,scope))"
	var schema string
	if err := db.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return err
	}
	for _, s := range my.order {
		if s.table == my.Quote(s.name) {
			s.table = my.Quote(schema) + "." + s.table
		}
		s.key = s.table
	}
	my.objects = func(s *source) []object {
		key := "'" + strings.ReplaceAll(s.key, "'", "''") + "'"
		event := func(suffix, events, each, body string, mask int) object {
			name := s.prefix + suffix
			fn := "public." + my.Quote(name)
			code := "BEGIN " + body + " RETURN NULL; END"
			// Quote the body as a string literal, including any quoted schema name.
			ddl := []string{"DROP TRIGGER IF EXISTS " + my.Quote(name) + " ON " + s.table,
				"CREATE OR REPLACE FUNCTION " + fn + "() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS '" + strings.ReplaceAll(code, "'", "''") + "'",
				"CREATE TRIGGER " + my.Quote(name) + " AFTER " + events + " ON " + s.table + " FOR EACH " + each + " EXECUTE FUNCTION " + fn + "()"}
			return object{`SELECT EXISTS(SELECT 1 FROM pg_trigger t JOIN pg_proc f ON t.tgfoid=f.oid
WHERE t.tgrelid=to_regclass($1) AND t.tgname=$2 AND t.tgenabled IN ('O','A') AND t.tgtype=$3
AND t.tgqual IS NULL AND f.prosrc=$4 AND f.oid=to_regprocedure($5))`, []any{s.table, name, mask, code, fn + "()"}, ddl}
		}
		base := "UPDATE " + my.clock + " SET version=version+1 WHERE resource=" + key + " AND scope='';"
		if s.tenant == "" {
			reset := s.prefix + "_reset"
			return []object{event("_write", "INSERT OR UPDATE OR DELETE OR TRUNCATE", "STATEMENT", base, 60),
				{"SELECT NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid=to_regclass($1) AND tgname=$2)", []any{s.table, reset}, []string{"DROP TRIGGER IF EXISTS " + my.Quote(reset) + " ON " + s.table, "DROP FUNCTION IF EXISTS public." + my.Quote(reset) + "()"}}}
		}
		col := my.Quote(s.tenant)
		bump := func(row string) string {
			return "INSERT INTO " + my.clock + " AS c(resource,scope,version) VALUES (" + key + "," + row + "." + col + "::text,1) ON CONFLICT(resource,scope) DO UPDATE SET version=c.version+1;"
		}
		body := "IF TG_OP='DELETE' OR (TG_OP='UPDATE' AND OLD." + col + " IS DISTINCT FROM NEW." + col + ") THEN " + bump("OLD") + " END IF; IF TG_OP<>'DELETE' THEN " + bump("NEW") + " END IF;"
		return []object{event("_write", "INSERT OR UPDATE OR DELETE", "ROW", body, 29), event("_reset", "TRUNCATE", "STATEMENT", base, 32)}
	}
	return nil
}
