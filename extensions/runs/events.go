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
			"kind": {Type: gql.NewNonNull(gql.String), Description: "事件类型为 run、action、asking、approved、denied、result、failed 或 cancelled。"},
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
				after, err = revision(c, token)
				if err != nil {
					return page, err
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
			var seq int64
			var kind, body string
			page.Rows = []any{}
			selected := engine.Projection(p.Info)("cursor")
			for rows.Next() {
				if err := rows.Scan(&seq, &kind, &body); err != nil {
					return page, err
				}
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
			page.Done = kind == "" || kind == "result" || kind == "failed" || kind == "cancelled"
			if !selected && len(page.Rows) > 0 && p.Args["follow"] == true {
				page.Cursor, err = c.Encode([]any{strconv.FormatInt(after, 10)})
			}
			return page, err
		})
	}
}

// Review registers a decision bound to an owner's event cursor.
func (my *Store) Review(name, events string, owner func(context.Context) (string, error)) engine.Extension {
	return func(s *engine.Schema) error {
		if owner == nil {
			return ErrInactive
		}
		cursors := s.Cursors(events)
		id := gql.NewNonNull(gql.ID)
		return s.ExternalMutation(name, "以待确认事件的游标提交一次决定。", gql.FieldConfigArgument{
			"runId": {Type: id}, "cursor": {Type: gql.NewNonNull(gql.String)}, "allow": {Type: gql.NewNonNull(gql.Boolean)},
		}, gql.Fields{"runId": {Type: id}}, func(p gql.ResolveParams) (any, error) {
			user, err := owner(p.Context)
			if err != nil {
				return nil, err
			}
			run := p.Args["runId"].(string)
			c, err := cursors([]string{user, run})
			if err != nil {
				return nil, err
			}
			rev, err := revision(c, p.Args["cursor"].(string))
			if err != nil {
				return nil, err
			}
			return map[string]any{"runId": run}, my.Decide(p.Context, user, run, rev, p.Args["allow"].(bool))
		})
	}
}

func revision(c *engine.Cursor, token string) (int64, error) {
	v, err := c.Decode(token, 1)
	if err != nil {
		return 0, err
	}
	raw, _ := v[0].(string)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 {
		return 0, ErrInactive
	}
	return n, nil
}
