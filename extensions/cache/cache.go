// Package cache adapts an eko/gocache store to gql2sql.Cache.
// The host owns the client, its limits, timeouts and lifetime.
package cache

import (
	"context"
	"errors"
	"time"

	"github.com/eko/gocache/lib/v4/cache"
	"github.com/eko/gocache/lib/v4/store"
)

type Cache struct{ entries *cache.Cache[string] }

func New(backend store.StoreInterface) *Cache {
	return &Cache{cache.New[string](backend)}
}

func (my *Cache) Get(ctx context.Context, key string) (string, error) {
	value, err := my.entries.Get(ctx, key)
	if _, miss := errors.AsType[*store.NotFound](err); miss {
		return "", nil
	}
	return value, err
}

func (my *Cache) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	// Some stores include the full payload in rejection errors.
	if err := my.entries.Set(ctx, key, value, store.WithExpiration(ttl), store.WithCost(int64(len(key)+len(value)))); err != nil {
		return errors.New("gocache write failed")
	}
	return nil
}
