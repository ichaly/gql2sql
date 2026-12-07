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
	Triggers(table, clock string) []string
}
type Clock struct {
	dialect Source
	tables  map[string]string
}

var name = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// New maps GraphQL resource names to physical tables. Each clock represents
// all tenants of one table. Caches still partition values by tenant.
func New(dialect Source, tables map[string]string) (*Clock, error) {
	c := &Clock{dialect: dialect, tables: map[string]string{}}
	for resource, table := range tables {
		if !name.MatchString(table) || len(table) > 63 {
			return nil, fmt.Errorf("invalid table %q", table)
		}
		c.tables[resource] = table
	}
	return c, nil
}
func clockName(table string) string {
	sum := sha256.Sum256([]byte(table))
	return fmt.Sprintf("gql_clock_%x", sum[:8])
}

// Migration returns ordered one-time migration statements. The incarnation
// distinguishes a rebuilt clock from cached values of an earlier installation.
func (my *Clock) Migration(resource string) ([]string, error) {
	table, ok := my.tables[resource]
	if !ok {
		return nil, fmt.Errorf("unknown resource %q", resource)
	}
	clock := clockName(table)
	q := my.dialect.Quote(clock)
	token := strings.ToLower(rand.Text())
	ddl := []string{"CREATE TABLE " + q + " (slot INTEGER PRIMARY KEY, epoch VARCHAR(64) NOT NULL, version BIGINT NOT NULL)",
		"INSERT INTO " + q + " (slot,epoch,version) VALUES (1,'" + token + "',0)"}
	return append(ddl, my.dialect.Triggers(table, clock)...), nil
}

// Revision reads a committed version from the same primary as the query.
func (my *Clock) Revision(ctx context.Context, db engine.Runner, resource, tenant string) (string, error) {
	table, ok := my.tables[resource]
	if !ok {
		return "", nil
	}
	rows, err := db.QueryContext(ctx, "SELECT epoch,version FROM "+my.dialect.Quote(clockName(table))+" WHERE slot=1")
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
	var version int64
	if err := rows.Scan(&epoch, &version); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%d", epoch, version), rows.Err()
}
