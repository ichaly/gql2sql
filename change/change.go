// Package change builds optional migrations for databases where the operator
// permits triggers. Applying DDL is always the caller's deployment decision.
package change

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type Source interface {
	catalog.Dialect
	Triggers(table, clock, tenant, prefix string) []string
}
type Clock struct {
	dialect Source
	tables  map[string]engine.Resource
}

var name = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// New derives the version namespace and tenant column from each resource.
func New(dialect Source, resources ...engine.Resource) (*Clock, error) {
	if dialect == nil {
		return nil, fmt.Errorf("change source required")
	}
	c := &Clock{dialect: dialect, tables: map[string]engine.Resource{}}
	for _, r := range resources {
		if _, exists := c.tables[r.Name]; exists || !name.MatchString(r.Name) {
			return nil, fmt.Errorf("invalid or duplicate resource %q", r.Name)
		}
		if !name.MatchString(r.Table) || len(r.Table) > 63 || r.Tenant != "" && !name.MatchString(r.Tenant) {
			return nil, fmt.Errorf("invalid table or tenant column %q", r.Table)
		}
		c.tables[r.Name] = r
	}
	return c, nil
}
func clockName(table string) string {
	sum := sha256.Sum256([]byte(table))
	return fmt.Sprintf("gql_clock_%x", sum[:8])
}

// Migration returns ordered one-time migration statements. The incarnation
// distinguishes a rebuilt clock from cached values of an earlier installation.
// Include all registered source resources whose writes can affect the result,
// including indirect cascade parents. Scoped sources must share tenant IDs.
func (my *Clock) Migration(resource string, dependencies ...string) ([]string, error) {
	r, ok := my.tables[resource]
	if !ok {
		return nil, fmt.Errorf("unknown resource %q", resource)
	}
	clock := clockName(r.Table)
	q := my.dialect.Quote(clock)
	token := strings.ToLower(rand.Text())
	// The base row is the readiness marker. MySQL DDL may commit partway
	// through setup; the engine bypasses caching until the last statement.
	ddl := []string{"CREATE TABLE " + q + " (slot VARCHAR(190) PRIMARY KEY, epoch VARCHAR(64) NOT NULL DEFAULT '', version BIGINT NOT NULL)"}
	ddl = append(ddl, my.dialect.Triggers(r.Table, clock, r.Tenant, clock)...)
	seen := map[string]bool{r.Table: true}
	for _, dep := range dependencies {
		source, ok := my.tables[dep]
		if !ok || seen[source.Table] {
			return nil, fmt.Errorf("invalid or duplicate revision source %q", dep)
		}
		seen[source.Table] = true
		tenant := source.Tenant
		if r.Tenant == "" {
			tenant = ""
		}
		prefix := clockName(r.Table + ":" + source.Table)
		ddl = append(ddl, my.dialect.Triggers(source.Table, clock, tenant, prefix)...)
	}
	return append(ddl, "INSERT INTO "+q+" (slot,epoch,version) VALUES ('','"+token+"',0)"), nil
}

// Revision reads a committed version from the same primary as the query.
func (my *Clock) Revision(ctx context.Context, db engine.Runner, resource, tenant string) (string, error) {
	r, ok := my.tables[resource]
	if !ok {
		return "", nil
	}
	clock := my.dialect.Quote(clockName(r.Table))
	var args []any
	query := "SELECT base.epoch,base.version,0 FROM " + clock + " base WHERE base.slot=''"
	if r.Tenant != "" {
		query = "SELECT base.epoch,base.version,COALESCE(t.version,0) FROM " + clock + " base LEFT JOIN " + clock + " t ON t.slot=" + my.dialect.Bind(1) + " WHERE base.slot=''"
		args = []any{tenant}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("clock not initialized for %s", resource)
	}
	var epoch string
	var version, scoped int64
	if err := rows.Scan(&epoch, &version, &scoped); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%d/%d", epoch, version, scoped), rows.Err()
}
