package gql2sql

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

// Every subscriber has already authenticated and compiled its SQL. Only the
// raw database round trip is shared, never loaders, cursors or response maps.
type pollQueue struct {
	epoch   time.Time
	mu      sync.Mutex
	pending map[string]*pollGroup
}

type pollGroup struct {
	done    chan struct{}
	timer   *time.Timer
	cancel  context.CancelFunc
	waiting int
	args    [][]any
	raw     []string
	err     error
}

func (my *readBatch) preparePoll() {
	c := &my.compiler
	if d, ok := c.dialect.(catalog.BatchBindings); ok {
		c.dialect, my.rebind = d.BatchBindings()
	} else if c.positional() {
		my.rebind = func(expr string, _ int) string { return expr }
	}
}

func (my *pollQueue) read(ctx context.Context, e *Engine, expr string, args []any, bind func(string, int) string) ([]string, error) {
	my.mu.Lock()
	group := my.pending[expr]
	if group == nil || group.waiting == 0 {
		batch, cancel := context.WithCancel(e.lifetime)
		group = &pollGroup{done: make(chan struct{}), cancel: cancel}
		ensureMap(&my.pending)[expr] = group
		group.timer = time.AfterFunc(min(e.refresh/10, 10*time.Millisecond), func() {
			my.mu.Lock()
			if my.pending[expr] == group {
				delete(my.pending, expr)
			}
			my.mu.Unlock()
			defer close(group.done)
			defer cancel()
			group.err = group.fetch(batch, e.db, expr, bind)
		})
	}
	group.waiting++
	// Do not wait out the collection interval once every active stream is here.
	if group.waiting == len(e.streams) && group.timer.Stop() {
		group.timer.Reset(0)
	}
	i := 0
	for i < len(group.args) && !reflect.DeepEqual(group.args[i], args) {
		i++
	}
	if i == len(group.args) {
		group.args = append(group.args, args)
	}
	my.mu.Unlock()
	select {
	case <-ctx.Done():
		my.mu.Lock()
		group.waiting--
		if group.waiting == 0 {
			group.cancel()
		}
		my.mu.Unlock()
		return nil, ctx.Err()
	case <-group.done:
		if group.err != nil {
			// Isolate a parameter-dependent database error to the failing member.
			if len(group.args) > 1 && ctx.Err() == nil {
				return readResults(ctx, e.db, "SELECT "+bind(expr, 0), args, 1, nil)
			}
			return nil, group.err
		}
		return group.raw[i : i+1 : i+1], nil
	}
}

func (my *pollGroup) fetch(ctx context.Context, r Runner, expr string, bind func(string, int) string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(my.args) == 1 {
		var err error
		my.raw, err = readResults(ctx, r, "SELECT "+bind(expr, 0), my.args[0], 1, nil)
		return err
	}
	var query strings.Builder
	query.Grow((len(expr)+1)*len(my.args) + 7)
	query.WriteString("SELECT ")
	args := make([]any, 0, len(my.args[0])*len(my.args))
	for i, values := range my.args {
		if i > 0 {
			query.WriteByte(',')
		}
		query.WriteString(bind(expr, len(args)))
		args = append(args, values...)
	}
	var err error
	my.raw, err = readResults(ctx, r, query.String(), args, len(my.args), nil)
	return err
}
