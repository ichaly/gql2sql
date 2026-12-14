package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Extension registers trusted host fields after tables and actions are compiled.
// Use Schema only during construction. A failure aborts the entire build.
type Extension func(*Schema) error

type Schema struct {
	engine             *Engine
	tables             map[string]*tableSchema
	queries, mutations gql.Fields
}

// Table is a read-only handle to a compiled table. Column arguments are physical names.
type Table struct {
	engine   *Engine
	schema   *tableSchema
	mutation *gql.Field
}

func (my *Schema) Table(name string) *Table {
	t := my.tables[name]
	if t == nil {
		return nil
	}
	return &Table{my.engine, t, my.mutations[t.model.PublicName]}
}

// Query installs a read-only resolver on the operation's runner. The resolver
// must authorize its own sources, including any custom SQL it executes.
func (my *Schema) Query(name string, field gql.Field, run func(gql.ResolveParams, Runner) (any, error)) error {
	if !publicField(name) || my.queries[name] != nil || field.Type == nil || run == nil || field.Resolve != nil {
		return fmt.Errorf("invalid extension query %q", name)
	}
	e := my.engine
	field.Resolve = func(p gql.ResolveParams) (any, error) {
		v, err := run(p, p.Context.Value(executionKey{}).(execution).runner)
		if err != nil {
			return nil, e.failed(p.Context, err)
		}
		return v, nil
	}
	my.queries[name] = &field
	return nil
}

func (my *Table) Name() string               { return my.schema.model.PublicName }
func (my *Table) TypeName() string           { return my.schema.model.typeName }
func (my *Table) Key() string                { return my.schema.model.key }
func (my *Table) Field(column string) string { return my.schema.names[column] }
func (my *Table) Live() bool                 { return my.engine.refresh > 0 }
func (my *Table) ReadOnly() bool             { return my.mutation == nil }
func (my *Table) Supports(op string) bool {
	m := my.schema.model
	return m.allows(op) && (op != "delete" || m.Delete)
}
func (my *Table) Allowed(ctx context.Context, a Access) bool {
	_, err := my.engine.authorize(ctx, my.schema.model, a)
	return err == nil
}

// CompareAndSwap registers a named mutation on a guarded text column.
// One statement checks the primary key, original value and custom action grant.
// The optional hook runs on the same transaction after exactly one update.
func (my *Schema) CompareAndSwap(table, name, column, from, to string, after func(context.Context, Runner, Grant, any) error) error {
	t := my.tables[table]
	if t == nil || !publicField(name) || my.queries[name] != nil || my.mutations[name] != nil || from == to || slices.Contains([]string{"get", "create", "list", "count", "stats", "update", "delete"}, name) {
		return fmt.Errorf("invalid conditional mutation %q", name)
	}
	m, d := t.model, my.engine.dialect
	if m.View != nil || m.types[m.key] == nil || column == m.key || m.types[column] != gql.String || unionKeyType(m.columns[column].Type) != "text" || m.columns[column].Generated || m.derivedSource(column) != "" || slices.Contains(m.Writable, column) || m.Arrays[column].Type != nil {
		return fmt.Errorf("invalid guarded column %s.%s", table, column)
	}
	prefix := "UPDATE " + catalog.TableSQL(d, table) + " SET " + d.Quote(column) + "="
	my.mutations[name] = my.engine.action(name, m, Action{
		Description: "按主键将可见记录从 " + from + " 变更为 " + to + "，状态不符时拒绝。",
		Type:        required(gql.Boolean), Args: gql.FieldConfigArgument{"id": inputArg(required(gql.ID), "目标记录主键。")},
		Run: func(ctx context.Context, r Runner, g Grant, args map[string]any) (any, error) {
			id := args["id"]
			s := statement{dialect: d}
			update := prefix + s.bind(to)
			s.match(m.key, "=", id)
			s.match(column, "=", from)
			s.restrict(g.Match)
			res, err := r.ExecContext(ctx, update+s.where(), s.args...)
			if err != nil {
				return nil, err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return nil, errors.New("conditional update unavailable")
			}
			if after != nil {
				if err := after(ctx, r, g, id); err != nil {
					return nil, err
				}
			}
			return true, nil
		}})
	return nil
}

// Lookup compiles a primary-key read with a second equality condition.
// projection is trusted SQL over reads, with its placeholders numbered first.
// Each call rechecks field, partition and row grants before executing the query.
func (my *Table) Lookup(reads []string, match string, projection func(catalog.Dialect) string) (func(context.Context, Runner, any, any, ...any) (*sql.Rows, error), error) {
	t, m, d := my.schema, my.schema.model, my.engine.dialect
	if t.args["id"] == nil || m.View != nil || m.types[match] == nil || projection == nil || len(reads) == 0 {
		return nil, errors.New("invalid lookup")
	}
	for _, col := range reads {
		if m.types[col] == nil {
			return nil, fmt.Errorf("invalid lookup column %q", col)
		}
	}
	query := "SELECT " + projection(d) + " FROM " + catalog.TableSQL(d, m.Table)
	reads = append([]string{m.key}, reads...)
	filters := []string{m.key, match}
	return func(ctx context.Context, r Runner, id, value any, args ...any) (*sql.Rows, error) {
		g, err := my.engine.authorize(ctx, m, Access{Action: "get", Reads: slices.Clone(reads), Filters: slices.Clone(filters), Fields: slices.Concat(reads, filters)})
		if err != nil {
			return nil, err
		}
		if err = t.requirePartition(g, nil, m.PartitionKey == m.key || m.PartitionKey == match); err != nil {
			return nil, err
		}
		s := statement{dialect: d, args: args}
		s.match(m.key, "=", id)
		s.match(match, "=", value)
		s.restrict(g.Match)
		return r.QueryContext(ctx, query+s.where(), s.args...)
	}, nil
}

// Column reports the key type family and external storage of an exposed physical column.
func (my *Table) Column(name string) (typ string, external bool) {
	m := my.schema.model
	if m.types[name] == nil || m.Arrays[name].Type != nil {
		return "", false
	}
	kind := m.columns[name].Type
	switch kind {
	case "tinytext", "mediumtext", "longtext":
		typ = "text"
	default:
		typ = unionKeyType(kind)
	}
	return typ, m.TextInputs[name].Load != nil
}
