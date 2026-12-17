package runs

import (
	"context"
	"strconv"
	"time"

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
			"kind": {Type: gql.NewNonNull(gql.String), Description: "事件类型为 run、retry、action、asking、approved、denied、result、failed 或 cancelled。"},
			"body": {Type: gql.NewNonNull(gql.String)}, "cursor": {Type: gql.NewNonNull(gql.String)},
		}})
		field := gql.Field{Type: gql.NewList(gql.NewNonNull(item)), Description: "按提交顺序读取当前账号的任务事件，跟随订阅在终态后结束。", Args: gql.FieldConfigArgument{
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
				if kind == "origin" {
					r, err := source(kind, body)
					if err != nil {
						return page, err
					}
					kind, body = "run", r.Label
				}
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

// Review registers the owner's pending list and a decision bound to an event cursor.
func (my *Store) Review(name, pending, events string, owner func(context.Context) (string, error)) engine.Extension {
	return func(s *engine.Schema) error {
		if owner == nil {
			return ErrInactive
		}
		cursors := s.Cursors(events)
		id := gql.NewNonNull(gql.ID)
		if err := my.pending(s, pending, cursors, owner); err != nil {
			return err
		}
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

// Pages are live snapshots of unexpired questions, not a second event log.
// The cursor identifies the decision. Pagination uses the last public run ID.
func (my *Store) pending(s *engine.Schema, name string, cursors engine.CursorFactory, owner func(context.Context) (string, error)) error {
	def, maxRows := s.PageLimits()
	if def == 0 {
		def = maxRows
	}
	text := gql.NewNonNull(gql.String)
	origin := gql.NewObject(gql.ObjectConfig{Name: strcase.ToPascal(name) + "Origin", Fields: gql.Fields{
		"kind": {Type: text}, "id": {Type: gql.NewNonNull(gql.ID)}, "eventId": {Type: gql.NewNonNull(gql.ID)}, "revision": {Type: gql.NewNonNull(gql.ID)},
	}})
	item := gql.NewObject(gql.ObjectConfig{Name: strcase.ToPascal(name) + "Item", Fields: gql.Fields{
		"threadId": {Type: gql.ID, Description: "送审时绑定的原对话。"},
		"origin":   {Type: origin, Description: "发起本次审批的来源及事件。"},
		"runId":    {Type: gql.NewNonNull(gql.ID)}, "body": {Type: text}, "cursor": {Type: text, Description: "提交决定时使用的待审事件游标。"},
	}})
	field := gql.Field{Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item))), Description: "当前账号待确认的任务，按任务编号升序，after 不包含边界。", Args: gql.FieldConfigArgument{
		"after": {Type: gql.ID}, "limit": {Type: gql.Int, DefaultValue: def},
	}}
	b := my.d.Bind
	from := " FROM " + my.runs + " r JOIN " + my.events + " e ON e.run_id=r.id AND e.revision=r.revision"
	where := " WHERE r.owner_ref=" + b(1) + " AND r.active_key IS NOT NULL AND r.state IN ('asking','held') AND r.lease_until>" + b(2) + " AND r.id>" + b(3) + " ORDER BY r.id LIMIT " + b(4)
	const columns = "SELECT r.id,r.revision,e.body"
	query := columns + from + where
	withOrigin := columns + ",o.body" + from + " LEFT JOIN " + my.events + " o ON o.run_id=r.id AND o.revision=1 AND o.kind='origin'" + where
	return s.Query(name, field, func(p gql.ResolveParams, r engine.Runner) (any, error) {
		user, err := owner(p.Context)
		if err != nil {
			return nil, err
		}
		after, _ := p.Args["after"].(string)
		limit, _ := p.Args["limit"].(int)
		if user == "" || limit < 1 || limit > maxRows {
			return nil, ErrInactive
		}
		projection := engine.Projection(p.Info)
		include := projection("origin") || projection("threadId")
		statement := query
		if include {
			statement = withOrigin
		}
		rows, err := r.QueryContext(p.Context, statement, user, time.Now().UnixMilli(), after, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		selected := projection("cursor")
		result := []any{}
		var id, body string
		var seq int64
		var raw *string
		dest := []any{&id, &seq, &body}
		if include {
			dest = append(dest, &raw)
		}
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				return nil, err
			}
			row := map[string]any{"runId": id, "body": body}
			if raw != nil {
				rec, err := source("origin", *raw)
				if err != nil {
					return nil, err
				}
				if rec.ThreadID != "" {
					row["threadId"] = rec.ThreadID
				}
				if o := rec.Origin; o != nil {
					row["origin"] = map[string]any{"kind": o.Kind, "id": o.ID, "eventId": o.EventID, "revision": strconv.FormatInt(o.Revision, 10)}
				}
			}
			if selected {
				c, err := cursors([]string{user, id})
				if err != nil {
					return nil, err
				}
				token, err := c.Encode([]any{strconv.FormatInt(seq, 10)})
				if err != nil {
					return nil, err
				}
				row["cursor"] = token
			}
			result = append(result, row)
		}
		return result, rows.Err()
	})
}
