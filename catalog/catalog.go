// Package catalog describes the physical columns used to build a GraphQL schema.
package catalog

import (
	"context"
	"database/sql"
	"strings"
)

type Column struct {
	Name, Type                                  string
	Required, Default, Primary, Generated, View bool
}

type Dialect interface {
	Columns(context.Context, *sql.DB, string) ([]Column, error)
	Quote(string) string
	Bind(int) string
}

// ConflictGetter targets only the primary key. A driver without targeted
// conflict SQL may instead recognize its primary-key duplicate error.
type ConflictGetter interface {
	ConflictGet(table, key string) (suffix string, duplicate func(error) bool)
}

// TableSQL renders a physical table, including the namespace of a scoped dialect.
func TableSQL(d Dialect, table string) string {
	if scoped, ok := d.(interface{ QuoteTable(string) string }); ok {
		return scoped.QuoteTable(table)
	}
	return d.Quote(table)
}

// ValueSQL renders a column in its public scalar representation.
func ValueSQL(d Dialect, column Column, expr string) string {
	if v, ok := d.(interface{ ValueSQL(Column, string) string }); ok {
		return v.ValueSQL(column, expr)
	}
	return expr
}

func Read(ctx context.Context, db *sql.DB, query, table string) ([]Column, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []Column
	for rows.Next() {
		var c Column
		if err := rows.Scan(&c.Name, &c.Type, &c.Required, &c.Default, &c.Primary, &c.Generated, &c.View); err != nil {
			return nil, err
		}
		c.Type = strings.ToLower(c.Type)
		columns = append(columns, c)
	}
	return columns, rows.Err()
}

// Relation identifies a single-column foreign key in the same schema.
type Relation struct{ Column, Table, Target string }

// CompositeRelations returns one ordered group of column pairs per foreign key.
type CompositeRelations interface {
	CompositeRelations(context.Context, *sql.DB, string) ([][]Relation, error)
}

type Relations interface {
	Relations(context.Context, *sql.DB, string) ([]Relation, error)
}

func ReadRelations(ctx context.Context, db *sql.DB, query, table string) ([]Relation, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Relation
	for rows.Next() {
		var r Relation
		if err := rows.Scan(&r.Column, &r.Table, &r.Target); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Tables lists ordinary tables in the connection's current schema.
type Tables interface {
	Tables(context.Context, *sql.DB) ([]string, error)
}

func ReadTables(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// UniqueKeys returns the complete column sets of unconditional unique indexes.
type UniqueKeys interface {
	UniqueKeys(context.Context, *sql.DB, string) ([][]string, error)
}

func ReadKeys(ctx context.Context, db *sql.DB, query, table string) ([][]string, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys [][]string
	var previous string
	for rows.Next() {
		var index, column string
		if err := rows.Scan(&index, &column); err != nil {
			return nil, err
		}
		if len(keys) == 0 || previous != index {
			keys = append(keys, nil)
			previous = index
		}
		keys[len(keys)-1] = append(keys[len(keys)-1], column)
	}
	return keys, rows.Err()
}

// Internal tables are never business resources.
func Internal(table string) bool {
	return strings.HasPrefix(strings.ToLower(table), "__gql2sql_") || strings.HasPrefix(table, "gql_clock_")
}

// Comments indexes descriptions by physical table and column. An empty column
// name identifies the table itself.
type Comments map[string]map[string]string

// CommentReader is optional; dialects without native comments can omit it.
type CommentReader interface {
	Comments(context.Context, *sql.DB) (Comments, error)
}

func ReadComments(ctx context.Context, db *sql.DB, query string, args ...any) (Comments, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := Comments{}
	for rows.Next() {
		var table, column, comment string
		if err := rows.Scan(&table, &column, &comment); err != nil {
			return nil, err
		}
		if out[table] == nil {
			out[table] = map[string]string{}
		}
		out[table][column] = comment
	}
	return out, rows.Err()
}

// NestedSQL renders JSON projections for a local relation. JSONList receives a
// paginated SELECT with columns _value (projected JSON row) and _key (sort key).
type NestedSQL interface {
	// Discriminator enforces case-sensitive matching independent of column collation.
	Discriminator(column string) string
	JSONScalar(column Column, expr string) string
	JSONRow(values []string) string
	JSONValue(expr string) string
	JSONList(page string) string
}

// JSONDates handles drivers that normally convert a native date column to
// time.Time. Probe returns an optional constant typed expression to scan on the
// same connection; it recovers driver options such as parseTime and location.
type JSONDates interface {
	DateProbe(table string, column Column) string
	DecodeDate(kind string, value any, probe any) any
}

// JSONObjects renders top-level members. Keys are validated schema identifiers,
// never request strings. Patch values are bound, JSON-encoded scalar values.
type JSONObjects interface {
	JSONMember(column, key string, integer bool) string
	JSONHas(column, key string) string
	JSONMerge(def Column, column string, keys, values []string) string
}

// Arrays supports typed arrays using native columns or JSON storage.
type Arrays interface {
	ArrayStorage(kind string) bool
	ArrayOverlap(column, param string) string
	ArrayMember(column, key string) string
}

// FullText prepares a trusted expression once at schema construction.
// The compiler supplies a quoted column and a bound query placeholder.
type FullText interface {
	FullText(context.Context, *sql.DB, string) (func(column, param string) string, error)
}

// PointBounds validates an optional database capability during schema construction.
type PointBounds interface {
	PointBounds(context.Context, *sql.DB, string, string) (func(string, []string) string, error)
}

// TableFunctions validates an optional database capability during schema construction.
type TableFunctions interface {
	TableFunction(context.Context, *sql.DB, string, string, []string) (func([]string) string, error)
}
