package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

type Options struct {
	// File selects a single-writer version history instead of database storage.
	File     string
	Module   string
	Base     engine.Config
	Registry Registry
	Identify func(context.Context) (string, error)
	// Poll refreshes published revisions until the OpenWorkspace context is cancelled.
	Poll time.Duration
}
type active struct {
	handler  http.Handler
	engine   *engine.Engine
	revision string
	fields   []string
}
type Workspace struct {
	options Options
	store   versionStore
	api     *engine.Management
	live    atomic.Pointer[active]
	lock    sync.Mutex
}

func OpenWorkspace(ctx context.Context, db *sql.DB, d catalog.Dialect, opts Options) (*Workspace, error) {
	if db == nil || d == nil || opts.Module == "" || len(opts.Module) > 63 || opts.Identify == nil || opts.Base.Policy == nil || opts.Poll < 0 {
		return nil, errors.New("invalid workspace options")
	}
	for _, c := range opts.Module {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return nil, errors.New("invalid module name")
		}
	}
	w := &Workspace{options: opts, store: versionStore{db: db, d: d, module: opts.Module, file: opts.File}}
	if err := w.store.migrate(ctx); err != nil {
		return nil, err
	}
	if _, err := w.store.latest(ctx, ""); err != nil {
		return nil, err
	}
	w.api = w.roots()
	v, err := w.store.latest(ctx, "publish")
	if err != nil {
		return nil, err
	}
	if err := w.loadVersion(ctx, v); err != nil {
		// Keep the management schema available for repair. No business resources are exposed.
		cfg := engine.Config{Policy: opts.Base.Policy, Management: w.api, Resources: []engine.Resource{}}
		fallback, e := engine.New(ctx, db, d, cfg)
		if e != nil {
			return nil, errors.Join(err, e)
		}
		w.live.Store(&active{engine: fallback, handler: fallback})
		if opts.Base.OnError != nil {
			opts.Base.OnError(ctx, err)
		}
	}
	if opts.Poll > 0 {
		go func() {
			tick := time.NewTicker(opts.Poll)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if err := w.Refresh(ctx); err != nil && opts.Base.OnError != nil {
						opts.Base.OnError(ctx, err)
					}
				}
			}
		}()
	}
	return w, nil
}
func (my *Workspace) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	my.live.Load().handler.ServeHTTP(w, r)
}
func (my *Workspace) candidate(ctx context.Context, data []byte) (*active, error) {
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if base := my.options.Base.Resources; base != nil {
		// Explicit host lists are a ceiling for newly exposed relation keys and junction tables.
		for _, rel := range doc.Many {
			if !slices.ContainsFunc(base, func(r engine.Resource) bool { return r.Table == rel.Table }) {
				return nil, fmt.Errorf("unavailable junction table %s", rel.Table)
			}
		}
		for _, r := range doc.Resources {
			i := slices.IndexFunc(base, func(v engine.Resource) bool { return v.Table == r.Table })
			if i < 0 {
				return nil, fmt.Errorf("unknown resource %s", r.Table)
			}
			var keys []string
			for _, j := range r.Joins {
				keys = append(keys, j.Column)
			}
			for _, c := range r.Relations {
				keys = append(keys, c.Column)
			}
			for _, c := range r.References {
				keys = append(keys, c.Column)
			}
			for _, key := range keys {
				if !slices.Contains(base[i].Fields, key) || key == base[i].Tenant || slices.Contains(doc.Exclude, r.Table+"."+key) {
					return nil, fmt.Errorf("unavailable relation key %s.%s", r.Table, key)
				}
			}
		}
	}
	if doc.Tables != nil {
		names, err := my.options.Base.CatalogTables(ctx, my.store.db, my.store.d)
		if err != nil {
			return nil, err
		}
		for _, name := range doc.Tables {
			if catalog.Internal(name) || !slices.Contains(names, name) {
				return nil, fmt.Errorf("unknown table %s", name)
			}
		}
		for _, name := range names {
			if catalog.Internal(name) || slices.Contains(doc.Tables, name) || slices.Contains(doc.Exclude, name) {
				continue
			}
			if my.options.Base.Resources != nil && !slices.ContainsFunc(my.options.Base.Resources, func(r engine.Resource) bool { return r.Table == name }) {
				continue
			}
			doc.Exclude = append(doc.Exclude, name)
		}
	}
	// A discovered tenant_id already scopes this resource; a visual override cannot change that boundary.
	for _, r := range doc.Resources {
		if r.Tenant == "" || r.Tenant == "tenant_id" || my.options.Base.Resources != nil {
			continue
		}
		inherited := ""
		if base := my.options.Base.Discovery; base != nil {
			for _, v := range base.Overrides {
				if v.Table == r.Table {
					inherited = v.Tenant
				}
			}
		}
		if inherited == "" {
			cols, err := my.store.d.Columns(ctx, my.store.db, r.Table)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(cols, func(c catalog.Column) bool { return c.Name == "tenant_id" }) {
				return nil, errors.New("cannot replace inferred tenant_id")
			}
		}
	}
	cfg, err := doc.apply(my.options.Base, my.options.Registry)
	if err != nil {
		return nil, err
	}
	cfg.Management = my.api
	e, err := engine.New(ctx, my.store.db, my.store.d, cfg)
	if err != nil {
		return nil, err
	}
	var handler http.Handler = e
	if spec := doc.Gateway; spec != nil && len(spec.Services)+len(spec.Relations) > 0 {
		if my.options.Registry.Compose == nil {
			return nil, errors.New("gateway adapter unavailable")
		}
		for _, name := range spec.Services {
			if !slices.Contains(my.options.Registry.Services, name) {
				return nil, fmt.Errorf("unknown service %s", name)
			}
		}
		handler, err = my.options.Registry.Compose(ctx, my.options.Module, e, *spec)
		if err != nil {
			return nil, err
		}
	}
	fields := e.Fields()
	if composed, ok := handler.(interface{ Fields() []string }); ok {
		fields = composed.Fields()
	}
	return &active{handler: handler, engine: e, fields: fields}, nil
}
func (my *Workspace) Refresh(ctx context.Context) error {
	my.lock.Lock()
	defer my.lock.Unlock()
	if my.store.file == "" {
		var rev string
		err := my.store.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(revision),0) FROM "+configTable+" WHERE module="+my.store.d.Bind(1)+" AND kind='publish'", my.options.Module).Scan(&rev)
		if err != nil {
			return err
		}
		if live := my.live.Load(); live != nil && live.revision == rev {
			return nil
		}
	}
	v, err := my.store.latest(ctx, "publish")
	if err != nil {
		return err
	}
	return my.loadVersion(ctx, v)
}
func (my *Workspace) loadVersion(ctx context.Context, v Version) error {
	if a := my.live.Load(); a != nil && a.revision == v.Revision {
		return nil
	}
	a, err := my.candidate(ctx, []byte(v.Document))
	if err != nil {
		return err
	}
	a.revision = v.Revision
	my.live.Store(a)
	return nil
}

func parseRevision(s any) (int64, error) {
	n, err := strconv.ParseInt(fmt.Sprint(s), 10, 64)
	if err != nil || n < 0 || n >= 1<<63-1 {
		return 0, errors.New("invalid revision")
	}
	return n, nil
}
func (my *Workspace) resolve(name string, p gql.ResolveParams) (any, error) {
	ctx := p.Context
	actor, err := my.options.Identify(ctx)
	if err != nil || actor == "" || len(actor) > 255 {
		return nil, errors.New("configuration access denied")
	}
	args := p.Args
	if input, ok := args["input"].(map[string]any); ok {
		args = input
	}
	if args["module"] != my.options.Module {
		return nil, errors.New("unknown module")
	}
	switch name {
	case "engineConfig":
		head, err := my.store.latest(ctx, "")
		if err != nil {
			return nil, err
		}
		pub, err := my.store.latest(ctx, "publish")
		if err != nil {
			return nil, err
		}
		var locked []string
		if my.options.Base.Discovery != nil {
			locked = my.options.Base.Discovery.Exclude
		}
		reg := my.options.Registry
		a := my.live.Load()
		return map[string]any{"resources": a.engine.PublicResources(), "locked": locked, "bindings": map[string]any{"policies": slices.Sorted(maps.Keys(reg.Policies)), "caches": slices.Sorted(maps.Keys(reg.Revisions)), "actions": slices.Sorted(maps.Keys(reg.Actions)), "services": reg.Services, "errors": slices.Sorted(maps.Keys(reg.Errors))}, "revision": head.Revision, "publishedRevision": pub.Revision, "loadedRevision": my.live.Load().revision, "document": head.Document, "publishedDocument": pub.Document, "kind": head.Kind}, nil
	case "engineCatalog":
		srv := Server{db: my.store.db, dialect: my.store.d, base: my.options.Base}
		tables, err := srv.tables(ctx)
		if err != nil {
			return nil, err
		}
		var comments catalog.Comments
		if reader, ok := srv.dialect.(catalog.CommentReader); ok {
			comments, err = reader.Comments(ctx, srv.db)
			if err != nil {
				return nil, err
			}
		}
		out := []map[string]any{}
		for _, t := range slices.Sorted(maps.Keys(tables)) {
			v := tables[t]
			base := my.options.Base
			rules := base.Resources
			if base.Discovery != nil {
				rules = base.Discovery.Overrides
			}
			i := slices.IndexFunc(rules, func(r engine.Resource) bool { return r.Table == t })
			var viewKey any
			if i >= 0 && rules[i].View != nil {
				viewKey = rules[i].View.Key
			}
			var lockedFields []string
			restrictFields := i >= 0 && (rules[i].Fields != nil || base.Resources != nil)
			columns := make([]map[string]any, 0, len(v.Columns))
			for _, c := range v.Columns {
				if restrictFields && !slices.Contains(rules[i].Fields, c.Name) {
					lockedFields = append(lockedFields, c.Name)
				}
				columns = append(columns, map[string]any{
					"name": c.Name, "type": c.Type, "comment": comments[t][c.Name],
					"required": c.Required, "default": c.Default, "primary": c.Primary, "generated": c.Generated,
				})
			}
			out = append(out, map[string]any{"name": t, "viewKey": viewKey, "comment": comments[t][""], "columns": columns, "locked": base.Resources != nil && i < 0, "lockedFields": lockedFields, "foreignKeys": v.ForeignKeys, "uniqueKeys": v.UniqueKeys, "loaders": slices.Sorted(maps.Keys(my.options.Registry.Loaders[t]))})
		}
		return out, nil
	case "engineConfigHistory":
		limit := 20
		if n, ok := args["first"].(int); ok {
			limit = n
		}
		if limit < 1 || limit > 100 {
			return nil, errors.New("first must be 1..100")
		}
		var before int64
		if args["after"] != nil {
			before, err = parseRevision(args["after"])
			if err != nil {
				return nil, err
			}
		}
		if arg := args["revision"]; arg != nil {
			n, e := parseRevision(arg)
			if e != nil {
				return nil, e
			}
			vs, e := my.store.rows(ctx, "", n+1, 1, engine.Projects(p.Info, "document"))
			if e == nil && len(vs) > 0 && vs[0].Revision != fmt.Sprint(n) {
				vs = nil
			}
			return vs, e
		}
		return my.store.rows(ctx, "", before, limit, engine.Projects(p.Info, "document"))
	}
	var data []byte
	if d, ok := args["document"]; ok {
		data, err = json.Marshal(d)
		if err != nil {
			return nil, err
		}
	}
	if name == "previewEngineConfig" {
		a, err := my.candidate(ctx, data)
		if err != nil {
			return nil, err
		}
		old := my.live.Load().fields
		return map[string]any{"added": difference(a.fields, old), "removed": difference(old, a.fields)}, nil
	}
	expected, err := parseRevision(args["expectedRevision"])
	if err != nil {
		return nil, err
	}
	my.lock.Lock()
	defer my.lock.Unlock()
	if name == "saveEngineConfigDraft" {
		return my.store.add(ctx, expected, "draft", actor, nil, data)
	}
	n, err := parseRevision(args["sourceRevision"])
	if err != nil || n == 0 {
		return nil, errors.New("source revision required")
	}
	versions, err := my.store.rows(ctx, "", n+1, 1, true)
	if err != nil {
		return nil, err
	}
	wanted := "draft"
	if name == "restoreEngineConfig" {
		wanted = "publish"
	}
	if len(versions) != 1 || versions[0].Revision != fmt.Sprint(n) || versions[0].Kind != wanted || wanted == "draft" && n != expected {
		return nil, errors.New("invalid source revision")
	}
	data = []byte(versions[0].Document)
	a, err := my.candidate(ctx, data)
	if err != nil {
		return nil, err
	}
	v, err := my.store.add(ctx, expected, "publish", actor, n, data)
	if err != nil {
		return nil, err
	}
	a.revision = v.Revision
	my.live.Store(a)
	return v, nil
}
func difference(a, b []string) []string {
	var diff []string
	for _, s := range a {
		if _, ok := slices.BinarySearch(b, s); !ok && !strings.HasPrefix(s, "EngineAdmin") {
			diff = append(diff, s)
		}
	}
	return diff
}
