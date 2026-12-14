// Package gql2sql builds a GraphQL schema over an existing SQL connection pool.
package gql2sql

import (
	"context"
	"crypto/rand"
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
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/gqlerrors"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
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
	PublicName          string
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
	Description string
	Type        gql.Output
	Key         string
	Load        func(context.Context, Runner, []string) (map[string]any, error)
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
	// CMS exposes authorized presentation metadata for selected physical tables.
	CMS map[string]CMSCollection
	// StripTablePrefixes removes the longest matching physical prefix once.
	StripTablePrefixes []string
	// NumericScalars exposes numeric primary keys, exact numeric columns and
	// aggregate values as JSON numbers. Exact numeric columns also accept numeric
	// input. Primary-key lookup arguments continue to use GraphQL ID.
	NumericScalars bool
	// DefaultLimit is the page size advertised by introspection; zero selects 50.
	DefaultLimit int
	Management   *Management
	Actions      map[string]Action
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
	cursorKey [32]byte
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
	results   *lru.Cache[[sha256.Size]byte, string]
	documents map[string]bool
}
type model struct {
	Resource
	discovered bool
	typeName   string
	key        string // Set only for a single-column primary key.
	keys       []string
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

func publicField(name string) bool {
	return identifier.MatchString(name) && name == strcase.ToCamel(name)
}

func New(ctx context.Context, db *sql.DB, dialect catalog.Dialect, c Config) (*Engine, error) {
	if db == nil || dialect == nil || c.Policy == nil {
		return nil, errors.New("database, dialect and policy are required")
	}
	if c.DefaultLimit == 0 {
		c.DefaultLimit = 50
	}
	if c.DefaultLimit < 1 || c.DefaultLimit > 200 {
		return nil, errors.New("default limit must be 1 to 200")
	}
	parsed, _ := lru.New[string, *ast.Document](256)
	results, _ := lru.New[[sha256.Size]byte, string](256)
	e := &Engine{streams: make(chan struct{}, 128), refresh: c.Refresh, db: db, dialect: dialect, policy: c.Policy, report: c.OnError, revision: c.Revision, parsed: parsed, results: results, documents: map[string]bool{}}
	rand.Read(e.cursorKey[:])
	queries, mutations, subscriptions := gql.Fields{}, gql.Fields{}, gql.Fields{}
	models := map[string]*model{}
	tables := map[string]*model{}
	pivots := map[string]*model{}
	auto := c.Resources == nil
	if slices.Contains(c.StripTablePrefixes, "") {
		return nil, errors.New("empty table prefix")
	}
	public := map[string]string{}
	resources, hidden, err := resourcesFor(ctx, db, dialect, c)
	if err != nil {
		return nil, err
	}
	for _, r := range resources {
		if r.PublicName == "" {
			prefix := ""
			for _, v := range c.StripTablePrefixes {
				if len(v) > len(prefix) && strings.HasPrefix(r.Table, v) {
					prefix = v
				}
			}
			r.PublicName = strcase.ToCamel(strings.TrimPrefix(r.Table, prefix))
		}
		if !publicField(r.PublicName) {
			return nil, fmt.Errorf("invalid public name for %s: %q", r.Table, r.PublicName)
		}
		if r.Name == "" {
			r.Name = resourceName(r.Table)
		}
		cols, err := dialect.Columns(ctx, db, r.Table)
		if err != nil {
			return nil, err
		}
		if auto {
			if !discoverable(r.Table, cols, c.Discovery != nil && c.Discovery.CompositeReads) {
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
		m, err := describe(cols, r, auto && c.Discovery != nil && c.Discovery.CompositeReads)
		if err != nil {
			return nil, err
		}
		m.typeName = strcase.ToPascal(r.PublicName)
		if old := public[m.typeName]; old != "" {
			return nil, fmt.Errorf("public name collision %s: %s and %s", r.PublicName, old, r.Table)
		}
		public[m.typeName] = r.Table
		m.discovered = auto
		models[r.Name] = m
		tables[r.Table] = m
	}
	if auto && len(models) == 0 && c.Management == nil {
		return nil, errors.New("no supported resources discovered")
	}
	for _, m := range models {
		if err := m.link(ctx, db, dialect, tables, c.Discovery); err != nil {
			return nil, err
		}
		// A visible foreign key that references an ID has the same GraphQL
		// input type on every dialect, including in composite primary keys.
		for _, rel := range m.links {
			if len(rel.keys) == 1 {
				k := rel.keys[0]
				if k.child == rel.target.key && m.types[k.parent] != nil {
					m.types[k.parent] = gql.ID
				}
			}
		}
	}
	if err := connectMany(ctx, db, dialect, c, tables, pivots, hidden); err != nil {
		return nil, err
	}
	if c.Refresh < 0 || c.Refresh > 0 && c.Refresh < 10*time.Millisecond {
		return nil, errors.New("refresh must be zero or at least 10ms")
	}
	if _, ok := dialect.(catalog.NestedSQL); !ok && len(models) > 0 {
		return nil, errors.New("dialect must support SQL JSON projection")
	}
	compiledTables := map[string]*tableSchema{}
	var comments catalog.Comments
	if reader, ok := dialect.(catalog.CommentReader); ok {
		comments, err = reader.Comments(ctx, db)
		if err != nil {
			return nil, err
		}
	}
	numberOutput := gql.String
	if c.NumericScalars {
		numberOutput = databaseNumber()
	}
	sortType := sortDirections()
	comparisonTypes := map[string]*gql.InputObject{}
	for _, m := range models {
		for _, op := range m.Operations {
			if !slices.Contains([]string{"get", "list", "count", "stats", "create", "update", "delete"}, op) {
				return nil, fmt.Errorf("unknown operation %s.%s", m.Name, op)
			}
		}
		t, err := newTableSchema(m, comments[m.Table], sortType, comparisonTypes, numberOutput, c.DefaultLimit)
		if err != nil {
			return nil, err
		}
		m.object = t.row
		compiledTables[m.Table] = t
	}
	if err := linkTableSchemas(compiledTables); err != nil {
		return nil, err
	}
	addRead := func(name string, t *tableSchema, typ gql.Output, args gql.FieldConfigArgument, description string) {
		root := &gql.Field{Type: typ, Args: args, Description: description, Resolve: func(p gql.ResolveParams) (any, error) {
			return p.Context.Value(batchKey{}).(*readBatch).resolve(t, p)
		}}
		queries[name] = root
		if c.Refresh > 0 {
			live := *root
			live.Description += " 订阅先返回当前快照，之后仅推送变化，每次刷新重新鉴权。"
			subscriptions[name] = &live
		}
	}
	for _, t := range compiledTables {
		m := t.model
		name := m.PublicName
		args := t.args
		collection := m.allows("list") || m.allows("count") || m.allows("stats")
		if !collection && args["id"] != nil {
			args = gql.FieldConfigArgument{"id": inputArg(required(gql.ID), "主键。")}
		}
		if collection || args["id"] != nil {
			addRead(name, t, required(gql.NewList(required(t.row))), args, "查询 "+name+" 的记录或分组。按主键返回零或一行。")
		}
		if mutation := t.mutation(e); mutation != nil {
			mutations[name] = mutation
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
		if !publicField(name) || mutations[name] != nil || models[action.Resource] == nil || action.Run == nil || action.Type == nil {
			return nil, fmt.Errorf("invalid action %q", name)
		}
		mutations[name] = e.action(name, models[action.Resource], action)
	}
	if len(c.CMS) > 0 {
		if queries["cms"] != nil {
			return nil, errors.New("cms query name collision")
		}
		queries["cms"], err = e.cmsField(c.CMS, compiledTables, mutations, c.Actions)
		if err != nil {
			return nil, err
		}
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
	config := gql.SchemaConfig{Coercion: gql.CoercionConfig{Mode: gql.CoercionSpec}, Query: gql.NewObject(gql.ObjectConfig{Name: "Query", Description: "同库表查询、分组及配置读取。", Fields: queries})}
	if len(subscriptions) > 0 {
		config.Subscription = gql.NewObject(gql.ObjectConfig{Name: "Subscription", Description: "按操作订阅最新可见快照。", Fields: subscriptions})
	}
	if len(mutations) > 0 {
		config.Mutation = gql.NewObject(gql.ObjectConfig{Name: "Mutation", Description: "写操作在一个事务中按顺序执行。", Fields: mutations})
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
func describe(cols []catalog.Column, r Resource, composite bool) (*model, error) {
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
			m.keys = append(m.keys, c.Name)
		}
	}
	if len(m.keys) == 1 && !identifier.MatchString(m.keys[0]) {
		return nil, fmt.Errorf("%s: invalid primary key name", r.Name)
	}
	if len(m.keys) == 1 {
		m.key = m.keys[0]
	} else if !composite || len(m.keys) == 0 {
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
		if !publicField(name) || m.columns[name].Name != "" || m.types[l.Key] == nil || l.Load == nil {
			return nil, fmt.Errorf("%s: invalid loader %q", r.Name, name)
		}
	}
	occupied := func(field string) bool {
		return m.columns[field].Name != "" || r.Loaders[field].Load != nil || r.Relations[field] != "" || r.Joins[field].Column != ""
	}
	for name, column := range r.References {
		key := name + "Key"
		typ := scalar(m.columns[column].Type)
		if !publicField(name) || !identifier.MatchString(column) || column == m.Tenant ||
			(typ != gql.Int && typ != gql.String) || occupied(name) || occupied(key) || r.References[key] != "" {
			return nil, fmt.Errorf("%s: invalid reference %q", r.Name, name)
		}
	}
	m.Groups = slices.Clone(r.Groups)
	m.Sums = slices.Clone(r.Sums)
	for _, f := range m.Groups {
		if m.types[f] == nil || m.types[f] == jsonColumn {
			return nil, fmt.Errorf("invalid group %q", f)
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
	case "json", "jsonb":
		return jsonColumn
	case "bool", "boolean":
		return gql.Boolean
	case "char", "character", "bpchar", "varchar", "character varying", "text", "timestamp", "timestamptz", "date", "datetime", "time", "longtext", "mediumtext", "tinytext", "uuid", "bigint", "int8", "numeric", "decimal", "money":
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
	valid := gql.ValidateDocument(&my.schema, variableDefaults(parsed, nil), nil)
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
	pool, canBegin := scope.runner.(interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	})
	if !control && canBegin && op.Operation == ast.OperationTypeMutation {
		tx, err = pool.BeginTx(ctx, nil)
		if err != nil {
			return failure(my.failed(ctx, err).Error())
		}
		defer tx.Rollback()
		scope = execution{runner: tx}
	}
	result := gql.Execute(gql.ExecuteParams{Schema: my.schema, AST: variableDefaults(parsed, variables), OperationName: name, Args: variables, Context: my.readContext(context.WithValue(ctx, executionKey{}, scope))})
	if tx != nil {
		if len(result.Errors) > 0 {
			result.Data = nil
		} else if err := tx.Commit(); err != nil {
			return failure(my.failed(ctx, err).Error())
		}
	}
	return result
}
