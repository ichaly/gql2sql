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
	names = slices.DeleteFunc(names, Internal)
	all := slices.Concat(names, views)
	unique, err := driver.UniqueKeys(ctx, db, all)
	if err != nil {
		return nil, err
	}
	columns, err := driver.Columns(ctx, db, all)
	if err != nil {
		return nil, err
	}
	relations, err := driver.Relations(ctx, db, all)
	if err != nil {
		return nil, err
	}
	for i, name := range all {
		view := i >= len(names)
		if _, dup := data.Records[name]; dup || name == "" || Internal(name) {
			return nil, fmt.Errorf("invalid catalog entry %q", name)
		}
		cols, keys := columns[name], relations[name]
		if len(cols) == 0 || cols[0].View != view {
			return nil, fmt.Errorf("unexpected catalog shape for %q", name)
		}
		data.Records[name] = record{cols, keys.Single, keys.Composite, unique[name]}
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

func project[T any](d *directory, names []string, value func(record) T) (map[string]T, error) {
	out := make(map[string]T, len(names))
	for _, name := range names {
		r, ok := d.Records[name]
		if !ok {
			return nil, fmt.Errorf("table %q absent from catalog", name)
		}
		out[name] = value(r)
	}
	return out, nil
}

func (my *directory) Columns(_ context.Context, _ *sql.DB, names []string) (ColumnSets, error) {
	return project(my, names, func(r record) []Column { return slices.Clone(r.Fields) })
}

func cloneGroups[T any](groups [][]T) [][]T {
	out := slices.Clone(groups)
	for i := range out {
		out[i] = slices.Clone(out[i])
	}
	return out
}

func (my *directory) Relations(_ context.Context, _ *sql.DB, names []string) (RelationSets, error) {
	return project(my, names, func(r record) ForeignKeys { return ForeignKeys{slices.Clone(r.Foreign), cloneGroups(r.Composite)} })
}

func (my *directory) UniqueKeys(_ context.Context, _ *sql.DB, names []string) (KeySets, error) {
	return project(my, names, func(r record) []UniqueKey {
		keys := slices.Clone(r.Unique)
		for i, key := range keys {
			keys[i].Columns = slices.Clone(key.Columns)
		}
		return keys
	})
}

func (my *directory) Comments(context.Context, *sql.DB) (Comments, error) {
	out := maps.Clone(my.Notes)
	for k, v := range out {
		out[k] = maps.Clone(v)
	}
	return out, nil
}
