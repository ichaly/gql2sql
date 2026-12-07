// Package gql2sql builds a GraphQL schema over an existing SQL connection pool.
package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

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
type Resource struct {
	Name, Table, Tenant string
	Fields, Writable    []string
	Delete              bool
	Loaders             map[string]Loader
}

// Loader resolves a computed string for every distinct key in one page.
// A missing key produces null. Context contains the caller's identity.
type Loader struct {
	Key  string
	Load func(context.Context, []string) (map[string]string, error)
}
type Access struct {
	Resource, Action string
	Fields           []string
}

// Policy must authorize every named field for the action. The return value
// is the trusted tenant ID for tenant-scoped tables.
type Policy func(context.Context, Access) (string, error)
type Config struct {
	Resources []Resource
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
	db        *sql.DB
	dialect   catalog.Dialect
	policy    Policy
	report    func(context.Context, error)
	revision  func(context.Context, Runner, string, string) (string, error)
	schema    gql.Schema
	plans     *lru.Cache[string, *ast.Document]
	results   *lru.Cache[string, []map[string]any]
	documents map[string]bool
}
type model struct {
	Resource
	key     string
	columns map[string]catalog.Column
	types   map[string]*gql.Scalar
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
	plans, _ := lru.New[string, *ast.Document](256)
	results, _ := lru.New[string, []map[string]any](256)
	e := &Engine{db: db, dialect: dialect, policy: c.Policy, report: c.OnError, revision: c.Revision, plans: plans, results: results, documents: map[string]bool{}}
	queries, mutations := gql.Fields{}, gql.Fields{}
	for _, r := range c.Resources {
		if !identifier.MatchString(r.Name) || !identifier.MatchString(r.Table) || len(r.Fields) == 0 {
			return nil, fmt.Errorf("invalid resource %q", r.Name)
		}
		if queries[r.Name] != nil {
			return nil, fmt.Errorf("duplicate resource %q", r.Name)
		}
		m, err := describe(ctx, db, dialect, r)
		if err != nil {
			return nil, err
		}
		if err := e.register(m, queries, mutations); err != nil {
			return nil, err
		}
	}
	config := gql.SchemaConfig{Query: gql.NewObject(gql.ObjectConfig{Name: "Query", Fields: queries})}
	if len(mutations) > 0 {
		config.Mutation = gql.NewObject(gql.ObjectConfig{Name: "Mutation", Fields: mutations})
	}
	var err error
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
func describe(ctx context.Context, db *sql.DB, d catalog.Dialect, r Resource) (*model, error) {
	cols, err := d.Columns(ctx, db, r.Table)
	if err != nil {
		return nil, err
	}
	r.Fields = slices.Clone(r.Fields)
	r.Writable = slices.Clone(r.Writable)
	loaders := map[string]Loader{}
	for k, v := range r.Loaders {
		loaders[k] = v
	}
	r.Loaders = loaders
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
	for name, l := range loaders {
		if !identifier.MatchString(name) || m.columns[name].Name != "" || m.types[l.Key] == nil || l.Load == nil {
			return nil, fmt.Errorf("%s: invalid loader %q", r.Name, name)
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
	case "char", "character", "bpchar", "varchar", "character varying", "text", "longtext", "mediumtext", "tinytext", "uuid", "bigint", "int8", "numeric", "decimal":
		return gql.String
	}
	return nil
}
func (my *Engine) prepare(doc string) (*ast.Document, []gqlerrors.FormattedError) {
	if len(doc) > 32768 {
		return nil, []gqlerrors.FormattedError{{Message: "document too large"}}
	}
	if cached, ok := my.plans.Get(doc); ok {
		return cached, nil
	}
	parsed, err := parser.Parse(parser.ParseParams{Source: doc})
	if err != nil {
		return nil, gqlerrors.FormatErrors(err)
	}
	valid := gql.ValidateDocument(&my.schema, parsed, nil)
	if !valid.IsValid {
		return nil, valid.Errors
	}
	my.plans.Add(doc, parsed)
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
	if len(my.documents) > 0 && !my.documents[doc] {
		return &gql.Result{Errors: []gqlerrors.FormattedError{{Message: "unregistered document"}}}
	}
	parsed, errs := my.prepare(doc)
	if len(errs) > 0 {
		return &gql.Result{Errors: errs}
	}
	return gql.Execute(gql.ExecuteParams{Schema: my.schema, AST: parsed, OperationName: name, Args: variables, Context: context.WithValue(ctx, executionKey{}, scope)})
}
