// Package migrate plans reviewed schema versions for explicitly managed tables.
package migrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/mysql"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"ariga.io/atlas/sql/sqlite"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/zclconf/go-cty/cty"
)

type codec struct {
	open    func(schema.ExecQuerier) (migrate.Driver, error)
	marshal func(any) ([]byte, error)
	eval    func([]byte, any, map[string]cty.Value) error
}

var codecs = map[string]codec{
	"postgres": {postgres.Open, postgres.MarshalHCL, postgres.EvalHCLBytes},
	"mysql":    {mysql.Open, mysql.MarshalHCL, mysql.EvalHCLBytes},
	"sqlite":   {sqlite.Open, sqlite.MarshalHCL, sqlite.EvalHCLBytes},
}

// Version explicitly approves removal of tables and columns per target.
type Version struct {
	Document  string
	AllowDrop bool
}

// Config owns one migration scope. Versions are trusted, complete Atlas HCL
// documents supplied by the host, never by GraphQL callers.
type Config struct {
	DB              *sql.DB
	Dialect, Schema string
	Tables          []string
	Versions        map[string]Version
	Authorize       func(context.Context, string, string) error
	Report          func(context.Context, error)
}

func (my Config) bind(name string) (*manager, error) {
	c, ok := codecs[my.Dialect]
	if !ok || my.DB == nil || my.Schema == "" || len(my.Tables) == 0 || my.Authorize == nil {
		return nil, errors.New("invalid migration scope")
	}
	my.Tables = slices.Clone(my.Tables)
	slices.Sort(my.Tables)
	for i, t := range my.Tables {
		if t == "" || catalog.Internal(t) || i > 0 && t == my.Tables[i-1] {
			return nil, fmt.Errorf("invalid managed table %q", t)
		}
	}
	my.Versions = maps.Clone(my.Versions)
	return &manager{Config: my, codec: c, name: name}, nil
}

type manager struct {
	name string
	Config
	codec
	mu sync.Mutex
}

func (my *manager) run(ctx context.Context, op, version, expected string) (any, error) {
	if err := my.Authorize(ctx, op, version); err != nil {
		return nil, err
	}
	if op != "schemaSnapshot" && (version == "" || my.Versions[version].Document == "") {
		return nil, errors.New("unknown schema version")
	}
	if op == "schemaApply" {
		my.mu.Lock()
		defer my.mu.Unlock()
	}
	conn, err := my.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	d, err := my.open(conn)
	if err != nil {
		return nil, err
	}
	if op == "schemaApply" && my.Dialect != "sqlite" {
		unlock, err := d.Lock(ctx, "gql2sql-schema", 5*time.Second)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	// A scoped plan still expires when another table changes. Inspect once,
	// hash the complete table catalog, then restrict the diff in memory.
	opts := &schema.InspectOptions{Mode: schema.InspectTables}
	if op == "schemaSnapshot" {
		opts.Tables = my.Tables
	}
	from, err := d.InspectSchema(ctx, my.Schema, opts)
	if err != nil {
		return nil, err
	}
	raw, err := my.marshal(from)
	if err != nil {
		return nil, err
	}
	if op == "schemaSnapshot" {
		return map[string]any{"source": my.name, "vendor": my.Dialect, "document": string(raw), "hash": fmt.Sprintf("%x", sha256.Sum256(raw))}, nil
	}
	outside := func(t *schema.Table) bool { _, ok := slices.BinarySearch(my.Tables, t.Name); return !ok }
	from.Tables = slices.DeleteFunc(from.Tables, outside)
	var to schema.Schema
	target := my.Versions[version].Document
	if err := my.eval([]byte(target), &to, nil); err != nil {
		return nil, err
	}
	if to.Name != my.Schema || len(to.Objects) > 0 || len(to.Views) > 0 {
		return nil, errors.New("expected a table-only version of the managed schema")
	}
	for _, t := range to.Tables {
		if outside(t) {
			return nil, fmt.Errorf("unmanaged table %q", t.Name)
		}
	}
	to.Attrs = from.Attrs
	changes, err := d.SchemaDiff(from, &to)
	if err != nil {
		return nil, err
	}
	drops := slices.ContainsFunc(changes, dropsData)
	if my.Dialect == "sqlite" {
		// Atlas 1.4 SQLite FormatType emits only T during CREATE TABLE,
		// including rebuilds. Preserve declared widths in the generated DDL.
		for _, table := range to.Tables {
			for _, col := range table.Columns {
				switch typ := col.Type.Type.(type) {
				case *schema.StringType:
					if typ.Size > 0 {
						typ.T += fmt.Sprintf("(%d)", typ.Size)
					}
				case *schema.DecimalType:
					if typ.Precision > 0 {
						typ.T += fmt.Sprintf("(%d,%d)", typ.Precision, typ.Scale)
					}
				}
			}
		}
	}
	plan, err := d.PlanChanges(ctx, version, changes)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", my.name)
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s", my.Dialect, my.Schema, version, raw, target)
	for _, table := range my.Tables {
		fmt.Fprintf(h, "\x00%s", table)
	}
	steps := make([]string, len(plan.Changes))
	for i, change := range plan.Changes {
		if len(change.Args) > 0 {
			return nil, errors.New("unexpected migration parameters")
		}
		steps[i] = change.Cmd
		fmt.Fprintf(h, "\x00%s", change.Cmd)
	}
	hash := fmt.Sprintf("%x", h.Sum(nil))
	if op == "schemaApply" && hash != expected {
		return nil, errStale
	}
	if drops && !my.Versions[version].AllowDrop {
		return nil, errDrop
	}
	if op == "schemaApply" && len(steps) > 0 {
		if err := apply(ctx, conn, steps, plan.Transactional); err != nil {
			return nil, err
		}
	}
	return map[string]any{"hash": hash, "statements": steps, "dropsData": drops, "transactional": plan.Transactional}, nil
}

func dropsData(change schema.Change) bool {
	switch c := change.(type) {
	case *schema.DropTable, *schema.DropColumn:
		return true
	case *schema.ModifyTable:
		return slices.ContainsFunc(c.Changes, dropsData)
	}
	return false
}

var errDrop = errors.New("version does not permit dropping tables or columns")
var errStale = errors.New("schema preview changed")

func apply(ctx context.Context, conn *sql.Conn, steps []string, atomic bool) (err error) {
	// Atlas brackets SQLite rebuilds with PRAGMAs. They have no effect
	// inside a transaction, so run them on the same pinned connection.
	rebuild := steps[0] == "PRAGMA foreign_keys = off"
	if rebuild {
		if len(steps) < 2 || steps[len(steps)-1] != "PRAGMA foreign_keys = on" || !atomic {
			return errors.New("invalid SQLite rebuild plan")
		}
		var enabled bool
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
			return err
		}
		if enabled {
			if _, err := conn.ExecContext(ctx, steps[0]); err != nil {
				return err
			}
			defer func() {
				if _, restore := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = on"); restore != nil {
					_ = conn.Raw(func(any) error { return driver.ErrBadConn })
					err = errors.Join(err, restore)
				}
			}()
		}
		steps = steps[1 : len(steps)-1]
	}
	var runner schema.ExecQuerier = conn
	if atomic {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		runner = tx
	}
	for _, stmt := range steps {
		if _, err := runner.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if tx, ok := runner.(*sql.Tx); ok {
		if rebuild {
			var table string
			if err := tx.QueryRowContext(ctx, `SELECT "table" FROM pragma_foreign_key_check LIMIT 1`).Scan(&table); err == nil {
				return fmt.Errorf("foreign key violation in %s", table)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		return tx.Commit()
	}
	return nil
}
