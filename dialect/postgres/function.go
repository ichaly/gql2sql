package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

// TableFunction resolves the exact input signature in the table's namespace.
// Binding with the same explicit casts keeps overloaded calls unambiguous.
func (my Dialect) TableFunction(ctx context.Context, db *sql.DB, table, name string, types []string) (catalog.Function, error) {
	casts := make([]string, len(types))
	for i, kind := range types {
		cast := map[string]string{"ID": "int8", "Int": "int4", "Float": "float8", "Boolean": "bool", "String": "text", "Object": "jsonb"}[kind]
		if cast == "" {
			return catalog.Function{}, fmt.Errorf("unknown function argument type %q", kind)
		}
		casts[i] = "pg_catalog." + cast
	}
	lookup, arg := my.lookup(table)
	var qualified string
	var set bool
	// Read OUT/TABLE columns or named composite attributes without invoking
	// the function. A single TABLE column uses its scalar type, not record.
	// A result of the registered table type reuses its entire schema.
	rows, err := db.QueryContext(ctx, `SELECT format('%I.%I',n.nspname,p.proname),
 p.proretset,p.prorettype=t.reltype, coalesce(outcol.name,''),coalesce(typ.typname,'')
 FROM pg_class t JOIN pg_namespace n ON t.relnamespace=n.oid
 JOIN pg_proc p ON p.pronamespace=n.oid AND p.proname=$2::text
 JOIN pg_type ret ON ret.oid=p.prorettype
 LEFT JOIN LATERAL (
    SELECT p.proargnames[i] AS name,p.proallargtypes[i] AS typeid,i AS pos
    FROM generate_subscripts(p.proallargtypes,1) i
    WHERE ret.typrelid=0 AND p.proargmodes[i] IN ('o','b','t')
    UNION ALL
    SELECT a.attname,a.atttypid,a.attnum FROM pg_attribute a
    WHERE a.attrelid=ret.typrelid AND ret.typrelid<>0 AND a.attnum>0 AND NOT a.attisdropped
 ) outcol ON p.prorettype<>t.reltype
 LEFT JOIN pg_type typ ON typ.oid=outcol.typeid AND typ.typnamespace='pg_catalog'::regnamespace
 WHERE t.oid=`+lookup+` AND p.oid=to_regprocedure(format('%I.%I(%s)',n.nspname,$2::text,$3::text))
 AND p.prokind='f' AND (p.proretset OR ret.typtype='c' OR p.prorettype='pg_catalog.record'::regtype)
 AND p.provolatile IN ('s','i') AND NOT p.prosecdef AND p.provariadic=0
 AND has_function_privilege(p.oid,'EXECUTE') ORDER BY outcol.pos`, arg, name, strings.Join(casts, ","))
	if err != nil {
		return catalog.Function{}, err
	}
	defer rows.Close()
	var result catalog.Function
	for rows.Next() {
		var same bool
		var col catalog.Column
		if err = rows.Scan(&qualified, &set, &same, &col.Name, &col.Type); err != nil {
			return catalog.Function{}, err
		}
		if !same {
			if col.Name == "" {
				return catalog.Function{}, fmt.Errorf("expected named row columns for %s", name)
			}
			col.View = true
			result.Columns = append(result.Columns, col)
		}
	}
	if err = rows.Err(); err != nil {
		return catalog.Function{}, err
	}
	if qualified == "" {
		return catalog.Function{}, fmt.Errorf("expected accessible stable invoker row function %s", name)
	}
	result.Call = func(params []string) string {
		for i, cast := range casts {
			params[i] += "::" + cast
		}
		call := qualified + "(" + strings.Join(params, ",") + ")"
		if set {
			return call
		}
		// Keep the composite intact until the NULL check. OFFSET 0 prevents
		// flattening and re-evaluating the function for every projected field.
		return "(SELECT (_f.v).* FROM (SELECT " + call + " AS v OFFSET 0) _f WHERE _f.v IS DISTINCT FROM NULL)"
	}
	return result, nil
}
