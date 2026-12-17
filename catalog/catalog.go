// Package catalog describes the physical columns used to build a GraphQL schema.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
)

type Column struct {
	Name, Type                                  string
	Required, Default, Primary, Generated, View bool
}

// BindRows returns comma-separated tuples of positional placeholders for
// a VALUES clause, or one tuple for IN. Numbering starts after offset.
func BindRows(d Dialect, rows, width, offset int) string {
	if rows <= 0 || width <= 0 {
		return ""
	}
	var sql strings.Builder
	sql.Grow(rows * (2*width + 2))
	n := offset
	for row := range rows {
		if row > 0 {
			sql.WriteByte(',')
		}
		sql.WriteByte('(')
		for col := range width {
			if col > 0 {
				sql.WriteByte(',')
			}
			n++
			sql.WriteString(d.Bind(n))
		}
		sql.WriteByte(')')
	}
	return sql.String()
}

type ColumnReader interface {
	Columns(context.Context, *sql.DB, string) ([]Column, error)
}

type Dialect interface {
	ColumnReader
	Quote(string) string
	Bind(int) string
}

type CalendarUnit uint8

const (
	Year CalendarUnit = iota
	Month
	Day
	Quarter
	Week
	Hour
	Minute
)

func (my CalendarUnit) Pattern() string {
	return [...]string{"%Y", "%Y-%m", "%Y-%m-%d", "%Y-Q", "%Y-%m-%d", "%Y-%m-%dT%H:00", "%Y-%m-%dT%H:%M"}[my]
}

// Calendar formats a temporal expression using a trusted calendar enum pattern.
type Calendar interface {
	TimeBucket(column Column, expr string, unit CalendarUnit, offset string) string
}

// ConflictGetter targets one constraint. An unnamed target denotes the primary key.
type ConflictGetter interface {
	ConflictGet(table string, key UniqueKey) (suffix string, duplicate func(error) bool)
}

// IgnoreConflict renders a targeted conflict clause for PostgreSQL and SQLite.
func IgnoreConflict(d Dialect, columns []string) string {
	quoted := make([]string, len(columns))
	for i, col := range columns {
		quoted[i] = d.Quote(col)
	}
	return " ON CONFLICT (" + strings.Join(quoted, ",") + ") DO NOTHING"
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

// Relation identifies a local column and its referenced table and column.
type Relation struct{ Column, Table, Target string }

type Relations interface {
	// Relations returns single-column keys and ordered composite keys separately.
	Relations(context.Context, *sql.DB, string) ([]Relation, [][]Relation, error)
}

// ReadRelations scans one catalog query ordered by constraint and key position.
func ReadRelations(ctx context.Context, db *sql.DB, schemas map[string]string, query string, args ...any) ([]Relation, [][]Relation, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var single []Relation
	var groups [][]Relation
	var last string
	var first Relation
	var group []Relation
	flush := func() {
		if group != nil {
			groups = append(groups, group)
		} else if first.Table != "" {
			single = append(single, first)
		}
	}
	for rows.Next() {
		var id, ns string
		var r Relation
		if err := rows.Scan(&id, &r.Column, &r.Table, &r.Target, &ns); err != nil {
			return nil, nil, err
		}
		if schemas != nil && schemas[r.Table] != ns {
			continue
		}
		if first.Table == "" || id != last {
			flush()
			last, first, group = id, r, nil
		} else {
			if group == nil {
				group = []Relation{first}
			}
			group = append(group, r)
		}
	}
	flush()
	return single, groups, rows.Err()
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

// UniqueKey preserves the index identity for drivers reporting duplicate names.
type UniqueKey struct {
	Name    string
	Columns []string
}

// KeySets groups unconditional unique indexes by physical table name.
// Columns within an index retain their declared order.
type KeySets map[string][]UniqueKey

// Columns exposes the ordered groups without driver-specific index identifiers.
func (my KeySets) Columns(table string) [][]string {
	var groups [][]string
	for _, key := range my[table] {
		groups = append(groups, key.Columns)
	}
	return groups
}

type UniqueKeys interface {
	UniqueKeys(context.Context, *sql.DB, []string) (KeySets, error)
}

// ReadKeys binds the requested tables as one JSON parameter. Rows must be
// ordered by table, index and column position, including expression slots.
func ReadKeys(ctx context.Context, db *sql.DB, query string, tables []string) (KeySets, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	names, err := json.Marshal(tables)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, query, string(names))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make(KeySets, len(tables))
	var previousTable, previousIndex string
	var key *UniqueKey
	for rows.Next() {
		var table, index, column string
		if err := rows.Scan(&table, &index, &column); err != nil {
			return nil, err
		}
		if table != previousTable || index != previousIndex {
			group := append(keys[table], UniqueKey{Name: index})
			keys[table] = group
			key = &group[len(group)-1]
			previousTable, previousIndex = table, index
		}
		// A prefix or expression invalidates the entire index, including earlier columns.
		if key == nil {
			continue
		}
		if column == "" {
			keys[table] = keys[table][:len(keys[table])-1]
			key = nil
			continue
		}
		key.Columns = append(key.Columns, column)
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

// Estimates reads database-maintained statistics in bulk. Missing entries
// are unknown, never an implicit zero. Snapshots do not carry live estimates.
type Estimates interface {
	RowEstimates(context.Context, *sql.DB) (map[string]int64, error)
}

func ReadEstimates(ctx context.Context, db *sql.DB, query string, args ...any) (map[string]int64, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var n sql.NullInt64
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		if n.Valid && n.Int64 >= 0 {
			out[name] = n.Int64
		}
	}
	return out, rows.Err()
}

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
	JSONMember(column, key, kind string) string
	JSONHas(column, key string) string
	JSONRemove(def Column, column string, keys []string) string
	JSONMerge(def Column, column string, keys, values []string) string
}

// Arrays supports typed arrays using native columns or JSON storage.
type Arrays interface {
	ArrayStorage(kind string) bool
	ArrayOverlap(column, param string) string
	ArrayContains(column, param string, inverse bool) string
	ArrayMember(column, key string) string
}

// CursorDate preserves database ordering when the driver normalizes timestamps.
type CursorDate interface{ CursorDate(expr string) string }

// AggregateCursor restores the native type of aggregate comparison parameters
// on drivers that cannot infer it from the aggregate expression.
type AggregateCursor interface{ AggregateCursor(value string) any }

// PartitionSeek renders an inclusive index boundary for non-null keys
// ordered in the same direction.
type PartitionSeek interface {
	PartitionSeek(columns, params []string, descending bool) string
}

// NullOrdering renders explicit null placement for dialects without NULLS FIRST/LAST.
type NullOrdering interface {
	OrderNulls(expr, dir string, first bool) string
}

// Regexp is implemented only for dialects with native regular expressions.
type Regexp interface {
	Regexp(column, param string, fold bool) string
}

// TextSearch describes the same matching semantics exposed by introspection.
type TextSearch struct {
	Derived     bool // Compile returns a derived source, which needs a separate alias for locking reads.
	Description string
	// Headline renders one indexed column by ordinal. Derived sources must
	// project it inside the index scan, where the hit is available.
	Headline func(alias, param string, column int) string
	Compile  func(alias, param, text string, ranked bool, projections string) SearchSQL
}

// SearchSQL uses a numbered parameter in a direct match, or a prefiltered
// source with positional arguments bound after the outer projection.
type SearchSQL struct {
	Source, Match, Rank string
	Args                []any
}

// IndexedSearch prepares the positional SQL once. The outer query can
// reuse the rank for projection, ordering and cursor comparisons.
func IndexedSearch(description, from, score string, bind func(string, bool) []any) *TextSearch {
	const base = "(SELECT _doc.*"
	plain := base + from + ")"
	scored := base + "," + score + " AS _gql_rank" + from + ")"
	return &TextSearch{Derived: true, Description: description, Compile: func(alias, _, text string, ranked bool, projections string) SearchSQL {
		sql := SearchSQL{Source: plain, Args: bind(text, ranked)}
		if ranked {
			sql.Source = scored
			sql.Rank = alias + "._gql_rank"
		}
		if projections != "" {
			sql.Source = base + projections + sql.Source[len(base):]
		}
		return sql
	}}
}

type FullText interface {
	FullText(context.Context, *sql.DB, string, Column, []Column, string) (*TextSearch, error)
}

type PointFilters struct {
	Inside, Near func(string, []string) string
}

// PointSource validates an optional database capability during schema construction.
type PointSource interface {
	PointFilters(context.Context, *sql.DB, string, string) (*PointFilters, error)
}

// Function binds a checked signature. Columns is nil for the original table row.
type Function struct {
	Columns []Column
	Call    func([]string) string
}

// TableFunctions validates an optional database capability during schema construction.
type TableFunctions interface {
	TableFunction(context.Context, *sql.DB, string, string, []string) (Function, error)
}

// JSONRows exposes objects in an array as _item with a stable _position.
// The dialect returns the FROM source and the predicate excluding nonobjects.
// Text storage requires validating the document before expansion.
type JSONRows interface {
	JSONObjects
	JSONRows(column string, text bool) (source, object string)
}

// BindAssignment appends scalar arguments for a complete, keyed update.
// The caller must restrict the UPDATE to precisely these n distinct rows.
// A common value needs one binding. Different values use a keyed CASE.
// pair must be deterministic and may be called twice per row.
func BindAssignment(d Dialect, key, column string, n int, args *[]any, pair func(int) (any, any)) string {
	if n <= 0 {
		return ""
	}
	_, first := pair(0)
	for i := 1; i < n; i++ {
		if _, v := pair(i); !reflect.DeepEqual(first, v) {
			return CaseAssignment(d, key, column, n, func(j int) (string, string) {
				id, value := pair(j)
				*args = append(*args, id, value)
				return d.Bind(len(*args) - 1), d.Bind(len(*args))
			})
		}
	}
	*args = append(*args, first)
	return d.Quote(column) + "=" + d.Bind(len(*args))
}

// CaseAssignment renders one sparse SET assignment for a keyed batch.
// bind supplies a bound key followed by the corresponding SQL expression.
// Rows without a branch retain the current column value.
func CaseAssignment(d Dialect, key, column string, n int, bind func(int) (string, string)) string {
	col, pk := d.Quote(column), d.Quote(key)
	var b strings.Builder
	b.Grow(2*len(col) + len(pk) + len("=CASE  ELSE  END") + n*len(" WHEN ? THEN ?"))
	b.WriteString(col + "=CASE " + pk)
	for i := range n {
		id, value := bind(i)
		b.WriteString(" WHEN " + id + " THEN " + value)
	}
	b.WriteString(" ELSE " + col + " END")
	return b.String()
}

// Statistics covers STDDEV_POP, STDDEV_SAMP, VAR_POP and VAR_SAMP as a group.
type Statistics interface {
	// copies is the number of positional bind lists needed by the rendered expression.
	Statistic(function, operand string) (sql string, copies int)
}

// PolygonPredicate renders a registered operation with a bound WKT argument.
type PolygonPredicate func(operation, column, parameter string) string

// PolygonSource validates the declared type and reference system at build time.
type PolygonSource interface {
	PolygonFilter(context.Context, *sql.DB, string, string) (PolygonPredicate, error)
}
