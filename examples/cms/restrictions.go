package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
)

func validateRoles(s *engine.Schema) error {
	if s.ReadOnly() {
		return nil
	}
	return s.OnWrite("app_roles", "角色名称不能包含控制字符或首尾空白。", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
		if value, ok := in.Value("name"); ok {
			name, _ := value.(string)
			if name == "" || strings.TrimSpace(name) != name || strings.ContainsFunc(name, unicode.IsControl) {
				return errors.New("invalid role name")
			}
		}
		return nil
	}})
}

const roleDDL = `CREATE TABLE app_roles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(20) NOT NULL,description TEXT,icon VARCHAR(64),parent_id INTEGER,builtin SMALLINT NOT NULL DEFAULT 0,
 UNIQUE(tenant_id,name),UNIQUE(id,tenant_id),
 FOREIGN KEY(parent_id) REFERENCES app_roles(id),FOREIGN KEY(parent_id,tenant_id) REFERENCES app_roles(id,tenant_id),
 CHECK(length(trim(name)) BETWEEN 1 AND 20 AND name=trim(name) AND lower(name) NOT IN ('admin','private','team') AND name NOT LIKE 'user:%'),
 CHECK((builtin=1 AND parent_id IS NULL AND name IN ('reader','editor','publisher')) OR
 (builtin=0 AND parent_id IS NOT NULL AND lower(name) NOT IN ('reader','editor','publisher'))));
CREATE INDEX role_parent ON app_roles(tenant_id,parent_id,id);
INSERT INTO app_roles(id,tenant_id,name,builtin) VALUES (1,'A','reader',1),(2,'A','editor',1),(3,'A','publisher',1),(4,'B','reader',1),(5,'B','editor',1),(6,'B','publisher',1);
`

// Traverse ancestors within each actor's tenant. UNION stops malformed cycles.
const lineage = `, lineage(actor_id,tenant_id,id,name,parent_id) AS (
 SELECT coalesce(a.id,''),r.tenant_id,r.id,r.name,r.parent_id FROM app_roles r JOIN actor a ON r.tenant_id=a.tenant_id AND r.name=a.role
 UNION SELECT l.actor_id,r.tenant_id,r.id,r.name,r.parent_id FROM app_roles r JOIN lineage l ON r.tenant_id=l.tenant_id AND r.id=l.parent_id
) `

var roles = []string{"reader", "editor", "publisher"}

// Limit dynamic policy targets to the public fields managed by this host.
var restrictedFields = map[string][]string{
	"articles":        {"title", "body", "authorId", "categoryId", "date", "status"},
	"translations":    {"title", "body", "locale", "articleId", "status"},
	"authors":         {"name", "bio"},
	"recommendations": {"senderId", "recipientId", "note"},
	"categories":      {"name"},
	"comments":        {"articleId", "body", "createdAt", "author"},
	"products":        {"name", "price", "stock", "sortOrder", "categoryId", "assetId", "weightGrams", "material", "recyclable"},
	"tags":            {"name"},
	"dashboards":      {"name", "audience"},
	"panels":          {"dashboardId", "title", "source", "metric", "dimension", "criteria", "positionX", "positionY", "width", "height"},
}
var restrictedCollections = slices.Sorted(maps.Keys(restrictedFields))
var restrictedOperations = []string{"access", "create", "update", "delete", "aggregate", "scope"}

type restriction struct{ collection, operation, field string }

var productTagsAccess = restriction{"products", "access", "tags"}

// Keep the editor options and the database constraints in sync.
func allowed(driver, name string, options []string) string {
	if driver == "mysql" {
		name = "CAST(" + name + " AS BINARY)"
	}
	return name + " IN ('" + strings.Join(options, "','") + "')"
}

func fieldConstraint(driver string) string {
	var targets []string
	for _, name := range restrictedCollections {
		targets = append(targets, "(collection='"+name+"' AND "+allowed(driver, "field_name", restrictedFields[name])+")")
	}
	return allowed(driver, "field_name", []string{"*"}) + " OR (operation<>'delete' AND (" + strings.Join(targets, " OR ") + "))"
}

func restrictionDDL(driver string) string {
	return `CREATE TABLE app_restrictions(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,
 role VARCHAR(20) NOT NULL,
 collection VARCHAR(32) NOT NULL CHECK(` + allowed(driver, "collection", restrictedCollections) + `),
 operation VARCHAR(32) NOT NULL CHECK(` + allowed(driver, "operation", restrictedOperations) + `),
 field_name VARCHAR(64) NOT NULL DEFAULT '*',
 category_id INTEGER,
 FOREIGN KEY(tenant_id,role) REFERENCES app_roles(tenant_id,name),FOREIGN KEY(category_id) REFERENCES app_categories(id),
 FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id),
 CHECK((operation<>'scope' AND category_id IS NULL) OR
       (operation='scope' AND field_name='*' AND
        ((collection='products' AND category_id IS NOT NULL) OR (collection='comments' AND category_id IS NULL)))),
 CHECK(` + fieldConstraint(driver) + ` OR (collection='products' AND operation='access' AND ` + allowed(driver, "field_name", []string{"tags"}) + `)),
 UNIQUE(tenant_id,role,collection,operation,field_name));` + "\n"
}

func fieldChoices(extra ...string) []string {
	fields := append([]string{"*"}, extra...)
	for _, names := range restrictedFields {
		fields = append(fields, names...)
	}
	slices.Sort(fields)
	return slices.Compact(fields)
}

func restrictionCollection() cmsmeta.Collection {
	return cmsmeta.Collection{Zh: "角色限制", En: "Role restrictions", Display: "collection", Fields: map[string]cmsmeta.Label{
		"role":        {Zh: "受限角色", En: "Restricted role", Control: "roleChoice"},
		"collection":  {Zh: "目标集合", En: "Target collection", Control: "collection", Options: restrictedCollections},
		"category_id": {Zh: "限定分类", En: "Allowed category", Control: "scopeCategory"},
		"field_name":  {Zh: "受限字段", En: "Restricted field", Control: "permissionField", Options: fieldChoices(productTagsAccess.field)},
		"operation":   {Zh: "限制类型", En: "Restriction", Control: "restrictionType", Options: restrictedOperations},
	}}
}

// A derived collection can reveal a value even through its row count
// (lowStock) or a copied snapshot. Resolve these dependencies once per request.
func (my session) restrict(rule restriction) {
	my.denied[rule] = true
	if rule.operation != "access" {
		return
	}
	all := rule.field == "*"
	hide := func(collection string) { my.denied[restriction{collection, "access", "*"}] = true }
	switch rule.collection {
	case "products":
		if all || rule.field == "stock" {
			hide("lowStock")
		} else if rule.field == "name" {
			my.denied[restriction{"lowStock", "access", "name"}] = true
		}
	case "articles":
		if all || rule.field == "body" || rule.field == "title" {
			hide("versions")
		}
		my.denied[restriction{"activity", "access", rule.field}] = true
	case "translations":
		my.denied[restriction{"translationHistory", "access", rule.field}] = true
	}
	for _, source := range eventSources {
		if source.table == "app_"+rule.collection && (all || source.display == rule.field) {
			my.denied[restriction{"events", "access", "label"}] = true
			break
		}
	}
}

func (my session) denies(a engine.Access, updates map[string]bool) bool {
	if len(my.denied) == 0 {
		return false
	}
	// Reads in either direction and setProductTags all authorize the pivot.
	if a.Resource == "AppProductTags" && my.denied[productTagsAccess] {
		return true
	}
	denied := func(op string, columns []string) bool {
		key := restriction{a.PublicName, op, "*"}
		if my.denied[key] {
			return true
		}
		for _, column := range columns {
			key.field = a.PublicField(column)
			if key.field != "" && my.denied[key] {
				return true
			}
		}
		return false
	}
	if denied("access", a.Fields()) {
		return true
	}
	switch {
	case a.Action == "count" || a.Action == "stats":
		return denied("aggregate", a.Measures)
	case a.Custom && (updates[a.Action] || a.Action == "forkVersion"):
		var columns []string
		switch a.Action {
		case "promoteVersion", "forkVersion":
			columns = []string{"title", "body"}
		case "setDashboardReaders", "setDashboardRoles":
			columns = []string{"audience"}
		case "setProductTags":
		default:
			columns = []string{"status"}
		}
		return denied("access", columns) || updates[a.Action] && denied("update", columns)
	case a.Action == "create" || a.Action == "update" || a.Action == "delete":
		return denied(a.Action, a.Inputs)
	}
	return false
}

// Read one request-scoped snapshot. The unique index starts with tenant and
// role, so resolving all rules needs no extra round trips per resource.
const activeAccounts = "SELECT a.id,a.tenant_id,a.role,(a.otp_secret IS NOT NULL) AS factor FROM app_accounts a "

func account(ctx context.Context, r engine.Runner, join, where string, args ...any) (session, error) {
	return policySession(ctx, r, activeAccounts+join+` WHERE a.status='active' AND `+where, args...)
}

// A null actor has no account or lineage. Public assignments only contribute
// explicit permissions, validations and defaults, never a built-in role level.
func policySession(ctx context.Context, r engine.Runner, actor string, args ...any) (session, error) {
	var who session
	err := readPolicies(ctx, r, actor, func(string) *session { return &who }, args...)
	return who, err
}

// Keep each actor separate through role inheritance, direct assignments,
// public grants and restrictions, including actors in the same tenant.
func readPolicies(ctx context.Context, r engine.Runner, actor string, resolve func(string) *session, args ...any) error {
	rows, err := r.QueryContext(ctx, "WITH RECURSIVE actor AS ("+actor+")"+lineage+effectivePolicies+
		`, rules AS (
 SELECT p.actor_id,p.tenant_id,p.access_level,x.collection,x.operation,x.field_name,x.category_id,x.author_id,'' AS validation_rule,0 AS threshold,NULL AS initial_text
 FROM effective p LEFT JOIN app_permissions x ON x.tenant_id=p.tenant_id AND x.policy_id=p.id
 UNION
 SELECT l.actor_id,r.tenant_id,NULL,r.collection,r.operation,r.field_name,r.category_id,NULL,'',0,NULL
 FROM lineage l JOIN app_restrictions r ON r.tenant_id=l.tenant_id AND r.role=l.name
 UNION
 SELECT p.actor_id,v.tenant_id,NULL,v.collection,v.operation,v.field_name,NULL,NULL,v.rule,coalesce(v.threshold,0),NULL
 FROM effective p JOIN app_validations v ON v.tenant_id=p.tenant_id AND v.policy_id=p.id
 UNION ALL
 SELECT p.actor_id,d.tenant_id,NULL,d.collection,'create',d.field_name,d.category_id,NULL,'default',coalesce(d.integer_value,0),d.text_value
 FROM effective p JOIN app_field_defaults d ON d.tenant_id=p.tenant_id AND d.policy_id=p.id
 )
 SELECT coalesce(a.id,''),a.tenant_id,coalesce(a.role,''),coalesce((SELECT id FROM app_roles WHERE name=a.role AND tenant_id=a.tenant_id),0),a.factor,coalesce(p.access_level,''),coalesce(p.collection,''),coalesce(p.operation,''),coalesce(p.field_name,''),p.category_id,p.author_id,coalesce(p.validation_rule,''),coalesce(p.threshold,0),coalesce(p.initial_text,'')
 FROM actor a
 LEFT JOIN rules p ON p.tenant_id=a.tenant_id AND p.actor_id=coalesce(a.id,'')
 WHERE a.role IS NULL OR (a.tenant_id,a.id) IN (SELECT tenant_id,actor_id FROM lineage WHERE parent_id IS NULL)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var id, tenant, role, roleID string
	var factor bool
	var level, check, initial string
	var threshold int
	var rule restriction
	var category, author *int64
	for rows.Next() {
		if err = rows.Scan(&id, &tenant, &role, &roleID, &factor, &level, &rule.collection, &rule.operation, &rule.field, &category, &author, &check, &threshold, &initial); err != nil {
			return err
		}
		who := resolve(id)
		if who == nil {
			continue
		}
		who.id, who.tenant, who.role, who.roleID, who.factor = id, tenant, role, roleID, factor
		if check == "default" {
			who.addDefault(rule.collection, rule.field, initial, threshold, category)
			continue
		}
		if check != "" {
			if who.validations == nil {
				who.validations = make(map[permission][]validation)
			}
			key := permission{rule.collection, rule.operation}
			who.validations[key] = append(who.validations[key], validation{rule.field, check, threshold})
			continue
		}
		if level != "" {
			who.allow(level, rule, category, author)
			continue
		}
		if rule.operation == "scope" {
			switch rule.collection {
			case "products":
				if category == nil || who.productScope != nil && who.productScope["category_id"] != *category {
					return unavailable
				}
				who.productScope = map[string]any{"category_id": *category}
			case "comments":
				who.ownComments = true
			default:
				return unavailable
			}
		} else if rule.collection != "" {
			if who.denied == nil {
				who.denied = make(map[restriction]bool)
			}
			who.restrict(rule)
		}
	}
	return rows.Err()
}
