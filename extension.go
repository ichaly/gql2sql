package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Extension registers trusted host fields after tables and actions are compiled.
// Use Schema only during construction. A failure aborts the entire build.
type Extension func(*Schema) error

type Schema struct {
	engine                            *Engine
	defaultLimit, maxLimit            int
	tables                            map[string]*tableSchema
	queries, mutations, subscriptions gql.Fields
	actions                           map[string]Action
	unique                            func([]string) (catalog.KeySets, error)
}

// Table is a read-only handle to a compiled table. Column arguments are physical names.
type Table struct {
	engine   *Engine
	schema   *tableSchema
	mutation *gql.Field
}

// PageLimits reports the effective SQL page sizes. A zero default means
// an omitted limit is unbounded in analytics mode.
func (my *Schema) PageLimits() (defaultLimit, maxLimit int) { return my.defaultLimit, my.maxLimit }

// ReadOnly reports whether business mutations are disabled for the entire source.
func (my *Schema) ReadOnly() bool { return my.engine.readOnly }

func (my *Schema) Table(name string) *Table {
	t := my.tables[name]
	if t == nil {
		return nil
	}
	table := &Table{engine: my.engine, schema: t}
	if !my.ReadOnly() {
		table.mutation = my.mutations[t.model.PublicName]
	}
	return table
}

// ActionSignature returns callback arguments (excluding generated query selectors and returnRows) and the compiled output for a mutation
// on this table. Caller access still requires Table.Allowed.
func (my *Schema) ActionSignature(table, name string) (gql.FieldConfigArgument, gql.Output) {
	t, a := my.tables[table], my.actions[name]
	if t == nil || my.ReadOnly() || a.Resource != t.model.Name {
		return nil, nil
	}
	if a.ReadKeys != nil {
		return a.keyArgs(), my.mutations[name].Type
	}
	return maps.Clone(a.Args), my.mutations[name].Type
}

// WriteInput is one proposed row (Creating) or partial update, after binding
// relationships and before applying derived columns and policy presets.
type WriteInput struct {
	Creating bool
	values   map[string]any
}

// Value looks up a physical column or a registered JSON member (column.key).
// Explicit null and removing a member both return (nil, true).
// Do not retain or modify input values.
func (my WriteInput) Value(column string) (any, bool) {
	if source, key, member := strings.Cut(column, "."); member {
		patch, _ := my.values[source].(jsonPatch)
		v, ok := patch[key]
		if _, removed := v.(removeJSONKey); removed {
			return nil, true
		}
		return v, ok
	}
	v, ok := my.values[column]
	return v, ok
}

// InsertDefaults supplies optional scalar values or relation IDs by physical column once per
// insert batch. A supplied value (including null) wins. Filled fields pass
// through the same create policy and validation as client input. The resolver
// must be concurrency-safe and return a read-only map. A nil value rejects omission of that field.
func (my *Schema) InsertDefaults(table, description string, resolve func(context.Context) map[string]any) error {
	t := my.Table(table)
	if t == nil || t.ReadOnly() || t.schema.insertFields == nil || description == "" || resolve == nil || t.schema.model.insertDefaults != nil {
		return fmt.Errorf("invalid or repeated insert defaults on %s", table)
	}
	t.schema.model.insertDefaults = resolve
	t.mutation.Args["insert"].Description += " " + description
	return nil
}

func (my *tableSchema) defaults(ctx context.Context) (map[string]any, error) {
	m := my.model
	if m.insertDefaults == nil {
		return nil, nil
	}
	defaults := maps.Clone(m.insertDefaults(ctx))
	for col, value := range defaults {
		name := my.names[col]
		if link := my.bindings[col]; link != "" {
			name = link
		}
		field := my.insertFields[name]
		if field == nil || col == m.key {
			return nil, fmt.Errorf("invalid insert default column %s", col)
		}
		if _, ok := field.Type.(*gql.InputObject); ok && my.bindings[col] != "" {
			switch value.(type) {
			case nil:
			case string, int, int32, int64:
				defaults[col] = map[string]any{"connect": gql.ID.ParseValue(value)}
			default:
				return nil, fmt.Errorf("invalid insert default for %s", name)
			}
			continue
		}
		scalar, ok := field.Type.(*gql.Scalar)
		if !ok || scalar == jsonColumn {
			return nil, fmt.Errorf("invalid insert default for %s", my.names[col])
		}
		if value != nil {
			defaults[col] = scalar.ParseValue(value)
		}
	}
	return defaults, nil
}

// ValidateInput attaches one pure, concurrency-safe check to standard writes.
// The context carries the authenticated identity of this operation.
// Both the description and errors are public. The check sees supplied values,
// not database defaults or the previous row. Keep persistent constraints in SQL.
func (my *Schema) ValidateInput(table, description string, check func(context.Context, WriteInput) error) error {
	t := my.Table(table)
	if t == nil || t.ReadOnly() || (t.mutation.Args["insert"] == nil && t.mutation.Args["update"] == nil) || description == "" || check == nil || t.schema.model.validateInput != nil {
		return fmt.Errorf("invalid or repeated input validation on %s", table)
	}
	t.schema.model.validateInput = check
	t.mutation.Description += " " + description
	return nil
}

// AfterInsert runs once per successful standard insert batch, after nested
// inserts and before commit. The keys have no guaranteed order. Use only the
// supplied runner for side effects and apply the appropriate tenant and row
// scopes. Later failures or enclosing savepoints can roll these writes back.
// Do not retain or modify keys. Errors are reported privately.
func (my *Schema) AfterInsert(table, description string, run func(context.Context, Runner, []any) error) error {
	t := my.Table(table)
	if t == nil || t.ReadOnly() || t.mutation.Args["insert"] == nil || description == "" || run == nil || t.schema.model.afterInsert != nil {
		return fmt.Errorf("invalid or repeated insert handler on %s", table)
	}
	t.schema.model.afterInsert = run
	t.mutation.Description += " " + description
	return nil
}

// ValidateRows checks the final state of standard inserts and updates once
// per table after all mutation roots succeed. Keys may repeat or have been
// deleted later. Use the supplied runner, enforce scope, and return only
// public errors. ExecuteOn callers must roll back on any error.
func (my *Schema) ValidateRows(table, description string, check func(context.Context, Runner, []any) error) error {
	t := my.Table(table)
	if t == nil || t.ReadOnly() || (t.mutation.Args["insert"] == nil && t.mutation.Args["update"] == nil) || description == "" || check == nil || t.schema.model.validateRows != nil {
		return fmt.Errorf("invalid or repeated row validation on %s", table)
	}
	t.schema.model.validateRows = check
	t.mutation.Description += " " + description
	return nil
}

type rowCheck struct {
	model *model
	ids   []any
}

func (my *model) trackRows(ctx context.Context, ids []any) {
	if my.validateRows == nil || len(ids) == 0 {
		return
	}
	scope := executionFrom(ctx)
	for i, check := range scope.checks {
		if check.model == my {
			scope.checks[i].ids = append(check.ids, ids...)
			return
		}
	}
	scope.checks = append(scope.checks, rowCheck{my, slices.Clip(ids)})
}

// Query installs a read-only resolver on the operation's runner. The resolver
// must authorize its own sources, including any custom SQL it executes.
func (my *Schema) Query(name string, field gql.Field, run func(gql.ResolveParams, Runner) (any, error)) error {
	if !publicField(name) {
		return fmt.Errorf("invalid extension query %q", name)
	}
	return my.query(name, field, run)
}

// ProtocolQuery reserves a single leading underscore for opt-in protocol
// extensions. Business fields continue to use Query and public names.
func (my *Schema) ProtocolQuery(name string, field gql.Field, run func(gql.ResolveParams, Runner) (any, error)) error {
	if !strings.HasPrefix(name, "_") || !publicField(name[1:]) {
		return fmt.Errorf("invalid protocol field %q", name)
	}
	return my.query(name, field, run)
}

func (my *Schema) query(name string, field gql.Field, run func(gql.ResolveParams, Runner) (any, error)) error {
	if my.queries[name] != nil || field.Type == nil || run == nil || field.Resolve != nil {
		return fmt.Errorf("invalid extension query %q", name)
	}
	e := my.engine
	field.Resolve = func(p gql.ResolveParams) (any, error) {
		v, err := run(p, executionFrom(p.Context).runner)
		if err != nil {
			return nil, e.failed(p.Context, err)
		}
		return v, nil
	}
	my.queries[name] = &field
	return nil
}

// Loader registers a batch field during schema construction. The parent key
// remains subject to the same read policy as a resource-defined loader.
func (my *Table) Loader(name string, loader Loader) error {
	t := my.schema
	m := t.model
	if !loader.valid(m, name) || !t.available(name) || t.output[name] != nil || t.computed[name] != nil || t.unions[name].typ != nil {
		return fmt.Errorf("%s: invalid loader %q", m.Name, name)
	}
	if m.Loaders == nil {
		m.Loaders = map[string]Loader{}
	}
	m.Loaders[name] = loader
	t.output[name] = loader.field(name)
	return nil
}

func (my Loader) field(name string) *gql.Field {
	field := &gql.Field{Type: my.Type, Description: my.Description, Args: my.Args}
	if field.Type == nil {
		field.Type = gql.String
	}
	if field.Description == "" {
		field.Description = "通过宿主加载器批量获取。"
	}
	if my.Project != nil {
		field.Resolve = func(p gql.ResolveParams) (any, error) {
			value := p.Source.(map[string]any)[name]
			if value == nil {
				return nil, nil
			}
			return my.Project(value, p.Args)
		}
	}
	return field
}

func (my *Table) Name() string               { return my.schema.model.PublicName }
func (my *Table) TypeName() string           { return my.schema.model.typeName }
func (my *Table) Key() string                { return my.schema.model.key }
func (my *Table) Field(column string) string { return my.schema.names[column] }
func (my *Table) MaxLimit() int              { return my.schema.maxLimit }
func (my *Table) Live() bool                 { return my.engine.refresh > 0 }
func (my *Table) ReadOnly() bool             { return my.mutation == nil }
func (my *Table) Supports(op string) bool {
	m := my.schema.model
	switch op {
	case "create", "update", "delete":
		if my.ReadOnly() {
			return false
		}
	}
	return m.allows(op) && (op != "delete" || m.Delete)
}

// Allowed includes the same fixed-column check as standard writes.
func (my *Table) Allowed(ctx context.Context, a Access) bool {
	_, err := my.engine.authorize(ctx, my.schema.model, a)
	return err == nil
}

type transition struct{ column, from string }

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
	if m.transitions == nil {
		m.transitions = map[string]transition{}
	}
	m.transitions[name] = transition{column, from}
	target := my.Table(table)
	prefix := "UPDATE " + catalog.TableSQL(d, table) + " SET " + d.Quote(column) + "="
	my.mutations[name] = my.engine.action(name, t, Action{
		Description: "按主键将可见记录从 " + from + " 变更为 " + to + "，状态不符时拒绝。",
		Type:        required(gql.Boolean), Args: gql.FieldConfigArgument{"id": inputArg(required(gql.ID), "目标记录主键。")},
		Run: func(ctx context.Context, r Runner, g Grant, args map[string]any) (any, error) {
			id := args["id"]
			visible, lookup, ok := target.itemVisibility(ctx)
			if !ok {
				return nil, errors.New("conditional update unavailable")
			}
			stateList, stateGet, ok := target.itemVisibility(ctx, column)
			if !ok {
				return nil, errors.New("conditional update unavailable")
			}
			s := statement{dialect: d}
			update := prefix + s.bind(to)
			s.match(m.key, "=", id)
			s.match(column, "=", from)
			s.restrictGrants(g, visible, lookup, stateList, stateGet)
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

// LookupKey pairs a primary key with the expected value of the match column.
type LookupKey struct{ ID, Value any }

// Lookup compiles one read for 1..200 non-null key pairs under the get grant.
// Missing and invisible rows are omitted. SQL result order is unspecified.
// projection is trusted SQL over reads, with its placeholders numbered first.
// Each call rechecks field, partition and row grants before executing the query.
func (my *Table) Lookup(reads []string, match string, projection func(catalog.Dialect) string) (func(context.Context, Runner, []LookupKey, ...any) (*sql.Rows, error), error) {
	t, m, d := my.schema, my.schema.model, my.engine.dialect
	if m.key == "" || t.args["id"] == nil || m.View != nil || m.types[match] == nil || projection == nil || len(reads) == 0 {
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
	columns := []string{d.Quote(m.key), d.Quote(match)}
	return func(ctx context.Context, r Runner, keys []LookupKey, args ...any) (*sql.Rows, error) {
		if len(keys) == 0 || len(keys) > 200 {
			return nil, errors.New("invalid lookup size")
		}
		g, err := my.engine.authorize(ctx, m, Access{Action: "get", Reads: slices.Clone(reads), Filters: slices.Clone(filters), Fields: slices.Concat(reads, filters)})
		if err != nil {
			return nil, err
		}
		if err = t.requirePartition(g, nil, m.PartitionKey == m.key || m.PartitionKey == match); err != nil {
			return nil, err
		}
		s := statement{dialect: d, args: args}
		s.args = slices.Grow(args, len(keys)*2)
		for _, key := range keys {
			if key.ID == nil || key.Value == nil {
				return nil, errors.New("null lookup key")
			}
			s.args = append(s.args, key.ID, key.Value)
		}
		s.conditions = append(s.conditions, s.snapshotSet(columns, len(args), len(keys), false))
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

// ExternalMutationType identifies an isolated write across GraphQL introspection.
func ExternalMutationType(name string) string { return "ExternalMutation" + strcase.ToPascal(name) }

// ExternalMutation registers a non-transactional operation. The extension must
// authorize the caller before issuing any external request.
func (my *Schema) ExternalMutation(name, description string, args gql.FieldConfigArgument, fields gql.Fields, run gql.FieldResolveFn) error {
	if !publicField(name) || ManagementField(name) || my.mutations[name] != nil || len(fields) == 0 || run == nil {
		return fmt.Errorf("invalid external mutation %q", name)
	}
	if my.ReadOnly() {
		return nil
	}
	e := my.engine
	if e.external == nil {
		e.external = map[string]bool{}
	}
	e.external[name] = true
	my.mutations[name] = &gql.Field{Description: description, Args: args, Type: gql.NewObject(gql.ObjectConfig{Name: ExternalMutationType(name), Fields: fields}), Resolve: func(p gql.ResolveParams) (any, error) {
		v, err := run(p)
		if err != nil {
			return nil, e.failed(p.Context, err)
		}
		return v, nil
	}}
	return nil
}
