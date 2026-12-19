package gql2sql

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestCacheBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		c := newResultCache(Config{CacheBytes: 5}, sqlite.Dialect{})
		set := func(k, v string) {
			if err := c.Set(ctx, k, v, time.Second); err != nil {
				t.Fatal(err)
			}
		}
		check := func(k, want string) {
			t.Helper()
			if got, err := c.Get(ctx, k); err != nil || got != want {
				t.Fatalf("%s: %q, want %q (%v)", k, got, want, err)
			}
		}
		set("a", "12")
		set("b", "345")
		set("c", "123456")
		check("c", "")
		check("a", "12")
		set("d", "99")
		check("b", "")
		set("d", "123")
		check("a", "12")
		check("d", "123")
		time.Sleep(time.Second)
		check("a", "")
		check("d", "")
	})
}

func TestCacheFlight(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c := &tableCompiler{engine: &Engine{results: newResultCache(Config{}, sqlite.Dialect{})}}
			var calls atomic.Int32
			unblock := make(chan struct{})
			read := func(ctx context.Context) <-chan error {
				done := make(chan error, 1)
				go func() {
					plan := resultPlan{ttl: time.Minute}
					rows, err := plan.read(ctx, c, nil, "SELECT ...", 1, func() ([]string, error) {
						calls.Add(1)
						select {
						case <-ctx.Done():
							return nil, ctx.Err()
						case <-unblock:
							return []string{"[[1]]"}, nil
						}
					})
					if err == nil && !slices.Equal(rows, []string{"[[1]]"}) {
						t.Errorf("unexpected result %v", rows)
					}
					done <- err
				}()
				return done
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a, b := ctx, t.Context()
			if !cancelFirst {
				a, b = b, a
			}
			first := read(a)
			synctest.Wait()
			second := read(b)
			var third <-chan error
			if !cancelFirst {
				third = read(t.Context())
			}
			synctest.Wait()
			if calls.Load() != 1 {
				t.Fatal("duplicate SQL")
			}
			cancel()
			if !cancelFirst {
				first, second = second, first
			}
			if !errors.Is(<-first, context.Canceled) {
				t.Fatal("cancellation ignored")
			}
			synctest.Wait()
			close(unblock)
			if err := <-second; err != nil {
				t.Fatal(err)
			}
			if third != nil {
				if err := <-third; err != nil {
					t.Fatal(err)
				}
			}
			if cancelFirst {
				if calls.Load() != 2 {
					t.Fatal("live waiter did not retry")
				}
			} else if err := <-read(t.Context()); err != nil || calls.Load() != 1 {
				t.Fatal("cache miss after successful read", err)
			}
		})
	}
}
