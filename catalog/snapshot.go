package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Version identifies the trusted deployment and migration that produced a catalog.
// Use a distinct source for each database and search path. Neither field is a DSN.
type Version struct{ Source, Revision string }

type snapshotDialect interface {
	Dialect
	Tables
	Relations
	UniqueKeys
	CatalogID() string
}

type record struct {
	Fields    []Column
	Foreign   []Relation
	Composite [][]Relation
	Unique    []UniqueKey
}

type directory struct {
	Format  int
	Version Version
	Dialect string
	Names   []string
	Records map[string]record
	Notes   Comments
}

// Snapshot is an immutable physical catalog bound to one pool. It carries no policy or SQL.
type Snapshot struct {
	db   *sql.DB
	data directory
}

func (my Version) check(db *sql.DB, d Dialect) (snapshotDialect, error) {
	driver, ok := d.(snapshotDialect)
	if !ok || db == nil || strings.TrimSpace(my.Source) == "" || strings.TrimSpace(my.Revision) == "" {
		return nil, errors.New("catalog requires database, supported dialect, source and revision")
	}
	return driver, nil
}

// Capture reads ordinary tables and explicitly named views. Store the bytes as
// a trusted deployment artifact. The checksum detects damage, not forgery.
func (my Version) Capture(ctx context.Context, db *sql.DB, d Dialect, views ...string) ([]byte, error) {
	driver, err := my.check(db, d)
	if err != nil {
		return nil, err
	}
	names, err := driver.Tables(ctx, db)
	if err != nil {
		return nil, err
	}
	data := directory{Format: 2, Version: my, Dialect: driver.CatalogID(), Records: make(map[string]record, len(names)+len(views))}
	if reader, ok := d.(CommentReader); ok {
		data.Notes, err = reader.Comments(ctx, db)
		if err != nil {
			return nil, err
		}
	}
	all := slices.Concat(names, views)
	unique, err := driver.UniqueKeys(ctx, db, all)
	if err != nil {
		return nil, err
	}
	for i, name := range all {
		view := i >= len(names)
		if !view && Internal(name) {
			continue
		}
		if _, dup := data.Records[name]; dup || name == "" || Internal(name) {
			return nil, fmt.Errorf("invalid catalog entry %q", name)
		}
		var r record
		r.Fields, err = d.Columns(ctx, db, name)
		if err != nil {
			return nil, err
		}
		if len(r.Fields) == 0 || r.Fields[0].View != view {
			return nil, fmt.Errorf("unexpected catalog shape for %q", name)
		}
		r.Foreign, r.Composite, err = driver.Relations(ctx, db, name)
		if err != nil {
			return nil, err
		}
		r.Unique = unique[name]
		data.Records[name] = r
		if !view {
			data.Names = append(data.Names, name)
		}
	}
	for name := range data.Notes {
		if _, ok := data.Records[name]; !ok {
			delete(data.Notes, name)
		}
	}
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	return append(sum[:], body...), nil
}

// Restore verifies the version, dialect and table bindings without querying the database.
func (my Version) Restore(db *sql.DB, d Dialect, raw []byte) (*Snapshot, error) {
	driver, err := my.check(db, d)
	if err != nil {
		return nil, err
	}
	if len(raw) <= sha256.Size {
		return nil, errors.New("truncated catalog")
	}
	body := raw[sha256.Size:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], raw[:sha256.Size]) {
		return nil, errors.New("catalog checksum mismatch")
	}
	var data directory
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	if data.Format != 2 || data.Version != my || data.Dialect != driver.CatalogID() || data.Records == nil {
		return nil, errors.New("catalog version or dialect mismatch")
	}
	for name, r := range data.Records {
		if name == "" || len(r.Fields) == 0 || Internal(name) {
			return nil, fmt.Errorf("catalog binding mismatch for %q", name)
		}
	}
	return &Snapshot{db, data}, nil
}

// Reader returns the live dialect when no snapshot was configured.
func (my *Snapshot) Reader(db *sql.DB, d Dialect) (ColumnReader, error) {
	if my == nil {
		return d, nil
	}
	driver, ok := d.(snapshotDialect)
	if !ok || db == nil || db != my.db || driver.CatalogID() != my.data.Dialect {
		return nil, errors.New("catalog belongs to a different database or dialect")
	}
	return &my.data, nil
}

func (my *directory) Tables(context.Context, *sql.DB) ([]string, error) {
	return slices.Clone(my.Names), nil
}

func (my *directory) lookup(name string) (record, error) {
	r, ok := my.Records[name]
	if !ok {
		return record{}, fmt.Errorf("table %q absent from catalog", name)
	}
	return r, nil
}

func (my *directory) Columns(_ context.Context, _ *sql.DB, name string) ([]Column, error) {
	r, err := my.lookup(name)
	return slices.Clone(r.Fields), err
}

func cloneGroups[T any](groups [][]T) [][]T {
	out := slices.Clone(groups)
	for i := range out {
		out[i] = slices.Clone(out[i])
	}
	return out
}

func (my *directory) Relations(_ context.Context, _ *sql.DB, name string) ([]Relation, [][]Relation, error) {
	r, err := my.lookup(name)
	return slices.Clone(r.Foreign), cloneGroups(r.Composite), err
}

func (my *directory) UniqueKeys(_ context.Context, _ *sql.DB, names []string) (KeySets, error) {
	keys := make(KeySets, len(names))
	for _, name := range names {
		r, err := my.lookup(name)
		if err != nil {
			return nil, err
		}
		keys[name] = slices.Clone(r.Unique)
		for i, key := range r.Unique {
			keys[name][i].Columns = slices.Clone(key.Columns)
		}
	}
	return keys, nil
}

func (my *directory) Comments(context.Context, *sql.DB) (Comments, error) {
	out := maps.Clone(my.Notes)
	for k, v := range out {
		out[k] = maps.Clone(v)
	}
	return out, nil
}
