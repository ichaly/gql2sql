package dbhooks

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
)

// Hook runs synchronously in the business transaction. Treat IDs and snapshots
// as borrowed, read-only data. Generated keys are available only after insert.
type Hook func(context.Context, Runner, Event) error
type Value func(context.Context, Event) (any, error)

// Reader returns one row per key, in key order. Select only approved columns
// using the supplied transaction. A missing key must fail the whole write.
type Reader func(context.Context, Runner, []any) ([]map[string]any, error)

type Event struct {
	Table, Action, Actor string
	At                   time.Time
	IDs                  []any
	Before, After        []map[string]any
	versions             []int
}

// Version returns the new version for row i, or zero without versioning.
func (my Event) Version(i int) int {
	if len(my.versions) == 0 {
		return 0
	}
	if my.Action == "create" {
		return 1
	}
	return my.versions[i]
}

// Fields lists changed columns, distinguishing SQL NULL from a missing field.
func (my Event) Fields(i int) []string {
	if my.Before == nil && my.After == nil {
		return nil
	}
	if my.Before == nil {
		return slices.Sorted(maps.Keys(my.After[i]))
	}
	if my.After == nil {
		return slices.Sorted(maps.Keys(my.Before[i]))
	}
	a, b := my.Before[i], my.After[i]
	var names []string
	for k, v := range a {
		if next, ok := b[k]; !ok || !reflect.DeepEqual(v, next) {
			names = append(names, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

// Table is configured once and shared by every writer of one physical table.
type Table struct {
	rules
	revision atomic.Uint64
}

type rules struct {
	name, version, deleted, prefix string
	columns                        []string
	clock                          Clock
	actor                          func(context.Context) string
	fills                          map[string][]fill
	before, after                  []Hook
	read                           Reader
}

type fill struct {
	column string
	value  Value
}

type Option func(*rules) error

func New(table string, options ...Option) (*Table, error) {
	if table == "" || len(options) == 0 {
		return nil, errors.New("table and at least one rule required")
	}
	t := new(Table)
	t.name = table
	for _, opt := range options {
		if opt == nil {
			return nil, errors.New("nil table rule")
		}
		if err := opt(&t.rules); err != nil {
			return nil, fmt.Errorf("%s: %w", table, err)
		}
	}
	return t, nil
}

func (my *rules) manage(name string, target *string) error {
	if name == "" || my.Manages(name) || target != nil && *target != "" {
		return fmt.Errorf("missing or duplicate managed column %q", name)
	}
	if target != nil {
		*target = name
	}
	my.columns = append(my.columns, name)
	return nil
}

func Actor(resolve func(context.Context) string) Option {
	return func(t *rules) error {
		if t.actor != nil || resolve == nil {
			return errors.New("invalid or repeated actor")
		}
		t.actor = resolve
		return nil
	}
}

func Version(column string) Option {
	return func(t *rules) error { return t.manage(column, &t.version) }
}

func SoftDelete(column string) Option {
	return func(t *rules) error { return t.manage(column, &t.deleted) }
}

func Now(_ context.Context, e Event) (any, error) { return e.At, nil }
func User(_ context.Context, e Event) (any, error) {
	if e.Actor == "" {
		return nil, errors.New("missing write identity")
	}
	return e.Actor, nil
}

// AutoFill defaults to creation. Each column belongs to one resolver.
func AutoFill(column string, resolve Value, actions ...string) Option {
	if len(actions) == 0 {
		actions = []string{"create"}
	}
	return func(t *rules) error {
		if err := t.manage(column, nil); err != nil {
			return err
		}
		if t.fills == nil {
			t.fills = make(map[string][]fill)
		}
		for i, op := range actions {
			if resolve == nil || !slices.Contains([]string{"create", "update", "delete", "restore"}, op) || slices.Contains(actions[:i], op) {
				return fmt.Errorf("invalid fill for %s on %s", column, op)
			}
			t.fills[op] = append(t.fills[op], fill{column, resolve})
		}
		return nil
	}
}

func Before(fn Hook) Option {
	return func(t *rules) error {
		if fn == nil {
			return errors.New("nil before hook")
		}
		t.before = append(t.before, fn)
		return nil
	}
}
func After(fn Hook) Option {
	return func(t *rules) error {
		if fn == nil {
			return errors.New("nil after hook")
		}
		t.after = append(t.after, fn)
		return nil
	}
}

func Snapshots(read Reader) Option {
	return func(t *rules) error {
		if t.read != nil || read == nil {
			return errors.New("invalid or repeated snapshot reader")
		}
		t.read = read
		return nil
	}
}

// Invalidate without an argument advances a local version after commit.
// With a clock the revision changes in the same transaction as the write.
func Invalidate(shared ...Clock) Option {
	return func(t *rules) error {
		if t.prefix != "" || t.clock != nil || len(shared) > 1 || len(shared) == 1 && shared[0] == nil {
			return errors.New("invalid or repeated invalidation")
		}
		if len(shared) == 1 {
			t.clock = shared[0]
		} else {
			t.prefix = rand.Text() + "."
		}
		return nil
	}
}

func (my *Table) VersionColumn() string    { return my.version }
func (my *Table) DeletedColumn() string    { return my.deleted }
func (my *Table) NeedsLock() bool          { return my.version == "" || my.read != nil || len(my.before) > 0 }
func (my *Table) Columns() []string        { return slices.Clone(my.columns) }
func (my *rules) Manages(name string) bool { return slices.Contains(my.columns, name) }

func (my *Table) Revision() string {
	if my.prefix == "" {
		return ""
	}
	return my.prefix + strconv.FormatUint(my.revision.Load(), 10)
}

var ErrConflict = errors.New("change target unavailable")

func Index(tables ...*Table) map[string]*Table {
	index := make(map[string]*Table, len(tables))
	for _, t := range tables {
		if t == nil {
			index[""] = nil
			continue
		}
		name := t.name
		if _, ok := index[name]; ok {
			t = nil
		}
		index[name] = t
	}
	return index
}

// Write represents one batch. Values are common to the batch, Versions are
// individual checked assignments in input order.
type Write struct {
	table    *Table
	Values   map[string]any
	Versions []int
	event    Event
}

// NeedsAfter reports whether a successful write has work left in the transaction.
func (my *Write) NeedsAfter() bool {
	t := my.table
	return t.read != nil || len(t.after) > 0 || t.clock != nil || t.prefix != ""
}

func (my *Table) snapshot(ctx context.Context, tx Runner, ids []any) ([]map[string]any, error) {
	rows, err := my.read(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) || slices.ContainsFunc(rows, func(row map[string]any) bool { return row == nil }) {
		return nil, ErrConflict
	}
	return rows, nil
}

func (my *Table) Prepare(ctx context.Context, tx Runner, action string, ids []any, expected []int) (Write, error) {
	if !Managed(ctx, tx) {
		return Write{}, errors.New("managed transaction required")
	}
	if action != "create" && (len(ids) == 0 || action != "update" && action != "delete" && (my.deleted == "" || action != "restore" && action != "purge")) {
		return Write{}, ErrConflict
	}
	e := Event{Table: my.name, Action: action, At: time.Now().UTC(), IDs: ids}
	if my.actor != nil {
		e.Actor = my.actor(ctx)
		if e.Actor == "" {
			return Write{}, errors.New("missing write identity")
		}
	}
	physical := action == "purge" || action == "delete" && my.deleted == ""
	var values map[string]any
	if !physical {
		values = make(map[string]any, len(my.columns))
	}
	if my.version != "" {
		if action == "create" {
			if len(expected) != 0 {
				return Write{}, ErrConflict
			}
			e.versions = []int{1}
		} else {
			if len(expected) == 0 || len(expected) != len(ids) {
				return Write{}, ErrConflict
			}
			e.versions = make([]int, len(expected))
			for i, v := range expected {
				if v <= 0 || v >= 1<<31-1 {
					return Write{}, ErrConflict
				}
				e.versions[i] = v + 1
			}
		}
		if !physical && len(e.versions) == 1 {
			values[my.version] = e.versions[0]
		}
	} else if len(expected) > 0 {
		return Write{}, ErrConflict
	}
	if my.deleted != "" {
		switch action {
		case "create", "restore":
			values[my.deleted] = nil
		case "delete":
			values[my.deleted] = e.At
		}
	}
	if my.read != nil && action != "create" {
		var err error
		if e.Before, err = my.snapshot(ctx, tx, ids); err != nil {
			return Write{}, err
		}
	}
	for _, fn := range my.before {
		if err := fn(ctx, tx, e); err != nil {
			return Write{}, err
		}
	}
	if !physical {
		for _, f := range my.fills[action] {
			value, err := f.value(ctx, e)
			if err != nil {
				return Write{}, err
			}
			values[f.column] = value
		}
	}
	return Write{my, values, e.versions, e}, nil
}

func (my Write) Apply(ctx context.Context, tx Runner, ids []any) error {
	if len(ids) == 0 || slices.Contains(ids, nil) || !Managed(ctx, tx) {
		return errors.New("managed transaction and write keys required")
	}
	t, e := my.table, my.event
	e.IDs = ids
	if t.read != nil && my.Values != nil {
		var err error
		if e.After, err = t.snapshot(ctx, tx, ids); err != nil {
			return err
		}
	}
	for _, fn := range t.after {
		if err := fn(ctx, tx, e); err != nil {
			return err
		}
	}
	if owner := Current(ctx); (t.prefix != "" || t.clock != nil) && !slices.Contains(owner.dirty, t) {
		if t.clock != nil {
			if err := t.clock.Advance(ctx, tx, t.name); err != nil {
				return err
			}
		}
		owner.dirty = append(owner.dirty, t)
	}
	return nil
}
