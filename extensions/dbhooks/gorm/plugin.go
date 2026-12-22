// Package gormhooks adapts typed GORM writes to dbhooks.
package gormhooks

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"gitee.com/ichaly/gql2sql/extensions/dbhooks"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Transaction owns a unit of work shared by GORM and ExecuteOn. Pass the
// transaction's Statement.Context and ConnPool together to other adapters.
func Transaction(db *gorm.DB, run func(*gorm.DB) error) error {
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return errors.New("dbhooks requires the outermost transaction")
	}
	var owner dbhooks.Transaction
	err := db.Transaction(func(tx *gorm.DB) error {
		return run(tx.WithContext(owner.Bind(tx.Statement.Context, tx.Statement.ConnPool)))
	})
	owner.Finish(err == nil, nil)
	return err
}

type plugin map[string]*dbhooks.Table

// New registers tables by physical name. Soft deletion uses gorm.DeletedAt and
// a single primary key. Changes require Model(&row).Updates(map) or Delete(&row).
func New(tables ...*dbhooks.Table) gorm.Plugin {
	return plugin(dbhooks.Index(tables...))
}

func (my plugin) Name() string { return "dbhooks" }

func (my plugin) Initialize(db *gorm.DB) error {
	for name, t := range my {
		if t == nil {
			return fmt.Errorf("duplicate hooks for %s", name)
		}
	}
	for _, action := range []string{"create", "update", "delete"} {
		callbacks := db.Callback().Create()
		switch action {
		case "update":
			callbacks = db.Callback().Update()
		case "delete":
			callbacks = db.Callback().Delete()
		}
		if err := callbacks.Before("gorm:"+action).Register("dbhooks:prepare", func(db *gorm.DB) {
			if db.Error != nil {
				return
			}
			t := my[db.Statement.Table]
			op := action
			if request, ok := db.InstanceGet(maintenance); ok {
				if t == nil || t.DeletedColumn() == "" || action != "delete" {
					db.AddError(errors.New("maintenance requires a managed soft-delete model"))
					return
				}
				op = request.(string)
			}
			if t != nil {
				db.AddError(prepare(db, t, op))
			}
		}); err != nil {
			return err
		}
		if err := callbacks.Before("gorm:commit_or_rollback_transaction").Register("dbhooks:apply", apply); err != nil {
			return err
		}
		if err := callbacks.After("gorm:commit_or_rollback_transaction").Register("dbhooks:finish", finish); err != nil {
			return err
		}
	}
	return nil
}

const maintenance = "dbhooks:maintenance"

// Restore and Purge require the caller's tenant and permission scope. Both
// only match already deleted records, with the configured version check.
func Restore(db *gorm.DB, row any) error { return maintain(db, row, "restore") }
func Purge(db *gorm.DB, row any) error   { return maintain(db, row, "purge") }

func maintain(db *gorm.DB, row any, op string) error {
	if _, ok := db.Config.Plugins["dbhooks"].(plugin); !ok {
		return errors.New("missing dbhooks plugin")
	}
	return db.Session(&gorm.Session{}).InstanceSet(maintenance, op).Delete(row).Error
}

const stateKey = "dbhooks:write"

type state struct {
	write     dbhooks.Write
	owner     *dbhooks.Transaction
	ctx       context.Context
	allowNoop bool
}

func prepare(db *gorm.DB, t *dbhooks.Table, action string) error {
	s, version, deleted := db.Statement, t.VersionColumn(), t.DeletedColumn()
	if db.DryRun || s.Unscoped || s.Schema == nil || s.ReflectValue.Kind() != reflect.Struct || len(s.Schema.PrimaryFields) != 1 ||
		len(s.Selects)+len(s.Omits) > 0 || s.SQL.Len() != 0 || s.Clauses["ON CONFLICT"].Expression != nil || s.Clauses["SET"].Expression != nil {
		return errors.New("unsupported managed write")
	}
	fields := s.Schema.FieldsByDBName
	key := s.Schema.PrimaryFields[0]
	managed := t.Columns()
	for _, name := range managed {
		f := fields[name]
		if f == nil || f == key || !f.Creatable ||
			name == version && !f.ReflectValueOf(s.Context, s.ReflectValue).CanInt() ||
			name == deleted && (f.FieldType != reflect.TypeFor[gorm.DeletedAt]() || f.TagSettings["ZEROVALUE"] != "") {
			return fmt.Errorf("invalid managed field %q", name)
		}
	}
	a := &state{ctx: s.Context, allowNoop: version == "" && action == "update"}
	if _, ok := db.InstanceGet("gorm:started_transaction"); ok {
		a.owner = new(dbhooks.Transaction)
		a.ctx = a.owner.Bind(s.Context, s.ConnPool)
	} else if !dbhooks.Managed(s.Context, s.ConnPool) {
		return errors.New("use gormhooks.Transaction for managed writes")
	}
	db.InstanceSet(stateKey, a)
	var ids []any
	var expected []int
	if action != "create" {
		id, zero := key.ValueOf(s.Context, s.ReflectValue)
		if zero {
			return errors.New("missing primary key")
		}
		ids = []any{id}
		where := clause.Where{Exprs: make([]clause.Expression, 1, 3)}
		where.Exprs[0] = clause.Eq{Column: clause.Column{Name: key.DBName}, Value: id}
		if version != "" {
			v := int(fields[version].ReflectValueOf(s.Context, s.ReflectValue).Int())
			expected = []int{v}
			where.Exprs = append(where.Exprs, clause.Eq{Column: clause.Column{Name: version}, Value: v})
		}
		if action == "restore" || action == "purge" {
			s.Unscoped = true
			where.Exprs = append(where.Exprs, clause.Neq{Column: clause.Column{Name: deleted}, Value: nil})
		} else if deleted != "" {
			gorm.SoftDeleteQueryClause{Field: fields[deleted]}.ModifyStatement(s)
		}
		s.AddClause(where)
		if t.NeedsLock() {
			q := db.Session(&gorm.Session{NewDB: true, SkipHooks: true}).Table(s.Table).Select(key.DBName).
				Clauses(s.Clauses["WHERE"].Expression, clause.Locking{Strength: "UPDATE"}).Take(&map[string]any{})
			if errors.Is(q.Error, gorm.ErrRecordNotFound) {
				return dbhooks.ErrConflict
			}
			if q.Error != nil {
				return q.Error
			}
		}
	}
	w, err := t.Prepare(a.ctx, s.ConnPool, action, ids, expected)
	if err != nil {
		return err
	}
	a.write = w
	if action == "create" {
		return fillModel(s, managed, w.Values)
	}
	if action == "update" {
		patch, ok := s.Dest.(map[string]any)
		if !ok || len(patch) == 0 {
			return errors.New("use Updates with a nonempty column map")
		}
		for k, v := range patch {
			f := fields[k]
			if f == nil || f == key || !f.Updatable || t.Manages(k) {
				return fmt.Errorf("invalid update column %s", k)
			}
			w.Values[k] = v
		}
	}
	if w.Values != nil {
		s.AddClause(clause.Assignments(w.Values))
		if action == "delete" || action == "restore" {
			s.AddClause(clause.Update{})
			s.Build(db.Callback().Update().Clauses...)
		}
	}
	return nil
}

func fillModel(s *gorm.Statement, managed []string, values map[string]any) error {
	if !s.ReflectValue.CanSet() {
		return errors.New("writable model required")
	}
	fields := s.Schema.FieldsByDBName
	for _, col := range managed {
		if _, ok := values[col]; !ok {
			if _, zero := fields[col].ValueOf(s.Context, s.ReflectValue); !zero {
				return fmt.Errorf("invalid create column %s", col)
			}
		}
	}
	for k, v := range values {
		if err := fields[k].Set(s.Context, s.ReflectValue, v); err != nil {
			return err
		}
	}
	return nil
}

func apply(db *gorm.DB) {
	raw, ok := db.InstanceGet(stateKey)
	if !ok || db.Error != nil {
		return
	}
	a := raw.(*state)
	if db.RowsAffected != 1 && !(a.allowNoop && db.RowsAffected == 0) {
		db.AddError(dbhooks.ErrConflict)
		return
	}
	if !a.write.NeedsAfter() {
		return
	}
	s := db.Statement
	id, _ := s.Schema.PrimaryFields[0].ValueOf(s.Context, s.ReflectValue)
	db.AddError(a.write.Apply(a.ctx, s.ConnPool, []any{id}))
}

func finish(db *gorm.DB) {
	if raw, ok := db.InstanceGet(stateKey); ok {
		if owner := raw.(*state).owner; owner != nil {
			owner.Finish(db.Error == nil, nil)
		}
	}
}
