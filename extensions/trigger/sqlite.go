package trigger

import (
	"context"
	"database/sql"
)

func (my *plan) sqlite() {
	my.lock = func(ctx context.Context, c *sql.Conn) (func(bool) error, error) {
		return transaction(ctx, c, "BEGIN IMMEDIATE")
	}
	my.exists = "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='" + table + "')"
	my.create = "CREATE TABLE " + table + "(resource TEXT NOT NULL,scope TEXT NOT NULL,epoch TEXT NOT NULL DEFAULT '',version INTEGER NOT NULL,PRIMARY KEY(resource,scope)) WITHOUT ROWID"
	my.objects = func(s *source) []object {
		var out []object
		for _, ev := range []string{"INSERT", "UPDATE", "DELETE"} {
			name := s.prefix + "_" + ev
			body := "UPDATE " + table + " SET version=version+1 WHERE resource='" + s.key + "' AND scope='';"
			if s.tenant != "" {
				col := my.Quote(s.tenant)
				const upsert = " ON CONFLICT(resource,scope) DO UPDATE SET version=version+1;"
				insert := "INSERT INTO " + table + "(resource,scope,version) "
				row := "NEW."
				if ev == "DELETE" {
					row = "OLD."
				}
				body = insert + "VALUES ('" + s.key + "'," + row + col + ",1)" + upsert
				if ev == "UPDATE" {
					body = insert + "SELECT '" + s.key + "',OLD." + col + ",1 WHERE OLD." + col + " IS NOT NEW." + col + upsert + body
				}
			}
			create := "CREATE TRIGGER " + my.Quote(name) + " AFTER " + ev + " ON " + s.table + " FOR EACH ROW BEGIN " + body + " END"
			out = append(out, object{"SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='trigger' AND name=? AND sql=?)", []any{name, create}, []string{"DROP TRIGGER IF EXISTS " + my.Quote(name), create}})
		}
		return out
	}
}
