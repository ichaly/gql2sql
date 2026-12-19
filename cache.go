package gql2sql

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"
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

type cachedRows struct {
	rows    []string
	expires time.Time
}

type resultKey struct{}
type resultPlan struct {
	deps   []Dependency
	grants []Grant
	ttl    time.Duration
	skip   bool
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
	if len(my.grants) == 0 || m.CacheTTL < my.ttl {
		my.ttl = m.CacheTTL
	}
	// Time alone cannot invalidate a row that is no longer visible to this caller.
	if len(g.Match) > 0 || g.Inherit || g.Tenant != "" || g.Partition != "" {
		my.ttl = 0
	}
	my.grants = append(my.grants, g)
}

func (my *resultPlan) eligible(e *Engine) bool {
	return my != nil && !my.skip && len(my.deps) > 0 && (e.revision != nil || my.ttl > 0)
}

func (my *resultPlan) lookup(ctx context.Context, c *tableCompiler, db Runner, query string) (key [sha256.Size]byte, entry cachedRows) {
	e := c.engine
	var version string
	if e.revision != nil {
		var err error
		version, err = e.revision(ctx, db, my.deps...)
		if err != nil && e.report != nil {
			e.report(ctx, err)
		}
		if err != nil || version == "" {
			return
		}
	} else {
		entry.expires = time.Now().Add(my.ttl)
	}
	b, err := json.Marshal([]any{query, c.args, my.deps, my.grants, version})
	if err != nil {
		if e.report != nil {
			e.report(ctx, err)
		}
		return
	}
	key = sha256.Sum256(b)
	if hit, ok := e.results.Get(key); ok && (hit.expires.IsZero() || time.Now().Before(hit.expires)) {
		entry = hit
	}
	return
}

func (my cachedRows) store(e *Engine, key [sha256.Size]byte, rows []string) {
	budget := 1 << 20
	for _, row := range rows {
		budget -= len(row)
		if budget < 0 {
			return
		}
	}
	my.rows = rows
	e.results.Add(key, my)
}
