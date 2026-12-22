// Package trigger maintains committed database versions independently of result caching.
package trigger

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

const table = catalog.InternalPrefix + "revisions"

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

type source struct {
	name, table, tenant, key, prefix string
	parents                          []string
}
type object struct {
	check string
	args  []any
	ddl   []string
}
type plan struct {
	catalog.Dialect
	sources               map[string]*source
	order                 []*source
	clock, create, exists string
	objects               func(*source) []object
	lock                  func(context.Context, *sql.Conn) (func(bool) error, error)
}

func prepare(ctx context.Context, db *sql.DB, d catalog.Dialect, resources []engine.Resource) (*plan, error) {
	dialect, ok := d.(interface{ CatalogID() string })
	if !ok || db == nil || len(resources) == 0 {
		return nil, errors.New("trigger requires a database, supported dialect and resources")
	}
	p := &plan{Dialect: d, sources: make(map[string]*source, len(resources)), clock: table}
	var names, linked []string
	for _, r := range resources {
		if !identifier.MatchString(r.Table) || catalog.Internal(r.Table) || r.View != nil || p.sources[r.Table] != nil || r.Tenant != "" && !identifier.MatchString(r.Tenant) {
			return nil, fmt.Errorf("invalid or duplicate version source %q", r.Table)
		}
		names = append(names, r.Table)
		if len(r.Relations) > 0 {
			linked = append(linked, r.Table)
		}
		s := &source{name: r.Table, table: catalog.TableSQL(d, r.Table), tenant: r.Tenant, key: r.Table}
		p.sources[r.Table] = s
		p.order = append(p.order, s)
	}
	all, err := d.Columns(ctx, db, names)
	if err != nil {
		return nil, err
	}
	links, err := catalog.ForeignKeysFor(ctx, db, d, linked)
	if err != nil {
		return nil, err
	}
	for _, r := range resources {
		columns := all[r.Table]
		if len(columns) == 0 || columns[0].View || r.Tenant != "" && !slices.ContainsFunc(columns, func(c catalog.Column) bool { return c.Name == r.Tenant }) {
			return nil, fmt.Errorf("missing table or tenant column for %s", r.Table)
		}
		require := func(target string) error {
			if p.sources[target] == nil {
				return fmt.Errorf("untracked dependency %s -> %s", r.Table, target)
			}
			return nil
		}
		for _, j := range r.Joins {
			if err := require(j.Table); err != nil {
				return nil, err
			}
		}
		for _, a := range r.Arrays {
			if a.Table != "" {
				if err := require(a.Table); err != nil {
					return nil, err
				}
			}
		}
		for _, u := range r.Polymorphic {
			for _, target := range u.Targets {
				if err := require(target); err != nil {
					return nil, err
				}
			}
		}
		refs := links[r.Table].Single
		for _, col := range r.Relations {
			i := slices.IndexFunc(refs, func(x catalog.Relation) bool { return x.Column == col })
			if i < 0 {
				return nil, fmt.Errorf("unknown dependency %s.%s", r.Table, col)
			}
			if err := require(refs[i].Table); err != nil {
				return nil, err
			}
		}
	}
	switch id := dialect.CatalogID(); {
	case id == "sqlite":
		p.sqlite()
	case id == "mysql":
		if err := p.mysql(ctx, db); err != nil {
			return nil, err
		}
	case strings.HasPrefix(id, "postgres"):
		if err := p.postgres(ctx, db); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported trigger dialect %q", id)
	}
	for _, s := range p.order {
		sum := sha256.Sum256([]byte(s.key))
		s.prefix = fmt.Sprintf("%s_%x", table, sum[:12])
	}
	return p, nil
}

// Migrate installs or repairs only the supplied physical resources. Removing a
// resource from the list never drops its data, versions or triggers.
func Migrate(ctx context.Context, db *sql.DB, d catalog.Dialect, resources ...engine.Resource) error {
	p, err := prepare(ctx, db, d, resources)
	if err != nil {
		return err
	}
	return p.migrate(ctx, db)
}

func (my *plan) migrate(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	finish, err := my.lock(ctx, conn)
	if err != nil {
		return err
	}
	err = my.ensure(ctx, conn, true)
	return errors.Join(err, finish(err == nil))
}

// Open validates the installation without DDL and returns a batched version reader.
func Open(ctx context.Context, db *sql.DB, d catalog.Dialect, resources ...engine.Resource) (engine.Revision, error) {
	p, err := prepare(ctx, db, d, resources)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err = p.ensure(ctx, conn, false); err != nil {
		return nil, err
	}
	return p.read, nil
}

func (my *plan) ensure(ctx context.Context, conn *sql.Conn, install bool) error {
	exec := func(query string, args ...any) error { _, err := conn.ExecContext(ctx, query, args...); return err }
	var exists bool
	if err := conn.QueryRowContext(ctx, my.exists).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if !install {
			return errors.New(table + " missing: run trigger.Migrate")
		}
		if err := exec(my.create); err != nil {
			return err
		}
	}
	for _, s := range my.order {
		objects := my.objects(s)
		ready := func() (bool, error) {
			for _, o := range objects {
				var ok bool
				err := conn.QueryRowContext(ctx, o.check, o.args...).Scan(&ok)
				if err != nil || !ok {
					return false, err
				}
			}
			return true, nil
		}
		ok, err := ready()
		if err != nil {
			return err
		}
		if ok {
			var epoch string
			err = conn.QueryRowContext(ctx, "SELECT epoch FROM "+my.clock+" WHERE resource="+my.Bind(1)+" AND scope=''", s.key).Scan(&epoch)
			if err == nil && epoch != "" {
				continue
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if !install {
			return fmt.Errorf("version source %s not ready: run trigger.Migrate", s.name)
		}
		// MySQL DDL can commit between statements. Withdraw readiness before any repair.
		if err = exec("DELETE FROM "+my.clock+" WHERE resource="+my.Bind(1)+" AND scope=''", s.key); err != nil {
			return err
		}
		for _, o := range objects {
			for _, ddl := range o.ddl {
				if err = exec(ddl); err != nil {
					return fmt.Errorf("migrate %s: %w", s.name, err)
				}
			}
		}
		if ok, err = ready(); err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("trigger verification failed for %s", s.name)
		}
		if err = exec("INSERT INTO "+my.clock+" (resource,scope,epoch,version) VALUES ("+my.Bind(1)+",'',"+my.Bind(2)+",0)", s.key, rand.Text()); err != nil {
			return err
		}
	}
	return nil
}

func (my *plan) read(ctx context.Context, db engine.Runner, deps ...engine.Dependency) (string, error) {
	if len(deps) == 0 {
		return "", errors.New("missing revision dependencies")
	}
	var keys []engine.Dependency
	var args []any
	var add func(engine.Dependency) error
	add = func(dep engine.Dependency) error {
		s := my.sources[dep.Table]
		if s == nil || (s.tenant == "") != (dep.Tenant == "") {
			return fmt.Errorf("untracked table or incompatible scope for %s", dep.Table)
		}
		if slices.Contains(keys, dep) {
			return nil
		}
		keys = append(keys, dep)
		args = append(args, s.key)
		if dep.Tenant != "" {
			args = append(args, dep.Tenant)
		}
		for _, name := range s.parents {
			parent := engine.Dependency{Table: name}
			if my.sources[name].tenant != "" {
				parent.Tenant = dep.Tenant
			}
			if err := add(parent); err != nil {
				return err
			}
		}
		return nil
	}
	for _, dep := range deps {
		if err := add(dep); err != nil {
			return "", err
		}
	}
	terms := make([]string, len(keys))
	i := 1
	for j, key := range keys {
		terms[j] = "(resource=" + my.Bind(i) + " AND scope IN (''"
		i++
		if key.Tenant != "" {
			terms[j] += "," + my.Bind(i)
			i++
		}
		terms[j] += "))"
	}
	rows, err := db.QueryContext(ctx, "SELECT resource,scope,epoch,version FROM "+my.clock+" WHERE "+strings.Join(terms, " OR ")+" ORDER BY resource,scope", args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	token := sha256.New()
	var ready int
	for rows.Next() {
		var res, scope, epoch string
		var v int64
		if err = rows.Scan(&res, &scope, &epoch, &v); err != nil {
			return "", err
		}
		if scope == "" && epoch != "" {
			ready++
		}
		fmt.Fprintf(token, "%q%q%q%d;", res, scope, epoch, v)
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	for j, k := range keys {
		if !slices.ContainsFunc(keys[:j], func(x engine.Dependency) bool { return x.Table == k.Table }) {
			ready--
		}
	}
	if ready != 0 {
		return "", errors.New("incomplete version sources")
	}
	return fmt.Sprintf("%x", token.Sum(nil)), nil
}

func transaction(ctx context.Context, conn *sql.Conn, begin string) (func(bool) error, error) {
	if _, err := conn.ExecContext(ctx, begin); err != nil {
		return nil, err
	}
	return func(commit bool) error {
		if commit {
			if _, err := conn.ExecContext(ctx, "COMMIT"); err == nil {
				return nil
			} else {
				_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
				return err
			}
		}
		_, err := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		return err
	}, nil
}
