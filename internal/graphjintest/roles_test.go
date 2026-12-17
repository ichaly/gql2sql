package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	up "github.com/dosco/graphjin/core/v3"
	"github.com/ettle/strcase"
)

// Map only the bounded subset of the fixture grammar. No configuration
// fragment is interpolated into SQL or accepted as a client variable.
var (
	upperID    = regexp.MustCompile(`^\{\s*id:\s*\{\s*lte:\s*(-?\d+)\s*\}\s*\}$`)
	betweenIDs = regexp.MustCompile(`^\{\s*and:\s*\[\s*\{\s*id:\s*\{\s*gte:\s*(-?\d+)\s*\}\s*\},\s*\{\s*id:\s*\{\s*lte:\s*(-?\d+)\s*\}\s*\}\s*\]\s*\}$`)
	matchID    = regexp.MustCompile(`^id (=|<) (\d+)$`)
)

func roleRange(filter string) (engine.ReadRange, bool) {
	r := engine.ReadRange{Min: math.MinInt64}
	var err error
	switch {
	case upperID.MatchString(filter):
		r.Max, err = strconv.ParseInt(upperID.FindStringSubmatch(filter)[1], 10, 64)
	case betweenIDs.MatchString(filter):
		bounds := betweenIDs.FindStringSubmatch(filter)
		r.Min, err = strconv.ParseInt(bounds[1], 10, 64)
		if err == nil {
			r.Max, err = strconv.ParseInt(bounds[2], 10, 64)
		}
	default:
		return r, false
	}
	return r, err == nil && r.Min <= r.Max
}

// Lower single-source grants to the same bounded role rules. Reject extra
// source options and mixed role definitions before consuming any settings.
func sourceRoles(cfg *up.Config) []up.Role {
	if len(cfg.Sources) != 1 || cfg.Identity.RoleMode != up.RoleModeUnion || cfg.RolesQuery != "" {
		return nil
	}
	src := cfg.Sources[0]
	grants := src.Access.Grants
	if len(grants) != len(cfg.Roles) || !reflect.DeepEqual(src, up.SourceConfig{Name: up.DefaultDBName, Kind: "database", Type: dbType, Default: true, Access: up.SourceAccessConfig{Read: up.AccessModeAdmin, Grants: grants}}) {
		return nil
	}
	roles := make([]up.Role, len(grants))
	for i, g := range grants {
		if len(g.Tables) != 1 || !reflect.DeepEqual(cfg.Roles[i], up.Role{Name: g.Role}) || !reflect.DeepEqual(g, up.SourceAccessGrant{Role: g.Role, Tables: g.Tables}) {
			return nil
		}
		t := g.Tables[0]
		if !reflect.DeepEqual(t, up.SourceAccessGrantTable{Name: t.Name, Columns: t.Columns, Filter: t.Filter}) {
			return nil
		}
		q := &up.Query{Columns: t.Columns, Filters: []string{t.Filter}}
		roles[i] = up.Role{Name: g.Role, Tables: []up.RoleTable{{Name: t.Name, Query: q}}}
	}
	return roles
}

func fixtureRanges(cfg *up.Config, c *engine.Config, d catalog.Dialect) bool {
	mode := cfg.Identity.RoleMode
	roles := cfg.Roles
	if cfg.Sources != nil {
		roles = sourceRoles(cfg)
	}
	if len(roles) < 2 || mode != up.RoleModeFirst && mode != up.RoleModeUnion {
		return false
	}
	type rule struct {
		name, op string
		id       int64
		interval engine.ReadRange
	}
	var rules []rule
	var table string
	for _, role := range roles {
		if role.Name == "" || len(role.Tables) != 1 {
			return false
		}
		t := role.Tables[0]
		q := t.Query
		if t.Name == "" || table != "" && table != t.Name || q == nil || len(q.Filters) != 1 || len(q.Columns) == 0 ||
			!reflect.DeepEqual(t, up.RoleTable{Name: t.Name, Query: &up.Query{Filters: q.Filters, Columns: q.Columns}}) {
			return false
		}
		table = t.Name
		interval, ok := roleRange(q.Filters[0])
		if !ok {
			return false
		}
		interval.Columns = q.Columns
		r := rule{name: role.Name, interval: interval}
		if cfg.RolesQuery != "" {
			m := matchID.FindStringSubmatch(role.Match)
			if m == nil {
				return false
			}
			var err error
			r.op = m[1]
			r.id, err = strconv.ParseInt(m[2], 10, 64)
			if err != nil {
				return false
			}
		} else if role.Match != "" {
			return false
		}
		rules = append(rules, r)
	}
	if cfg.RolesQuery != "" {
		// Both pinned identity lookups select the authenticated user's id.
		switch strings.Join(strings.Fields(cfg.RolesQuery), " ") {
		case "query { users(id: $user_id) { id } }", "SELECT * FROM users WHERE id = $user_id":
		default:
			return false
		}
		c.Authenticate = func(ctx context.Context, runner engine.Runner) (context.Context, error) {
			id := ctx.Value(up.UserIDKey)
			if id == nil {
				return ctx, nil
			}
			rows, err := runner.QueryContext(ctx, "SELECT id FROM users WHERE id = "+d.Bind(1), id)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			if !rows.Next() {
				return nil, rows.Err()
			}
			var user int64
			if err := rows.Scan(&user); err != nil {
				return nil, err
			}
			var roles []string
			for _, r := range rules {
				if r.op == "=" && user == r.id || r.op == "<" && user < r.id {
					roles = append(roles, r.name)
				}
			}
			return context.WithValue(ctx, up.IdentityRolesKey, roles), nil
		}
	}
	fixtureResource(c.Discovery, table).Name = table
	c.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if a.Resource != table || a.Custom || ctx.Value(up.UserIDKey) == nil {
			return engine.Grant{}, errors.New("no matching role")
		}
		names, _ := ctx.Value(up.IdentityRolesKey).([]string)
		var ranges engine.ReadRanges
		for _, r := range rules {
			if slices.Contains(names, r.name) {
				ranges = append(ranges, r.interval)
				if mode == up.RoleModeFirst {
					break
				}
			}
		}
		if len(ranges) == 0 {
			return engine.Grant{}, errors.New("no matching role")
		}
		return engine.Grant{Match: map[string]any{"id": ranges}}, nil
	}
	cfg.Identity.RoleMode = ""
	cfg.Roles = nil
	cfg.Sources = nil
	cfg.RolesQuery = ""
	return true
}

func TestRangeRoleMapping(t *testing.T) {
	for _, bad := range []string{"filter", "limit", "mutation", "identity", "match", "query"} {
		var cfg up.Config
		cfg.Identity.RoleMode = up.RoleModeUnion
		for _, name := range []string{"reader", "member"} {
			if err := cfg.AddRoleTable(name, "products", up.Query{Columns: []string{"id"}, Filters: []string{"{ id: { lte: 2 } }"}}); err != nil {
				t.Fatal(err)
			}
		}
		last := &cfg.Roles[1]
		table := &last.Tables[0]
		switch bad {
		case "filter":
			table.Query.Filters[0] += " { active: true }"
		case "limit":
			table.Query.Limit = 1
		case "mutation":
			table.Update = &up.Update{}
		case "identity":
			cfg.Identity.RoleMode = "unknown"
		case "match":
			last.Match = "id = 1"
		case "query":
			cfg.RolesQuery = "SELECT id FROM users"
			for i := range cfg.Roles {
				cfg.Roles[i].Match = "id = 1"
			}
		}
		c := engine.Config{Discovery: &engine.Discovery{}}
		if fixtureRanges(&cfg, &c, nil) || len(cfg.Roles) != 2 || c.Policy != nil || c.Authenticate != nil {
			t.Fatalf("partial mapping: %s", bad)
		}
	}
}

func TestSourceRanges(t *testing.T) {
	var cfg up.Config
	cfg.Identity.RoleMode = up.RoleModeUnion
	src := up.SourceConfig{Name: up.DefaultDBName, Kind: "database", Type: dbType, Default: true, Access: up.SourceAccessConfig{Read: up.AccessModeAdmin}}
	for _, role := range []string{"finance", "sales"} {
		cfg.Roles = append(cfg.Roles, up.Role{Name: role})
		src.Access.Grants = append(src.Access.Grants, up.SourceAccessGrant{Role: role, Tables: []up.SourceAccessGrantTable{{Name: "products", Columns: []string{"id"}, Filter: "{ id: { lte: 2 } }"}}})
	}
	cfg.Sources = []up.SourceConfig{src}
	valid := cfg
	c := engine.Config{Discovery: &engine.Discovery{}}
	if !fixtureRanges(&valid, &c, nil) || valid.Sources != nil || !reflect.DeepEqual(valid, up.Config{}) {
		t.Fatal("unmapped grants")
	}
	for _, bad := range []string{"block", "related", "extra", "role", "mode"} {
		g := &cfg.Sources[0].Access.Grants[1]
		original := g.Tables[0]
		switch bad {
		case "block":
			g.Tables[0].Block = true
		case "related":
			g.Tables[0].IgnoreRelatedLimits = true
		case "extra":
			g.Tables = append(g.Tables, original)
		case "role":
			g.Role = "unknown"
		case "mode":
			cfg.Sources[0].Access.Read = up.AccessModeAuthenticated
		}
		if sourceRoles(&cfg) != nil {
			t.Fatalf("accepted unmapped option %s", bad)
		}
		g.Tables = []up.SourceAccessGrantTable{original}
		g.Role = "sales"
	}
}

// Authenticated sources can carry a role's own filters to referencing
// tables. Only one effective role is supported by this fixture adapter.
func fixtureRelated(cfg *up.Config, c *engine.Config) bool {
	if len(cfg.Sources) != 1 || cfg.RolesQuery != "" || cfg.Identity.RoleMode != "" {
		return false
	}
	src := cfg.Sources[0]
	grants := src.Access.Grants
	if len(grants) == 0 || len(grants) != len(cfg.Roles) || !reflect.DeepEqual(src, up.SourceConfig{Name: up.DefaultDBName, Kind: "database", Type: dbType, Default: true, Access: up.SourceAccessConfig{Read: up.AccessModeAuthenticated, Grants: grants}}) {
		return false
	}
	type rule struct {
		block, ignore bool
		ranges        engine.ReadRanges
	}
	rules := map[string]map[string]rule{}
	tables := map[string]bool{}
	for i, g := range grants {
		if g.Role == "" || rules[g.Role] != nil || !reflect.DeepEqual(cfg.Roles[i], up.Role{Name: g.Role}) || !reflect.DeepEqual(g, up.SourceAccessGrant{Role: g.Role, Tables: g.Tables}) {
			return false
		}
		byTable := map[string]rule{}
		for _, t := range g.Tables {
			if _, dup := byTable[t.Name]; dup || t.Name == "" || !reflect.DeepEqual(t, up.SourceAccessGrantTable{Name: t.Name, Block: t.Block, IgnoreRelatedLimits: t.IgnoreRelatedLimits, Filter: t.Filter}) || t.Block && (t.Filter != "" || t.IgnoreRelatedLimits) {
				return false
			}
			r := rule{block: t.Block, ignore: t.IgnoreRelatedLimits}
			if t.Filter != "" {
				interval, ok := roleRange(t.Filter)
				if !ok {
					return false
				}
				r.ranges = engine.ReadRanges{interval}
			}
			byTable[t.Name] = r
			tables[t.Name] = true
		}
		rules[g.Role] = byTable
	}
	for table := range tables {
		fixtureResource(c.Discovery, table).Name = table
	}
	c.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		names, _ := ctx.Value(up.IdentityRolesKey).([]string)
		if ctx.Value(up.UserIDKey) == nil || len(names) != 1 || a.Custom || a.Action != "list" && a.Action != "get" && a.Action != "stats" && a.Action != "count" {
			return engine.Grant{}, errors.New("unauthorized")
		}
		rule := rules[names[0]][a.Resource]
		if rule.block && !a.Related {
			return engine.Grant{}, engine.ErrResourceNotFound
		}
		grant := engine.Grant{Inherit: !rule.ignore && !rule.block}
		if rule.ranges != nil {
			grant.Match = map[string]any{"id": rule.ranges}
		}
		return grant, nil
	}
	cfg.Sources = nil
	cfg.Roles = nil
	return true
}

func TestRelatedRuleMapping(t *testing.T) {
	for _, tables := range [][]up.SourceAccessGrantTable{
		{{Name: "items", Filter: "{ active: true }"}},
		{{Name: "items", Block: true, IgnoreRelatedLimits: true}},
		{{Name: "items", Block: true, Filter: "{ id: { lte: 2 } }"}},
		{{Name: "items", Columns: []string{"id"}}},
		{{Name: "items"}, {Name: "items", IgnoreRelatedLimits: true}},
	} {
		var cfg up.Config
		cfg.Roles = []up.Role{{Name: "staff"}}
		cfg.Sources = []up.SourceConfig{{Name: up.DefaultDBName, Type: dbType, Kind: "database", Default: true, Access: up.SourceAccessConfig{Read: up.AccessModeAuthenticated, Grants: []up.SourceAccessGrant{{Role: "staff", Tables: tables}}}}}
		c := engine.Config{Discovery: &engine.Discovery{}}
		if fixtureRelated(&cfg, &c) || len(cfg.Sources) == 0 || len(cfg.Roles) == 0 || len(c.Discovery.Overrides) != 0 || c.Policy != nil {
			t.Fatalf("partially mapped %+v", tables)
		}
	}
}

// Translate a single trusted insert preset. Other role options must not
// silently disappear when mapping a fixture to the public schema.
func fixtureInsertPreset(cfg *up.Config, c *engine.Config) bool {
	if len(cfg.Roles) != 1 || len(cfg.Roles[0].Tables) != 1 {
		return false
	}
	t := cfg.Roles[0].Tables[0]
	if t.Name == "" || t.Insert == nil || len(t.Insert.Presets) != 1 {
		return false
	}
	want := up.Role{Name: "user", Tables: []up.RoleTable{{Name: t.Name, Insert: &up.Insert{Presets: t.Insert.Presets}}}}
	if !reflect.DeepEqual(cfg.Roles[0], want) {
		return false
	}
	var column string
	for name, value := range t.Insert.Presets {
		if name == "" || value != "$user_id" {
			return false
		}
		column = name
	}
	if cfg.EnableCamelcase {
		column = strcase.ToSnake(column)
	}
	r := fixtureResource(c.Discovery, t.Name)
	r.Name = t.Name
	r.Presets = []string{column}
	cfg.EnableCamelcase = false
	cfg.Roles = nil
	c.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		id := ctx.Value(up.UserIDKey)
		if id != nil && !a.Custom {
			switch a.Action {
			case "get", "list":
				return engine.Grant{}, nil
			case "create":
				if a.Resource == t.Name {
					return engine.Grant{Match: map[string]any{column: id}}, nil
				}
			}
		}
		return engine.Grant{}, errors.New("insert preset denied")
	}
	return true
}

func TestInsertPreset(t *testing.T) {
	for _, ins := range []up.Insert{
		{Presets: map[string]string{"ownerId": "$user_id"}},
		{Presets: map[string]string{"ownerId": "$input"}},
		{Presets: map[string]string{"ownerId": "$user_id"}, Block: true},
	} {
		cfg := up.Config{EnableCamelcase: true}
		if err := cfg.AddRoleTable("user", "notes", ins); err != nil {
			t.Fatal(err)
		}
		c := engine.Config{Discovery: &engine.Discovery{}}
		ok := fixtureInsertPreset(&cfg, &c)
		if ins.Block || ins.Presets["ownerId"] != "$user_id" {
			if ok || len(cfg.Roles) == 0 || c.Policy != nil {
				t.Fatal("accepted unsupported preset")
			}
			continue
		}
		if !ok || !slices.Equal(c.Discovery.Overrides[0].Presets, []string{"owner_id"}) {
			t.Fatal("missing fixed column")
		}
		a := engine.Access{Resource: "notes", Action: "create"}
		if _, err := c.Policy(t.Context(), a); err == nil {
			t.Fatal("anonymous insert accepted")
		}
		ctx := context.WithValue(t.Context(), up.UserIDKey, 3)
		g, err := c.Policy(ctx, a)
		if err != nil || g.Match["owner_id"] != 3 {
			t.Fatal(g, err)
		}
		a.Action = "update"
		if _, err := c.Policy(ctx, a); err == nil {
			t.Fatal("insert grant allowed update")
		}
	}
}

// The pinned self-service queries expose users as me. The short form
// limits the unique id to one row. Neither form grants writes.
func fixtureCurrentUser(cfg up.Config) (engine.Config, bool) {
	if len(cfg.Tables) != 1 || !reflect.DeepEqual(cfg.Tables[0], up.Table{Name: "me", Table: "users"}) {
		return engine.Config{}, false
	}
	for _, rule := range []up.Query{
		{Filters: []string{"{ id: { eq: $user_id } }"}},
		{Filters: []string{"{ id: $user_id }"}, Limit: 1},
	} {
		if reflect.DeepEqual(cfg, up.Config{Tables: cfg.Tables, Roles: []up.Role{{Name: "user", Tables: []up.RoleTable{{Name: "me", Query: &rule}}}}}) {
			return currentUserConfig(), true
		}
	}
	return engine.Config{}, false
}

func currentUserConfig() engine.Config {
	return engine.Config{
		NumericScalars: true,
		Resources: []engine.Resource{
			{Name: "User", Table: "users", PublicName: "me", Fields: []string{"id", "email"}, Operations: []string{"list"}},
			{Name: "Product", Table: "products", Fields: []string{"id", "owner_id"}, Relations: map[string]string{"owner": "owner_id"}, Operations: []string{"list"}},
		},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			id, ok := ctx.Value(up.UserIDKey).(int)
			if ok && a.Action == "list" {
				switch a.Resource {
				case "User":
					return engine.Grant{Match: map[string]any{"id": id}}, nil
				case "Product":
					return engine.Grant{Inherit: true}, nil
				}
			}
			return engine.Grant{}, errors.New("unavailable")
		},
	}
}

func TestCurrentUserMapping(t *testing.T) {
	for _, q := range []up.Query{
		{Filters: []string{"{ id: { eq: $user_id } }"}},
		{Filters: []string{"{ id: $user_id }"}, Limit: 1},
	} {
		cfg := up.Config{Tables: []up.Table{{Name: "me", Table: "users"}}}
		if err := cfg.AddRoleTable("user", "me", q); err != nil {
			t.Fatal(err)
		}
		if _, ok := fixtureCurrentUser(cfg); !ok {
			t.Fatal("self filter rejected")
		}
		cfg.Roles[0].Tables[0].Query.Block = true
		if _, ok := fixtureCurrentUser(cfg); ok {
			t.Fatal("blocked role widened")
		}
	}
}

// The two pinned rules read the same flag by trusted primary key. Never execute
// configuration text or accept additional grants through this mapping.
func accountRule(cfg up.Config) bool {
	var match string
	switch strings.Join(strings.Fields(cfg.RolesQuery), " ") {
	case "SELECT * FROM users WHERE id = $user_id":
		match = "disabled = true"
	case "query { users(id: $user_id) { disabled } }":
		match = "disabled = true or disabled = 1"
	default:
		return false
	}
	return reflect.DeepEqual(cfg, up.Config{RolesQuery: cfg.RolesQuery, Roles: []up.Role{{
		Name: "disabled_user", Match: match,
		Tables: []up.RoleTable{{Name: "users", Query: &up.Query{Block: true}}},
	}}})
}

type accountEnabled struct{}

func accountConfig(ctx context.Context, pool *sql.DB, d catalog.Dialect) (engine.Config, error) {
	const status = `query($id:ID!){users(id:$id){disabled}}`
	lookup, err := engine.New(ctx, pool, d, engine.Config{
		Documents: []string{status},
		Resources: []engine.Resource{{Name: "User", Table: "users", Fields: []string{"id", "disabled"}, Operations: []string{"get"}}},
		Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
	})
	if err != nil {
		return engine.Config{}, err
	}
	return engine.Config{
		NumericScalars: true, Refresh: 20 * time.Millisecond,
		Resources: []engine.Resource{{Name: "User", Table: "users", Fields: []string{"id", "full_name", "email"}, Operations: []string{"list"}}},
		Authenticate: func(ctx context.Context, runner engine.Runner) (context.Context, error) {
			id, ok := ctx.Value(up.UserIDKey).(int)
			if !ok {
				return context.WithValue(ctx, accountEnabled{}, false), nil
			}
			r := lookup.ExecuteOn(ctx, runner, status, "", map[string]any{"id": id})
			if len(r.Errors) > 0 {
				return nil, r.Errors[0]
			}
			rows := r.Data.(map[string]any)["users"].([]any)
			enabled := len(rows) == 1 && rows[0].(map[string]any)["disabled"] == false
			return context.WithValue(ctx, accountEnabled{}, enabled), nil
		},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(accountEnabled{}) != true || a.Resource != "User" || a.Action != "list" {
				return engine.Grant{}, errors.New("account unavailable")
			}
			return engine.Grant{}, nil
		},
	}, nil
}

func TestAccountRule(t *testing.T) {
	for _, tc := range []struct{ query, match string }{
		{"SELECT * FROM users WHERE id = $user_id", "disabled = true"},
		{"query {\nusers(id: $user_id) { disabled }\n}", "disabled = true or disabled = 1"},
	} {
		fixture := func() up.Config {
			cfg := up.Config{RolesQuery: tc.query, Roles: []up.Role{{Name: "disabled_user", Match: tc.match}}}
			if err := cfg.AddRoleTable("disabled_user", "users", up.Query{Block: true}); err != nil {
				t.Fatal(err)
			}
			return cfg
		}
		if !accountRule(fixture()) {
			t.Fatal(tc)
		}
		for _, mutate := range []func(*up.Config){
			func(c *up.Config) { c.RolesQuery += " LIMIT 1" },
			func(c *up.Config) { c.Roles[0].Match = "disabled = false" },
			func(c *up.Config) { c.Roles[0].Tables[0].Query.Block = false },
			func(c *up.Config) { c.Roles[0].Tables[0].Name = "products" },
			func(c *up.Config) { c.Roles = append(c.Roles, up.Role{Name: "other"}) },
		} {
			bad := fixture()
			mutate(&bad)
			if accountRule(bad) {
				t.Fatal("accepted altered account rule")
			}
		}
	}
}

// TestMutiSchema selects exactly one role-qualified table. The request can
// confirm that binding, but it cannot select a namespace for the connection.
func schemaRule(cfg up.Config) (up.RoleTable, bool) {
	if len(cfg.Roles) != 1 || len(cfg.Roles[0].Tables) != 1 {
		return up.RoleTable{}, false
	}
	table := cfg.Roles[0].Tables[0]
	if table.Schema == "" || table.Name == "" {
		return up.RoleTable{}, false
	}
	want := up.RoleTable{Name: table.Name, Schema: table.Schema, Query: &up.Query{Filters: []string{`{ colUMN_12: { is_null: true } }`}, Limit: 1}}
	return table, reflect.DeepEqual(cfg, up.Config{Roles: []up.Role{{Name: "user", Tables: []up.RoleTable{want}}}})
}

func schemaCandidate(pool *sql.DB, t up.RoleTable) (*candidate, error) {
	d, err := postgres.WithSchemas(context.Background(), pool, t.Schema)
	if err != nil {
		return nil, err
	}
	c, err := buildCandidate(pool, d, engine.Config{
		DefaultLimit: t.Query.Limit, MaxLimit: t.Query.Limit, NumericScalars: true,
		Resources: []engine.Resource{{Name: "Scoped", Table: t.Name, Fields: []string{"id", "column1", "column2", "column3", "colUMN_13"}, Operations: []string{"list"}}},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(up.UserIDKey) == nil || a.Action != "list" || a.Resource != "Scoped" {
				return engine.Grant{}, errors.New("unavailable")
			}
			return engine.Grant{Match: map[string]any{"colUMN_12": nil}}, nil
		},
	}, nil, nil)
	if err == nil {
		c.namespace = t.Schema
	}
	return c, err
}

// The upstream fixture is empty. Add a filtered row and two visible rows
// beside a decoy table, so neither dropping the filter nor a wrong namespace passes.
func checkSchemaRule(t *testing.T, pool *sql.DB) {
	ctx := t.Context()
	for _, ns := range []string{"scope_a", "scope_b"} {
		if _, err := pool.ExecContext(ctx, "CREATE SCHEMA "+ns); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := pool.Exec("DROP SCHEMA " + ns + " CASCADE"); err != nil {
				t.Error(err)
			}
		}()
		if _, err := pool.ExecContext(ctx, `CREATE TABLE `+ns+`.test_table_12_3(id bigint primary key,column1 text,column2 text,column3 text,"colUMN_12" text,"colUMN_13" bigint)`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.ExecContext(ctx, `INSERT INTO scope_a.test_table_12_3(id,"colUMN_12","colUMN_13") VALUES(1,'hidden',11),(2,NULL,22),(3,NULL,33);INSERT INTO scope_b.test_table_12_3(id,"colUMN_13") VALUES(2,99)`); err != nil {
		t.Fatal(err)
	}
	var cfg up.Config
	if err := cfg.AddRoleTable("user", "scope_a.test_table_12_3", up.Query{Filters: []string{`{ colUMN_12: { is_null: true } }`}, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	table, ok := schemaRule(cfg)
	if !ok {
		t.Fatal("unrecognized scoped role")
	}
	c, err := schemaCandidate(pool, table)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	const doc = `{test_table_12_3(order_by:{id:asc}) @schema(name:"scope_a"){id colUMN_13}}`
	for _, bad := range []string{strings.Replace(doc, "scope_a", "scope_b", 1), strings.Replace(doc, `@schema(name:"scope_a")`, "", 1)} {
		if _, err := c.translate(bad, nil, nil, "user"); err == nil {
			t.Fatal("accepted invalid namespace")
		}
	}
	q, err := c.translate(doc, nil, nil, "user")
	if err != nil {
		t.Fatal(err)
	}
	counter := &queryCounter{Runner: pool}
	if r := c.api.ExecuteOn(ctx, counter, q, "", nil); len(r.Errors) == 0 || counter.statements != 0 {
		t.Fatal("anonymous query", r, counter.statements)
	}
	var id, ref int
	if err := pool.QueryRowContext(ctx, `SELECT id,"colUMN_13" FROM scope_a.test_table_12_3 WHERE "colUMN_12" IS NULL ORDER BY id LIMIT 1`).Scan(&id, &ref); err != nil {
		t.Fatal(err)
	}
	r := c.api.ExecuteOn(context.WithValue(ctx, up.UserIDKey, 1), counter, q, "", nil)
	got, err := json.Marshal(r.Data)
	want := fmt.Appendf(nil, `{"test_table_12_3":[{"id":%d,"colUMN_13":%d}]}`, id, ref)
	if len(r.Errors) > 0 || counter.statements != 1 || result(got, err, want).status != "matched" {
		t.Fatal(q, r.Errors, counter.statements, string(got))
	}
	cfg.Roles[0].Tables[0].Query.Limit = 2
	if _, ok := schemaRule(cfg); ok {
		t.Fatal("accepted different role limit")
	}
}

func checkDenied(t *testing.T, api *engine.Engine, ctx context.Context, db engine.Runner, doc string, vars map[string]any, statements int) {
	t.Helper()
	counter := &queryCounter{Runner: db}
	r := api.ExecuteOn(ctx, counter, doc, "", vars)
	if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil || counter.statements != statements {
		t.Fatal(doc, r, counter.statements)
	}
}

func checkAggregatePolicy(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	var name string
	if err := db.QueryRowContext(ctx, "SELECT name FROM products WHERE id=1").Scan(&name); err != nil || name != "Product 1" {
		t.Fatal(name, err)
	}
	for _, functions := range []bool{false, true} {
		q := up.Query{DisableFunctions: functions}
		if !functions {
			q.Columns = []string{"id", "name"}
		}
		cfg := up.Config{}
		if err := cfg.AddRoleTable("anon", "products", q); err != nil {
			t.Fatal(err)
		}
		discovery := &engine.Discovery{}
		policy := fixturePolicy(&cfg, discovery)
		if policy == nil {
			t.Fatal("missing aggregate policy")
		}
		api, err := engine.New(ctx, db, d, engine.Config{Discovery: discovery, Policy: policy, NumericScalars: true})
		if err != nil {
			t.Fatal(err)
		}
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		checkListResult(t, db, api, "allowed", `{products(id:1){id name}}`, nil, map[string]any{"products": []map[string]any{{"id": 1, "name": name}}})
		names := []string{"Example_queryWithAggregationBlockedColumn", "Example_queryWithExprRoleAllowlist"}
		if functions {
			names = []string{"Example_queryWithFunctionsBlocked"}
		}
		for _, fn := range names {
			op := explicitSample(t, schema, cases, fn)
			checkDenied(t, api, ctx, db, op.query, nil, 0)
			cases.verified(t, fn)
		}
	}
}
