// Package admin manages the local relation configuration for one engine instance.
package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// Relations adds local joins and junctions to the host's trusted base configuration.
type Relations struct {
	Joins map[string]map[string]engine.Join `json:"joins,omitempty"`
	Many  []engine.Many                     `json:"many,omitempty"`
}

func (my Relations) apply(base engine.Config) (engine.Config, error) {
	resources := slices.Clone(base.Resources)
	var discovery engine.Discovery
	if resources == nil {
		if base.Discovery != nil {
			discovery = *base.Discovery
		}
		resources = slices.Clone(discovery.Overrides)
	}
	for table, joins := range my.Joins {
		i := slices.IndexFunc(resources, func(r engine.Resource) bool { return r.Table == table })
		if i < 0 {
			if base.Resources != nil {
				return base, fmt.Errorf("unknown resource table %q", table)
			}
			i = len(resources)
			resources = append(resources, engine.Resource{Table: table})
		}
		fields := maps.Clone(resources[i].Joins)
		if fields == nil {
			fields = map[string]engine.Join{}
		}
		for name, j := range joins {
			if _, exists := fields[name]; exists {
				return base, fmt.Errorf("join already configured: %s.%s", table, name)
			}
			fields[name] = j
		}
		resources[i].Joins = fields
	}
	if base.Resources == nil {
		discovery.Overrides = resources
		base.Discovery = &discovery
	} else {
		base.Resources = resources
	}
	base.Many = append(slices.Clone(base.Many), my.Many...)
	return base, nil
}

type snapshot struct {
	engine *engine.Engine
	data   []byte
	tag    string
}
type Server struct {
	db      *sql.DB
	dialect catalog.Dialect
	base    engine.Config
	path    string
	allow   func(context.Context) bool
	writer  sync.Mutex
	current atomic.Pointer[snapshot]
}

// Open loads path when present. A single writer process owns each config file.
func Open(ctx context.Context, db *sql.DB, d catalog.Dialect, base engine.Config, path string, allow func(context.Context) bool) (*Server, error) {
	if path == "" || allow == nil {
		return nil, errors.New("config file and administrator check required")
	}
	my := &Server{db: db, dialect: d, base: base, path: path, allow: allow}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte("{}")
	} else if err != nil {
		return nil, err
	}
	next, err := my.build(ctx, data)
	if err != nil {
		return nil, err
	}
	my.current.Store(next)
	return my, nil
}
func (my *Server) build(ctx context.Context, data []byte) (*snapshot, error) {
	var config *Relations
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&config); err != nil {
		return nil, err
	}
	if config == nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected one configuration object")
	}
	base, err := config.apply(my.base)
	if err != nil {
		return nil, err
	}
	e, err := engine.New(ctx, my.db, my.dialect, base)
	if err != nil {
		return nil, err
	}
	data, err = json.Marshal(config)
	if err != nil {
		return nil, err
	}
	return &snapshot{e, data, fmt.Sprintf("\"%x\"", sha256.Sum256(data))}, nil
}
func (my *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	my.current.Load().engine.ServeHTTP(w, r)
}

// Settings is mounted separately from the GraphQL handler, behind host authentication.
func (my *Server) Settings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !my.allow(r.Context()) {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Has("catalog") {
		my.catalog(w, r)
		return
	}
	if r.Method == http.MethodGet {
		current := my.current.Load()
		w.Header().Set("ETag", current.tag)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(current.data)
		return
	}
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", 405)
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		http.Error(w, "application/json required", 415)
		return
	}
	if r.Header.Get("If-Match") == "" {
		http.Error(w, "If-Match required", 428)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid configuration body", 400)
		return
	}
	my.writer.Lock()
	defer my.writer.Unlock()
	if r.Header.Get("If-Match") != my.current.Load().tag {
		http.Error(w, "configuration changed", 412)
		return
	}
	next, err := my.build(r.Context(), data)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	if err = persist(my.path, next.data); err != nil {
		http.Error(w, "could not save configuration", 500)
		return
	}
	my.current.Store(next)
	w.Header().Set("ETag", next.tag)
	w.WriteHeader(http.StatusNoContent)
}
func persist(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".relations-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (my *Server) catalog(w http.ResponseWriter, r *http.Request) {
	reader, ok := my.dialect.(catalog.Tables)
	if !ok {
		http.Error(w, "table discovery unavailable", 501)
		return
	}
	tables, err := reader.Tables(r.Context(), my.db)
	if err != nil {
		http.Error(w, "catalog unavailable", 500)
		return
	}
	type tableInfo struct {
		Columns     []catalog.Column   `json:"columns"`
		ForeignKeys []catalog.Relation `json:"foreignKeys"`
		UniqueKeys  [][]string         `json:"uniqueKeys"`
	}
	result := map[string]tableInfo{}
	for _, table := range tables {
		if strings.HasPrefix(table, "gql_clock_") {
			continue
		}
		cols, err := my.dialect.Columns(r.Context(), my.db, table)
		if err != nil {
			http.Error(w, "catalog unavailable", 500)
			return
		}
		info := tableInfo{Columns: cols}
		if refs, ok := my.dialect.(catalog.Relations); ok {
			info.ForeignKeys, err = refs.Relations(r.Context(), my.db, table)
			if err != nil {
				http.Error(w, "catalog unavailable", 500)
				return
			}
		}
		if keys, ok := my.dialect.(catalog.UniqueKeys); ok {
			info.UniqueKeys, err = keys.UniqueKeys(r.Context(), my.db, table)
			if err != nil {
				http.Error(w, "catalog unavailable", 500)
				return
			}
		}
		result[table] = info
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}
