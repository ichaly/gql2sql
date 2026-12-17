package watch

import (
	"context"
	"sync"
	"time"
)

// Assignment identifies a running observation. Never expose the fence to clients.
type Assignment struct{ Owner, ID, Fence string }

// Active returns approved assignments for one resolved definition in ID order.
func (my *Inbox) Active(ctx context.Context, action, flow string) ([]Assignment, error) {
	now := time.Now().UnixMilli()
	rows, err := my.db.QueryContext(ctx, my.active, action, flow, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rules []Assignment
	for rows.Next() {
		var rule Assignment
		if err := rows.Scan(&rule.Owner, &rule.ID, &rule.Fence); err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

// Supervise reconciles a trusted assignment list. Stopped observations are
// retried on the next pass. An unchanged assignment keeps its running stream.
// Observe must honor context cancellation. Report may be called concurrently.
func Supervise(ctx context.Context, interval time.Duration, list func(context.Context) ([]Assignment, error), observe func(context.Context, Assignment) error, report func(error)) {
	var group sync.WaitGroup
	defer group.Wait()
	type stream struct {
		ctx    context.Context
		cancel context.CancelFunc
	}
	active := map[Assignment]stream{}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for ctx.Err() == nil {
		rules, err := list(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			report(err)
		} else {
			next := make(map[Assignment]stream, len(rules))
			for _, rule := range rules {
				if _, ok := next[rule]; ok {
					continue
				}
				if current, ok := active[rule]; ok && current.ctx.Err() == nil {
					next[rule] = current
					delete(active, rule)
					continue
				}
				child, cancel := context.WithCancel(ctx)
				next[rule] = stream{child, cancel}
				group.Go(func() {
					defer cancel()
					if err := observe(child, rule); err != nil && child.Err() == nil {
						report(err)
					}
				})
			}
			for _, old := range active {
				old.cancel()
			}
			active = next
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
