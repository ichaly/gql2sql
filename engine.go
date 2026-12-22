// Package gql2sql builds a GraphQL schema over an existing SQL connection pool.
package gql2sql

import (
	"cmp"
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
	"gitee.com/ichaly/gql2sql/internal/approval"
	"gitee.com/ichaly/gql2sql/internal/gqlname"
	"gitee.com/ichaly/gql2sql/internal/querylimit"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/gqlerrors"
	"github.com/gql-go/graphql/language/ast"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/tink-crypto/tink-go/v2/daead/subtle"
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

// Derived computes read-only outputs together whenever its source column changes.
// Resource.Derived is keyed by the physical source name. Compute must return
// exactly the declared output columns, including explicit nil values.
type Derived struct {
	Columns []string
	Compute func(any) (map[string]any, error)
}

func (my *Resource) derivedSource(name string) string {
	for source, d := range my.Derived {
		if slices.Contains(d.Columns, name) {
			return source
		}
	}
	return ""
}

// TextInput resolves a client reference to text inside the authorized write transaction.
type TextInput struct {
	// Type replaces String in mutations with a string-valued enum or
	// input object. Resolve receives objects as JSON and is optional for
	// enums. Reads and equality filters stay textual.
	Type gql.Input
	// For external text, Resolve stages the payload and returns its logical
	// value. Key maps that value to the stored reference after derivation
	// and in equality filters. Load must resolve every authorized key.
	Key         func(string) string
	Load        func(context.Context, Runner, []string) (map[string]any, error)
	Description string
	Resolve     func(context.Context, Runner, string) (string, error)
}

// View declares a read-only SQL view. Key, if set, must be unique and non-null
// in the view definition. SQL catalogs generally cannot infer this invariant.
type View struct{ Key string }

// Search enables indexed full-text or type-aware matching on physical columns.
type Search struct {
	CrossField bool // Literal substrings for text, exact matches for IDs and numbers. No index configuration or ranking.
	Columns    []string
	Config     string
}

type Resource struct {
	// CacheTTL opts ordinary unscoped reads into bounded staleness without a Revision source.
	// With a Revision it limits retention (default one hour).
	CacheTTL time.Duration
	// Acyclic lists writable self-reference columns checked independently at commit.
	Acyclic []string
	// SortField opts into manual ordering by a writable integer column.
	SortField string
	// PartitionKey requires bounded read predicates on this exposed physical column.
	PartitionKey string
	Polygon      string // Physical WGS84 polygon column used by topology predicates.
	Point        string // Physical WGS84 point column exposed only through spatial filters.
	Functions    map[string]TableFunction
	Computed     map[string]Computed
	Search       Search
	Polymorphic  map[string]Polymorphic
	View         *View
	Arrays       map[string]Array
	JSONKeys     map[string]map[string]JSONKey
	JSONRows     map[string]JSONRows
	TextInputs   map[string]TextInput
	Derived      map[string]Derived
	// Joins declares local many-to-one relations without a physical foreign key.
	Joins               map[string]Join
	Name, Table, Tenant string
	PublicName          string
	Fields, Writable    []string
	// Conditional columns and computed fields are nullable in the output and accept a per-row where predicate.
	Conditional []string
	// Presets are immutable columns supplied by Grant.Match on every insert.
	Presets      []string
	Groups, Sums []string
	// Operations limits standard operations. With nil only discovered tables allow delete.
	Operations []string
	Loaders    map[string]Loader
	// Relations maps a public field to the local column of a single-column foreign key.
	Relations map[string]string
	// References exposes <name>Key: ID for explicitly authorized remote associations.
	References map[string]string
}

// Loader resolves a typed field for every distinct key in one page.
// Key may be a private physical column. Both the loader and the key are
// authorized on every read. Load receives stored keys before external text
// is decoded. A missing key produces null.
type Loader struct {
	// Project applies field arguments per alias to a shared, read-only loaded value.
	Args        gql.FieldConfigArgument
	Project     func(value any, args map[string]any) (any, error)
	Description string
	Type        gql.Output
	Key         string
	Load        func(context.Context, Runner, []string) (map[string]any, error)
}

func (my Loader) valid(m *model, name string) bool {
	return publicField(name) && m.columns[name].Name == "" && my.Load != nil && (len(my.Args) == 0 || my.Project != nil) &&
		(m.exposed[my.Key].scalar != nil || identifier.MatchString(my.Key) && m.columns[my.Key].Name != "" && my.Key != m.Tenant)
}

type Access struct {
	conditional  bool
	publicFields map[string]rowField
	jsonPaths    map[string][]string
	wholeJSON    []string
	// PublicName is the exposed GraphQL root name. Resource remains the stable policy identifier.
	PublicName string
	// Related requests only the row scope of a referenced table.
	Related bool
	// Unrestricted requests an implicit temporal partition exemption. Only Grant can authorize it.
	Unrestricted              bool
	Resource, Action          string
	Function                  string // Public name of the registered table function, if any.
	Filters, Inputs, Measures []string
	Reads                     []string // Projected fields and required loader/reference fields.
	Custom                    bool     // A registered business operation.
}

// Grant contains trusted server-side row predicates. Match applies to reads,
// counts and writes, and supplies immutable values on create.
type Grant struct {
	// Inherit applies parent list scopes to standard reads, updates, deletes and CompareAndSwap.
	// Updates cannot change links used by inherited conditions.
	Inherit bool `json:",omitempty"`
	// AllowUnboundedRead exempts reads from partition bounds only, never tenant or Match.
	AllowUnboundedRead bool `json:",omitempty"`
	Tenant             string
	Match              map[string]any
	// MatchAny adds OR branches to Match and tenant constraints for standard
	// reads, updates, deletes and CompareAndSwap. Updates cannot change any branch column. Each
	// map is a conjunction. Nil adds no constraint, an empty slice denies all rows.
	MatchAny []map[string]any `json:",omitzero"`
	// Partition separates materialized results when external session settings
	// affect visibility beyond Tenant and Match.
	Partition string
}
type Policy func(context.Context, Access) (Grant, error)

// Authenticate resolves the current identity once per operation or subscription
// snapshot. A nil context without an error indicates an expired session.
type Authenticate func(context.Context, Runner) (context.Context, error)

// MutationScope runs once after authentication in a business mutation's
// transaction. Optional cleanup runs before commit, including on resolver
// failure. With ExecuteOn, the caller must roll back on any error.
type MutationScope func(context.Context, Runner) (cleanup func() error, err error)

type Config struct {
	// Writes optionally binds guarded table writes and their transaction lifecycle.
	Writes WritePlugin `json:"-" yaml:"-"`
	// ReadOnly omits all business mutations. Independently authorized management operations remain available.
	ReadOnly bool
	// CursorKey is a dedicated 64-byte random secret shared only by replicas of
	// the same deployment. Nil creates an ephemeral per-engine key.
	CursorKey    []byte `json:"-" yaml:"-"`
	Authenticate Authenticate
	// MutationScope enters the authenticated write and cleans up before commit.
	MutationScope MutationScope
	// Queries exposes host reads under the same policy as named mutations.
	Queries    map[string]Action
	Extensions []Extension

	// StripTablePrefixes removes the longest matching physical prefix once.
	StripTablePrefixes []string
	// NumericScalars exposes numeric primary keys, exact numeric columns and
	// aggregate values as JSON numbers. Exact numeric columns also accept numeric
	// input. Primary-key lookup arguments continue to use GraphQL ID.
	NumericScalars bool
	// Analytics removes the implicit page size and infers visible temporal partitions.
	// Use only on dedicated reporting instances. Mutually exclusive with DefaultLimit and MaxLimit.
	Analytics bool
	// DefaultLimit is the page size advertised by introspection; zero selects min(50, MaxLimit) outside analytics.
	DefaultLimit int
	// MaxLimit caps each requested page of rows or groups in SQL. Zero selects 200.
	MaxLimit   int
	Management *Management
	Actions    map[string]Action
	// Refresh enables latest-state subscriptions when positive.
	Refresh   time.Duration
	Resources []Resource
	Discovery *Discovery
	// Catalog supplies a versioned snapshot of physical metadata. Nil uses live discovery.
	Catalog *catalog.Snapshot
	Many    []Many
	Policy  Policy
	// Optional error sink for database and integration errors, never sent to clients.
	OnError func(context.Context, error)
	// Revision covers all dependencies including external writes. An empty
	// version or error bypasses caching, even when CacheTTL is set.
	Revision Revision
	// Cache supplies the host-owned result store. Nil uses bounded process-local memory.
	Cache Cache
	// CacheNamespace must identify the environment, database, schema and policy generation of a shared store.
	CacheNamespace string
	// CacheBytes bounds local result payloads. Zero selects 32 MiB.
	CacheBytes int
	// CacheTables limits cacheable roots by physical table. Dependencies still contribute versions.
	// Nil allows all eligible roots.
	CacheTables []string
	// When nonempty, only these exact GraphQL documents may execute.
	// Named operations must be unique across documents within this instance.
	// Pass an empty document and the operation name to run a registered operation.
	Documents []string
	// MaxRegisteredDefinitions bounds the sum of operations and fragments
	// in each immutable document set. Zero leaves the set size unrestricted.
	MaxRegisteredDefinitions int
}
type Engine struct {
	lifetime                 context.Context
	retire                   context.CancelFunc
	authenticate             Authenticate
	writes                   WritePlugin
	mutationScope            MutationScope
	cursors                  *subtle.AESSIV
	resources                []PublicResource
	managed                  bool
	rules                    MutationRules
	readOnly                 bool
	streams                  chan struct{}
	polls                    *pollQueue
	refresh                  time.Duration
	db                       *sql.DB
	dialect                  catalog.Dialect
	policy                   Policy
	report                   func(context.Context, error)
	revision                 Revision
	schema                   gql.Schema
	persisted                *lru.Cache[[sha256.Size]byte, string]
	parsed                   *lru.TwoQueueCache[uint64, *preparedDocument]
	rejected                 *lru.Cache[[sha256.Size]byte, fieldIssue]
	results                  *resultCache
	maxRegisteredDefinitions int
	documents                map[string]bool
	named                    map[string]string
}

// rowField is the compiled public column shared by validation, policies and SQL.
// Physical columns, including private keys, stay in the database catalog.
type rowField struct {
	name                                          string
	scalar                                        *gql.Scalar
	ops                                           []comparison
	writable, groupable, summable, sortable, list bool
}

type model struct {
	transitions map[string]transition
	write       WriteHooks
	guard       *WriteGuard
	Resource
	analytics, implicitPartition bool
	polygon                      catalog.PolygonPredicate
	points                       *catalog.PointFilters
	fullText                     *catalog.TextSearch
	jsonPaths, jsonRowInputs     map[string][]string
	discovered, directRead       bool
	typeName                     string
	key                          string // Set only for a single-column primary key.
	keys                         []string
	conflictKeys                 []catalog.UniqueKey
	columns                      map[string]catalog.Column
	exposed                      map[string]rowField
	links                        map[string]link
	parents                      []parentLinks
	many                         map[string]collection
	foreign                      []catalog.Relation
}
type execution struct {
	runner            Runner
	pooled            bool
	mutation, columns bool
	position          *streamPosition
	batch             *readBatch
	checks            []rowCheck
	lifecycle         CommitHooks
	notifications     callbacks
}
type executionKey struct{}

func executionFrom(ctx context.Context) *execution {
	scope, _ := ctx.Value(executionKey{}).(*execution)
	return scope
}

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func publicField(name string) bool {
	return identifier.MatchString(name) && name == strcase.ToCamel(name)
}

func New(ctx context.Context, db *sql.DB, dialect catalog.Dialect, c Config) (*Engine, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case db == nil || dialect == nil || c.Policy == nil:
		return nil, errors.New("database, dialect and policy are required")
	case c.Cache != nil && strings.TrimSpace(c.CacheNamespace) == "":
		return nil, errors.New("external cache requires a cache namespace")
	case c.CacheBytes < 0 || c.Cache != nil && c.CacheBytes != 0:
		return nil, errors.New("cache bytes apply only to the local cache and must be nonnegative")
	case c.Refresh < 0 || c.Refresh > 0 && c.Refresh < 10*time.Millisecond:
		return nil, errors.New("refresh must be zero or at least 10ms")
	case c.MaxRegisteredDefinitions < 0:
		return nil, errors.New("maximum registered definitions cannot be negative")
	case c.Analytics && (c.DefaultLimit != 0 || c.MaxLimit != 0):
		return nil, errors.New("analytics cannot set page limits")
	}
	c.MaxLimit = cmp.Or(c.MaxLimit, 200)
	if c.MaxLimit < 1 || c.MaxLimit > 200 {
		return nil, errors.New("maximum limit must be 1 to 200")
	}
	if !c.Analytics && c.DefaultLimit == 0 {
		c.DefaultLimit = min(50, c.MaxLimit)
	}
	if c.DefaultLimit < 0 || c.DefaultLimit > c.MaxLimit {
		return nil, errors.New("default limit must be positive and within maximum limit")
	}
	parsed, _ := lru.New2Q[uint64, *preparedDocument](256)

	e := &Engine{rules: make(MutationRules), maxRegisteredDefinitions: c.MaxRegisteredDefinitions, readOnly: c.ReadOnly, authenticate: c.Authenticate, mutationScope: c.MutationScope, writes: c.Writes, streams: make(chan struct{}, 128), refresh: c.Refresh, db: db, dialect: dialect, policy: c.Policy, report: c.OnError, revision: c.Revision, parsed: parsed}
	e.rejected, _ = lru.New[[sha256.Size]byte, fieldIssue](64)
	key := slices.Clone(c.CursorKey)
	if key == nil {
		key = make([]byte, subtle.AESSIVKeySize)
		rand.Read(key)
	}
	cursors, err := subtle.NewAESSIV(key)
	if err != nil {
		return nil, errors.New("cursor key must contain 64 bytes")
	}
	e.cursors = cursors
	metadata, err := c.Catalog.Reader(db, dialect)
	if err != nil {
		return nil, err
	}
	models, unique, err := e.buildModels(ctx, metadata, c)
	if err != nil {
		return nil, err
	}
	if _, ok := dialect.(catalog.NestedSQL); !ok && len(models) > 0 {
		return nil, errors.New("dialect must support SQL JSON projection")
	}
	queries, mutations, subscriptions := gql.Fields{}, gql.Fields{}, gql.Fields{}
	schema := &Schema{engine: e, defaultLimit: c.DefaultLimit, maxLimit: c.MaxLimit, queries: queries, mutations: mutations, subscriptions: subscriptions, actions: c.Actions}
	if err := schema.buildTables(ctx, metadata, models, unique, c.NumericScalars); err != nil {
		return nil, err
	}
	if err := schema.registerActions(c, models); err != nil {
		return nil, err
	}
	if err := schema.extend(ctx, metadata, c); err != nil {
		return nil, err
	}
	config := gql.SchemaConfig{
		Directives: append(slices.Clip(gql.SpecifiedDirectives), columnsDirective),
		Coercion:   gql.CoercionConfig{Mode: gql.CoercionSpec},
		Query:      gql.NewObject(gql.ObjectConfig{Name: "Query", Description: "同库表查询、分组及配置读取。", Fields: queries}),
	}
	if len(subscriptions) > 0 {
		config.Subscription = gql.NewObject(gql.ObjectConfig{Name: "Subscription", Description: "按操作订阅最新可见快照。", Fields: subscriptions})
	}
	if len(mutations) > 0 {
		config.Mutation = gql.NewObject(gql.ObjectConfig{Name: "Mutation", Description: "同库写入在一个事务中按顺序执行。外部写入必须单独执行。", Fields: mutations})
	}
	e.schema, err = gql.NewSchema(config)
	if err != nil {
		return nil, err
	}
	// The GraphQL library checks identifier syntax only. Validate reachable
	// enums once, including those supplied by host extensions and actions.
	for _, typ := range e.schema.TypeMap() {
		if enum, ok := typ.(*gql.Enum); ok {
			for _, value := range enum.Values() {
				if gqlname.ReservedEnum(value.Name) {
					return nil, fmt.Errorf("reserved GraphQL enum value %s.%s", enum.Name(), value.Name)
				}
			}
		}
	}
	if root := e.schema.SubscriptionType(); root != nil {
		for _, field := range root.Fields() {
			field.Subscribe = inspectSource
		}
	}
	e.lifetime, e.retire = context.WithCancel(context.Background())
	if e.refresh > 0 {
		e.polls = &pollQueue{epoch: time.Now()}
	}
	return e.bindDocuments(c.Documents)
}

const retiredMessage = "engine configuration changed; reconnect"

// Retire rejects new operations and stops business subscriptions on this
// generation, including WithDocuments views. Existing management subscriptions
// observe the live workspace independently. In-flight writes finish normally.
func (my *Engine) Retire() { my.retire() }

// WithDocuments builds an immutable allowlist on the same schema and policy.
// The host selects the instance. A restricted parent permits only subsets.
// Registration and APQ state are private to the returned instance.
func (my Engine) WithDocuments(docs []string) (*Engine, error) {
	if len(docs) == 0 {
		return nil, errors.New("empty document allowlist")
	}
	if len(my.documents) > 0 {
		for _, doc := range docs {
			if !my.documents[doc] {
				return nil, errors.New("unregistered document")
			}
		}
	}
	return my.bindDocuments(docs)
}

// DocumentLimitError reports the host's limit for one document set.
type DocumentLimitError struct{ Limit int }

func (my *DocumentLimitError) Error() string {
	return fmt.Sprintf("registered document set exceeds %d definitions", my.Limit)
}

func (my *Engine) bindDocuments(docs []string) (*Engine, error) {
	my.persisted, _ = lru.New[[sha256.Size]byte, string](256)
	limit := my.maxRegisteredDefinitions
	if n := len(docs); n > 0 {
		if limit > 0 {
			n = min(n, limit)
		}
		my.documents = make(map[string]bool, n)
		my.named = make(map[string]string, n)
	}
	count := 0
	for _, doc := range docs {
		if my.documents[doc] {
			continue
		}
		parsed, errs := my.prepare(doc)
		if len(errs) > 0 {
			return nil, fmt.Errorf("invalid registered document: %s", errs[0].Message)
		}
		count += len(parsed.Definitions)
		if limit > 0 && count > limit {
			return nil, &DocumentLimitError{Limit: limit}
		}
		for _, def := range parsed.Definitions {
			op, ok := def.(*ast.OperationDefinition)
			if !ok || op.Name == nil {
				continue
			}
			name := op.Name.Value
			if _, exists := my.named[name]; exists {
				return nil, fmt.Errorf("duplicate registered operation %q", name)
			}
			my.named[name] = doc
		}
		my.documents[doc] = true
	}
	return my, nil
}

// Resolve conflict targets and junction uniqueness in the same catalog read.
func (my *Engine) bindSources(ctx context.Context, m *model, hidden map[string]bool) error {
	db, dialect := my.db, my.dialect
	visible := func(col string) bool {
		return m.allows("list") && identifier.MatchString(col) && !hidden[col] && m.columns[col].Type != ""
	}
	var err error
	if col := m.Polygon; col != "" {
		geo, ok := dialect.(catalog.PolygonSource)
		if !ok || !visible(col) {
			return fmt.Errorf("%s: invalid polygon column or dialect", m.Table)
		}
		m.polygon, err = geo.PolygonFilter(ctx, db, m.Table, col)
		if err != nil {
			return err
		}
	}
	if col := m.Point; col != "" {
		geo, ok := dialect.(catalog.PointSource)
		if !ok || !visible(col) {
			return fmt.Errorf("%s: invalid point column or dialect", m.Table)
		}
		m.points, err = geo.PointFilters(ctx, db, m.Table, col)
		if err != nil {
			return err
		}
	}
	if search := m.Search; search.CrossField || search.Columns != nil || search.Config != "" {
		if !m.allows("list") || len(search.Columns) == 0 || search.CrossField && search.Config != "" {
			return fmt.Errorf("%s: invalid search configuration", m.Table)
		}
		m.Search.Columns = slices.Clone(search.Columns)
		cols := make([]catalog.Column, len(search.Columns))
		for i, name := range search.Columns {
			col := m.columns[name]
			source := name
			valid := col.Type == "tsvector" || m.exposed[name].scalar == gql.String
			if search.CrossField {
				valid = m.exposed[name].scalar != nil && m.Arrays[name].Type == nil && m.TextInputs[name].Key == nil
				if column, key, member := strings.Cut(name, "."); member {
					source = column
					valid = m.exposed[column].scalar == jsonColumn && m.JSONKeys[column][key].kind() != ""
				}
			}
			if !valid || !identifier.MatchString(source) || slices.Contains(search.Columns[:i], name) || hidden[source] {
				return fmt.Errorf("%s: invalid search column %s", m.Table, name)
			}
			cols[i] = col
		}
		if !search.CrossField {
			ft, ok := dialect.(catalog.FullText)
			if !ok {
				return fmt.Errorf("%s: unsupported full-text search", m.Table)
			}
			m.fullText, err = ft.FullText(ctx, db, m.Table, m.columns[m.key], cols, search.Config)
			if err != nil {
				return err
			}
			for name := range m.columns {
				if strings.EqualFold(name, "_gql_rank") || m.fullText.Derived && m.fullText.Headline != nil && strings.HasPrefix(strings.ToLower(name), "_gql_headline_") {
					return fmt.Errorf("%s.%s conflicts with full text search", m.Table, name)
				}
			}
		}
	}
	return nil
}

func (my *Resource) setNames(prefixes []string) error {
	if my.PublicName == "" {
		prefix := ""
		for _, v := range prefixes {
			if len(v) > len(prefix) && strings.HasPrefix(my.Table, v) {
				prefix = v
			}
		}
		my.PublicName = strcase.ToCamel(strings.TrimPrefix(my.Table, prefix))
	}
	if !publicField(my.PublicName) {
		return fmt.Errorf("invalid public name for %s: %q", my.Table, my.PublicName)
	}
	if my.Name == "" {
		my.Name = strcase.ToPascal(my.Table)
	}
	return nil
}

func (my *Engine) buildModels(ctx context.Context, metadata catalog.ColumnReader, c Config) (map[string]*model, catalog.KeySets, error) {
	db, dialect := my.db, my.dialect
	pivots := map[string]*model{}
	auto := c.Resources == nil
	composite := auto && c.Discovery != nil && c.Discovery.CompositeReads
	if slices.Contains(c.StripTablePrefixes, "") {
		return nil, nil, errors.New("empty table prefix")
	}
	resources, hidden, err := resourcesFor(ctx, db, metadata, c)
	if err != nil {
		return nil, nil, err
	}
	names := mapSlice(resources, func(r Resource) string { return r.Table })
	for _, j := range c.Many {
		if !slices.Contains(names, j.Table) && !hidden[j.Table][""] && !catalog.Internal(j.Table) {
			names = append(names, j.Table)
		}
	}
	columns, err := metadata.Columns(ctx, db, names)
	if err != nil {
		return nil, nil, err
	}
	var guards map[string]WriteGuard
	if c.Writes != nil {
		guards, err = c.Writes.Guards()
		if err != nil {
			return nil, nil, err
		}
	}
	models := make(map[string]*model, len(resources))
	tables := make(map[string]*model, len(resources))
	public := make(map[string]string, len(resources))
	linked := make([]string, 0, len(resources))
	for _, r := range resources {
		if r.CacheTTL < 0 {
			return nil, nil, fmt.Errorf("%s: negative cache TTL", r.Table)
		}
		if my.results == nil && (c.CacheTables == nil || len(c.CacheTables) > 0) && (my.revision != nil || r.CacheTTL > 0) {
			my.results = newResultCache(c, dialect)
		}
		if err := r.setNames(c.StripTablePrefixes); err != nil {
			return nil, nil, err
		}
		cols := columns[r.Table]
		r.Fields = slices.Clone(r.Fields)
		r.Writable = slices.Clone(r.Writable)
		if err := r.checkView(cols); err != nil {
			return nil, nil, err
		}
		if auto {
			if err := excludeColumns(hidden, r, cols); err != nil {
				return nil, nil, err
			}
			if r.View == nil && !discoverable(r.Table, cols, composite) {
				if identifier.MatchString(r.Table) {
					pivots[r.Table] = pivotModel(r, cols)
					linked = append(linked, r.Table)
				}
				continue
			}
			if err := infer(&r, cols, hidden[r.Table], guards[r.Table].Managed); err != nil {
				return nil, nil, err
			}
		}
		switch {
		case !identifier.MatchString(r.Name) || !identifier.MatchString(r.Table):
			return nil, nil, fmt.Errorf("invalid resource %q", r.Name)
		case models[r.Name] != nil && models[r.Name].Table != r.Table:
			return nil, nil, fmt.Errorf("duplicate resource %q for tables %s and %s: specify distinct Resource.Name values", r.Name, models[r.Name].Table, r.Table)
		case tables[r.Table] != nil:
			return nil, nil, fmt.Errorf("duplicate resource %q", r.Name)
		case len(r.Fields) == 0:
			return nil, nil, fmt.Errorf("%s: no public fields", r.Table)
		}
		m, err := describe(cols, r, c.Analytics, composite)
		if err != nil {
			return nil, nil, err
		}
		if guard, ok := guards[r.Table]; ok {
			if err := m.bindGuard(guard); err != nil {
				return nil, nil, err
			}
		}
		if err := my.bindSources(ctx, m, hidden[r.Table]); err != nil {
			return nil, nil, err
		}
		m.typeName = strcase.ToPascal(r.PublicName)
		if old := public[m.typeName]; old != "" {
			return nil, nil, fmt.Errorf("public name collision %s: %s and %s", r.PublicName, old, r.Table)
		}
		public[m.typeName] = r.Table
		m.discovered = auto && r.View == nil
		m.directRead = c.CacheTables != nil
		models[r.Name] = m
		tables[r.Table] = m
		if m.discovered || len(m.Relations) > 0 {
			linked = append(linked, r.Table)
		}
	}
	for table := range guards {
		if tables[table] == nil {
			return nil, nil, fmt.Errorf("unknown guarded table %q", table)
		}
	}
	for _, table := range c.CacheTables {
		if tables[table] == nil {
			return nil, nil, fmt.Errorf("unknown cache table %q", table)
		}
		tables[table].directRead = false
	}
	if auto && len(models) == 0 && c.Management == nil {
		return nil, nil, errors.New("no supported resources discovered")
	}
	refs, err := catalog.ForeignKeysFor(ctx, db, metadata, linked)
	if err != nil {
		return nil, nil, err
	}
	for name, p := range pivots {
		p.foreign = refs[name].Single
	}
	for _, m := range models {
		if err := m.link(tables, c.Discovery, refs[m.Table]); err != nil {
			return nil, nil, err
		}
		m.parents = m.parentLinks(dialect)
	}
	unique, err := loadKeys(ctx, db, dialect, metadata, c, tables, pivots)
	if err != nil {
		return nil, nil, err
	}
	return models, unique, connectMany(dialect, c, tables, pivots, hidden, unique, columns)
}

func (my *Schema) buildTables(ctx context.Context, metadata catalog.ColumnReader, models map[string]*model, unique catalog.KeySets, numericScalars bool) error {
	db := my.engine.db
	my.tables = make(map[string]*tableSchema, len(models))
	var err error
	var comments catalog.Comments
	if reader, ok := metadata.(catalog.CommentReader); ok {
		comments, err = reader.Comments(ctx, db)
		if err != nil {
			return err
		}
	}
	my.numberOutput = gql.String
	if numericScalars {
		my.numberOutput = databaseNumber()
	}
	my.sortDirection = sortDirections()
	units := gql.EnumValueConfigMap{
		"year": {Value: catalog.Year, Description: "年 YYYY"}, "month": {Value: catalog.Month, Description: "月 YYYY-MM"}, "day": {Value: catalog.Day, Description: "日 YYYY-MM-DD"},
		"quarter": {Value: catalog.Quarter, Description: "季度 YYYY-Q1 至 YYYY-Q4"},
		"week":    {Value: catalog.Week, Description: "当周周一 YYYY-MM-DD"},
	}
	my.dates = gql.NewEnum(gql.EnumConfig{Name: "DateUnit", Values: maps.Clone(units)})
	units["hour"] = &gql.EnumValueConfig{Value: catalog.Hour, Description: "小时 YYYY-MM-DDTHH:00"}
	units["minute"] = &gql.EnumValueConfig{Value: catalog.Minute, Description: "分钟 YYYY-MM-DDTHH:mm"}
	my.unit = gql.NewEnum(gql.EnumConfig{Name: "CalendarUnit", Values: units})
	my.comparisons = map[string]*gql.InputObject{}
	my.text = plainText
	if _, ok := my.engine.dialect.(catalog.Regexp); ok {
		my.text = regexText
		if _, ok := my.engine.dialect.(catalog.Similar); ok {
			my.text = similarText
		}
	}
	for _, m := range models {
		for _, op := range m.Operations {
			if !slices.Contains(standardOperations, op) && !(m.guard != nil && m.guard.Hidden != "" && (op == "restore" || op == "purge")) {
				return fmt.Errorf("unknown operation %s.%s", m.Name, op)
			}
		}
		t, err := my.readTable(m, comments[m.Table])
		if err != nil {
			return err
		}
		my.tables[m.Table] = t
	}
	if err := my.linkTables(unique); err != nil {
		return err
	}
	addRead := func(name string, t *tableSchema, args gql.FieldConfigArgument, description string) {
		root := &gql.Field{Type: t.resultList, Args: args, Description: description, Resolve: func(p gql.ResolveParams) (any, error) {
			return executionFrom(p.Context).batch.resolve(t, p)
		}}
		my.queries[name] = root
		if my.engine.refresh > 0 {
			my.subscriptions[name] = liveField(root, t.model.allows("list") && args["after"] != nil)
		}
	}
	for _, t := range my.tables {
		m := t.model
		name := m.PublicName
		args := t.args
		collection := m.allows("list") || m.allows("count") || m.allows("stats")
		if !collection && args["id"] != nil {
			args = gql.FieldConfigArgument{"id": inputArg(required(args["id"].Type), "主键。")}
		}
		if collection || args["id"] != nil {
			desc := "查询 " + name + " 的记录或分组。"
			if m.View != nil {
				desc += "只读视图。"
			}
			if args["id"] != nil {
				desc += "按唯一键返回零或一行。"
			}
			addRead(name, t, args, desc)
		}
		t.write = t.mutation(my.engine)
		m.Acyclic = slices.Clone(m.Acyclic)
		for i, col := range m.Acyclic {
			if !slices.Contains(t.selfKeys, col) || m.exposed[col].list || slices.Contains(m.Acyclic[:i], col) {
				return fmt.Errorf("invalid acyclic relation %s.%s", m.Table, col)
			}
			if t.write.Args != nil {
				t.write.Description += " " + t.name(col) + " 的上级链不能成环。"
			}
		}
		if t.write.Args != nil {
			my.mutations[name] = &t.write
		}
	}
	for _, t := range my.tables {
		t.addChildren()
		t.relatedUpdates()
		for name, fn := range t.model.Functions {
			if my.queries[name] != nil {
				return fmt.Errorf("duplicate query %q", name)
			}
			root, err := t.functionRoot(ctx, my, name, fn)
			if err != nil {
				return err
			}
			addRead(name, root, root.args, fn.Description)
		}
	}
	var membership *gql.InputObject
	for _, m := range models {
		for field, rel := range m.many {
			if rel.set == "" {
				continue
			}
			if my.mutations[rel.set] != nil {
				return fmt.Errorf("duplicate mutation %s", rel.set)
			}
			if membership == nil {
				membership = membershipInput()
			}
			my.mutations[rel.set] = my.engine.setField(m, field, rel, membership)
		}
	}
	return nil
}

func (my *Schema) extend(ctx context.Context, metadata catalog.ColumnReader, c Config) error {
	if len(c.Extensions) > 0 {
		my.unique = func(names []string) (catalog.KeySets, error) {
			reader, ok := metadata.(catalog.UniqueKeys)
			if !ok {
				return nil, errors.New("unique key discovery unavailable")
			}
			return reader.UniqueKeys(ctx, my.engine.db, names)
		}
		for _, extend := range c.Extensions {
			if extend == nil {
				return errors.New("nil schema extension")
			}
			if err := extend(my); err != nil {
				return err
			}
		}
		for _, t := range my.tables {
			for name, rel := range t.relations {
				if !rel.list && rel.target.display != "" {
					t.displayLinks = append(t.displayLinks, name)
				}
			}
			slices.Sort(t.displayLinks)
		}
	}
	for _, t := range my.tables {
		t.describeQueries(my.queries[t.model.PublicName])
	}
	// Extensions and actions share the same business root. Keep configuration
	// writes independent, so an operator can still manage a read-only source.
	if c.ReadOnly {
		clear(my.mutations)
	}
	if c.Management != nil {
		groups := []struct{ roots, extra gql.Fields }{{my.queries, c.Management.Queries}, {my.mutations, c.Management.Mutations}, {my.subscriptions, c.Management.Subscriptions}}
		if c.Refresh == 0 {
			groups = groups[:2]
		}
		for _, pair := range groups {
			for name := range pair.roots {
				if ManagementField(name) {
					return fmt.Errorf("management field collision: %s", name)
				}
			}
			for name, field := range pair.extra {
				if c.ReadOnly && name == "schemaApply" {
					continue
				}
				if !ManagementField(name) {
					return fmt.Errorf("management field collision: %s", name)
				}
				pair.roots[name] = field
			}
		}
		e := my.engine
		e.managed = true
		for _, t := range my.tables {
			m := t.model
			e.resources = append(e.resources, PublicResource{m.Table, m.Name, m.Tenant, slices.Clone(m.Fields), sortedKeys(t.row.Fields())})
		}
		slices.SortFunc(e.resources, func(a, b PublicResource) int { return strings.Compare(a.Table, b.Table) })
	}
	return nil
}

func (my *Schema) registerActions(c Config, models map[string]*model) error {
	for _, group := range []struct {
		roots   gql.Fields
		actions map[string]Action
		read    bool
	}{{my.queries, c.Queries, true}, {my.mutations, my.actions, false}} {
		for name, action := range group.actions {
			m := models[action.Resource]
			_, conflict := my.actions[name]
			if !publicField(name) || group.roots[name] != nil || m == nil || group.read && (conflict || action.Exclusive) {
				return fmt.Errorf("invalid action %q", name)
			}
			if action.Rows != nil {
				_, reserved := action.Args["returnRows"]
				if group.read || reserved || action.Type != nil || action.Run != nil || !m.hasSingleID() || !m.allows("list") {
					return fmt.Errorf("invalid row action %q", name)
				}
			} else if action.Run == nil || action.Type == nil {
				return fmt.Errorf("invalid action %q", name)
			}
			t := my.tables[m.Table]
			if action.AllowEmptyKeys && action.ReadKeys == nil {
				return fmt.Errorf("missing key selection for %q", name)
			}
			if action.ReadKeys != nil {
				if group.read || action.ByQuery || action.Args["keys"] != nil || !m.hasSingleID() || m.View != nil || !m.allows("list") {
					return fmt.Errorf("invalid key selection for %q", name)
				}
				for _, column := range action.ReadKeys {
					if m.exposed[column].scalar == nil || t.name(column) == "" {
						return fmt.Errorf("invalid key selection column %q", column)
					}
				}
				action.Args = action.keyArgs()
			}
			if action.ByQuery || action.TargetFields != nil || action.UpdateTargets {
				if !action.ByQuery || group.read {
					return fmt.Errorf("invalid query selector for %q", name)
				}
				action.Args = t.queryActionArgs(&action)
				if action.UpdateTargets && action.Args != nil && !my.ReadOnly() {
					patch := t.write.Args["update"]
					if len(action.targets) == 0 || patch == nil || t.model.guard != nil {
						return fmt.Errorf("invalid update targets for %q", name)
					}
					action.Args["patch"] = inputArg(patch.Type, "仅按条件选择且指定 expectedCount 时可用。按普通更新权限修改同一批目标，再执行动作，失败一起回滚。")
				}
				if action.Args == nil {
					return fmt.Errorf("invalid query selector for %q", name)
				}
			}
			field := my.engine.action(name, t, action)
			group.roots[name] = field
			if group.read && my.engine.refresh > 0 {
				my.subscriptions[name] = field
			}
		}
	}
	return nil
}

func loadKeys(ctx context.Context, db *sql.DB, dialect catalog.Dialect, metadata catalog.ColumnReader, c Config, tables, pivots map[string]*model) (catalog.KeySets, error) {
	reader, ok := metadata.(catalog.UniqueKeys)
	if !ok {
		return nil, nil
	}
	_, returns := dialect.(interface{ ReturningKey(string) string })
	_, conflicts := dialect.(catalog.ConflictGetter)
	requested := map[string]*model{}
	if c.Resources == nil {
		for name := range pivots {
			requested[name] = nil
		}
	}
	for _, r := range c.Many {
		if r.Set != "" {
			requested[r.Table] = nil
		}
	}
	for name, m := range tables {
		for _, a := range m.Arrays {
			if target := tables[a.Table]; a.Column != "" && target != nil && a.Column != target.key {
				if _, ok := requested[a.Table]; !ok {
					requested[a.Table] = nil
				}
			}
		}
		key := m.columns[m.key]
		if conflicts && !c.ReadOnly && m.key != "" && m.View == nil && (key.Generated || returns && key.Default) && m.allows("create") && m.allows("list") && len(m.Writable) > 0 {
			requested[name] = m
		} else if c.Resources == nil && len(m.foreign) >= 2 {
			requested[name] = nil
		}
	}
	if len(requested) == 0 {
		return nil, nil
	}
	keys, err := reader.UniqueKeys(ctx, db, slices.Collect(maps.Keys(requested)))
	if err != nil {
		return nil, err
	}
	for name, target := range requested {
		if target != nil {
			target.conflictKeys = keys[name]
		}
	}
	return keys, nil
}

func describe(cols []catalog.Column, r Resource, analytics, composite bool) (*model, error) {
	r.Arrays = maps.Clone(r.Arrays)
	r.Presets = slices.Clone(r.Presets)
	r.Operations = slices.Clone(r.Operations)
	r.Conditional = slices.Clone(r.Conditional)
	r.Derived = maps.Clone(r.Derived)
	r.TextInputs = maps.Clone(r.TextInputs)
	r.Loaders = maps.Clone(r.Loaders)
	r.References = maps.Clone(r.References)
	m := &model{Resource: r, columns: make(map[string]catalog.Column, len(cols)), exposed: make(map[string]rowField, len(r.Fields))}
	for _, c := range cols {
		m.columns[c.Name] = c
		if c.Primary {
			m.keys = append(m.keys, c.Name)
		}
	}
	if len(m.keys) == 1 {
		if !identifier.MatchString(m.keys[0]) {
			return nil, fmt.Errorf("%s: invalid primary key name", r.Name)
		}
		m.key = m.keys[0]
	} else if r.View == nil && (!composite || len(m.keys) == 0) {
		return nil, fmt.Errorf("%s: one named primary key required", r.Name)
	}
	if r.Tenant != "" && (!identifier.MatchString(r.Tenant) || m.columns[r.Tenant].Name == "") {
		return nil, fmt.Errorf("%s: invalid tenant column", r.Name)
	}
	if err := m.compileFields(); err != nil {
		return nil, err
	}
	m.analytics = analytics
	switch {
	case analytics && m.PartitionKey == NoPartition:
		m.PartitionKey = ""
	case analytics && m.PartitionKey == "":
		m.PartitionKey = m.temporalPartition()
		m.implicitPartition = m.PartitionKey != ""
	case m.PartitionKey == TemporalPartition:
		m.PartitionKey = m.temporalPartition()
		if m.PartitionKey == "" {
			return nil, fmt.Errorf("%s: no exposed temporal partition column", r.Name)
		}
	}
	if key := m.PartitionKey; key != "" && (m.exposed[key].scalar == nil || m.exposed[key].scalar == jsonColumn) {
		return nil, fmt.Errorf("%s: invalid partition key %q", r.Name, key)
	}
	if f := m.SortField; f != "" && (m.exposed[f].scalar != gql.Int || !m.hasSingleID() || m.View != nil || m.PartitionKey != "" || !m.exposed[f].writable || !m.allows("list") || !m.allows("update")) {
		return nil, fmt.Errorf("%s: invalid manual sort field %q", r.Name, f)
	}
	if err := m.checkWriteFields(); err != nil {
		return nil, err
	}
	for name, l := range r.Loaders {
		if !l.valid(m, name) {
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
	return m, nil
}

// Validate host-defined inputs and freeze derived column lists before use.
func (my *model) checkWriteFields() error {
	for f, input := range my.TextInputs {
		if input.Key != nil && (slices.Contains(my.Search.Columns, f) || my.exposed[f].groupable || my.Arrays[f].Type != nil) {
			return fmt.Errorf("%s: incompatible external text column %q", my.Name, f)
		}
		switch typ := input.Type.(type) {
		case nil, *gql.InputObject:
			if input.Resolve == nil || typ == (*gql.InputObject)(nil) {
				return fmt.Errorf("%s: missing text resolver for %q", my.Name, f)
			}
		case *gql.Enum:
			if typ == nil || typ.Error() != nil || len(typ.Values()) == 0 {
				return fmt.Errorf("%s: invalid enum for %q", my.Name, f)
			}
			for _, value := range typ.Values() {
				if _, ok := value.Value.(string); !ok {
					return fmt.Errorf("%s: non-string enum for %q", my.Name, f)
				}
			}
		default:
			return fmt.Errorf("%s: invalid text input type for %q", my.Name, f)
		}
		if my.exposed[f].scalar != gql.String || !my.exposed[f].writable || input.Key != nil && input.Resolve == nil || (input.Key == nil) != (input.Load == nil) || input.Description == "" {
			return fmt.Errorf("%s: invalid text input %q", my.Name, f)
		}
	}
	outputs := map[string]bool{}
	for source, d := range my.Derived {
		if !my.exposed[source].writable || len(d.Columns) == 0 || d.Compute == nil {
			return fmt.Errorf("%s: invalid derivation from %q", my.Name, source)
		}
		d.Columns = slices.Clone(d.Columns)
		my.Derived[source] = d
		for _, f := range d.Columns {
			col, ok := my.columns[f]
			if !ok || !identifier.MatchString(f) || outputs[f] || col.Generated || col.Primary || f == my.Tenant || my.exposed[f].writable || slices.Contains(my.Presets, f) {
				return fmt.Errorf("%s: invalid derived column %q", my.Name, f)
			}
			outputs[f] = true
		}
	}
	for _, f := range my.Presets {
		c, ok := my.columns[f]
		if !ok || !identifier.MatchString(f) || c.Primary || c.Generated || my.Tenant == f || my.exposed[f].writable {
			return fmt.Errorf("%s: invalid insert preset %q", my.Name, f)
		}
	}
	return nil
}

// Composite keys and private single keys cannot be used as scalar GraphQL IDs.
func (my *model) hasSingleID() bool { return my.exposed[my.key].scalar != nil }

func (my *model) compileFields() error {
	for _, f := range my.Fields {
		c, ok := my.columns[f]
		if !identifier.MatchString(f) || !ok || my.exposed[f].scalar != nil || f == my.Tenant {
			return fmt.Errorf("%s: invalid field %q", my.Name, f)
		}
		typ := scalar(my.fieldKind(c))
		if f == my.key {
			typ = gql.ID
		}
		if typ == nil {
			return fmt.Errorf("%s.%s: unsupported type %s", my.Name, f, c.Type)
		}
		_, rows := my.JSONRows[f]
		my.exposed[f] = rowField{scalar: typ, list: rows || my.Arrays[f].Table != ""}
	}
	for _, f := range my.Writable {
		field := my.exposed[f]
		if field.scalar == nil || f == my.key || my.columns[f].Generated {
			return fmt.Errorf("%s: invalid writable field %q", my.Name, f)
		}
		field.writable = true
		my.exposed[f] = field
	}
	for _, f := range my.Groups {
		field := my.exposed[f]
		if field.scalar == nil || field.scalar == jsonColumn || field.list {
			return fmt.Errorf("invalid group %q", f)
		}
		field.groupable = true
		my.exposed[f] = field
	}
	for _, f := range my.Sums {
		field := my.exposed[f]
		if field.scalar == nil || !numeric(my.columns[f]) {
			return fmt.Errorf("invalid measure %q", f)
		}
		field.summable = true
		my.exposed[f] = field
	}
	return nil
}

func scalar(name string) *gql.Scalar {
	name, _, _ = strings.Cut(name, "(")
	switch strings.TrimSpace(name) {
	case "integer", "int", "int4", "int2", "smallint", "tinyint", "mediumint":
		return gql.Int
	case "real", "float", "float4", "float8", "double", "double precision":
		return gql.Float
	case "json", "jsonb", "_int4", "_int8", "_text", "_varchar":
		return jsonColumn
	case "bool", "boolean":
		return gql.Boolean
	case "char", "character", "bpchar", "varchar", "character varying", "text", "timestamp", "timestamptz", "date", "datetime", "time", "longtext", "mediumtext", "tinytext", "uuid", "bigint", "int8", "numeric", "decimal", "money":
		return gql.String
	}
	return nil
}
func (my *Engine) prepare(doc string) (*preparedDocument, []gqlerrors.FormattedError) {
	if len(doc) > querylimit.Bytes {
		return nil, []gqlerrors.FormattedError{{Message: "document too large"}}
	}
	// Keep recurring operations hot during scans. Eviction history stores
	// only digests, never the document text or its literal values.
	key := documentKey(doc)
	if cached, ok := my.parsed.Get(key); ok && cached.text == doc {
		return cached, nil
	}
	tree, err := parseDocument(doc)
	if err != nil {
		return nil, gqlerrors.FormatErrors(err)
	}
	parsed := &preparedDocument{Document: tree, text: doc}
	if my.readOnly {
		for _, def := range parsed.Definitions {
			op, ok := def.(*ast.OperationDefinition)
			if !ok || op.Operation != ast.OperationTypeMutation {
				continue
			}
			if my.managed {
				if admin, other := rootKinds(parsed.Document, op, ManagementField); admin > 0 && other == 0 {
					continue
				}
			}
			return nil, gqlerrors.FormatErrors(errors.New("mutation blocked on read-only data source"))
		}
	}
	defaults := parsed.variableDefaults(nil)
	if defaults != parsed {
		parsed.defaults = defaults
	}
	if issues := my.validateDocument(doc, defaults.Document); len(issues) != 0 {
		return nil, issues
	}
	my.parsed.Add(key, parsed)
	return parsed, nil
}

// WithWritesHeld blocks GraphQL mutations in this context and its descendants.
// Pass it to delegated work. Start approved operations from a fresh authorized
// request. This restriction does not apply to direct SQL or external calls.
func WithWritesHeld(ctx context.Context) context.Context {
	return approval.Hold(ctx)
}

func (my *Engine) Execute(ctx context.Context, doc, name string, variables map[string]any) *gql.Result {
	return my.run(ctx, execution{runner: my.db, pooled: true}, &operationRequest{Query: doc, Operation: name, Variables: variables})
}

// ExecuteOn never caches results, so reads can observe uncommitted writes.
func (my *Engine) ExecuteOn(ctx context.Context, tx Runner, doc, name string, variables map[string]any) *gql.Result {
	if tx == nil {
		return failure("transaction required")
	}
	return my.run(ctx, execution{runner: tx}, &operationRequest{Query: doc, Operation: name, Variables: variables})
}
func (my *Engine) run(ctx context.Context, scope execution, req *operationRequest) *gql.Result {
	const expected = "expected a query or mutation"
	if result := my.selectOperation(req, expected); result != nil {
		return result
	}
	parsed, op, variables := req.doc, req.op, req.Variables
	if op.Operation == ast.OperationTypeSubscription {
		return failure(expected)
	}
	if err := my.validateVariables(op, variables); err != nil {
		return failure(err.Error())
	}
	if op.Operation == ast.OperationTypeMutation {
		if err := approval.Check(ctx); err != nil {
			return failure(err.Error())
		}
	}
	if req.management > 0 && op.Operation == ast.OperationTypeMutation && (req.business != 0 || req.management != 1 || !scope.pooled) {
		return failure("configuration mutation must execute alone")
	}
	if req.unregistered && !req.control() {
		return failure("unregistered document")
	}
	external, err := my.rules.check(parsed.Document, op, scope.pooled)
	if err != nil {
		return failure(err.Error())
	}
	var tx *sql.Tx
	pool, canBegin := scope.runner.(interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	})
	scope.mutation = !req.control() && !external && op.Operation == ast.OperationTypeMutation
	if scope.mutation && canBegin {
		tx, err = pool.BeginTx(ctx, nil)
		if err != nil {
			return failure(my.failed(ctx, err).Error())
		}
		defer tx.Rollback()
		scope.runner, scope.pooled = tx, false
	}
	if my.writes != nil {
		var runner Runner
		if scope.mutation {
			runner = scope.runner
		}
		ctx, scope.lifecycle = my.writes.Begin(ctx, runner, tx != nil)
	} else if tx != nil {
		scope.lifecycle = &scope.notifications
	}
	scope.columns = op.Operation == ast.OperationTypeQuery && slices.ContainsFunc(op.Directives, func(d *ast.Directive) bool { return d.Name.Value == columnsDirective.Name })
	result := my.execute(ctx, &scope, parsed.variableDefaults(variables), req.Operation, variables)
	if tx != nil {
		if len(result.Errors) > 0 {
			result.Data = nil
		} else if err := tx.Commit(); err != nil {
			result = failure(my.failed(ctx, err).Error())
		}
		if owner := scope.lifecycle; owner != nil {
			scope.lifecycle = nil
			var report func(error)
			if my.report != nil {
				report = func(err error) { my.report(ctx, err) }
			}
			owner.Finish(len(result.Errors) == 0, report)
		}
	}
	return result
}

func (my *Engine) execute(ctx context.Context, scope *execution, doc *preparedDocument, name string, vars map[string]any) (result *gql.Result) {
	var observe QueryObserver
	if !scope.mutation && scope.position == nil {
		observe, _ = ctx.Value(observerKey{}).(QueryObserver)
	}
	if my.authenticate != nil {
		user, err := my.authenticate(ctx, scope.runner)
		if err != nil {
			return failure(my.failed(ctx, err).Error())
		}
		if user == nil {
			return failure("session expired")
		}
		ctx = user
	}
	if scope.mutation && my.mutationScope != nil {
		cleanup, err := my.mutationScope(ctx, scope.runner)
		if err != nil {
			return failure(my.failed(ctx, err).Error())
		}
		if cleanup != nil {
			defer func() {
				if err := cleanup(); err != nil {
					e := my.failed(ctx, err)
					if result != nil && len(result.Errors) == 0 {
						result = failure(e.Error())
					}
				}
			}()
		}
	}
	batch := my.newReadBatch()
	if scope.columns || observe.Page != nil || observe.MissingName != nil {
		batch.compiler.observer = &queryReport{QueryObserver: observe}
		if scope.columns {
			batch.compiler.observer.columns = []ResultColumn{}
		}
	}
	if my.results != nil && scope.pooled && !scope.mutation && (my.revision != nil || scope.position == nil) {
		batch.cache = &resultPlan{}
	} else if scope.position != nil && scope.position.poll && len(my.streams) > 1 {
		batch.preparePoll()
	}
	scope.batch = batch
	ctx = context.WithValue(ctx, executionKey{}, scope)
	plan, err := doc.plan(&my.schema, name)
	if err != nil {
		return &gql.Result{Errors: gqlerrors.FormatErrors(err)}
	}
	result = gql.ExecutePlan(plan, gql.ExecuteParams{AST: doc.Document, OperationName: name, Args: vars, Context: ctx})
	if len(result.Errors) > 0 {
		return result
	}
	for _, check := range scope.checks {
		if err := check.validate(ctx, my, scope.runner); err != nil {
			return failure(err.Error())
		}
	}
	if batch.compiler.observer != nil {
		batch.report(ctx)
		if scope.columns {
			batch.compiler.observer.publishColumns(result)
		}
	}
	return result
}
