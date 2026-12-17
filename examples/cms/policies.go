package main

import (
	"cmp"

	"database/sql"
	"iter"
	"maps"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/cms"
)

// Roles and accounts use the same optimistic, tenant-scoped membership mutation
// as other many-to-many relationships. The two link tables keep real foreign keys.
func registerPolicies(cfg *engine.Config, collections map[string]cms.Collection, d catalog.Dialect) {
	fields := []string{"id", "policy_name", "owner_kind", "account_id", "role_id", "policy_id", "sort"}
	cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "app_access_rules", View: &engine.View{Key: "id"},
		Joins:  map[string]engine.Join{"policy": {Table: "app_policies", Column: "policy_id"}, "role": {Table: "app_roles", Column: "role_id"}, "account": {Table: "app_accounts", Column: "account_id"}},
		Fields: fields, Search: engine.Search{CrossField: true, Columns: fields}})
	collections["app_access_rules"] = cms.Collection{Actions: []string{"createAccessRules", "updateAccessRules"}, DeleteAction: "deleteAccessRules", Zh: "访问规则", En: "Access rules", Display: "policy_name", Fields: map[string]cms.Label{
		"owner_kind":  {Zh: "主体类型", En: "Assign to", Options: []string{"role", "account", "public"}},
		"policy_name": {Zh: "访问策略", En: "Policy"}, "account_id": {Zh: "账号", En: "Account"}, "role_id": {Zh: "角色编号", En: "Role ID"}, "policy_id": {Zh: "策略编号", En: "Policy ID"}, "sort": {Zh: "排序值", En: "Sort order"},
	}}
	registerRuleActions(cfg, d)
	for _, owner := range []string{"role", "account"} {
		title := cms.Label{Zh: "角色", En: "Role"}
		if owner == "account" {
			title = cms.Label{Zh: "账号", En: "Account"}
		}
		table := "app_" + owner + "_policies"
		cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: table, Writable: []string{"sort"}, Operations: []string{"get", "list", "count", "update"}})
		collections[table] = cms.Collection{Zh: title.Zh + "策略关联", En: title.En + " policy links", Display: owner + "_id", Fields: map[string]cms.Label{
			owner + "_id": title, "policy_id": {Zh: "访问策略", En: "Policy"}, "sort": {Zh: "排序值", En: "Sort order"},
		}}
		cfg.Many = append(cfg.Many, engine.Many{
			Table: table, Tenant: "tenant_id", Set: "set" + strings.ToUpper(owner[:1]) + owner[1:] + "Policies",
			From: engine.End{Table: "app_" + owner + "s", Column: owner + "_id"},
			To:   engine.End{Table: "app_policies", Column: "policy_id"},
		})
	}
	collections["app_policies"] = cms.Collection{Zh: "访问策略", En: "Access policies", Display: "name", Fields: map[string]cms.Label{
		"name":         {Zh: "策略名称", En: "Policy name"},
		"description":  {Zh: "说明", En: "Description", Control: "textarea"},
		"icon":         {Zh: "图标", En: "Icon"},
		"state":        {Zh: "策略状态", En: "Policy status", Options: policyStates},
		"access_level": {Zh: "基础权限", En: "Base permissions", Options: policyLevels},
	}}
	collections["app_validations"] = validationCollection()
	collections["app_field_defaults"] = defaultCollection()
	collections["app_permissions"] = cms.Collection{Zh: "策略权限", En: "Policy permissions", Display: "collection", Fields: map[string]cms.Label{
		"author_id":   {Zh: "授权作者", En: "Allowed author", Control: "grantAuthor"},
		"category_id": {Zh: "授权分类", En: "Allowed category", Control: "grantCategory"},
		"policy_id":   {Zh: "所属策略", En: "Policy"},
		"collection":  {Zh: "授权集合", En: "Collection", Control: "collection", Options: restrictedCollections},
		"field_name":  {Zh: "授权字段", En: "Allowed field", Control: "grantField", Options: fieldChoices()},
		"operation":   {Zh: "允许操作", En: "Allowed action", Control: "policyAction", Options: policyActions},
	}}
}

var policyStates = []string{"active", "paused"}
var policyLevels = slices.Concat([]string{"custom"}, roles)
var policyActions = []string{"read", "create", "update", "delete"}

// NULL means any category or author. Normalize it for uniqueness without reserving
// an integer ID or relying on dialect-specific NULL index semantics.
func policyDDL(driver string) string {
	// SQLite reports no view column type for untyped literal expressions.
	kind := func(name string) string {
		if driver == "sqlite3" {
			return "CAST('" + name + "' AS TEXT)"
		}
		return "'" + name + "'"
	}
	identity := "uuid()"
	switch driver {
	case "pgx":
		identity = "gen_random_uuid()::text"
	case "sqlite3":
		identity = "lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-'||substr('89ab',1+(random() & 3),1)||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))"
	}
	key := "id VARCHAR(36) NOT NULL PRIMARY KEY DEFAULT (" + identity + "),sort INT4 CHECK(sort BETWEEN -2147483648 AND 2147483647),"

	return `CREATE TABLE app_policies(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(100) NOT NULL CHECK(trim(name)<>''),description TEXT,icon VARCHAR(64),
 state VARCHAR(12) NOT NULL DEFAULT 'active' CHECK(` + allowed(driver, "state", policyStates) + `),
 access_level VARCHAR(20) NOT NULL DEFAULT 'custom' CHECK(` + allowed(driver, "access_level", policyLevels) + `),
 UNIQUE(id,tenant_id),UNIQUE(tenant_id,name));
CREATE TABLE app_permissions(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,policy_id INTEGER NOT NULL,
 collection VARCHAR(32) NOT NULL CHECK(` + allowed(driver, "collection", restrictedCollections) + `),
 operation VARCHAR(16) NOT NULL CHECK(` + allowed(driver, "operation", policyActions) + `),
 field_name VARCHAR(64) NOT NULL DEFAULT '*',
 category_id INTEGER,author_id INTEGER,
 author_key CHAR(20) GENERATED ALWAYS AS (coalesce(CAST(author_id AS CHAR(20)),'*')) STORED,
 category_key CHAR(20) GENERATED ALWAYS AS (coalesce(CAST(category_id AS CHAR(20)),'*')) STORED,
 CHECK(` + fieldConstraint(driver) + `),
 CHECK(author_id IS NULL OR collection='articles'),
 FOREIGN KEY(author_id) REFERENCES app_authors(id),
 FOREIGN KEY(author_id,tenant_id) REFERENCES app_authors(id,tenant_id),
 CHECK(category_id IS NULL OR collection IN ('products','articles')),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),
 FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id),
 UNIQUE(tenant_id,policy_id,collection,operation,field_name,category_key,author_key),
 FOREIGN KEY(policy_id) REFERENCES app_policies(id) ON DELETE CASCADE,
 FOREIGN KEY(policy_id,tenant_id) REFERENCES app_policies(id,tenant_id) ON DELETE CASCADE);
CREATE TABLE app_role_policies(` + key + `role_id INTEGER NOT NULL,policy_id INTEGER NOT NULL,tenant_id VARCHAR(20) NOT NULL,
 UNIQUE(role_id,policy_id),FOREIGN KEY(role_id,tenant_id) REFERENCES app_roles(id,tenant_id) ON DELETE CASCADE,
 FOREIGN KEY(policy_id,tenant_id) REFERENCES app_policies(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX policy_roles ON app_role_policies(policy_id,tenant_id);
CREATE TABLE app_account_policies(` + key + `account_id VARCHAR(32) NOT NULL,policy_id INTEGER NOT NULL,tenant_id VARCHAR(20) NOT NULL,
 UNIQUE(account_id,policy_id),FOREIGN KEY(account_id,tenant_id) REFERENCES app_accounts(id,tenant_id) ON DELETE CASCADE,
 FOREIGN KEY(policy_id,tenant_id) REFERENCES app_policies(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX policy_accounts ON app_account_policies(policy_id,tenant_id);
CREATE TABLE app_public_policies(` + key + `policy_id INTEGER NOT NULL,tenant_id VARCHAR(20) NOT NULL,
 UNIQUE(tenant_id,policy_id),FOREIGN KEY(policy_id,tenant_id) REFERENCES app_policies(id,tenant_id) ON DELETE CASCADE);
CREATE VIEW app_access_rules AS
 SELECT r.id,r.tenant_id,` + kind("role") + ` AS owner_kind,r.role_id,NULL AS account_id,r.policy_id,r.sort,p.name AS policy_name
 FROM app_role_policies r JOIN app_policies p ON p.id=r.policy_id AND p.tenant_id=r.tenant_id
 UNION ALL
 SELECT a.id,a.tenant_id,` + kind("account") + `,NULL,a.account_id,a.policy_id,a.sort,p.name
 FROM app_account_policies a JOIN app_policies p ON p.id=a.policy_id AND p.tenant_id=a.tenant_id
 UNION ALL
 SELECT b.id,b.tenant_id,` + kind("public") + `,NULL,NULL,b.policy_id,b.sort,p.name
 FROM app_public_policies b JOIN app_policies p ON p.id=b.policy_id AND p.tenant_id=b.tenant_id;
INSERT INTO app_policies(id,tenant_id,name,access_level) SELECT id,tenant_id,name,name FROM app_roles WHERE builtin=1;
INSERT INTO app_role_policies(role_id,policy_id,tenant_id) SELECT id,id,tenant_id FROM app_roles WHERE builtin=1;
`
}

// Group each policy once. Only a purely public assignment drops the account
// access level. Shares use the same projection to recheck publication rights.
const effectivePolicies = `, assigned(actor_id,tenant_id,policy_id,is_public) AS (
 SELECT l.actor_id,l.tenant_id,b.policy_id,0 FROM lineage l JOIN app_role_policies b ON b.role_id=l.id AND b.tenant_id=l.tenant_id
 UNION ALL SELECT coalesce(a.id,''),a.tenant_id,b.policy_id,0 FROM actor a JOIN app_account_policies b ON b.account_id=a.id AND b.tenant_id=a.tenant_id
 UNION ALL SELECT coalesce(a.id,''),a.tenant_id,b.policy_id,1 FROM actor a JOIN app_public_policies b ON b.tenant_id=a.tenant_id WHERE a.role IS NULL
), effective AS (
 SELECT b.actor_id,p.tenant_id,p.id,CASE WHEN min(b.is_public)=1 THEN 'custom' ELSE p.access_level END AS access_level
 FROM assigned b JOIN app_policies p ON p.id=b.policy_id AND p.tenant_id=b.tenant_id WHERE p.state='active'
 GROUP BY b.actor_id,p.tenant_id,p.id,p.access_level
) `

type permission struct{ collection, operation string }

type rowKey struct{ category, author sql.NullInt64 }
type rowSet map[rowKey]bool

type fieldScope struct {
	global map[string]bool
	rows   map[rowKey]map[string]bool
}

func (my *session) allow(level string, rule restriction, category, author *int64) {
	switch level {
	case "publisher":
		my.publish = true
	case "editor":
		my.edit = true
	case "reader":
		my.read = true
	}
	if rule.collection == "" {
		return
	}
	if my.permissions == nil {
		my.permissions = make(map[permission]*fieldScope)
	}
	key := permission{rule.collection, rule.operation}
	if rule.operation != "read" {
		my.writes = true
	}
	// An existing nil entry grants every field on every row, so
	// narrower rules cannot add anything regardless of their SQL order.
	scope, exists := my.permissions[key]
	if exists && scope == nil {
		return
	}
	if category == nil && author == nil && rule.field == "*" {
		my.permissions[key] = nil
		return
	}
	if !exists {
		scope = &fieldScope{}
		my.permissions[key] = scope
	}
	add := func(fields map[string]bool) map[string]bool {
		if fields == nil {
			fields = map[string]bool{}
			if rule.operation == "read" {
				fields["id"] = true
			}
		}
		fields[rule.field] = true
		return fields
	}
	if category == nil && author == nil {
		scope.global = add(scope.global)
		return
	}
	if scope.rows == nil {
		scope.rows = map[rowKey]map[string]bool{}
	}
	var row rowKey
	if category != nil {
		row.category = sql.NullInt64{Int64: *category, Valid: true}
	}
	if author != nil {
		row.author = sql.NullInt64{Int64: *author, Valid: true}
	}
	scope.rows[row] = add(scope.rows[row])
}

func (my *session) permitsWrite(a engine.Access) (rowSet, bool) {
	if a.Custom {
		return nil, false
	}
	ids, ok := my.permits(a, a.Action, a.Inputs, nil)
	if !ok || len(a.Filters) == 0 || my.read {
		return ids, ok
	}
	return my.permits(a, "read", a.Filters, ids)
}

// Evaluate all requested fields at the same row. A category-only grant
// and an author-only grant can jointly cover their intersection.
func (my *session) permits(a engine.Access, op string, columns []string, within rowSet) (rowSet, bool) {
	scope, exists := my.permissions[permission{a.PublicName, op}]
	if scope == nil {
		return within, exists
	}
	covers := func(key rowKey) bool {
		cat, author := rowKey{category: key.category}, rowKey{author: key.author}
		if within != nil && !within[key] && !within[cat] && !within[author] {
			return false
		}
		exact, byCategory, byAuthor := scope.rows[key], scope.rows[cat], scope.rows[author]
		if exact["*"] || byCategory["*"] || byAuthor["*"] {
			return true
		}
		return a.CoversFields(columns, scope.global, exact, byCategory, byAuthor)
	}
	if scope.global != nil && covers(rowKey{}) {
		return within, true
	}
	result := rowSet{}
	var categories, authors []sql.NullInt64
	for _, keys := range []iter.Seq[rowKey]{maps.Keys(scope.rows), maps.Keys(within)} {
		for key := range keys {
			if covers(key) {
				result[key] = true
			} else if !key.author.Valid {
				categories = append(categories, key.category)
			} else if !key.category.Valid {
				authors = append(authors, key.author)
			}
		}
	}
	// Drop redundant pairs before enforcing the branch budget. Only partial
	// grants that failed alone can contribute a new intersection.
	for key := range result {
		if key.category.Valid && key.author.Valid && (result[rowKey{category: key.category}] || result[rowKey{author: key.author}]) {
			delete(result, key)
		}
	}
	if len(categories) > 0 && len(authors) > 0 && (len(categories) > 200 || len(authors) > 200) {
		return nil, false
	}
	for _, category := range categories {
		for _, author := range authors {
			key := rowKey{category, author}
			if covers(key) {
				result[key] = true
				if len(result) > 200 {
					return nil, false
				}
			}
		}
	}
	return result, len(result) > 0
}

func (my rowSet) apply(action string, g *engine.Grant) bool {
	if g.Match != nil {
		return my[rowKey{category: sql.NullInt64{Int64: g.Match["category_id"].(int64), Valid: true}}]
	}
	if action == "create" && len(my) != 1 || len(my) > 200 {
		return false
	}
	if action != "create" {
		var category, author bool
		for key := range my {
			category = category || key.category.Valid
			author = author || key.author.Valid
			if category && author {
				break
			}
		}
		if category != author {
			column := "category_id"
			if author {
				column = "author_id"
			}
			ids := make(engine.IDSet, 0, len(my))
			for key := range my {
				if author {
					ids = append(ids, key.author.Int64)
				} else {
					ids = append(ids, key.category.Int64)
				}
			}
			g.Match = map[string]any{column: ids}
			return true
		}
	}
	keys := slices.SortedFunc(maps.Keys(my), func(a, b rowKey) int {
		for _, pair := range [][2]sql.NullInt64{{a.category, b.category}, {a.author, b.author}} {
			x, y := pair[0], pair[1]
			if x.Valid != y.Valid {
				if x.Valid {
					return 1
				}
				return -1
			}
			if n := cmp.Compare(x.Int64, y.Int64); n != 0 {
				return n
			}
		}
		return 0
	})
	for _, key := range keys {
		branch := map[string]any{}
		if key.category.Valid {
			branch["category_id"] = key.category.Int64
		}
		if key.author.Valid {
			branch["author_id"] = key.author.Int64
		}
		if action == "create" {
			g.Match = branch
			return true
		}
		g.MatchAny = append(g.MatchAny, branch)
	}
	return true
}
