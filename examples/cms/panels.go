package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func checkPanelRange(in engine.WriteInput) error {
	value, _ := in.Value("criteria")
	if value == nil {
		return nil
	}
	var criteria struct {
		Zone, Start, End string
		Days             int
	}
	raw, _ := value.(string)
	if json.Unmarshal([]byte(raw), &criteria) != nil {
		return errors.New("invalid panel range")
	}
	if criteria.Zone != "" && criteria.Days == 0 && engine.CheckCalendarRange(criteria.Zone, criteria.Start, criteria.End) != nil {
		return errors.New("invalid panel range")
	}
	return nil
}

// Serialize checks on each destination dashboard, including concurrent
// inserts. The second locking read also sees current rows on MySQL.
func panelLayout(d catalog.Dialect) engine.Extension {
	return func(s *engine.Schema) error {
		if s.ReadOnly() {
			return nil
		}
		return s.OnWrite("app_panels", "同一仪表盘内手动定位的面板不能重叠。", engine.WriteHooks{ValidateRows: func(ctx context.Context, r engine.Runner, ids []any) error {
			who, _ := ctx.Value(identity{}).(session)
			for part := range slices.Chunk(ids, 200) {
				where := "a.tenant_id=" + d.Bind(1) + " AND a.id IN (" + catalog.BindRows(d, len(part), 1, 1) + ")"
				args := append([]any{who.tenant}, part...)
				if lock := rowLock(d); lock != "" {
					rows, err := r.QueryContext(ctx, "SELECT id FROM app_dashboards WHERE id IN (SELECT a.dashboard_id FROM app_panels a WHERE "+where+") ORDER BY id"+lock, args...)
					if err != nil {
						return errors.New("operation failed")
					}
					for rows.Next() {
					}
					if rows.Err() != nil {
						return errors.New("operation failed")
					}
				}
				rows, err := r.QueryContext(ctx, `SELECT 1 FROM app_panels a JOIN app_panels b
 ON b.tenant_id=a.tenant_id AND b.dashboard_id=a.dashboard_id AND b.id<>a.id
 AND b.position_x<a.position_x+a.width AND a.position_x<b.position_x+b.width
 AND b.position_y<a.position_y+a.height AND a.position_y<b.position_y+b.height
 WHERE `+where+" LIMIT 1"+rowLock(d), args...)
				if err != nil {
					return errors.New("operation failed")
				}
				found := rows.Next()
				if rows.Close() != nil || rows.Err() != nil {
					return errors.New("operation failed")
				}
				if found {
					return errors.New("panel overlap")
				}
			}
			return nil
		}})
	}
}
