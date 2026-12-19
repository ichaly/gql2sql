package gql2sql

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/hashicorp/golang-lru/v2/simplelru"
)

// Dependency is a physical table and its authorized tenant. Global tables have no tenant.
type Dependency struct{ Table, Tenant string }

// Revision reads one committed version covering every dependency in the batch.
// An empty value or an error always bypasses both cache reads and writes.
type Revision func(context.Context, Runner, ...Dependency) (string, error)

// Dependencies lists physical resources reachable from the selected roots in
// this schema, including hidden junctions. It never discovers additional tables.
func (my *Schema) Dependencies(roots ...string) ([]Resource, error) {
	sources := map[string]Resource{}
	seen := map[*tableSchema]bool{}
	add := func(m *model) {
		sources[m.Table] = Resource{Table: m.Table, Tenant: m.Tenant, View: m.View}
	}
	var visit func(*tableSchema)
	visit = func(t *tableSchema) {
		if seen[t] {
			return
		}
		seen[t] = true
		if t.embedded == nil && t.function == nil {
			add(t.model)
		}
		for _, rel := range t.relations {
			if rel.pivot != nil {
				add(rel.pivot)
			}
			visit(rel.target)
		}
		for _, u := range t.unions {
			for _, b := range u.branches {
				visit(b.target)
			}
		}
		for _, p := range t.model.parents {
			if parent := my.tables[p.target.Table]; parent != nil {
				visit(parent)
			}
		}
	}
	for _, name := range roots {
		t := my.tables[name]
		if t == nil {
			return nil, fmt.Errorf("unknown dependency root %q", name)
		}
		visit(t)
	}
	resources := make([]Resource, 0, len(sources))
	for _, name := range sortedKeys(sources) {
		resources = append(resources, sources[name])
	}
	return resources, nil
}

// Cache stores opaque SQL results. An empty string means a miss. Implementations
// must be concurrency-safe, honor TTL without renewing it and report failures.
type Cache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
}

const maxResult = 1 << 20

type resultCache struct {
	Cache
	namespace string
	shared    bool
	pending   sync.Map // key to *pendingRead
}
type localEntry struct {
	value   string
	expires time.Time
}
type localCache struct {
	mu          sync.Mutex
	lru         *simplelru.LRU[string, localEntry]
	used, limit int
}

func newResultCache(c Config, d catalog.Dialect) *resultCache {
	shared := c.Cache != nil
	if !shared {
		m := &localCache{limit: cmp.Or(c.CacheBytes, 32<<20)}
		m.lru, _ = simplelru.NewLRU(256, func(_ string, v localEntry) { m.used -= len(v.value) })
		c.Cache = m
	}
	name := fmt.Sprintf("%T", d)
	if id, ok := d.(interface{ CatalogID() string }); ok {
		name = id.CatalogID()
	}
	return &resultCache{Cache: c.Cache, shared: shared, namespace: fmt.Sprintf("%q%q", name, c.CacheNamespace)}
}

func (my *localCache) Get(_ context.Context, key string) (string, error) {
	my.mu.Lock()
	defer my.mu.Unlock()
	v, ok := my.lru.Get(key)
	if ok && !time.Now().Before(v.expires) {
		my.lru.Remove(key)
		return "", nil
	}
	return v.value, nil
}
func (my *localCache) Set(_ context.Context, key, value string, ttl time.Duration) error {
	if len(value) > my.limit {
		return nil
	}
	my.mu.Lock()
	defer my.mu.Unlock()
	my.lru.Remove(key)
	my.lru.Add(key, localEntry{value, time.Now().Add(ttl)})
	my.used += len(value)
	for my.used > my.limit {
		my.lru.RemoveOldest()
	}
	return nil
}

type resultKey struct{}
type resultPlan struct {
	deps              []Dependency
	grants            []Grant
	ttl               time.Duration
	skip, versionOnly bool
}

// Collect at authorization, which also visits implicit filters, inherited grants and pivots.
func (my *resultPlan) add(m *model, g Grant) {
	if m.View != nil || m.Table == "" {
		my.skip = true
		return
	}
	d := Dependency{Table: m.Table}
	if m.Tenant != "" {
		d.Tenant = g.Tenant
	}
	if !slices.Contains(my.deps, d) {
		my.deps = append(my.deps, d)
	}
	if m.CacheTTL == 0 {
		my.versionOnly = true
	} else if my.ttl == 0 || m.CacheTTL < my.ttl {
		my.ttl = m.CacheTTL
	}
	// Time alone cannot invalidate a row that is no longer visible to this caller.
	if len(g.Match) > 0 || g.Inherit || g.Tenant != "" || g.Partition != "" {
		my.versionOnly = true
	}
	my.grants = append(my.grants, g)
}

func (my *resultPlan) eligible(e *Engine) bool {
	return my != nil && !my.skip && len(my.deps) > 0 && (e.revision != nil || !my.versionOnly && my.ttl > 0)
}

// Bind the exact query and policy to the version before sharing any work.
// Encode dynamic values directly into the hash, without a temporary JSON copy.
func (my *resultPlan) key(ctx context.Context, c *tableCompiler, db Runner, query string) (string, error) {
	e := c.engine
	var version string
	if e.revision != nil {
		var err error
		version, err = e.revision(ctx, db, my.deps...)
		if err != nil || version == "" {
			return "", err
		}
		my.ttl = cmp.Or(my.ttl, time.Hour)
	}
	h := sha256.New()
	err := json.NewEncoder(h).Encode(struct {
		Namespace, SQL, Version string
		TTL                     time.Duration
		Args                    []any
		Deps                    []Dependency
		Grants                  []Grant
	}{e.results.namespace, query, version, my.ttl, c.args, my.deps, my.grants})
	if err != nil {
		return "", err
	}
	var sum [sha256.Size]byte
	return "gql2sql:1:" + base64.RawURLEncoding.EncodeToString(h.Sum(sum[:0])), nil
}

// Detect a damaged payload or a value returned for another key by a shared store.
func fingerprint(key, value string) string {
	sum := sha256.Sum256([]byte(key + value))
	return string(sum[:])
}

func (my *resultCache) lookup(ctx context.Context, key string, roots int) ([]string, error) {
	data, err := my.Get(ctx, key)
	if err != nil || data == "" {
		return nil, err
	}
	if my.shared {
		if len(data) <= sha256.Size || len(data) > maxResult+sha256.Size || data[:sha256.Size] != fingerprint(key, data[sha256.Size:]) {
			return nil, errors.New("invalid shared SQL cache entry")
		}
		data = data[sha256.Size:]
	}
	if roots == 1 {
		return []string{data}, nil
	}
	rows := strings.Split(data, "\x00")
	if len(rows) != roots {
		return nil, errors.New("invalid SQL cache batch")
	}
	return rows, nil
}

type pendingRead struct {
	done chan struct{}
	rows []string
	err  error
}

// Share only the read. Each caller reconstructs its own projection and loaders.
func (my *resultPlan) read(ctx context.Context, c *tableCompiler, db Runner, query string, roots int, load func() ([]string, error)) ([]string, error) {
	e := c.engine
	cache := e.results
	key, err := my.key(ctx, c, db, query)
	if err == nil && key == "" {
		return load()
	}
	var hit []string
	if err == nil {
		hit, err = cache.lookup(ctx, key, roots)
	}
	if err != nil {
		if e.report != nil {
			e.report(ctx, err)
		}
		return load()
	}
	if hit != nil {
		return hit, nil
	}
	// Run the first miss inline. If it unwinds before load returns, waiters retry on their own connection.
	first := &pendingRead{done: make(chan struct{}), err: context.Canceled}
	if existing, waiting := cache.pending.LoadOrStore(key, first); waiting {
		r := existing.(*pendingRead)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-r.done:
			if ctx.Err() == nil && (errors.Is(r.err, context.Canceled) || errors.Is(r.err, context.DeadlineExceeded)) {
				return load()
			}
			return r.rows, r.err
		}
	}
	defer close(first.done)
	defer cache.pending.Delete(key)
	deadline := time.Now().Add(my.ttl)
	rows, err := load()
	first.rows, first.err = rows, err
	if err != nil {
		return nil, err
	}
	size := len(rows) - 1
	for _, row := range rows {
		size += len(row)
	}
	if ttl := time.Until(deadline); size <= maxResult && ttl > 0 && ctx.Err() == nil {
		// A literal NUL cannot occur in a JSON document.
		value := strings.Join(rows, "\x00")
		if cache.shared {
			value = fingerprint(key, value) + value
		}
		if err := cache.Set(ctx, key, value, ttl); err != nil && e.report != nil {
			e.report(ctx, err)
		}
	}
	return rows, nil
}
