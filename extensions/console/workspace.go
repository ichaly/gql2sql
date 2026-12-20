package console

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	lru "github.com/hashicorp/golang-lru/v2"
)

type Options struct {
	// Enabled exposes the editor and its GraphQL fields. Published settings apply either way.
	Enabled bool
	// Prefix is the public application base path, including a trailing slash. It defaults to "/".
	Prefix string
	// File selects a local file with advisory locking instead of database storage.
	File     string
	Module   string
	Base     engine.Config
	Registry Registry
	// Identify returns the authorized module administrator, or an empty name for anonymous requests.
	Identify func(context.Context) (string, error)
	// Poll refreshes published revisions until the Open context is cancelled.
	Poll time.Duration
}
type active struct {
	settings        optionHashes
	catalog         *catalog.Snapshot
	handler         http.Handler
	engine          *engine.Engine
	revision        string
	fields          []string
	generation      uint64
	documents       func() ([]engine.RegisteredDocument, error)
	coordinateHash  string
	catalogRevision string
	sources         []string
}

var errPreview = errors.New("configuration preview expired or changed")

type configPreview struct {
	actor, catalogRevision string
	generation             uint64
	expires                time.Time
}

type Workspace struct {
	rules    map[string]*engine.Resource
	api      *engine.Management // Keep generated fields separate from reusable host options.
	page     []byte
	services []string
	previews *lru.Cache[string, configPreview]
	events   configEvents
	options  Options
	store    versionStore
	live     atomic.Pointer[active]
	lock     sync.Mutex
}

var basePath = regexp.MustCompile("^/(?:[A-Za-z0-9_-]+/)*$")
var moduleName = regexp.MustCompile("^[a-z0-9_]{1,63}$")

// Open serves GraphQL and the optional editor under the same application prefix.
func Open(ctx context.Context, db *sql.DB, d catalog.Dialect, opts Options) (*Workspace, error) {
	if db == nil || d == nil || !moduleName.MatchString(opts.Module) || opts.Enabled && opts.Identify == nil || opts.Base.Policy == nil || opts.Poll < 0 {
		return nil, errors.New("invalid workspace options")
	}
	opts.Prefix = cmp.Or(opts.Prefix, "/")
	if !basePath.MatchString(opts.Prefix) {
		return nil, errors.New("invalid console prefix")
	}
	w := &Workspace{options: opts, api: opts.Base.Management, store: versionStore{db: db, d: d, module: opts.Module, file: opts.File}}
	rules := opts.Base.Resources
	if opts.Base.Discovery != nil {
		rules = opts.Base.Discovery.Overrides
	}
	w.rules = make(map[string]*engine.Resource, len(rules))
	for i := range rules {
		w.rules[rules[i].Table] = &rules[i]
	}
	if g := opts.Registry.Gateway; g != nil {
		names, err := g.ServiceNames()
		if err != nil {
			return nil, err
		}
		w.services = names
	}
	if opts.Enabled {
		w.previews, _ = lru.New[string, configPreview](128)
		w.page = w.editor()
		api := w.roots()
		if base := opts.Base.Management; base != nil {
			for _, pair := range [][2]gql.Fields{{api.Queries, base.Queries}, {api.Mutations, base.Mutations}, {api.Subscriptions, base.Subscriptions}} {
				for name, field := range pair[1] {
					if pair[0][name] != nil {
						return nil, fmt.Errorf("duplicate management field %s", name)
					}
					pair[0][name] = field
				}
			}
		}
		w.api = api
		if err := w.store.migrate(ctx); err != nil {
			return nil, err
		}
	}
	v, err := w.published(ctx)
	if err != nil {
		return nil, err
	}
	// Keep the catalog with the engine that was built from it.
	w.options.Base.Catalog = nil
	if err := w.loadVersion(ctx, v, opts.Base.Catalog); err != nil {
		if !opts.Enabled {
			return nil, err
		}
		// Keep the management schema available for repair. No business resources are exposed.
		cfg := engine.Config{Policy: opts.Base.Policy, Management: w.roots(), Resources: []engine.Resource{}}
		fallback, e := engine.New(ctx, db, d, cfg)
		if e != nil {
			return nil, errors.Join(err, e)
		}
		w.live.Store(&active{documents: fallback.RegisteredDocuments, catalog: opts.Base.Catalog, engine: fallback, handler: fallback, sources: []string{}})
		if opts.Base.OnError != nil {
			opts.Base.OnError(ctx, err)
		}
	}
	if w.options.Poll > 0 {
		go func() {
			tick := time.NewTicker(w.options.Poll)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if err := w.Refresh(ctx); err != nil && w.options.Base.OnError != nil {
						w.options.Base.OnError(ctx, err)
					}
				}
			}
		}()
	}
	return w, nil
}

// A read-only host can start before the first configuration is published.
func (my *Workspace) published(ctx context.Context) (Version, error) {
	if !my.options.Enabled && my.store.file == "" {
		cols, err := catalog.TableColumns(ctx, my.store.db, my.store.d, configTable)
		if err != nil || len(cols) == 0 {
			return Version{Revision: "0", Document: "{}"}, err
		}
	}
	return my.store.latest(ctx, "publish")
}
func decodeDocument(data []byte) (Document, error) {
	var doc Document
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return doc, err
	}
	if doc.Tables != nil {
		for _, path := range doc.Exclude {
			if !strings.Contains(path, ".") {
				return doc, errors.New("exclude only accepts column paths when tables is set")
			}
		}
	}
	return doc, nil
}

func (my *Workspace) candidate(ctx context.Context, data []byte, snapshot *catalog.Snapshot) (*active, error) {
	baseConfig := my.options.Base
	baseConfig.Catalog = snapshot
	doc, err := decodeDocument(data)
	if err != nil {
		return nil, err
	}
	if doc.Tables != nil {
		names, err := baseConfig.CatalogTables(ctx, my.store.db, my.store.d)
		if err != nil {
			return nil, err
		}
		// Validate selected names and derive exclusions in catalog order.
		hidden := make(map[string]bool, len(names))
		for _, name := range names {
			hidden[name] = true
		}
		for _, name := range doc.Tables {
			if _, ok := hidden[name]; !ok {
				return nil, fmt.Errorf("unknown table %s", name)
			}
			hidden[name] = false
		}
		for _, name := range names {
			if hidden[name] && (baseConfig.Resources == nil || my.rules[name] != nil) {
				doc.Exclude = append(doc.Exclude, name)
			}
		}
	}
	var check []string
	// A discovered tenant_id already scopes this resource; a visual override cannot change that boundary.
	for _, r := range doc.Resources {
		if r.Tenant == "" || r.Tenant == "tenant_id" || baseConfig.Resources != nil {
			continue
		}
		if host := my.rules[r.Table]; host != nil && host.Tenant != "" {
			continue
		}
		check = append(check, r.Table)
	}
	if len(check) != 0 {
		metadata, err := snapshot.Reader(my.store.db, my.store.d)
		if err != nil {
			return nil, err
		}
		columns, err := metadata.Columns(ctx, my.store.db, check)
		if err != nil {
			return nil, err
		}
		for _, cols := range columns {
			if slices.ContainsFunc(cols, func(c catalog.Column) bool { return c.Name == "tenant_id" }) {
				return nil, errors.New("cannot replace inferred tenant_id")
			}
		}
	}
	cfg, err := doc.apply(baseConfig, my.options.Registry)
	if err != nil {
		return nil, err
	}
	if cfg.Cache != nil && strings.TrimSpace(cfg.CacheNamespace) != "" {
		cfg.CacheNamespace = fmt.Sprintf("%q%q%x", cfg.CacheNamespace, my.options.Module, sha256.Sum256(data))
	}
	cfg.Management = my.api
	e, err := engine.New(ctx, my.store.db, my.store.d, cfg)
	if err != nil {
		return nil, err
	}
	var handler http.Handler = e
	sources := []string{my.options.Module}
	if spec := doc.Gateway; spec != nil && len(spec.Services)+len(spec.Relations) > 0 {
		g := my.options.Registry.Gateway
		if g == nil {
			return nil, errors.New("gateway adapter unavailable")
		}
		links := make(map[string]string, len(spec.Relations))
		for _, l := range spec.Relations {
			if _, ok := links[l.From]; ok {
				return nil, fmt.Errorf("duplicate relation %s", l.From)
			}
			links[l.From] = l.To
		}
		sources = append(sources, spec.Services...)
		handler, err = g.Compose(ctx, my.options.Module, e, spec.Services, links)
		if err != nil {
			return nil, err
		}
	}
	schema, ok := handler.(interface{ Fields() []string })
	if !ok {
		schema = e
	}
	fields := schema.Fields()
	settings, err := options(data)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	for _, field := range fields {
		hash.Write([]byte(field))
		hash.Write([]byte{0})
	}
	coords := fmt.Sprintf("%x", hash.Sum(nil))
	hash.Write(data)
	return &active{coordinateHash: coords, catalogRevision: fmt.Sprintf("%x", hash.Sum(nil)), settings: settings, documents: sync.OnceValues(e.RegisteredDocuments), catalog: snapshot, handler: handler, engine: e, fields: fields, sources: sources}, nil
}
func (my *Workspace) Refresh(ctx context.Context) error { return my.refresh(ctx, false, nil) }

// Reload rebuilds the published schema after external catalog changes,
// even when the configuration revision has not changed.
// Pass nil for live discovery. Once a snapshot is active a replacement is required.
func (my *Workspace) Reload(ctx context.Context, snapshot *catalog.Snapshot) error {
	return my.refresh(ctx, true, snapshot)
}

func (my *Workspace) refresh(ctx context.Context, force bool, snapshot *catalog.Snapshot) error {
	my.lock.Lock()
	defer my.lock.Unlock()
	current := my.live.Load()
	if !force {
		snapshot = current.catalog
	} else if snapshot == nil && current.catalog != nil {
		return errors.New("catalog snapshot required")
	}
	if !force && my.store.file == "" && (my.options.Enabled || current.revision != "0") {
		var rev string
		err := my.store.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(revision),0) FROM "+configTable+" WHERE module="+my.store.d.Bind(1)+" AND kind='publish'", my.options.Module).Scan(&rev)
		if err != nil {
			return err
		}
		if current.revision == rev {
			return nil
		}
	}
	v, err := my.published(ctx)
	if err != nil {
		return err
	}
	if !force && current.revision == v.Revision {
		return nil
	}
	return my.loadVersion(ctx, v, snapshot)
}

func (my *Workspace) activate(a *active, revision string) {
	if prev := my.live.Load(); prev != nil {
		a.generation = prev.generation
	}
	a.generation++
	a.revision = revision
	if prev := my.live.Swap(a); prev != nil {
		prev.engine.Retire()
	}
}
func (my *Workspace) loadVersion(ctx context.Context, v Version, snapshot *catalog.Snapshot) error {
	a, err := my.candidate(ctx, []byte(v.Document), snapshot)
	if err != nil {
		return err
	}
	my.activate(a, v.Revision)
	return nil
}

func parseRevision(s any) (int64, error) {
	n, err := strconv.ParseInt(fmt.Sprint(s), 10, 64)
	if err != nil || n < 0 || n >= 1<<63-1 {
		return 0, errors.New("invalid revision")
	}
	return n, nil
}
func (my *Workspace) actor(ctx context.Context) (string, int) {
	name, err := my.options.Identify(ctx)
	if err != nil || len(name) > 255 {
		return "", http.StatusForbidden
	}
	if strings.TrimSpace(name) == "" {
		return "", http.StatusUnauthorized
	}
	return name, 0
}
func (my *Workspace) resolve(name string, p gql.ResolveParams) (any, error) {
	ctx := p.Context
	actor, status := my.actor(ctx)
	if status != 0 {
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
		a := my.live.Load()
		selected := engine.Projection(p.Info)
		data := map[string]any{"loadedRevision": a.revision, "loadedSources": a.sources, "generation": strconv.FormatUint(a.generation, 10), "coordinateHash": a.coordinateHash, "catalogRevision": a.catalogRevision}
		if selected("loadedDocuments") {
			docs, err := a.documents()
			if err != nil {
				return nil, err
			}
			data["loadedDocuments"] = docs
		}
		if selected("resources") {
			data["resources"] = a.engine.PublicResources()
		}
		if selected("revision") || selected("document") || selected("kind") {
			head, err := my.store.latest(ctx, "")
			if err != nil {
				return nil, err
			}
			data["revision"], data["document"], data["kind"] = head.Revision, head.Document, head.Kind
		}
		if selected("publishedRevision") || selected("publishedDocument") {
			pub, err := my.store.latest(ctx, "publish")
			if err != nil {
				return nil, err
			}
			data["publishedRevision"], data["publishedDocument"] = pub.Revision, pub.Document
		}
		data["hostReadOnly"] = my.options.Base.ReadOnly
		data["locked"] = cmp.Or(my.options.Base.Discovery, &engine.Discovery{}).Exclude
		if selected("bindings") {
			reg := my.options.Registry
			bindings := map[string]any{
				"policies":        slices.Sorted(maps.Keys(reg.Policies)),
				"cacheStores":     slices.Sorted(maps.Keys(reg.Caches)),
				"revisionSources": slices.Sorted(maps.Keys(reg.Revisions)),
				"actions":         slices.Sorted(maps.Keys(reg.Actions)),
				"services":        my.services,
				"errors":          slices.Sorted(maps.Keys(reg.Errors)),
			}
			if tables := my.options.Base.CacheTables; tables != nil {
				bindings["cacheTables"] = tables
			}
			data["bindings"] = bindings
		}
		return data, nil
	case "engineCatalog", "engineNamespace":
		if name == "engineNamespace" {
			args = nil
		}
		return my.catalog(ctx, args, engine.Projection(p.Info))
	case "engineConfigHistory", "engineConfigEvents":
		limit, ok := args["first"].(int)
		if !ok {
			limit = 20
		}
		if limit < 1 || limit > 100 {
			return nil, errors.New("first must be 1..100")
		}
		if name == "engineConfigEvents" {
			return my.events.latest(limit), nil
		}
		var before int64
		var err error
		if args["after"] != nil {
			before, err = parseRevision(args["after"])
			if err != nil {
				return nil, err
			}
		}
		withDocument := engine.Projection(p.Info)("document")
		if arg := args["revision"]; arg != nil {
			n, err := parseRevision(arg)
			if err != nil {
				return nil, err
			}
			return my.store.revision(ctx, n, withDocument)
		}
		return my.store.rows(ctx, "", before, limit, withDocument)
	}
	return my.configure(name, actor, args, p)
}

func (my *Workspace) configure(name, actor string, args map[string]any, p gql.ResolveParams) (result any, err error) {
	ctx := p.Context
	if name != "previewEngineConfig" {
		my.lock.Lock()
		defer my.lock.Unlock()
	}
	event := configEvent{Operation: name}
	defer func() {
		if err != nil {
			result = nil
			event.ErrorCount = 1
			event.ChangeCount = 0
		} else if version, ok := result.(Version); ok {
			event.Revision = &version.Revision
		}
		my.events.add(event)
	}()
	var data []byte
	if d, ok := args["document"]; ok {
		data, err = json.Marshal(d)
		if err != nil {
			return nil, err
		}
	}
	if name == "previewEngineConfig" {
		old := my.live.Load()
		a, err := my.candidate(ctx, data, old.catalog)
		if err != nil {
			return nil, err
		}
		event.ChangeCount = old.settings.changes(a.settings)
		diff := map[string]any{"added": difference(a.fields, old.fields), "removed": difference(old.fields, a.fields)}
		selected := engine.Projection(p.Info)
		if selected("addedDocuments") || selected("removedDocuments") {
			before, err := old.documents()
			if err != nil {
				return nil, err
			}
			after, err := a.documents()
			if err != nil {
				return nil, err
			}
			diff["addedDocuments"] = documentDifference(after, before)
			diff["removedDocuments"] = documentDifference(before, after)
		}
		diff["catalogRevision"] = a.catalogRevision
		if selected("previewId") || selected("expiresAt") {
			id, expires := rand.Text(), time.Now().UTC().Add(10*time.Minute)
			my.previews.Add(id, configPreview{actor, a.catalogRevision, old.generation, expires})
			diff["previewId"], diff["expiresAt"] = id, expires.Format(time.RFC3339Nano)
		}
		return diff, nil
	}
	expected, err := parseRevision(args["expectedRevision"])
	if err != nil {
		return nil, err
	}
	if name == "saveEngineConfigDraft" {
		if _, err := decodeDocument(data); err != nil {
			return nil, err
		}
		settings, err := options(data)
		if err != nil {
			return nil, err
		}
		event.ChangeCount = my.live.Load().settings.changes(settings)
		return my.store.add(ctx, expected, "draft", actor, nil, data)
	}
	n, err := parseRevision(args["sourceRevision"])
	if err != nil || n == 0 {
		return nil, errors.New("source revision required")
	}
	versions, err := my.store.revision(ctx, n, true)
	if err != nil {
		return nil, err
	}
	wanted := "draft"
	if name == "restoreEngineConfig" {
		wanted = "publish"
	}
	if len(versions) != 1 || versions[0].Kind != wanted || wanted == "draft" && n != expected {
		return nil, errors.New("invalid source revision")
	}
	data = []byte(versions[0].Document)
	old := my.live.Load()
	id, _ := args["previewId"].(string)
	preview, ok := my.previews.Peek(id)
	if !ok || preview.actor != actor || preview.generation != old.generation || !time.Now().Before(preview.expires) {
		return nil, errPreview
	}
	a, err := my.candidate(ctx, data, old.catalog)
	if err != nil {
		return nil, err
	}
	if a.catalogRevision != preview.catalogRevision || !time.Now().Before(preview.expires) {
		return nil, errPreview
	}
	v, err := my.store.add(ctx, expected, "publish", actor, n, data)
	if err != nil {
		return nil, err
	}
	event.ChangeCount = old.settings.changes(a.settings)
	my.activate(a, v.Revision)
	return v, nil
}
func documentDifference(a, b []engine.RegisteredDocument) []engine.RegisteredDocument {
	known := make(map[string]bool, len(b))
	for _, doc := range b {
		known[doc.SourceHash] = true
	}
	var diff []engine.RegisteredDocument
	for _, doc := range a {
		if !known[doc.SourceHash] {
			diff = append(diff, doc)
		}
	}
	return diff
}

func difference(a, b []string) []string {
	var diff []string
	for _, s := range a {
		if _, ok := slices.BinarySearch(b, s); !ok {
			diff = append(diff, s)
		}
	}
	return diff
}
