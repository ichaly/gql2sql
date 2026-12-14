package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// TableFunction resolves the exact input signature in the table's namespace.
// Binding with the same explicit casts keeps overloaded calls unambiguous.
func (my Dialect) TableFunction(ctx context.Context, db *sql.DB, table, name string, types []string) (func([]string) string, error) {
	casts := make([]string, len(types))
	for i, kind := range types {
		cast := map[string]string{"Int": "int4", "Float": "float8", "Boolean": "bool", "String": "text", "Object": "jsonb"}[kind]
		if cast == "" {
			return nil, fmt.Errorf("unknown function argument type %q", kind)
		}
		casts[i] = "pg_catalog." + cast
	}
	lookup, arg := my.lookup(table)
	var qualified string
	err := db.QueryRowContext(ctx, `SELECT format('%I.%I',n.nspname,p.proname)
 FROM pg_class t JOIN pg_namespace n ON t.relnamespace=n.oid
 JOIN pg_proc p ON p.pronamespace=n.oid AND p.proname=$2::text
 WHERE t.oid=`+lookup+` AND p.oid=to_regprocedure(format('%I.%I(%s)',n.nspname,$2::text,$3::text))
 AND p.prokind='f' AND p.proretset AND p.prorettype=t.reltype
 AND p.provolatile IN ('s','i') AND NOT p.prosecdef AND p.provariadic=0
 AND has_function_privilege(p.oid,'EXECUTE')`, arg, name, strings.Join(casts, ",")).Scan(&qualified)
	if err != nil {
		return nil, fmt.Errorf("expected accessible stable invoker function %s returning SETOF %s: %w", name, table, err)
	}
	return func(params []string) string {
		for i, cast := range casts {
			params[i] += "::" + cast
		}
		return qualified + "(" + strings.Join(params, ",") + ")"
	}, nil
}
