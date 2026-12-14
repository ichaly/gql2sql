package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func unionFixture(t testing.TB, n int) (*sql.DB, engine.Config) {
	t.Helper()
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE timeline(id INTEGER PRIMARY KEY,tenant_id TEXT,kind TEXT COLLATE NOCASE,item_id INTEGER)")
	exec(t, db, "CREATE INDEX timeline_page ON timeline(tenant_id,id)")
	targets := map[string]string{}
	for i := range n {
		name := fmt.Sprintf("source%d", i)
		targets[name] = name
		exec(t, db, "CREATE TABLE "+name+"(id INTEGER PRIMARY KEY,tenant_id TEXT,label TEXT)")
		exec(t, db, "INSERT INTO "+name+" VALUES(1,'A','sample')")
	}
	exec(t, db, fmt.Sprintf("WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<10000) INSERT INTO timeline SELECT i,'A','source'||(i%%%d),1 FROM n", n))
	return db, engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "timeline", Writable: []string{}, Operations: []string{"list"}, Polymorphic: map[string]engine.Polymorphic{"item": {Kind: "kind", ID: "item_id", Targets: targets}}}}}}
}

func TestUnionContract(t *testing.T) {
	db, cfg := unionFixture(t, 2)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	type deny struct{}
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if denied, _ := ctx.Value(deny{}).(string); slices.Contains(a.Fields, denied) {
			return engine.Grant{}, errors.New("denied")
		}
		return policy(ctx, a)
	}
	d := sqlite.Dialect{}
	e := setup(t, db, d, &cfg)
	rule := &cfg.Discovery.Overrides[0]
	clear(rule.Polymorphic["item"].Targets)
	const doc = `{timeline(limit:1){item{...Details}}} fragment Details on TimelineItem{__typename ...on Source1{label}}`
	success(t, e.Execute(ctx, doc, "", nil))
	for _, field := range []string{"kind", "item_id", "item", "label"} {
		c := &counting{Runner: db}
		res := e.ExecuteOn(context.WithValue(ctx, deny{}, field), c, doc, "", nil)
		if len(res.Errors) == 0 || c.queries.Load() != 0 {
			t.Fatalf("access to %q not checked before SQL", field)
		}
	}
	for _, targets := range []map[string]string{nil, {"a": "missing"}, {"a": "source1", "b": "source1"}, {"": "source0"}} {
		rule.Polymorphic["item"] = engine.Polymorphic{ID: "item_id", Kind: "kind", Targets: targets}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("invalid mapping accepted", targets)
		}
	}
	rule.Polymorphic["item"] = engine.Polymorphic{ID: "item_id", Kind: "kind", Targets: map[string]string{"a": "source0"}}
	rule.Writable = []string{"item_id"}
	if _, err := engine.New(ctx, db, d, cfg); err == nil {
		t.Fatal("writable target key accepted")
	}
}

func BenchmarkPolymorphicPage(b *testing.B) {
	for _, n := range []int{2, 8} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			db, cfg := unionFixture(b, n)
			e := setup(b, db, sqlite.Dialect{}, &cfg)
			ctx := context.WithValue(b.Context(), identity{}, "A")
			doc := "{timeline(limit:50){id item{__typename"
			for i := range n {
				doc += fmt.Sprintf(" ...on Source%d{label}", i)
			}
			doc += "}}}"
			c := &counting{Runner: db}
			rows := success(b, e.ExecuteOn(ctx, c, doc, "", nil))["timeline"].([]any)
			if len(rows) != 50 || c.queries.Load() != 1 {
				b.Fatal(len(rows), c.queries.Load())
			}
			for i, r := range rows {
				item := r.(map[string]any)["item"].(map[string]any)
				if item["label"] != "sample" || item["__typename"] != fmt.Sprintf("Source%d", (i+1)%n) {
					b.Fatal(item)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				success(b, e.Execute(ctx, doc, "", nil))
			}
		})
	}
}
