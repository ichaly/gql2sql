package main

import (
	"context"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
)

// A missing package retains its configuration with a NULL kind until removed.
const extensionDDL = `
CREATE TABLE app_extensions(id VARCHAR(36) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(100) NOT NULL,kind VARCHAR(24),bundle VARCHAR(36),source VARCHAR(20) NOT NULL,release_tag VARCHAR(40) NOT NULL,enabled SMALLINT NOT NULL CHECK(enabled IN (0,1)),partial_flag SMALLINT NOT NULL CHECK(partial_flag IN (0,1)),operation_key VARCHAR(100),UNIQUE(tenant_id,operation_key),UNIQUE(tenant_id,name));
CREATE TABLE app_extension_packages(installation VARCHAR(36) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,extension_id VARCHAR(36) NOT NULL,version_id VARCHAR(36) NOT NULL,archive_hash VARCHAR(64) NOT NULL,payload BLOB NOT NULL,UNIQUE(tenant_id,extension_id),FOREIGN KEY(installation) REFERENCES app_extensions(id) ON DELETE CASCADE);
CREATE INDEX extension_bundle ON app_extensions(tenant_id,bundle,id);
INSERT INTO app_extensions(id,tenant_id,name,kind,bundle,source,release_tag,enabled,partial_flag) VALUES
('1ed33490-e710-477b-9125-e2e0cdc6d881','A','reviewChecks','bundle',NULL,'local','1.0.0',1,1),
('1ed33490-e710-477b-9125-e2e0cdc6d882','A','requireBody','operation','1ed33490-e710-477b-9125-e2e0cdc6d881','local','1.0.0',1,0),
('1ed33490-e710-477b-9125-e2e0cdc6d883','A','requireDate','operation','1ed33490-e710-477b-9125-e2e0cdc6d881','local','1.0.0',1,0),
('1ed33490-e710-477b-9125-e2e0cdc6d884','A','notify','operation',NULL,'local','1.0.0',1,0);
UPDATE app_extensions SET operation_key=name WHERE kind='operation' AND source='local';
`

func registerExtensions(cfg *engine.Config, collections map[string]cmsmeta.Collection, d catalog.Dialect) {
	cfg.Discovery.Exclude = append(cfg.Discovery.Exclude, "app_extension_packages")
	cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "app_extensions", Operations: []string{"get", "list", "count"}})
	collections["app_extensions"] = cmsmeta.Collection{Zh: "扩展管理", En: "Extensions", Display: "name"}
	id := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.ID)}
	cfg.Actions["updateExtension"] = engine.Action{Resource: "AppExtensions", Type: gql.NewNonNull(gql.Boolean), Description: "启停扩展，同步扩展包与子项状态。", Args: gql.FieldConfigArgument{"id": id, "enabled": {Type: gql.NewNonNull(gql.Boolean)}}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		return true, toggleExtension(ctx, r, d, g.Tenant, a["id"].(string), a["enabled"].(bool))
	}}
	cfg.Actions["deleteExtension"] = engine.Action{Resource: "AppExtensions", Type: gql.NewNonNull(gql.Boolean), Description: "移除已缺失扩展及其子项的配置。", Args: gql.FieldConfigArgument{"id": id}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		b := d.Bind
		res, err := r.ExecContext(ctx, "DELETE FROM app_extensions WHERE tenant_id="+b(1)+" AND id="+b(2)+" AND kind IS NULL AND bundle IS NULL", g.Tenant, a["id"])
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		_, err = r.ExecContext(ctx, "DELETE FROM app_extensions WHERE tenant_id="+b(1)+" AND bundle="+b(2), g.Tenant, a["id"])
		return true, err
	}}
}

// Lock the same family in key order for both bundle and child changes.
// A child may only be toggled individually for a partial bundle.
func toggleExtension(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant, id string, enabled bool) error {
	b := d.Bind
	rows, err := r.QueryContext(ctx, `SELECT e.id,e.kind,e.enabled,e.partial_flag,coalesce(t.bundle,t.id)
 FROM app_extensions t JOIN app_extensions e ON e.tenant_id=t.tenant_id AND (e.id=coalesce(t.bundle,t.id) OR e.bundle=coalesce(t.bundle,t.id))
 WHERE t.tenant_id=`+b(1)+" AND t.id="+b(2)+" AND t.kind IS NOT NULL ORDER BY e.id"+rowLock(d), tenant, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var parent string
	var valid, found, other bool
	for rows.Next() {
		var key string
		var kind *string
		var state, partial int
		if err := rows.Scan(&key, &kind, &state, &partial, &parent); err != nil {
			return err
		}
		if kind == nil {
			return unavailable
		}
		if key == parent {
			valid = key == id || *kind == "bundle" && partial == 1
		}
		if key == id {
			found = true
		} else if key != parent && state == 1 {
			other = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !valid || !found {
		return unavailable
	}
	state := 0
	if enabled {
		state = 1
	}
	// Only the last enabled child turns its parent off.
	where := "id=" + b(3)
	args := []any{state, tenant, id}
	if parent == id {
		where += " OR bundle=" + b(4)
		args = append(args, id)
	} else if enabled || !other {
		where += " OR id=" + b(4)
		args = append(args, parent)
	}
	_, err = r.ExecContext(ctx, "UPDATE app_extensions SET enabled="+b(1)+" WHERE tenant_id="+b(2)+" AND ("+where+")", args...)
	return err
}
