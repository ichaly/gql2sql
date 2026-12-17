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
	return ImportRelations(my).apply(base, Registry{})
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
	my.current.Swap(next).engine.Retire()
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
	names, err := my.catalogNames(r.Context(), nil)
	if err != nil {
		http.Error(w, "catalog unavailable", 500)
		return
	}
	result, err := my.tables(r.Context(), names, func(string) bool { return true })
	if err != nil {
		http.Error(w, "catalog unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

type tableInfo struct {
	Columns     []catalog.Column   `json:"columns"`
	ForeignKeys []catalog.Relation `json:"foreignKeys"`
	UniqueKeys  [][]string         `json:"uniqueKeys"`
}

type catalogSearch string

func searchTerm(args map[string]any) catalogSearch {
	text, _ := args["search"].(string)
	return catalogSearch(strings.ToLower(strings.TrimSpace(text)))
}

func (my catalogSearch) score(name string) int {
	if my == "" {
		return 0
	}
	name = strings.ToLower(name)
	switch strings.Index(name, string(my)) {
	case -1:
		return 0
	case 0:
		if len(name) == len(my) {
			return 3
		}
		return 2
	default:
		return 1
	}
}

func (my *Server) catalogNames(ctx context.Context, args map[string]any) ([]string, error) {
	offset, _ := args["offset"].(int)
	limit, bounded := args["limit"].(int)
	if offset < 0 || bounded && limit < 1 {
		return nil, errors.New("invalid catalog pagination")
	}
	names, err := my.base.CatalogTables(ctx, my.db, my.dialect)
	if err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, catalog.Internal)
	if args == nil {
		return names, nil
	}
	if term := searchTerm(args); term != "" {
		// Group matches before paging. Fetch column and constraint metadata only for the page.
		var groups [3][]string
		for _, name := range names {
			if score := term.score(name); score != 0 {
				groups[3-score] = append(groups[3-score], name)
			}
		}
		names = names[:0]
		for _, group := range groups {
			slices.Sort(group)
			names = append(names, group...)
		}
	} else {
		slices.Sort(names)
	}
	if offset >= len(names) {
		return nil, nil
	}
	names = names[offset:]
	if bounded {
		names = names[:min(limit, len(names))]
	}
	return names, nil
}

func (my *Server) tables(ctx context.Context, tables []string, selected func(string) bool) (map[string]tableInfo, error) {
	metadata, err := my.base.Catalog.Reader(my.db, my.dialect)
	if err != nil {
		return nil, err
	}
	var unique catalog.KeySets
	if keys, ok := metadata.(catalog.UniqueKeys); ok && selected("uniqueKeys") {
		unique, err = keys.UniqueKeys(ctx, my.db, tables)
		if err != nil {
			return nil, err
		}
	}
	result := map[string]tableInfo{}
	for _, table := range tables {
		info := tableInfo{UniqueKeys: unique.Columns(table)}
		if selected("columns") || selected("lockedFields") {
			info.Columns, err = metadata.Columns(ctx, my.db, table)
			if err != nil {
				return nil, err
			}
		}
		if refs, ok := metadata.(catalog.Relations); ok && selected("foreignKeys") {
			info.ForeignKeys, _, err = refs.Relations(ctx, my.db, table)
			if err != nil {
				return nil, err
			}
		}
		result[table] = info
	}
	return result, nil
}
