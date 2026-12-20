package graphjintest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
	up "github.com/dosco/graphjin/core/v3"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// The original functions receive a fresh disposable database per invocation.
// Record whether the assertion actually went through the candidate engine;
// some upstream examples print their expected output on skipped dialects.
var db *sql.DB
var dbType string
var SpatialiteAvailable bool
var eventMu sync.Mutex

func auditEvent(event string) {
	path := os.Getenv("GRAPHJIN_CASE_AUDIT")
	if path == "" {
		return
	}
	eventMu.Lock()
	defer eventMu.Unlock()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		panic(err)
	}
	_, err = fmt.Fprintln(f, event)
	if err != nil {
		panic(err)
	}
	if err = f.Close(); err != nil {
		panic(err)
	}
}

// Each SQLite case has its own file. Readers and subscription writers use
// separate connections, so apply the lock wait to every connection.
func openCaseDB(driver, dsn string) (*sql.DB, error) {
	if driver == "sqlite" || driver == extended.Driver {
		dsn += "?_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	}
	return sql.Open(driver, dsn)
}

func TestMain(m *testing.M) {
	dbType = os.Getenv("GRAPHJIN_CASE_DIALECT")
	if dbType != "" {
		driver := map[string]string{"sqlite": extended.Driver, "postgres": "pgx", "mysql": "mysql"}[dbType]
		var err error
		db, err = openCaseDB(driver, os.Getenv("GRAPHJIN_CASE_DSN"))
		if err != nil {
			panic(err)
		}
	}
	code := m.Run()
	if db != nil {
		db.Close()
	}
	os.Exit(code)
}

// The upstream SQL oracle uses its own pool calls, outside this counter.
type queryCounter struct {
	engine.Runner
	statements int
}

func (my *queryCounter) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	my.statements++
	return my.Runner.QueryContext(ctx, q, args...)
}
func (my *queryCounter) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	my.statements++
	return my.Runner.ExecContext(ctx, q, args...)
}

type candidate struct {
	record     *documentFiles
	registries map[string]*engine.Engine
	apq        sync.Map // GraphJin operation key to SHA-256 only. The engine owns the document.
	namespace  string
	price      json.Number
	orders     orderPresets
	api        *engine.Engine
	schema     clientSchema
	cancel     context.CancelFunc
	life       context.Context
}

func fixtureResource(d *engine.Discovery, name string) *engine.Resource {
	for i := range d.Overrides {
		if d.Overrides[i].Table == name {
			return &d.Overrides[i]
		}
	}
	d.Overrides = append(d.Overrides, engine.Resource{Table: name})
	return &d.Overrides[len(d.Overrides)-1]
}

// OLAP enforces a predicate instead of injecting OLTP's DefaultRangeDays.
func fixtureAnalytics(cfg *up.Config, c *engine.Config) {
	if !cfg.AnalyticsMode || c.DefaultLimit != 0 {
		return
	}
	for _, t := range cfg.Tables {
		p := t.Partition
		if t.Name == "" || p == nil || !reflect.DeepEqual(t, up.Table{Name: t.Name, Partition: p}) || p.None != (p.Column == "") || p.DefaultRangeDays < 0 || p.None && p.DefaultRangeDays != 0 {
			return
		}
		r := fixtureResource(c.Discovery, t.Name)
		if r.PartitionKey != "" {
			return
		}
		if p.None {
			r.PartitionKey = engine.NoPartition
		} else {
			r.PartitionKey = p.Column
		}
	}
	c.Analytics = true
	cfg.AnalyticsMode = false
	cfg.Tables = nil
}

// Accept only a single trusted group predicate. Never source groups from GraphQL variables.
var groupFilter = regexp.MustCompile(`^\s*\{\s*([_A-Za-z][_A-Za-z0-9]*)\s*:\s*\{\s*in\s*:\s*\$user_groups\s*\}\s*\}\s*$`)

func fixturePolicy(cfg *up.Config, discovery *engine.Discovery) engine.Policy {
	if len(cfg.Roles) == 0 {
		return func(_ context.Context, a engine.Access) (engine.Grant, error) {
			return engine.Grant{AllowUnboundedRead: a.Unrestricted}, nil
		}
	}
	role := cfg.Roles[0]
	if len(cfg.Roles) != 1 || role.Name == "" || role.Match != "" || len(role.Tables) == 0 {
		return nil
	}
	groupColumns := map[string]string{}
	rules := map[string]*up.Query{}
	for _, table := range role.Tables {
		q := table.Query
		if q == nil || table.Name == "" || rules[table.Name] != nil || q.Limit != 0 || !reflect.DeepEqual(table, up.RoleTable{Name: table.Name, Query: q}) {
			return nil
		}
		if role.Name != "anon" {
			if len(q.Filters) != 1 {
				return nil
			}
			match := groupFilter.FindStringSubmatch(q.Filters[0])
			if match == nil {
				return nil
			}
			groupColumns[table.Name] = match[1]
		} else if len(q.Filters) != 0 {
			return nil
		}
		rules[table.Name] = q
	}
	for name := range rules {
		fixtureResource(discovery, name).Name = name
	}
	cfg.Roles = nil
	return func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		q := rules[a.Resource]
		roles, _ := ctx.Value(up.IdentityRolesKey).([]string)
		authenticated := ctx.Value(up.UserIDKey) != nil
		allowed := !authenticated && role.Name == "anon" || authenticated && role.Name != "anon" && slices.Equal(roles, []string{role.Name})
		if q == nil || !allowed || q.Block || a.Action != "list" && a.Action != "get" && a.Action != "stats" && a.Action != "count" || q.DisableFunctions && (len(a.Measures) != 0 || a.Function != "") {
			return engine.Grant{}, errors.New("query not allowed")
		}
		if len(q.Columns) > 0 {
			for _, column := range a.Fields() {
				if column != "*" && !slices.Contains(q.Columns, column) {
					return engine.Grant{}, errors.New("column not allowed")
				}
			}
		}
		if col := groupColumns[a.Resource]; col != "" {
			vars, _ := ctx.Value(up.IdentityVarsKey).(map[string]any)
			groups, _ := vars[up.UserGroupsVar].([]string)
			// The pinned users fixture has an integer primary key. The
			// upstream identity still supplies group names as strings.
			if a.Resource == "users" && col == "id" {
				ids := make(engine.IDSet, len(groups))
				for i, group := range groups {
					id, err := strconv.ParseInt(group, 10, 64)
					if err != nil {
						return engine.Grant{}, err
					}
					ids[i] = id
				}
				return engine.Grant{Match: map[string]any{col: ids}}, nil
			}
			return engine.Grant{Match: map[string]any{col: engine.OneOf(groups)}}, nil
		}
		return engine.Grant{}, nil
	}
}

func fixtureMemberships() []engine.Many {
	// Neither fixture enforces a unique pair. Register read-only membership
	// and name both directions of the self-link instead of guessing at discovery.
	return []engine.Many{
		{Table: "graph_edge", From: engine.End{Table: "graph_node", Column: "src_node", Field: "dstNode"}, To: engine.End{Table: "graph_node", Column: "dst_node", Field: "srcNode"}},
		{Table: "purchases", From: engine.End{Table: "products", Column: "product_id", Field: "customer"}, To: engine.End{Table: "users", Column: "customer_id", Field: "purchasedProducts"}},
	}
}

func fixtureHotView(discovery *engine.Discovery, key string) {
	r := fixtureResource(discovery, "hot_products")
	r.View = &engine.View{Key: key}
	r.Fields = []string{"product_id", "country_code"}
	r.Joins = map[string]engine.Join{"product": {Column: "product_id", Table: "products"}}
}

// Accept only declared integer object members and explicit id references.
func fixtureJSONRows(t up.Table, discovery *engine.Discovery) bool {
	if t.Name == "" || t.Table == "" || len(t.Columns) == 0 || !reflect.DeepEqual(t, up.Table{Name: t.Name, Table: t.Table, Type: "json", Columns: t.Columns}) {
		return false
	}
	rows := engine.JSONRows{Fields: map[string]engine.JSONKey{}, Joins: map[string]engine.Join{}}
	for _, col := range t.Columns {
		if rows.Fields[col.Name].Type != nil || !reflect.DeepEqual(col, up.Column{Name: col.Name, Type: "int", ForeignKey: col.ForeignKey}) {
			return false
		}
		rows.Fields[col.Name] = engine.JSONKey{Type: gql.Int}
		if col.ForeignKey != "" {
			target, ok := strings.CutSuffix(col.ForeignKey, ".id")
			name, ref := strings.CutSuffix(col.Name, "_id")
			if !ok || !ref || name == "" || target == "" {
				return false
			}
			rows.Joins[name] = engine.Join{Column: col.Name, Table: target}
		}
	}
	fixtureResource(discovery, t.Table).JSONRows = map[string]engine.JSONRows{t.Name: rows}
	return true
}

// Only the isolated test fixture has a public, tenant-free hot_products view.
func fixtureProductArrays(r *engine.Resource, d catalog.Dialect) {
	if _, native := d.(postgres.Dialect); !native {
		r.Arrays = map[string]engine.Array{"category_ids": {Type: gql.Int}, "tags": {Type: gql.String}}
	}
}

func fixtureHotProducts(r *engine.Resource, dialect catalog.Dialect) {
	hot := func(id string) string {
		if _, ok := dialect.(postgres.Dialect); ok {
			return "is_hot_product(" + id + ")"
		}
		return "EXISTS (SELECT 1 FROM hot_products h WHERE h.product_id=" + id + ")"
	}
	r.Conditional = append(r.Conditional, "isHotProduct", "hotById")
	r.Computed = map[string]engine.Computed{
		"isHotProduct": {
			Column: "id", Type: gql.Boolean, Description: "当前商品是否热门",
			SQL: func(id string, _ func(string) string) string { return hot(id) },
		},
		"hotById": {
			Column: "id", Type: gql.Boolean, Description: "指定编号的商品是否热门",
			Args: map[string]engine.Parameter{"productId": {Type: gql.ID, Description: "商品编号"}},
			SQL:  func(_ string, bind func(string) string) string { return hot(bind("productId")) },
		},
	}
}

func fixtureProductDisplay(schema *engine.Schema) error {
	_, err := schema.Display("products", "name")
	return err
}

func newIntroCandidate(conf *up.Config, pool *sql.DB, fs interface{ Put(string, []byte) error }) (*candidate, error) {
	cfg := *conf
	cfg.EnableIntrospection = false
	c, err := newCandidate(&cfg, pool)
	if err != nil || !conf.EnableIntrospection {
		return c, err
	}
	auditEvent("operation")
	data, err := c.api.Introspect(c.life)
	if err == nil {
		err = fs.Put("intro.json", data)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	auditEvent("result")
	return c, nil
}

func newCandidate(conf *up.Config, pool *sql.DB, opts ...documentFiles) (*candidate, error) {
	cfg := *conf
	var files *documentFiles
	if len(opts) == 1 {
		cfg.EnableSchema = false
		files = &opts[0]
		cfg.Production = false
		opts = nil
	}
	var cursorKey []byte
	if cfg.SecretKey != "" {
		// Map the fixture secret to a deployment key, never to production configuration.
		digest := sha512.Sum512([]byte(cfg.SecretKey))
		cursorKey = digest[:]
		cfg.SecretKey = ""
	}
	cfg.DBType = ""
	cfg.Debug = false // Verbose upstream logging does not affect results.
	cfg.DisableAllowList = false
	cfg.DBSchemaPollDuration = 0
	cfg.SubsPollDuration = 0
	cfg.DefaultLimit = 0
	n := conf.DefaultLimit
	if n == 0 && !cfg.AnalyticsMode {
		n = 20
	}
	d := map[string]catalog.Dialect{"sqlite": extended.Dialect{}, "postgres": postgres.Dialect{}, "mysql": mysql.Dialect{}}[dbType]
	if files == nil && len(opts) == 0 && cursorKey == nil && conf.DefaultLimit == 0 {
		if table, ok := schemaRule(cfg); ok && dbType == "postgres" {
			return schemaCandidate(pool, table)
		}
		if accountRule(cfg) {
			c, err := accountConfig(context.Background(), pool, d)
			if err != nil {
				return nil, err
			}
			return buildCandidate(pool, d, c, nil, nil)
		}
		if account, ok := fixtureCurrentUser(cfg); ok {
			return buildCandidate(pool, d, account, nil, nil)
		}
	}
	config := engine.Config{Discovery: &engine.Discovery{CompositeReads: true}, CursorKey: cursorKey, NumericScalars: true, DefaultLimit: n, MaxLimit: conf.DefaultLimit, Refresh: 20 * time.Millisecond}
	// GraphJin matches the same anchored pattern against tables and columns.
	// Map only literal identifiers. Other patterns remain unmapped.
	if len(cfg.Blocklist) > 0 {
		names, err := config.CatalogTables(context.Background(), pool, d)
		if err != nil {
			return nil, err
		}
		for _, name := range cfg.Blocklist {
			if name == "" || regexp.QuoteMeta(name) != name {
				return nil, fmt.Errorf("unsupported blocklist pattern %q", name)
			}
			config.Discovery.Exclude = append(config.Discovery.Exclude, "*."+name)
			if slices.Contains(names, name) {
				config.Discovery.Exclude = append(config.Discovery.Exclude, name)
			}
		}
		cfg.Blocklist = nil
	}
	locations := dbType == "mysql"
	if dbType == "postgres" {
		var fixture bool
		if err := pool.QueryRow("SELECT to_regclass('json_key_items') IS NOT NULL, to_regclass('locations') IS NOT NULL").Scan(&fixture, &locations); err != nil {
			return nil, err
		}
		if fixture && cursorKey != nil {
			config.Discovery.Overrides = []engine.Resource{{
				Table: "json_key_items", JSONKeys: fixtureJSONKeys("json_key_items"),
			}}
		}
	}
	if locations {
		fixtureResource(config.Discovery, "locations").Point = "geom"
	}
	// These fixtures explicitly aggregate the product primary key.
	products := engine.Resource{
		Table:    "products",
		Sums:     []string{"id", "price", "count_likes", "owner_id"},
		JSONKeys: map[string]map[string]engine.JSONKey{"metadata": {"foo": {Type: gql.Boolean}, "bar": {Type: gql.Boolean}}},
	}
	if dbType == "postgres" {
		products.Search = engine.Search{Columns: []string{"tsv"}, Config: "english"}
	} else if dbType == "sqlite" {
		products.Search = engine.Search{Columns: []string{"name", "description"}, Config: "products_fts"}
	} else if dbType == "mysql" {
		products.Search = engine.Search{Columns: []string{"name", "description"}, Config: "name"}
	}
	// Match the upstream list inputs on both non-native stores. Some SQLite
	// seed tags are plain text and must still fail if read before replacement.
	fixtureProductArrays(&products, d)
	config.Discovery.Overrides = append(config.Discovery.Overrides, products, engine.Resource{
		Table: "quotations", JSONKeys: map[string]map[string]engine.JSONKey{"validity_period": {"issue_date": {Type: gql.String}}},
	})
	if os.Getenv("GRAPHJIN_CASE_ADVENTUREWORKS") != "1" {
		for _, name := range []string{"products", "users"} {
			fixtureResource(config.Discovery, name).Conditional = []string{"id"}
		}
		if dbType == "postgres" {
			fixtureHotProducts(fixtureResource(config.Discovery, "products"), d)
			if reflect.DeepEqual(cfg.Functions, []up.Function{{Name: "is_hot_product", ReturnType: "boolean"}}) {
				cfg.Functions = nil
			}
		}
		// The upstream fixture names this relation after its target table.
		fixtureResource(config.Discovery, "purchases").Relations = map[string]string{"products": "product_id"}
		config.Extensions = []engine.Extension{fixtureProductDisplay}
		config.Many = fixtureMemberships()
	} else {
		scoped, err := postgres.WithSchemas(context.Background(), pool, "sales", "person", "production", "humanresources", "purchasing")
		if err != nil {
			return nil, err
		}
		d = scoped
		config.Discovery = &engine.Discovery{CompositeReads: true, TableRelationNames: true, Overrides: []engine.Resource{
			{Table: "person", Joins: map[string]engine.Join{"salesperson": {Column: "businessentityid", Table: "salesperson"}}},
			{Table: "businessentityaddress", Joins: map[string]engine.Join{"person": {Column: "businessentityid", Table: "person"}}},
		}}
	}
	fixtureAnalytics(&cfg, &config)
	// The pinned DDL declares this same read-only projection on all three
	// databases (materialized on PostgreSQL). The key is optional upstream.
	if len(cfg.Tables) == 1 && cfg.Tables[0].Name == "hot_products" {
		view := up.Table{Name: "hot_products", Columns: []up.Column{{Name: "product_id", Type: "int", ForeignKey: "products.id"}}}
		key := ""
		if len(cfg.Tables[0].Columns) == 2 {
			key = "product_id"
			view.Columns = append(view.Columns, up.Column{Name: key, Primary: true})
		}
		if reflect.DeepEqual(cfg.Tables[0], view) {
			fixtureHotView(config.Discovery, key)
			cfg.Tables = nil
			cfg.EnableCamelcase = false
		}
	}
	// Accept only named column/direction lists. Additional table options
	// still go through the unsupported-configuration check below.
	var orders orderPresets
	if len(cfg.Tables) == 1 {
		t := cfg.Tables[0]
		if len(t.OrderBy) > 0 && reflect.DeepEqual(t, up.Table{Name: t.Name, OrderBy: t.OrderBy}) {
			orders = orderPresets{t.Name: t.OrderBy}
			cfg.Tables = nil
		}
	}
	if len(cfg.Tables) > 0 && cfg.Tables[0].Type == "json" && fixtureJSONRows(cfg.Tables[0], config.Discovery) {
		cfg.Tables = cfg.Tables[1:]
		if len(cfg.Tables) == 0 {
			cfg.Tables = nil
		}
	}
	// The fixture seeds exactly these two tags. The relationship metadata
	// alone never grants access to an arbitrary table named by a row.
	if len(cfg.Tables) == 1 && cfg.Tables[0].Type == "polymorphic" {
		subject := up.Table{Name: "subject", Type: "polymorphic", Columns: []up.Column{{Name: "subject_id", ForeignKey: "subject_type.id"}}}
		if reflect.DeepEqual(cfg.Tables[0], subject) {
			r := fixtureResource(config.Discovery, "notifications")
			r.Writable = []string{}
			r.Polymorphic = map[string]engine.Polymorphic{"subject": {Kind: "subject_type", ID: "subject_id", Targets: map[string]string{"users": "users", "products": "products"}}}
			cfg.Tables = nil
		}
	}
	// A declared array foreign key replaces the raw key list in both directions.
	if len(cfg.Tables) == 1 && len(cfg.Tables[0].Columns) == 1 {
		t := cfg.Tables[0]
		col := t.Columns[0]
		target, ok := strings.CutSuffix(col.ForeignKey, ".id")
		if ok && target != "" && reflect.DeepEqual(t, up.Table{Name: t.Name, Columns: []up.Column{{Name: col.Name, Array: true, ForeignKey: col.ForeignKey}}}) {
			columns, err := catalog.TableColumns(context.Background(), pool, d, target)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(columns, func(c catalog.Column) bool { return c.Name == "id" && c.Primary }) {
				a := engine.Array{Table: target}
				if dbType != "postgres" {
					a.Type = gql.Int
				}
				r := fixtureResource(config.Discovery, t.Name)
				if r.Arrays == nil {
					r.Arrays = map[string]engine.Array{}
				}
				r.Arrays[col.Name] = a
				cfg.Tables = nil
			}
		}
	}
	// This fixture's declared merge column has two known scalar members.
	// Unregistered JSON columns continue to use whole-document writes.
	if dbType == "postgres" && reflect.DeepEqual(cfg.Tables, []up.Table{{Name: "json_merge_items", Columns: []up.Column{{Name: "doc", MergeOnUpdate: true}}}}) {
		fixtureResource(config.Discovery, "json_merge_items").JSONKeys = fixtureJSONKeys("json_merge_items")
		cfg.Tables = nil
	}
	// Native PostgreSQL arrays are discovered automatically. Accept only
	// plain array flags and verify every declared column against introspection.
	var arrays []up.Table
	if dbType == "postgres" && len(cfg.Tables) > 0 {
		arrays = cfg.Tables
		cfg.Tables = nil
		for _, t := range arrays {
			if len(t.Columns) == 0 || !reflect.DeepEqual(t, up.Table{Name: t.Name, Columns: t.Columns}) {
				cfg.Tables = arrays
				break
			}
			for _, col := range t.Columns {
				if !reflect.DeepEqual(col, up.Column{Name: col.Name, Array: true}) {
					cfg.Tables = arrays
					break
				}
			}
		}
	}
	// The upstream read-only fixtures use a single default data source.
	// Keep role and table allowlists exact; reject additional options.
	if src, ok := cfg.Databases["default"]; ok && len(cfg.Databases) == 1 && reflect.DeepEqual(src, up.DatabaseConfig{Type: dbType, ReadOnly: src.ReadOnly}) {
		config.ReadOnly = src.ReadOnly
		cfg.Databases = nil
		if src.ReadOnly && reflect.DeepEqual(cfg.Roles, []up.Role{{Name: "user", Tables: []up.RoleTable{{Name: "users"}}}}) {
			if reflect.DeepEqual(cfg.Tables, []up.Table{{Name: "users"}}) {
				cfg.Tables = nil
			}
			cfg.Roles = nil
			fixtureResource(config.Discovery, "users").Name = "users"
			config.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if ctx.Value(up.UserIDKey) == nil || a.Resource != "users" {
					return engine.Grant{}, engine.ErrResourceNotFound
				}
				return engine.Grant{}, nil
			}
		}
	}
	if config.Policy == nil && !fixtureInsertPreset(&cfg, &config) && !fixtureRelated(&cfg, &config) && !fixtureRanges(&cfg, &config, d) {
		config.Policy = fixturePolicy(&cfg, config.Discovery)
	}
	// Only the numeric price parameter is configured in the pinned V01 examples.
	var price json.Number
	if len(cfg.Vars) == 1 {
		raw := jsontext.Value(cfg.Vars["product_price"])
		if raw.Kind() == '0' && raw.IsValid() {
			price = json.Number(raw)
			cfg.Vars = nil
		}
	}
	// Reject a host configuration that was never mapped. A false-positive
	// pass from running a role test with an unrestricted policy is worse than a gap.
	if len(opts) != 0 || !reflect.ValueOf(cfg).IsZero() {
		var keys []string
		for i := range reflect.ValueOf(cfg).NumField() {
			field := reflect.ValueOf(cfg).Field(i)
			if !field.IsZero() {
				keys = append(keys, reflect.TypeOf(cfg).Field(i).Name)
			}
		}
		reason := "unmapped upstream configuration: " + strings.Join(keys, ",")
		auditEvent(reason)
		return nil, errors.New(reason)
	}
	if conf.EnableSchema {
		version := catalog.Version{Source: dbType, Revision: upstreamCommit}
		var err error
		if conf.Production {
			var raw []byte
			raw, err = files.fs.Get("db.ddl")
			if err == nil {
				config.Catalog, err = version.Restore(pool, d, raw)
			}
		} else {
			var raw []byte
			raw, err = version.Capture(context.Background(), pool, d)
			if err == nil {
				err = files.fs.Put("db.ddl", raw)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	c, err := buildCandidate(pool, d, config, arrays, orders)
	if err == nil {
		c.price = price
		if files != nil && conf.Production {
			c.registries, err = files.load(c.api)
			if err != nil {
				c.Close()
				return nil, err
			}
		} else if !conf.DisableAllowList {
			c.record = files
		}
	}
	return c, err
}

func buildCandidate(pool *sql.DB, d catalog.Dialect, config engine.Config, arrays []up.Table, orders orderPresets) (*candidate, error) {
	e, err := engine.New(context.Background(), pool, d, config)
	if err != nil {
		return nil, err
	}
	s, err := discover(context.Background(), e)
	if err != nil {
		return nil, err
	}
	for _, t := range arrays {
		for _, col := range t.Columns {
			field, ok := inputField(s[strcase.ToPascal(t.Name)+"Where"].InputFields, col.Name)
			if !ok || !strings.HasSuffix(field.Type.base(), "ArrayComparison") {
				return nil, fmt.Errorf("missing native array %s.%s", t.Name, col.Name)
			}
		}
	}
	ctx, close := context.WithCancel(context.Background())
	return &candidate{orders: orders, api: e, schema: s, cancel: close, life: ctx}, nil
}
func (my *candidate) Close() { my.cancel() }

// The pinned examples mix the standalone id shortcut with a price predicate.
// Keep the original predicate and selection. Only the explicit lane normalizes
// the two arguments and gives the optional integer default its GraphQL type.
var pricedProduct = regexp.MustCompile(`^\s*query\s*(?:\(\s*\$product_id\s*=\s*(-?[0-9]+)\s*\)\s*)?\{\s*products\(id:\s*\$product_id,\s*where:\s*\{`)

func (my *candidate) prepare(ctx context.Context, q string, vars json.RawMessage, pages pageBridge) (string, map[string]any, error) {
	var v map[string]any
	if len(vars) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(vars))
		decoder.UseNumber()
		if err := decoder.Decode(&v); err != nil {
			return "", nil, err
		}
	}
	if my.price != "" {
		if v == nil {
			v = map[string]any{}
		}
		v["product_price"] = my.price
	}
	if q != "" && os.Getenv("GRAPHJIN_CASE_LANE") == "explicit" {
		if my.price != "" {
			m := pricedProduct.FindStringSubmatch(q)
			if m == nil {
				return "", nil, errors.New("unsupported configured price query")
			}
			decl := ""
			if m[1] != "" {
				decl = "($product_id:ID!=" + m[1] + ")"
			}
			q = "query " + decl + "{products(where:{id:{eq:$product_id}," + q[len(m[0]):]
		}
		role := "anon"
		if ctx.Value(up.UserIDKey) != nil {
			role = "user"
		}
		x, err := my.translate(q, v, pages, role)
		if err != nil {
			return "", nil, err
		}
		q = x
		if id := ctx.Value(up.UserIDKey); id != nil && strings.Contains(q, "$user_id:") {
			if v == nil {
				v = map[string]any{}
			}
			v["user_id"] = id
		}
	}
	if path := os.Getenv("GRAPHJIN_CASE_DOCUMENTS"); path != "" {
		eventMu.Lock()
		defer eventMu.Unlock()
		out, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return "", nil, err
		}
		err = json.NewEncoder(out).Encode(map[string]any{"query": q, "variables": v})
		closeErr := out.Close()
		if err != nil || closeErr != nil {
			return "", nil, errors.Join(err, closeErr)
		}
	}
	return q, v, nil
}
func (my pageBridge) restore(value any) error {
	if len(my) == 0 {
		return nil
	}
	data, ok := value.(map[string]any)
	if !ok {
		return errors.New("missing page data")
	}
	for key, children := range my {
		rows, ok := data[key].([]any)
		if !ok {
			return errors.New("missing page rows")
		}
		var last any
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok || row[bridgeCursor] == nil {
				return errors.New("missing row cursor")
			}
			if err := children.restore(row); err != nil {
				return err
			}
			last = row[bridgeCursor]
			delete(row, bridgeCursor)
		}
		data[key+"_cursor"] = last
	}
	return nil
}

func (my pageBridge) result(r *gql.Result) (*up.Result, error) {
	if r == nil {
		return &up.Result{}, errors.New("missing result")
	}
	if len(r.Errors) == 0 {
		if err := my.restore(r.Data); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(r.Data)
	// Some upstream assertions print nested json.RawMessage directly, retaining
	// separator spaces. Format the transport without altering strings or numbers.
	if err == nil {
		err = (*jsontext.Value)(&b).Format(jsontext.SpaceAfterColon(true), jsontext.SpaceAfterComma(true), jsontext.PreserveRawStrings(true))
	}
	if len(r.Errors) > 0 {
		err = r.Errors[0]
	}
	if err == nil {
		auditEvent("result")
	}
	return &up.Result{Data: b}, err
}

type queryResult struct {
	*up.Result
	pages []engine.PageInfo
	gaps  []up.NamingGapInfo
}

func (my *queryResult) NamingGaps() []up.NamingGapInfo { return my.gaps }
func (my *queryResult) RootLimits() []engine.PageInfo  { return my.pages }
func (my *queryResult) TruncatedRoots() []engine.PageInfo {
	var full []engine.PageInfo
	for _, p := range my.pages {
		if p.MayBeTruncated() {
			full = append(full, p)
		}
	}
	return full
}
func (my *candidate) GraphQL(c context.Context, q string, vars json.RawMessage, rc *up.RequestConfig) (*queryResult, error) {
	var r queryResult
	c = engine.WithQueryObserver(c, engine.QueryObserver{Page: func(page engine.PageInfo) { r.pages = append(r.pages, page) }, MissingName: func(h engine.NameHint) {
		r.gaps = append(r.gaps, up.NamingGapInfo{Path: h.Path, Table: strcase.ToSnake(h.Table), KeyColumn: strcase.ToSnake(h.Key), NameColumn: strcase.ToSnake(h.Name), Relationship: h.Relationship})
	}})
	data, err := my.GraphQLTx(c, nil, q, vars, rc)
	r.Result = data
	return &r, err
}

// Keep the upstream key in the test client. On a cache hit the HTTP request
// contains only the digest and variables, never a replay of the source text.
func (my *candidate) persisted(ctx context.Context, key, q string, vars json.RawMessage) (*up.Result, error) {
	var hash string
	if q != "" {
		doc, _, err := my.prepare(ctx, q, vars, nil)
		if err != nil {
			return nil, err
		}
		q = doc
		hash = fmt.Sprintf("%x", sha256.Sum256([]byte(q)))
	} else if v, ok := my.apq.Load(key); ok {
		hash = v.(string)
	} else {
		return nil, errors.New("unknown operation key")
	}
	body, err := json.Marshal(map[string]any{"query": q, "variables": vars, "extensions": map[string]any{"persistedQuery": map[string]any{"version": 1, "sha256Hash": hash}}})
	if err != nil {
		return nil, err
	}
	req := httptest.NewRequestWithContext(ctx, "POST", "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	my.api.ServeHTTP(w, req)
	var r gql.Result
	decoder := json.NewDecoder(w.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&r); err != nil {
		return nil, err
	}
	if len(r.Errors) == 0 && q != "" {
		my.apq.Store(key, hash)
	}
	return pageBridge(nil).result(&r)
}

func (my *candidate) GraphQLTx(c context.Context, tx *sql.Tx, q string, vars json.RawMessage, rc *up.RequestConfig) (*up.Result, error) {
	return my.execute(c, tx, q, "", vars, rc)
}

func (my *candidate) execute(c context.Context, tx *sql.Tx, q, name string, vars json.RawMessage, rc *up.RequestConfig) (*up.Result, error) {
	auditEvent("operation")
	api := my.api
	if my.registries != nil || name != "" {
		var err error
		api, err = my.registry(rc)
		if err != nil {
			return &up.Result{}, err
		}
		rc = nil
	}
	if tx == nil && rc != nil && rc.APQKey != "" && reflect.DeepEqual(*rc, up.RequestConfig{APQKey: rc.APQKey}) {
		return my.persisted(c, rc.APQKey, q, vars)
	}
	if rc != nil {
		auditEvent("unmapped upstream request configuration")
		return &up.Result{}, errors.New("unmapped request configuration")
	}
	pages := pageBridge{}
	q, v, err := my.prepare(c, q, vars, pages)
	if err != nil {
		return &up.Result{}, err
	}
	if os.Getenv("GRAPHJIN_CASE_ADVENTUREWORKS") == "1" {
		counter := &queryCounter{Runner: db}
		if tx != nil {
			counter.Runner = tx
		}
		result := api.ExecuteOn(c, counter, q, name, v)
		if len(result.Errors) == 0 && counter.statements != 1 {
			return &up.Result{}, fmt.Errorf("expected one data SQL statement, observed %d", counter.statements)
		}
		return pages.result(result)
	}
	if tx != nil {
		return pages.result(api.ExecuteOn(c, tx, q, name, v))
	}
	r := api.Execute(c, q, name, v)
	if my.record != nil && len(r.Errors) == 0 {
		if err := my.record.save(q); err != nil {
			return nil, err
		}
	}
	return pages.result(r)
}

func (my *candidate) GraphQLByName(ctx context.Context, name string, vars json.RawMessage, rc *up.RequestConfig) (*up.Result, error) {
	return my.execute(ctx, nil, "", name, vars, rc)
}

type member struct {
	Result chan *up.Result
	cancel context.CancelFunc
}

func (my *member) Unsubscribe() { my.cancel() }
func (my *candidate) Subscribe(c context.Context, q string, vars json.RawMessage, rc *up.RequestConfig) (*member, error) {
	auditEvent("operation")
	api := my.api
	if my.registries != nil {
		var err error
		api, err = my.registry(rc)
		if err != nil {
			return nil, err
		}
		rc = nil
	}
	if rc != nil {
		auditEvent("unmapped upstream request configuration")
		return nil, errors.New("unmapped request configuration")
	}
	pages := pageBridge{}
	q, v, err := my.prepare(c, q, vars, pages)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(c)
	stop := context.AfterFunc(my.life, cancel)
	ch, err := api.Subscribe(ctx, q, "", v)
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	m := &member{make(chan *up.Result), cancel}
	go func() {
		defer stop()
		defer cancel()
		defer close(m.Result)
		record := my.record
		for r := range ch {
			resp, err := pages.result(r)
			if err != nil {
				auditEvent("subscription error: " + err.Error())
				return
			}
			if record != nil {
				if err := record.save(q); err != nil {
					auditEvent("subscription registration failed")
					return
				}
				record = nil
			}
			select {
			case m.Result <- resp:
			case <-ctx.Done():
				return
			}
		}
	}()
	return m, nil
}

// The upstream examples call this Snowflake-only diagnostic after an error.
func logSnowflakeQueryFailure(*candidate, string, json.RawMessage, error) {}
