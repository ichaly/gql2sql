package watch

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

var actionDecision, flowDecision = reviewDecision("Action"), reviewDecision("Flow")

func reviewDecision(kind string) *gql.Enum {
	values := gql.EnumValueConfigMap{
		"approve": {Value: "approve", Description: "批准当前版本。"},
		"reject":  {Value: "reject", Description: "拒绝当前版本并撤回批准。"},
	}
	if kind == "Flow" {
		values["preview"] = &gql.EnumValueConfig{Value: "preview", Description: "试运行当前流程，保持审核决定。"}
	}
	return gql.NewEnum(gql.EnumConfig{Name: "Watch" + kind + "Decision", Values: values})
}

// ReviewFlow binds approval to a successful preview of the current flow.
// Only expose on an owner-scoped resource with read-only review columns.
func (my *Inbox) ReviewFlow(resource string, flow FlowPreview) engine.Action {
	return my.review(resource, flow.Resolve, &flow)
}

// ReviewAction binds the decision to exactly one visible rule. Register only
// on the Inbox rules table, with owner_ref as its tenant column. Do not expose
// direct updates to either decision column or the action hash.
func (my *Inbox) ReviewAction(resource string, resolve ResolveAction) engine.Action {
	return my.review(resource, resolve, nil)
}

func (my *Inbox) review(resource string, resolve ResolveAction, flow *FlowPreview) engine.Action {
	b := my.d.Bind
	kind, label := "Action", "动作"
	fields := []string{"action_hash", "approved_hash", "rejected_hash"}
	decisionType := actionDecision
	extra, update := "NULL", ""
	args := gql.FieldConfigArgument{}
	if flow != nil {
		kind, label = "Flow", "流程"
		fields = []string{"flow_hash", "approved_flow_hash", "rejected_flow_hash", "flow_preview"}
		extra = "flow_preview"
		update = ",flow_preview=" + b(4)
		decisionType = flowDecision
		args["samples"] = &gql.ArgumentConfig{Type: gql.NewList(gql.NewNonNull(flow.Sample)), Description: "提供 1 至 20 个样本，省略时使用最近的完整事件。"}
		args["eventLimit"] = &gql.ArgumentConfig{Type: gql.Int, Description: "历史事件数量，取值 1 至 20，不能与 samples 同用。"}
	}
	expected := "expected" + kind + "Hash"
	args["decision"] = &gql.ArgumentConfig{Type: gql.NewNonNull(decisionType)}
	args[expected] = &gql.ArgumentConfig{Type: gql.NewNonNull(gql.String), Description: "审核时读取的当前" + label + "摘要。"}
	read := "SELECT id,owner_ref," + strings.Join(fields[:3], ",") + "," + extra + " FROM " + my.rules + " WHERE id=" + b(1) + " AND owner_ref=" + b(2)
	n := len(fields) + 1
	write := "UPDATE " + my.rules + " SET " + fields[1] + "=" + b(1) + "," + fields[2] + "=" + b(2) + ",updated_at=" + b(3) + update
	where := " WHERE id=" + b(n) + " AND owner_ref=" + b(n+1) + " AND " + fields[0] + "=" + b(n+2)
	revoke := write + ",fence=" + b(n) + " WHERE id=" + b(n+1) + " AND owner_ref=" + b(n+2) + " AND " + fields[0] + "=" + b(n+3)
	write += where
	return engine.Action{Exclusive: true, Resource: resource, Description: "仅审核一条本人可见的订阅" + label + "。keys 必须恰好包含一个主键。", ReadKeys: fields, Args: args,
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
			var approved, rejected, stored sql.NullString
			if err := rows.Scan(&id, &owner, &hash, &approved, &rejected, &stored); err != nil {
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
			if id != keys[0] || owner != g.Tenant || hash == "" || hash != args[expected] {
				return nil, ErrStale
			}
			actual, err := resolve(ctx, r, owner, id)
			if err != nil {
				return nil, err
			}
			if actual != hash {
				return nil, ErrStale
			}
			decision := args["decision"]
			yes, no, next := approved, rejected, stored
			if decision == "reject" {
				if args["samples"] != nil || args["eventLimit"] != nil {
					return nil, errors.New("reject cannot preview")
				}
				yes, no = sql.NullString{}, sql.NullString{String: hash, Valid: true}
			} else {
				ok := true
				if flow != nil {
					data, passed, err := my.evaluate(ctx, r, flow, owner, id, hash, stored.String, args)
					if err != nil {
						return nil, err
					}
					next = sql.NullString{String: data, Valid: true}
					ok = passed
				}
				if decision == "approve" {
					yes, no = sql.NullString{}, sql.NullString{}
					if ok {
						yes = sql.NullString{String: hash, Valid: true}
					}
				}
			}
			if approved != yes || rejected != no || next != stored {
				query := write
				params := []any{yes, no, time.Now().UnixMilli()}
				if flow != nil {
					params = append(params, next)
				}
				if approved.Valid && !yes.Valid {
					query = revoke
					params = append(params, rand.Text())
				}
				if err := oneRow(r.ExecContext(ctx, query, append(params, id, owner, hash)...)); err != nil {
					return nil, err
				}
			}
			return keys, nil
		},
	}
}

// ReviewVersion is read from the authorized, locked rule by the host.
type ReviewVersion struct {
	Fence, ActionHash, FlowHash string
}

// Revise replaces hashes in the same transaction as the definition update.
// Include the effective flow hash in the action's settings. The returned
// fence is usable only after commit.
func (my *Inbox) Revise(ctx context.Context, tx engine.Runner, owner, id string, old ReviewVersion, actionHash, flowHash string) (string, error) {
	if tx == nil || owner == "" || id == "" || old.Fence == "" {
		return "", ErrStale
	}
	reset := ""
	if old.ActionHash != actionHash {
		reset = ",approved_hash=NULL,rejected_hash=NULL"
	}
	if old.FlowHash != flowHash {
		if actionHash != "" && old.ActionHash == actionHash {
			return "", ErrStale
		}
		reset += ",approved_flow_hash=NULL,rejected_flow_hash=NULL,flow_preview=NULL"
	}
	b := my.d.Bind
	query := "UPDATE " + my.rules + " SET action_hash=" + b(1) + ",flow_hash=" + b(2) + ",fence=" + b(3) + ",absence_at=0,absence_count=0,failure_count=0,retry_at=NULL,last_error=NULL,updated_at=" + b(4) + reset +
		" WHERE owner_ref=" + b(5) + " AND id=" + b(6) + " AND fence=" + b(7) + " AND action_hash=" + b(8) + " AND flow_hash=" + b(9)
	next := rand.Text()
	if err := oneRow(tx.ExecContext(ctx, query, actionHash, flowHash, next, time.Now().UnixMilli(), owner, id, old.Fence, old.ActionHash, old.FlowHash)); err != nil {
		return "", err
	}
	return next, nil
}
