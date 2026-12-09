// Package gql2sql builds a GraphQL schema over an existing SQL connection pool.
package gql2sql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/gqlerrors"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
	lru "github.com/hashicorp/golang-lru/v2"
)

// Runner is implemented by database/sql pools and transactions, and by
// GORM's standard ConnPool. The caller owns its lifetime and transaction.
type Runner interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}
type Join struct {
	Column string `json:"column"`
	Table  string `json:"table"`
}

type Resource struct {
	// Joins declares local many-to-one relations without a physical foreign key.
	Joins               map[string]Join
	Name, Table, Tenant string
	Fields, Writable    []string
	Groups, Sums        []string
	Operations          []string
	Delete              bool
	Loaders             map[string]Loader
	// Relations maps a public field to the local column of a single-column foreign key.
	Relations map[string]string
	// References exposes <name>Key: ID for explicitly authorized remote associations.
	References map[string]string
}

// Loader resolves a typed field for every distinct key in one page.
// A missing key produces null. Context contains the caller's identity.
type Loader struct {
	Type gql.Output
	Key  string
	Load func(context.Context, Runner, []string) (map[string]any, error)
}
type Access struct {
	Resource, Action          string
	Filters, Inputs, Measures []string
	Fields                    []string // Union retained for policies that check all uses alike.
	Reads                     []string // Projected fields and required loader/reference fields.
	Custom                    bool     // A registered business mutation.
}

// Grant contains trusted server-side row predicates. Match applies to reads,
// counts and writes, and supplies immutable values on create.
type Grant struct {
	Tenant string
	Match  map[string]any
	// Partition separates materialized results when external session settings
	// affect visibility beyond Tenant and Match.
	Partition string
}
type Policy func(context.Context, Access) (Grant, error)
type Config struct {
	Management *Management
	Actions    map[string]Action
	// Refresh enables latest-state subscriptions when positive.
	Refresh   time.Duration
	Resources []Resource
	Discovery *Discovery
	Many      []Many
	Policy    Policy
	// Optional error sink for database and integration errors, never sent to clients.
	OnError func(context.Context, error)
	// Revision must change for every committed change visible to reads of the
	// resource, including external writes. Nil disables the SQL result cache.
	Revision func(context.Context, Runner, string, string) (string, error)
	// When nonempty, only these exact GraphQL documents may execute.
	Documents []string
}
type Engine struct {
	resources []PublicResource
	managed   bool
	streams   chan struct{}
	refresh   time.Duration
	db        *sql.DB
	dialect   catalog.Dialect
	policy    Policy
	report    func(context.Context, error)
	revision  func(context.Context, Runner, string, string) (string, error)
	schema    gql.Schema
	parsed    *lru.Cache[string, *ast.Document]
	results   *lru.Cache[[sha256.Size]byte, []map[string]any]
	documents map[string]bool
}
type model struct {
	Resource
	discovered bool
	key        string
	columns    map[string]catalog.Column
	types      map[string]*gql.Scalar
	object     *gql.Object
	links      map[string]link
	many       map[string]collection
	foreign    []catalog.Relation
}
type execution struct {
	runner Runner
	pooled bool
}
type executionKey struct{}

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func New(ctx context.Context, db *sql.DB, dialect catalog.Dialect, c Config) (*Engine, error) {
	if db == nil || dialect == nil || c.Policy == nil {
		return nil, errors.New("database, dialect and policy are required")
	}
	parsed, _ := lru.New[string, *ast.Document](256)
	results, _ := lru.New[[sha256.Size]byte, []map[string]any](256)
	e := &Engine{streams: make(chan struct{}, 128), refresh: c.Refresh, db: db, dialect: dialect, policy: c.Policy, report: c.OnError, revision: c.Revision, parsed: parsed, results: results, documents: map[string]bool{}}
	queries, mutations, subscriptions := gql.Fields{}, gql.Fields{}, gql.Fields{}
	models := map[string]*model{}
	tables := map[string]*model{}
	pivots := map[string]*model{}
	auto := c.Resources == nil
	resources, hidden, err := resourcesFor(ctx, db, dialect, c)
	if err != nil {
		return nil, err
	}
	for _, r := range resources {
		cols, err := dialect.Columns(ctx, db, r.Table)
		if err != nil {
			return nil, err
		}
		if auto {
			if !discoverable(r.Table, cols) {
				if identifier.MatchString(r.Table) {
					pivots[r.Table] = pivotModel(r, cols)
				}
				continue
			}
			if err := infer(&r, cols, hidden[r.Table]); err != nil {
				return nil, err
			}
		}
		if !identifier.MatchString(r.Name) || !identifier.MatchString(r.Table) {
			return nil, fmt.Errorf("invalid resource %q", r.Name)
		}
		if models[r.Name] != nil || tables[r.Table] != nil {
			return nil, fmt.Errorf("duplicate resource %q", r.Name)
		}
		if len(r.Fields) == 0 {
			return nil, fmt.Errorf("%s: no public fields", r.Table)
		}
		m, err := describe(cols, r)
		if err != nil {
			return nil, err
		}
		m.discovered = auto
		models[r.Name] = m
		tables[r.Table] = m
	}
	if auto && len(models) == 0 && c.Management == nil {
		return nil, errors.New("no supported resources discovered")
	}
	for _, m := range models {
		if err := m.link(ctx, db, dialect, tables); err != nil {
			return nil, err
		}
		m.object = gql.NewObject(gql.ObjectConfig{Name: m.Name, Fields: gql.FieldsThunk(func() gql.Fields { return m.output() })})
	}
	if err := connectMany(ctx, db, dialect, c, tables, pivots, hidden); err != nil {
		return nil, err
	}
	for _, m := range models {
		e.register(m, queries, mutations)
		if m.Operations != nil {
			for _, op := range m.Operations {
				if queries[op+m.Name] == nil && mutations[op+m.Name] == nil {
					return nil, fmt.Errorf("unavailable operation %s.%s", m.Name, op)
				}
			}
			for _, op := range []string{"get", "list", "count", "stats", "create", "update", "delete"} {
				if !slices.Contains(m.Operations, op) {
					delete(queries, op+m.Name)
					delete(mutations, op+m.Name)
				}
			}
		}
	}
	if c.Refresh < 0 || c.Refresh > 0 && c.Refresh < 10*time.Millisecond {
		return nil, errors.New("refresh must be zero or at least 10ms")
	}
	if c.Refresh > 0 {
		for name := range models {
			if queries["list"+name] == nil {
				continue
			}
			field := *queries["list"+name]
			field.Description = "Latest snapshot, refreshed at the configured interval. Intermediate states may be coalesced."
			subscriptions["watch"+name] = &field
		}
	}
	for _, m := range models {
		for field, rel := range m.many {
			if rel.set == "" {
				continue
			}
			if mutations[rel.set] != nil {
				return nil, fmt.Errorf("duplicate mutation %s", rel.set)
			}
			mutations[rel.set] = e.setField(m, field, rel)
		}
	}
	for name, action := range c.Actions {
		if !identifier.MatchString(name) || mutations[name] != nil || models[action.Resource] == nil || action.Run == nil || action.Type == nil {
			return nil, fmt.Errorf("invalid action %q", name)
		}
		mutations[name] = e.action(name, models[action.Resource], action)
	}
	if c.Management != nil {
		for _, pair := range []struct{ roots, extra gql.Fields }{{queries, c.Management.Queries}, {mutations, c.Management.Mutations}} {
			for name, field := range pair.extra {
				if !ManagementField(name) || pair.roots[name] != nil {
					return nil, fmt.Errorf("management field collision: %s", name)
				}
				pair.roots[name] = field
			}
		}
		e.managed = true
	}
	if e.managed {
		for _, m := range tables {
			e.resources = append(e.resources, PublicResource{m.Table, m.Name, m.Tenant, slices.Clone(m.Fields), slices.Sorted(maps.Keys(m.object.Fields()))})
		}
		slices.SortFunc(e.resources, func(a, b PublicResource) int { return strings.Compare(a.Table, b.Table) })
	}
	config := gql.SchemaConfig{Query: gql.NewObject(gql.ObjectConfig{Name: "Query", Fields: queries})}
	if len(subscriptions) > 0 {
		config.Subscription = gql.NewObject(gql.ObjectConfig{Name: "Subscription", Fields: subscriptions})
	}
	if len(mutations) > 0 {
		config.Mutation = gql.NewObject(gql.ObjectConfig{Name: "Mutation", Fields: mutations})
	}
	e.schema, err = gql.NewSchema(config)
	if err != nil {
		return nil, err
	}
	for _, doc := range c.Documents {
		if _, errs := e.prepare(doc); len(errs) > 0 {
			return nil, fmt.Errorf("invalid registered document: %s", errs[0].Message)
		}
		e.documents[doc] = true
	}
	return e, nil
}
func describe(cols []catalog.Column, r Resource) (*model, error) {
	r.Joins = maps.Clone(r.Joins)
	r.Fields = slices.Clone(r.Fields)
	r.Writable = slices.Clone(r.Writable)
	r.Loaders = maps.Clone(r.Loaders)
	r.Relations = maps.Clone(r.Relations)
	r.References = maps.Clone(r.References)
	m := &model{Resource: r, columns: map[string]catalog.Column{}, types: map[string]*gql.Scalar{}}
	for _, c := range cols {
		m.columns[c.Name] = c
		if c.Primary {
			if m.key != "" {
				return nil, fmt.Errorf("%s: composite key unsupported", r.Name)
			}
			m.key = c.Name
		}
	}
	if !identifier.MatchString(m.key) {
		return nil, fmt.Errorf("%s: one named primary key required", r.Name)
	}
	if r.Tenant != "" && (!identifier.MatchString(r.Tenant) || m.columns[r.Tenant].Name == "") {
		return nil, fmt.Errorf("%s: invalid tenant column", r.Name)
	}
	for _, f := range r.Fields {
		c, ok := m.columns[f]
		if !identifier.MatchString(f) || !ok || m.types[f] != nil || f == r.Tenant {
			return nil, fmt.Errorf("%s: invalid field %q", r.Name, f)
		}
		typ := scalar(c.Type)
		if f == m.key {
			typ = gql.ID
		}
		if typ == nil {
			return nil, fmt.Errorf("%s.%s: unsupported type %s", r.Name, f, c.Type)
		}
		m.types[f] = typ
	}
	for _, f := range r.Writable {
		if m.types[f] == nil || f == m.key || m.columns[f].Generated {
			return nil, fmt.Errorf("%s: invalid writable field %q", r.Name, f)
		}
	}
	for name, l := range r.Loaders {
		if !identifier.MatchString(name) || m.columns[name].Name != "" || m.types[l.Key] == nil || l.Load == nil {
			return nil, fmt.Errorf("%s: invalid loader %q", r.Name, name)
		}
	}
	occupied := func(field string) bool {
		return m.columns[field].Name != "" || r.Loaders[field].Load != nil || r.Relations[field] != "" || r.Joins[field].Column != ""
	}
	for name, column := range r.References {
		key := name + "Key"
		typ := scalar(m.columns[column].Type)
		if !identifier.MatchString(name) || !identifier.MatchString(column) || column == m.Tenant ||
			(typ != gql.Int && typ != gql.String) || occupied(name) || occupied(key) || r.References[key] != "" {
			return nil, fmt.Errorf("%s: invalid reference %q", r.Name, name)
		}
	}
	m.Groups = slices.Clone(r.Groups)
	m.Sums = slices.Clone(r.Sums)
	for _, f := range m.Groups {
		if m.types[f] == nil {
			return nil, fmt.Errorf("unknown group %q", f)
		}
	}
	for _, f := range m.Sums {
		if m.types[f] == nil || !numeric(m.columns[f]) {
			return nil, fmt.Errorf("invalid measure %q", f)
		}
	}
	return m, nil
}
func scalar(name string) *gql.Scalar {
	name, _, _ = strings.Cut(name, "(")
	switch strings.TrimSpace(name) {
	case "integer", "int", "int4", "int2", "smallint", "tinyint", "mediumint":
		return gql.Int
	case "real", "float", "float4", "float8", "double", "double precision":
		return gql.Float
	case "bool", "boolean":
		return gql.Boolean
	case "char", "character", "bpchar", "varchar", "character varying", "text", "timestamp", "timestamptz", "date", "datetime", "time", "longtext", "mediumtext", "tinytext", "uuid", "bigint", "int8", "numeric", "decimal":
		return gql.String
	}
	return nil
}
func (my *Engine) prepare(doc string) (*ast.Document, []gqlerrors.FormattedError) {
	if len(doc) > 32768 {
		return nil, []gqlerrors.FormattedError{{Message: "document too large"}}
	}
	if cached, ok := my.parsed.Get(doc); ok {
		return cached, nil
	}
	if err := checkTokens(doc); err != nil {
		return nil, gqlerrors.FormatErrors(err)
	}
	parsed, err := parser.Parse(parser.ParseParams{Source: doc})
	if err != nil {
		return nil, gqlerrors.FormatErrors(err)
	}
	if err := budget(parsed); err != nil {
		return nil, gqlerrors.FormatErrors(err)
	}
	valid := gql.ValidateDocument(&my.schema, parsed, nil)
	if !valid.IsValid {
		return nil, valid.Errors
	}
	my.parsed.Add(doc, parsed)
	return parsed, nil
}
func (my *Engine) Execute(ctx context.Context, doc, name string, variables map[string]any) *gql.Result {
	return my.run(ctx, execution{my.db, true}, doc, name, variables)
}

// ExecuteOn never caches results, so reads can observe uncommitted writes.
func (my *Engine) ExecuteOn(ctx context.Context, tx Runner, doc, name string, variables map[string]any) *gql.Result {
	if tx == nil {
		return &gql.Result{Errors: []gqlerrors.FormattedError{{Message: "transaction required"}}}
	}
	return my.run(ctx, execution{tx, false}, doc, name, variables)
}
func (my *Engine) run(ctx context.Context, scope execution, doc, name string, variables map[string]any) *gql.Result {
	if !my.managed && len(my.documents) > 0 && !my.documents[doc] {
		return &gql.Result{Errors: []gqlerrors.FormattedError{{Message: "unregistered document"}}}
	}
	parsed, errs := my.prepare(doc)
	if len(errs) > 0 {
		return &gql.Result{Errors: errs}
	}
	op, err := operation(parsed, name)
	if err != nil || op.Operation == ast.OperationTypeSubscription {
		return failure("expected a query or mutation")
	}
	control := false
	if my.managed && (op.Operation == ast.OperationTypeMutation || len(my.documents) > 0) {
		n, other := rootKinds(parsed, op)
		control = n > 0 && other == 0
		if n > 0 && op.Operation == ast.OperationTypeMutation && (other != 0 || n != 1 || !scope.pooled) {
			return failure("configuration mutation must execute alone")
		}
		if !control && len(my.documents) > 0 && !my.documents[doc] {
			return failure("unregistered document")
		}
	}
	var tx *sql.Tx
	if !control && scope.pooled && op.Operation == ast.OperationTypeMutation {
		tx, err = my.db.BeginTx(ctx, nil)
		if err != nil {
			return failure(my.failed(ctx, err).Error())
		}
		defer tx.Rollback()
		scope = execution{runner: tx}
	}
	result := gql.Execute(gql.ExecuteParams{Schema: my.schema, AST: parsed, OperationName: name, Args: variables, Context: context.WithValue(ctx, executionKey{}, scope)})
	if tx != nil {
		if len(result.Errors) > 0 {
			result.Data = nil
		} else if err := tx.Commit(); err != nil {
			return failure(my.failed(ctx, err).Error())
		}
	}
	return result
}
