package watch

import (
	"context"
	"crypto/rand"
	"time"

	engine "gitee.com/ichaly/gql2sql"
)

// Fail records one transient subscription failure and invalidates the failed
// observer's assignment. Pass zero for the default five consecutive failures.
// Raw driver and GraphQL errors belong only in the host's error handler.
func (my Position) Fail(ctx context.Context, limit int) (terminal bool, err error) {
	if my.inbox == nil || my.failures < 0 || limit < 0 {
		return false, ErrStale
	}
	if limit == 0 {
		limit = 5
	}
	n := my.failures + 1
	terminal = n >= limit
	status := "active"
	now := time.Now().UnixMilli()
	var retry any
	if terminal {
		status = "error"
	} else {
		delay := min(time.Second<<min(n-1, 9), 5*time.Minute)
		retry = now + delay.Milliseconds()
	}
	b := my.inbox.d.Bind
	err = my.updateRetry(ctx, now, "state="+b(1)+",failure_count="+b(2)+",retry_at="+b(3)+",fence="+b(4)+",last_error='subscription failed'", status, n, retry, rand.Text())
	return terminal && err == nil, err
}

// An identical first snapshot after a reconnect clears failures without
// adding another event or moving the cursor.
func (my Position) recovered(ctx context.Context) (Position, bool, error) {
	if err := my.updateRetry(ctx, time.Now().UnixMilli(), "failure_count=0,retry_at=NULL,last_error=NULL"); err != nil {
		return my, false, err
	}
	my.failures = 0
	return my, false, nil
}

func (my Position) updateRetry(ctx context.Context, now int64, changes string, args ...any) error {
	b := my.inbox.d.Bind
	n := len(args) + 1
	query := "UPDATE " + my.inbox.rules + " SET " + changes + ",updated_at=" + b(n) +
		" WHERE owner_ref=" + b(n+1) + " AND id=" + b(n+2) + " AND fence=" + b(n+3) +
		" AND revision=" + b(n+4) + " AND failure_count=" + b(n+5) + " AND state='active' AND (expires_at IS NULL OR expires_at>" + b(n+6) + ")"
	return oneRow(my.inbox.db.ExecContext(ctx, query, append(args, now, my.owner, my.id, my.fence, my.revision, my.failures, now)...))
}

// Restart allows the owner to retry a stopped subscription. Never grant
// callers direct write access to state, retry_at, failure_count or fence.
func (my *Inbox) Restart(resource string) engine.Action {
	return my.transition(resource, "error", "active", "重新启动一条因连续失败而停止的本人订阅，保留审批、游标与已投递事件。")
}

// Pause invalidates the current observer without losing its checkpoint.
func (my *Inbox) Pause(resource string) engine.Action {
	return my.transition(resource, "active", "paused", "暂停本人的订阅，保留审批、游标与重试记录。")
}

// Resume keeps any outstanding retry deadline and prior approvals.
func (my *Inbox) Resume(resource string) engine.Action {
	return my.transition(resource, "paused", "active", "恢复本人已暂停的订阅，仍需符合原有审批与重试条件。")
}

func (my *Inbox) transition(resource, from, to, description string) engine.Action {
	b := my.d.Bind
	reset := ""
	if from == "error" {
		reset = "failure_count=0,retry_at=NULL,last_error=NULL,"
	}
	query := "UPDATE " + my.rules + " SET state='" + to + "'," + reset + "fence=" + b(1) + ",updated_at=" + b(2) +
		" WHERE id=" + b(3) + " AND owner_ref=" + b(4) + " AND state='" + from + "' AND (expires_at IS NULL OR expires_at>" + b(5) + ")"
	return engine.Action{Resource: resource, Description: description, ReadKeys: []string{"state", "failure_count", "retry_at"},
		Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) ([]any, error) {
			keys := args["keys"].([]any)
			if len(keys) != 1 || g.Tenant == "" {
				return nil, ErrStale
			}
			now := time.Now().UnixMilli()
			if err := oneRow(r.ExecContext(ctx, query, rand.Text(), now, keys[0], g.Tenant, now)); err != nil {
				return nil, err
			}
			return keys, nil
		}}
}
