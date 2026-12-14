package main

import (
	"context"
	"errors"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func registerMove(cfg *engine.Config, d catalog.Dialect) {
	b := d.Bind
	cfg.Actions["moveFolder"] = engine.Action{Resource: "AppFolder", Type: gql.Boolean, Description: "移动文件夹，previous 为原上级，根目录用 null。", Args: gql.FieldConfigArgument{
		"id": {Type: gql.NewNonNull(gql.ID)}, "parent": {Type: gql.ID}, "previous": {Type: gql.ID},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		id, parent := a["id"], a["parent"]
		if parent != nil {
			// 移动约束需要核对整条路径，不受展示深度和分页限制。UNION 对环去重。
			rows, err := r.QueryContext(ctx, `WITH RECURSIVE ancestors(id,parent_id) AS (
 SELECT id,parent_id FROM app_folders WHERE tenant_id=`+b(1)+" AND id="+b(2)+`
 UNION SELECT f.id,f.parent_id FROM app_folders f JOIN ancestors a ON a.parent_id=f.id WHERE f.tenant_id=`+b(3)+`
 ) SELECT 1 FROM ancestors WHERE parent_id IS NULL AND NOT EXISTS(SELECT 1 FROM ancestors WHERE id=`+b(4)+")", g.Tenant, parent, g.Tenant, id)
			if err != nil {
				return nil, err
			}
			ok := rows.Next()
			rows.Close()
			if !ok {
				return nil, errors.New("invalid folder destination")
			}
		}
		args := []any{parent, g.Tenant, id}
		match := "parent_id IS NULL"
		if prev := a["previous"]; prev != nil {
			match = "parent_id=" + b(4)
			args = append(args, prev)
		}
		res, err := r.ExecContext(ctx, "UPDATE app_folders SET parent_id="+b(1)+" WHERE tenant_id="+b(2)+" AND id="+b(3)+" AND "+match, args...)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return nil, errors.New("folder changed")
		}
		return true, nil
	}}
}
