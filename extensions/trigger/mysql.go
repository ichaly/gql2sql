package trigger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

func (my *plan) mysql(ctx context.Context, db *sql.DB) error {
	my.lock = func(ctx context.Context, c *sql.Conn) (func(bool) error, error) {
		const name = "SHA2(CONCAT(DATABASE(),'." + table + "'),256)"
		var ok bool
		if err := c.QueryRowContext(ctx, "SELECT GET_LOCK("+name+",30)").Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("trigger migration lock timeout")
		}
		return func(bool) error {
			_, err := c.ExecContext(context.WithoutCancel(ctx), "SELECT RELEASE_LOCK("+name+")")
			return err
		}, nil
	}
	my.exists = "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='" + table + "')"
	my.create = "CREATE TABLE " + table + "(resource VARCHAR(128) NOT NULL,scope VARCHAR(190) NOT NULL,epoch VARCHAR(64) NOT NULL DEFAULT '',version BIGINT NOT NULL,PRIMARY KEY(resource,scope)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin"
	my.objects = func(s *source) []object {
		var out []object
		for _, ev := range []string{"INSERT", "UPDATE", "DELETE"} {
			name := s.prefix + "_" + ev
			body := "UPDATE " + table + " SET version=version+1 WHERE resource='" + s.key + "' AND scope='';"
			if s.tenant != "" {
				col := my.Quote(s.tenant)
				bump := func(row string) string {
					return "INSERT INTO " + table + "(resource,scope,version) VALUES ('" + s.key + "'," + row + "." + col + ",1) ON DUPLICATE KEY UPDATE version=version+1;"
				}
				switch ev {
				case "INSERT":
					body = bump("NEW")
				case "DELETE":
					body = bump("OLD")
				case "UPDATE":
					body = "IF NOT (OLD." + col + " <=> NEW." + col + ") THEN " + bump("OLD") + " END IF; " + bump("NEW")
				}
			}
			body = "BEGIN " + body + " END"
			out = append(out, object{`SELECT EXISTS(SELECT 1 FROM information_schema.triggers WHERE trigger_schema=DATABASE() AND trigger_name=? AND event_object_table=? AND event_manipulation=? AND action_timing='AFTER' AND BINARY action_statement=?)`, []any{name, s.name, ev, body}, []string{"DROP TRIGGER IF EXISTS " + my.Quote(name), "CREATE TRIGGER " + my.Quote(name) + " AFTER " + ev + " ON " + s.table + " FOR EACH ROW " + body}})
		}
		return out
	}
	// InnoDB cascades bypass child triggers. Include every modifying ancestor
	// in the same version query, even when GraphQL only reads the child.
	rows, err := db.QueryContext(ctx, `SELECT r.constraint_name,r.table_name,r.referenced_table_name,k.column_name,k.referenced_column_name,r.unique_constraint_schema=DATABASE()
 FROM information_schema.referential_constraints r JOIN information_schema.key_column_usage k USING(constraint_schema,table_name,constraint_name)
 WHERE r.constraint_schema=DATABASE() AND (r.delete_rule IN ('CASCADE','SET NULL') OR r.update_rule IN ('CASCADE','SET NULL'))`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pair struct {
		constraint    string
		child, parent *source
	}
	linked := map[pair]bool{}
	for rows.Next() {
		var constraint, a, b, x, y string
		var local bool
		if err := rows.Scan(&constraint, &a, &b, &x, &y, &local); err != nil {
			return err
		}
		child, parent := my.sources[a], my.sources[b]
		if child == nil {
			continue
		}
		if parent == nil || !local {
			return fmt.Errorf("untracked cascade %s -> %s", a, b)
		}
		edge := pair{constraint, child, parent}
		linked[edge] = linked[edge] || parent.tenant == "" || child.tenant == x && parent.tenant == y
	}
	for edge, ok := range linked {
		if !ok {
			return fmt.Errorf("cascade lacks shared tenant constraint: %s -> %s", edge.child.name, edge.parent.name)
		}
		edge.child.parents = append(edge.child.parents, edge.parent.name)
		slices.Sort(edge.child.parents)
	}
	return rows.Err()
}
