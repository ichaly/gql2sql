package watch_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/watch"
)

func TestSupervise(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rule := watch.Assignment{Owner: "A", ID: "orders", Fence: "v1"}
		failed := errors.New("stream interrupted")
		round := 0
		list := func(context.Context) ([]watch.Assignment, error) {
			round++
			switch round {
			case 4:
				return nil, failed
			case 5:
				rule.Fence = "v2"
			case 6:
				return nil, nil
			}
			return []watch.Assignment{rule, rule}, nil
		}
		var starts, stops, reports atomic.Int32
		observe := func(ctx context.Context, rule watch.Assignment) error {
			if starts.Add(1) == 1 {
				return failed
			}
			<-ctx.Done()
			stops.Add(1)
			return ctx.Err()
		}
		report := func(err error) {
			if err != failed {
				t.Error(err)
			}
			reports.Add(1)
		}
		go watch.Supervise(ctx, time.Minute, list, observe, report)
		check := func(n, end, problems int32) {
			t.Helper()
			synctest.Wait()
			if starts.Load() != n || stops.Load() != end || reports.Load() != problems {
				t.Fatal(starts.Load(), stops.Load(), reports.Load())
			}
		}
		check(1, 0, 1)
		for _, want := range [][3]int32{{2, 0, 1}, {2, 0, 1}, {2, 0, 2}, {3, 1, 2}, {3, 2, 2}, {4, 2, 2}} {
			time.Sleep(time.Minute)
			check(want[0], want[1], want[2])
		}
		cancel()
		check(4, 3, 2)
	})
}

func TestSuperviseStopDuringList(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	list := func(ctx context.Context) ([]watch.Assignment, error) { cancel(); return nil, ctx.Err() }
	watch.Supervise(ctx, time.Minute, list, func(context.Context, watch.Assignment) error { t.Error("observer started after stop"); return nil }, func(err error) { t.Error(err) })
}
