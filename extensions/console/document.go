package console

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type NamedColumn struct {
	Name   string `json:"name"`
	Column string `json:"column"`
}
type LocalJoin struct {
	Name   string `json:"name"`
	Column string `json:"column"`
	Table  string `json:"table"`
}
type Resource struct {
	CacheSeconds *int          `json:"cacheSeconds,omitempty"`
	Table        string        `json:"table"`
	Name         string        `json:"name,omitempty"`
	Tenant       string        `json:"tenant,omitempty"`
	Fields       []string      `json:"fields"`
	Conditional  []string      `json:"conditional"`
	Search       []string      `json:"search"`
	Writable     []string      `json:"writable"`
	Operations   []string      `json:"operations"`
	Groups       []string      `json:"groups"`
	Sums         []string      `json:"sums"`
	Joins        []LocalJoin   `json:"joins,omitempty"`
	Relations    []NamedColumn `json:"relations,omitempty"`
	References   []NamedColumn `json:"references,omitempty"`
	Loaders      []string      `json:"loaders,omitempty"`
}
type Link struct {
	From string `json:"from"`
	To   string `json:"to"`
}
type Gateway struct {
	Services  []string `json:"services"`
	Relations []Link   `json:"relations,omitempty"`
}
type Document struct {
	ReadOnly       bool          `json:"readOnly,omitempty"`
	Tables         []string      `json:"tables"`
	ErrorSink      string        `json:"errorSink,omitempty"`
	Gateway        *Gateway      `json:"gateway,omitempty"`
	Exclude        []string      `json:"exclude,omitempty"`
	Resources      []Resource    `json:"resources,omitempty"`
	Many           []engine.Many `json:"many,omitempty"`
	RefreshMs      *int          `json:"refreshMs,omitempty"`
	Documents      []string      `json:"documents"`
	Policy         string        `json:"policy,omitempty"`
	CacheStore     string        `json:"cacheStore,omitempty"`
	RevisionSource string        `json:"revisionSource,omitempty"`
	CacheTables    []string      `json:"cacheTables"`
	Actions        []string      `json:"actions,omitempty"`
}

// Composer selects host-approved services without importing a gateway implementation.
type Composer interface {
	ServiceNames() ([]string, error)
	Compose(context.Context, string, *engine.Engine, []string, map[string]string) (http.Handler, error)
}
type Registry struct {
	Errors    map[string]func(context.Context, error)
	Gateway   Composer
	Policies  map[string]engine.Policy
	Caches    map[string]engine.Cache
	Revisions map[string]engine.Revision
	Actions   map[string]engine.Action
	Loaders   map[string]map[string]engine.Loader // physical table => field name => loader
}

// Copy before adding workspace entries: a host may reuse its configuration.
func extend[V any](base map[string]V, n int) map[string]V {
	out := make(map[string]V, len(base)+n)
	maps.Copy(out, base)
	return out
}

func restrict(base, override []string, explicit bool) ([]string, error) {
	if explicit && base == nil {
		base = []string{}
	}
	if override == nil {
		return base, nil
	}
	for _, v := range override {
		if base != nil && !slices.Contains(base, v) {
			return nil, fmt.Errorf("host disallows %s", v)
		}
	}
	return slices.Clone(override), nil
}
func (my Document) apply(base engine.Config, registry Registry) (engine.Config, error) {
	cfg := base
	cfg.ReadOnly = base.ReadOnly || my.ReadOnly
	if my.ErrorSink != "" {
		sink := registry.Errors[my.ErrorSink]
		if sink == nil {
			return cfg, errors.New("unregistered error sink")
		}
		cfg.OnError = sink
	}
	if my.RefreshMs != nil {
		if *my.RefreshMs < 0 || *my.RefreshMs > 86400000 {
			return cfg, errors.New("invalid refresh interval")
		}
		cfg.Refresh = time.Duration(*my.RefreshMs) * time.Millisecond
	}
	if my.Policy != "" {
		p := registry.Policies[my.Policy]
		if p == nil {
			return cfg, errors.New("unregistered policy")
		}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			host, err := base.Policy(ctx, a)
			if err != nil {
				return engine.Grant{}, err
			}
			more, err := p(ctx, a)
			if err != nil {
				return engine.Grant{}, err
			}
			if host.Tenant != "" && more.Tenant != "" && host.Tenant != more.Tenant {
				return engine.Grant{}, errors.New("conflicting tenant grants")
			}
			more.Tenant = cmp.Or(more.Tenant, host.Tenant)
			if host.MatchAny != nil {
				if more.MatchAny != nil && !reflect.DeepEqual(host.MatchAny, more.MatchAny) {
					return engine.Grant{}, errors.New("conflicting scope alternatives")
				}
				more.MatchAny = host.MatchAny
			}
			more.Inherit = more.Inherit || host.Inherit
			more.AllowUnboundedRead = host.AllowUnboundedRead && more.AllowUnboundedRead
			more.Match = extend(more.Match, len(host.Match))
			for k, v := range host.Match {
				if x, ok := more.Match[k]; ok && !reflect.DeepEqual(x, v) {
					return engine.Grant{}, errors.New("conflicting row grants")
				}
				more.Match[k] = v
			}
			partition, _ := json.Marshal([]string{host.Partition, more.Partition})
			more.Partition = string(partition)
			return more, nil
		}
	}
	if my.CacheStore != "" {
		cfg.Cache = registry.Caches[my.CacheStore]
		if cfg.Cache == nil {
			return cfg, errors.New("unregistered cache store")
		}
		cfg.CacheBytes = 0
	}
	if my.CacheTables != nil {
		tables, err := restrict(base.CacheTables, my.CacheTables, false)
		if err != nil {
			return cfg, err
		}
		cfg.CacheTables = tables
	}
	if my.RevisionSource != "" {
		p := registry.Revisions[my.RevisionSource]
		if p == nil {
			return cfg, errors.New("unregistered revision source")
		}
		cfg.Revision = p
	}
	if my.Documents != nil {
		if len(base.Documents) > 0 && len(my.Documents) == 0 {
			return cfg, errors.New("host requires registered documents")
		}
		var err error
		cfg.Documents, err = restrict(base.Documents, my.Documents, false)
		if err != nil {
			return cfg, err
		}
	}
	cfg.Actions = extend(base.Actions, len(my.Actions))
	for _, key := range my.Actions {
		a, ok := registry.Actions[key]
		if _, exists := cfg.Actions[key]; !ok || exists {
			return cfg, fmt.Errorf("unavailable action %s", key)
		}
		cfg.Actions[key] = a
	}
	disc := *cmp.Or(base.Discovery, &engine.Discovery{})
	rows := disc.Overrides
	explicit := base.Resources != nil
	if explicit {
		rows = base.Resources
		for _, rel := range my.Many {
			if !slices.ContainsFunc(rows, func(r engine.Resource) bool { return r.Table == rel.Table }) {
				return cfg, fmt.Errorf("unavailable junction table %s", rel.Table)
			}
		}
	}
	rows = slices.Clone(rows)
	seen := map[string]bool{}
	for _, r := range my.Resources {
		if seen[r.Table] || catalog.Internal(r.Table) {
			return cfg, errors.New("duplicate or reserved resource")
		}
		seen[r.Table] = true
		i := slices.IndexFunc(rows, func(v engine.Resource) bool { return v.Table == r.Table })
		if i < 0 {
			if explicit {
				return cfg, fmt.Errorf("unknown resource %s", r.Table)
			}
			i = len(rows)
			rows = append(rows, engine.Resource{Table: r.Table})
		}
		v := &rows[i]
		if explicit && v.Operations == nil && slices.Contains(r.Operations, "delete") {
			return cfg, errors.New("host disallows delete")
		}
		if n := r.CacheSeconds; n != nil {
			if *n < 0 || *n > 2147483647 {
				return cfg, errors.New("invalid cache duration")
			}
			ttl := time.Duration(*n) * time.Second
			if v.CacheTTL > 0 && (ttl > v.CacheTTL || ttl == 0 && cfg.Revision != nil) {
				return cfg, fmt.Errorf("cache duration exceeds host limit for %s", r.Table)
			}
			v.CacheTTL = ttl
		}
		// Joins may use an unselected host field but never its tenant key or an excluded field.
		hostFields, hostTenant := v.Fields, v.Tenant
		allowed := func(key string) bool {
			return !explicit || slices.Contains(hostFields, key) && key != hostTenant && !slices.Contains(my.Exclude, r.Table+"."+key)
		}
		for _, j := range r.Joins {
			if !allowed(j.Column) {
				return cfg, fmt.Errorf("unavailable relation key %s.%s", r.Table, j.Column)
			}
		}
		if r.Name != "" && v.Name != "" && v.Name != r.Name {
			return cfg, errors.New("host owns resource name")
		}
		if r.Tenant != "" && v.Tenant != "" && v.Tenant != r.Tenant {
			return cfg, errors.New("host owns tenant key")
		}
		v.Name, v.Tenant = cmp.Or(v.Name, r.Name), cmp.Or(v.Tenant, r.Tenant)
		for _, pair := range []struct {
			dst *[]string
			src []string
		}{{&v.Fields, r.Fields}, {&v.Conditional, r.Conditional}, {&v.Writable, r.Writable}, {&v.Operations, r.Operations}, {&v.Groups, r.Groups}, {&v.Sums, r.Sums}} {
			value, err := restrict(*pair.dst, pair.src, explicit && pair.dst != &v.Operations)
			if err != nil {
				return cfg, err
			}
			*pair.dst = value
		}
		if r.Search != nil {
			if !v.Search.CrossField && (v.Search.Columns != nil || v.Search.Config != "") {
				return cfg, errors.New("host owns indexed search")
			}
			columns, err := restrict(v.Search.Columns, r.Search, explicit)
			if err != nil {
				return cfg, err
			}
			v.Search = engine.Search{}
			if len(columns) > 0 {
				v.Search = engine.Search{CrossField: true, Columns: columns}
			}
		}
		if len(r.Joins) > 0 {
			v.Joins = extend(v.Joins, len(r.Joins))
			for _, j := range r.Joins {
				if _, ok := v.Joins[j.Name]; ok {
					return cfg, errors.New("duplicate join")
				}
				v.Joins[j.Name] = engine.Join{Column: j.Column, Table: j.Table}
			}
		}
		for _, pair := range []struct {
			dst *map[string]string
			src []NamedColumn
		}{{&v.Relations, r.Relations}, {&v.References, r.References}} {
			if len(pair.src) == 0 {
				continue
			}
			m := extend(*pair.dst, len(pair.src))
			for _, c := range pair.src {
				if !allowed(c.Column) || v.Fields != nil && !slices.Contains(v.Fields, c.Column) {
					return cfg, fmt.Errorf("unavailable relation key %s.%s", r.Table, c.Column)
				}
				if _, ok := m[c.Name]; ok {
					return cfg, errors.New("duplicate relation")
				}
				m[c.Name] = c.Column
			}
			*pair.dst = m
		}
		if len(r.Loaders) > 0 {
			v.Loaders = extend(v.Loaders, len(r.Loaders))
			for _, name := range r.Loaders {
				l := registry.Loaders[r.Table][name]
				if l.Load == nil || v.Loaders[name].Load != nil {
					return cfg, errors.New("unavailable loader")
				}
				v.Loaders[name] = l
			}
		}
	}
	cfg.Many = append(slices.Clone(base.Many), my.Many...)
	if explicit {
		for _, path := range my.Exclude {
			table, col, field := strings.Cut(path, ".")
			if field && slices.Contains(my.Exclude, table) {
				continue
			}
			i := slices.IndexFunc(rows, func(r engine.Resource) bool { return r.Table == table })
			if i < 0 {
				return cfg, fmt.Errorf("unknown exclusion %s", path)
			}
			if !field {
				rows = slices.Delete(rows, i, i+1)
				continue
			}
			v := &rows[i]
			if !slices.Contains(v.Fields, col) {
				return cfg, fmt.Errorf("unknown exclusion %s", path)
			}
			excludeColumns(v, func(f string) bool { return f == col })
		}
		cfg.Resources = rows
	} else {
		disc.Exclude = append(slices.Clone(disc.Exclude), my.Exclude...)
		rows = slices.DeleteFunc(rows, func(r engine.Resource) bool { return r.View == nil && slices.Contains(disc.Exclude, r.Table) })
		for i := range rows {
			r := &rows[i]
			excludeColumns(r, func(f string) bool {
				return slices.Contains(disc.Exclude, r.Table+"."+f) || slices.Contains(disc.Exclude, "*."+f)
			})
		}
		disc.Overrides = rows
		cfg.Discovery = &disc
	}
	return cfg, nil
}

func excludeColumns(r *engine.Resource, match func(string) bool) {
	for _, fields := range []*[]string{&r.Fields, &r.Conditional, &r.Writable, &r.Groups, &r.Sums} {
		if slices.ContainsFunc(*fields, match) {
			*fields = slices.DeleteFunc(slices.Clone(*fields), match)
		}
	}
}
