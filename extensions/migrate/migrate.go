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

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/internal/gqlname"
	gql "github.com/gql-go/graphql"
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

type manager struct {
	name string
	Config
	codec
	mu sync.Mutex
}

// Sources exposes only registered database names through introspection.
// Each source has independent authorization, versions and locking.
type Sources map[string]Config

func (my Sources) Management() (*engine.Management, error) {
	values := gql.EnumValueConfigMap{}
	for name, cfg := range my {
		if gqlname.ReservedEnum(name) {
			return nil, errors.New("invalid schema source")
		}
		c, ok := codecs[cfg.Dialect]
		if !ok || cfg.DB == nil || cfg.Schema == "" || len(cfg.Tables) == 0 || cfg.Authorize == nil {
			return nil, errors.New("invalid migration scope")
		}
		cfg.Tables = slices.Clone(cfg.Tables)
		slices.Sort(cfg.Tables)
		for i, t := range cfg.Tables {
			if t == "" || catalog.Internal(t) || i > 0 && t == cfg.Tables[i-1] {
				return nil, fmt.Errorf("invalid managed table %q", t)
			}
		}
		cfg.Versions = maps.Clone(cfg.Versions)
		values[name] = &gql.EnumValueConfig{Value: &manager{name: name, Config: cfg, codec: c}}
	}
	source := gql.NewEnum(gql.EnumConfig{Name: "SchemaSource", Values: values})
	if err := source.Error(); err != nil {
		return nil, err
	}
	text := gql.NewNonNull(gql.String)
	snapshot := gql.NewObject(gql.ObjectConfig{Name: "SchemaSnapshot", Fields: gql.Fields{
		"source": {Type: text}, "vendor": {Type: text},
		"hash": {Type: text}, "document": {Type: text, Description: "当前管理范围内的 Atlas HCL。"},
	}})
	plan := gql.NewObject(gql.ObjectConfig{Name: "SchemaPlan", Fields: gql.Fields{
		"hash":          {Type: text, Description: "当前结构、目标版本及有序语句的摘要。"},
		"statements":    {Type: gql.NewNonNull(gql.NewList(text))},
		"dropsData":     {Type: gql.NewNonNull(gql.Boolean), Description: "目标结构是否删除已有表或列。类型转换等其他变更仍需单独检查。"},
		"transactional": {Type: gql.NewNonNull(gql.Boolean), Description: "是否在一个事务中执行全部语句。"},
	}})
	src := &gql.ArgumentConfig{Type: gql.NewNonNull(source), Description: "宿主登记的数据源。"}
	version := &gql.ArgumentConfig{Type: text, Description: "宿主已审核的目标版本。"}
	hash := &gql.ArgumentConfig{Type: text, Description: "最近一次 schemaDiff 返回的摘要。"}
	return &engine.Management{
		Queries: gql.Fields{
			"schemaSnapshot": {Type: snapshot, Args: gql.FieldConfigArgument{"source": src}, Resolve: resolve},
			"schemaDiff":     {Type: plan, Args: gql.FieldConfigArgument{"source": src, "version": version}, Resolve: resolve},
		},
		Mutations: gql.Fields{
			"schemaApply": {Type: plan, Args: gql.FieldConfigArgument{"source": src, "version": version, "hash": hash}, Resolve: resolve},
		},
	}, nil
}

var errDrop = errors.New("version does not permit dropping tables or columns")
var errStale = errors.New("schema preview changed")

func resolve(p gql.ResolveParams) (any, error) {
	version, _ := p.Args["version"].(string)
	hash, _ := p.Args["hash"].(string)
	m := p.Args["source"].(*manager)
	v, err := m.run(p.Context, p.Info.FieldName, version, hash)
	if err == nil || errors.Is(err, errStale) || errors.Is(err, errDrop) {
		return v, err
	}
	if m.Report != nil {
		m.Report(p.Context, err)
	}
	return nil, errors.New("schema operation failed")
}

func (my *manager) run(ctx context.Context, op, version, expected string) (any, error) {
	if err := my.Authorize(ctx, op, version); err != nil {
		return nil, err
	}
	target := my.Versions[version]
	opts := &schema.InspectOptions{Mode: schema.InspectTables}
	if op == "schemaSnapshot" {
		opts.Tables = my.Tables
	} else if version == "" || target.Document == "" {
		return nil, errors.New("unknown schema version")
	}
	applying := op == "schemaApply"
	if applying {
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
	if applying && my.Dialect != "sqlite" {
		unlock, err := d.Lock(ctx, "gql2sql-schema", 5*time.Second)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	// A scoped plan still expires when another table changes. Inspect once,
	// hash the complete table catalog, then restrict the diff in memory.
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
	if err := my.eval([]byte(target.Document), &to, nil); err != nil {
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
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", my.name, my.Dialect, my.Schema, version)
	h.Write(raw)
	fmt.Fprintf(h, "\x00%s", target.Document)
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
	if applying && hash != expected {
		return nil, errStale
	}
	drops := slices.ContainsFunc(changes, dropsData)
	if drops && !target.AllowDrop {
		return nil, errDrop
	}
	result := map[string]any{"hash": hash, "statements": steps, "dropsData": drops, "transactional": plan.Transactional}
	if applying && len(steps) > 0 {
		return result, apply(ctx, conn, steps, plan.Transactional)
	}
	return result, nil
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
