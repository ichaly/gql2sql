package watch

import (
	"context"
	"database/sql"
	"errors"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

var decision = gql.NewEnum(gql.EnumConfig{Name: "WatchActionDecision", Values: gql.EnumValueConfigMap{
	"approve": {Value: "approve", Description: "批准当前动作。"},
	"reject":  {Value: "reject", Description: "拒绝当前动作并撤回批准。"},
}})

// ReviewAction binds the decision to exactly one visible rule. Register only
// on the Inbox rules table, with owner_ref as its tenant column. Do not expose
// direct updates to either decision column or the action hash.
func (my *Inbox) ReviewAction(resource string, resolve ResolveAction) engine.Action {
	b := my.d.Bind
	read := "SELECT id,owner_ref,action_hash,approved_hash,rejected_hash FROM " + my.rules + " WHERE id=" + b(1) + " AND owner_ref=" + b(2)
	write := "UPDATE " + my.rules + " SET approved_hash=" + b(1) + ",rejected_hash=" + b(2) + ",updated_at=" + b(3) + " WHERE id=" + b(4) + " AND owner_ref=" + b(5) + " AND action_hash=" + b(6)
	return engine.Action{
		Resource: resource, Description: "仅审核一条本人可见的订阅动作。keys 必须恰好包含一个主键。动作变更后须重新审核。",
		ReadKeys: []string{"action_hash", "approved_hash", "rejected_hash"},
		Args: gql.FieldConfigArgument{
			"decision":           {Type: gql.NewNonNull(decision)},
			"expectedActionHash": {Type: gql.NewNonNull(gql.String), Description: "审核页面读取的当前动作摘要。"},
		},
		Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) ([]any, error) {
			keys := args["keys"].([]any)
			if len(keys) != 1 || g.Tenant == "" || resolve == nil {
				return nil, errors.New("expected one review target")
			}
			rows, err := r.QueryContext(ctx, read, keys[0], g.Tenant)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			if !rows.Next() {
				if err := rows.Err(); err != nil {
					return nil, err
				}
				return nil, ErrStale
			}
			var id, owner, hash string
			var approved, rejected sql.NullString
			if err := rows.Scan(&id, &owner, &hash, &approved, &rejected); err != nil {
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
			if id != keys[0] || owner != g.Tenant || hash == "" || hash != args["expectedActionHash"] {
				return nil, ErrStale
			}
			actual, err := resolve(ctx, r, owner, id)
			if err != nil {
				return nil, err
			}
			if actual != hash {
				return nil, ErrStale
			}
			var yes, no sql.NullString
			if args["decision"] == "approve" {
				yes = sql.NullString{String: hash, Valid: true}
			} else {
				no = sql.NullString{String: hash, Valid: true}
			}
			if approved != yes || rejected != no {
				if err := oneRow(r.ExecContext(ctx, write, yes, no, time.Now().UnixMilli(), id, owner, hash)); err != nil {
					return nil, err
				}
			}
			return keys, nil
		},
	}
}
