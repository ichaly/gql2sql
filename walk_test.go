package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func treeFixture(t testing.TB, n int) (engine.Config, *sql.DB) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id TEXT,parent_id INTEGER REFERENCES nodes(id),label TEXT)")
	exec(t, db, "CREATE INDEX nodes_parent ON nodes(tenant_id,parent_id)")
	exec(t, db, fmt.Sprintf("WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<%d) INSERT INTO nodes SELECT i,'A',NULLIF(i/2,0),'node'||i FROM n", n))
	return engine.Config{Policy: policy, Discovery: &engine.Discovery{}}, db
}

func BenchmarkWalkFilter(b *testing.B) {
	cfg, db := treeFixture(b, 1023)
	c := &counting{Runner: db}
	e := setup(b, db, sqlite.Dialect{}, &cfg)
	ctx := context.WithValue(b.Context(), identity{}, "A")
	const q = `{nodes(where:{walk:{direction:children,depth:16,where:{label:{eq:"node1023"}}}}){id}}`
	rows := success(b, e.ExecuteOn(ctx, c, q, "", nil))["nodes"].([]any)
	if len(rows) != 9 || c.queries.Load() != 1 {
		b.Fatal(rows, c.queries.Load())
	}
	for i, row := range rows {
		if row.(map[string]any)["id"] != fmt.Sprint(2<<i-1) {
			b.Fatal(rows)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		success(b, e.Execute(ctx, q, "", nil))
	}
}

func TestWalkFilter(t *testing.T) {
	cfg, db := treeFixture(t, 7)
	cfg.Refresh = 20 * time.Millisecond
	type deny struct{}
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if col, _ := ctx.Value(deny{}).(string); slices.Contains(a.Filters, col) {
			return engine.Grant{}, errors.New("denied")
		}
		return policy(ctx, a)
	}
	var nodes *engine.Table
	cfg.Extensions = []engine.Extension{func(s *engine.Schema) error { nodes = s.Table("nodes"); return nil }}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	if !nodes.CanFilter(ctx, "walk") || !slices.ContainsFunc(nodes.FilterLinks(), func(link engine.LinkInfo) bool {
		return link.Name == "walk" && link.Target == "nodes" && link.MaxDepth == 16
	}) {
		t.Fatal(nodes.FilterLinks())
	}
	const filter = `{nodes(where:{walk:{direction:children,depth:2,where:{label:{eq:"node7"}}}}){id}}`
	c := &counting{Runner: db}
	for _, col := range []string{"walk", "parent_id", "id", "label"} {
		denied := context.WithValue(ctx, deny{}, col)
		if r := e.ExecuteOn(denied, c, filter, "", nil); len(r.Errors) == 0 || c.queries.Load() != 0 || col != "label" && nodes.CanFilter(denied, "walk") {
			t.Fatalf("missing filter check for %s", col)
		}
	}
	for _, path := range []string{`direction:parents,depth:1,where:{}`, `depth:2,where:{id:{eq:1}}`, `direction:parents,depth:2`} {
		if r := e.ExecuteOn(ctx, c, "{nodes(where:{walk:{"+path+"}}){id}}", "", nil); len(r.Errors) == 0 || c.queries.Load() != 0 {
			t.Fatal(path, r.Errors)
		}
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := e.Subscribe(watchCtx, "subscription "+filter, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	frame(t, stream, `{"nodes":[{"id":"1"},{"id":"3"}]}`)
	exec(t, db, "UPDATE nodes SET parent_id=2 WHERE id=7")
	frame(t, stream, `{"nodes":[{"id":"1"},{"id":"2"}]}`)
	exec(t, db, "UPDATE nodes SET tenant_id='B' WHERE id=2")
	frame(t, stream, `{"nodes":[]}`)
	cancel()
	frame(t, stream, "")
}
