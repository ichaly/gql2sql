package runs

import (
	"context"
	"strconv"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Events publishes an ordered page and a finite follow subscription. Owner
// must reauthorize every read and return a stable, tenant-qualified identity.
func (my *Store) Events(name string, owner func(context.Context) (string, error)) engine.Extension {
	return func(s *engine.Schema) error {
		if owner == nil {
			return ErrInactive
		}
		def, maxRows := s.PageLimits()
		if def == 0 {
			def = maxRows
		}
		cursors := s.Cursors(name)
		item := gql.NewObject(gql.ObjectConfig{Name: strcase.ToPascal(name) + "Item", Fields: gql.Fields{
			"kind": {Type: gql.NewNonNull(gql.String), Description: "事件类型为 run、action、result、failed 或 cancelled。"},
			"body": {Type: gql.NewNonNull(gql.String)}, "cursor": {Type: gql.NewNonNull(gql.String)},
		}})
		field := gql.Field{Type: gql.NewList(item), Description: "按提交顺序读取当前账号的任务事件，跟随订阅在终态后结束。", Args: gql.FieldConfigArgument{
			"runId": {Type: gql.NewNonNull(gql.ID)}, "after": {Type: gql.String}, "limit": {Type: gql.Int, DefaultValue: def},
		}}
		return s.CursorQuery(name, field, func(p gql.ResolveParams, r engine.Runner) (engine.CursorPage, error) {
			var page engine.CursorPage
			user, err := owner(p.Context)
			if err != nil {
				return page, err
			}
			id, _ := p.Args["runId"].(string)
			limit, _ := p.Args["limit"].(int)
			if user == "" || id == "" || limit < 1 || limit > maxRows {
				return page, ErrInactive
			}
			c, err := cursors([]string{user, id})
			if err != nil {
				return page, err
			}
			var after int64
			if token, ok := p.Args["after"].(string); ok {
				v, err := c.Decode(token, 1)
				if err != nil {
					return page, err
				}
				raw, _ := v[0].(string)
				after, err = strconv.ParseInt(raw, 10, 64)
				if err != nil || after < 1 {
					return page, ErrInactive
				}
			}
			// Include the previous revision to tell an idle run from a completed
			// one on reconnect. The query omits its potentially large payload.
			if after != 0 {
				limit++
			}
			rows, err := r.QueryContext(p.Context, my.read, after, user, id, after, limit)
			if err != nil {
				return page, err
			}
			defer rows.Close()
			page.Done = true
			page.Rows = []any{}
			selected := engine.Projection(p.Info)("cursor")
			for rows.Next() {
				var seq int64
				var kind, body string
				if err := rows.Scan(&seq, &kind, &body); err != nil {
					return page, err
				}
				page.Done = kind != "run" && kind != "action"
				if seq == after {
					continue
				}
				after = seq
				row := map[string]any{"kind": kind, "body": body}
				if selected {
					page.Cursor, err = c.Encode([]any{strconv.FormatInt(after, 10)})
					if err != nil {
						return page, err
					}
					row["cursor"] = page.Cursor
				}
				page.Rows = append(page.Rows, row)
			}
			if err := rows.Err(); err != nil {
				return page, err
			}
			if !selected && len(page.Rows) > 0 && p.Args["follow"] == true {
				page.Cursor, err = c.Encode([]any{strconv.FormatInt(after, 10)})
			}
			return page, err
		})
	}
}
