package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	gql "github.com/gql-go/graphql"
)

func TestArrayContract(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := context.WithValue(t.Context(), identity{}, "A")
		kind, invalid := "JSON", `'[null]'`
		_, native := d.(postgres.Dialect)
		if native {
			kind, invalid = "VARCHAR[]", "ARRAY[NULL]::varchar[]"
		}
		exec(t, db, "CREATE TABLE lists(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),items "+kind+" NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE lists") })
		exec(t, db, "INSERT INTO lists VALUES(1,'A',"+invalid+")")
		config := func(a map[string]engine.Array) engine.Config {
			return engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "lists", Arrays: a}}}}
		}
		for _, bad := range []map[string]engine.Array{
			{"items": {Type: gql.String, Column: "slug"}}, {"items": {Type: gql.Float}}, {"items": {Type: gql.String, Table: "missing"}}, {"id": {Type: gql.Int}}, {"missing": {Type: gql.String}},
		} {
			if _, err := engine.New(ctx, db, d, config(bad)); err == nil {
				t.Fatal("invalid array accepted")
			}
		}
		fields := map[string]engine.Array{"items": {Type: gql.String}}
		if native {
			delete(fields, "items")
		}
		cfg := config(fields)
		e := setup(t, db, d, &cfg)
		fields["items"] = engine.Array{Type: gql.Int}
		for _, doc := range []string{`{lists{items}}`, `mutation{lists(id:1,update:{items:null}){id}}`, `mutation{lists(insert:{id:2}){id}}`} {
			if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
				t.Fatal(doc)
			}
		}
		value := []any{"a,b", "中文", "'", ""}
		data := success(t, e.Execute(ctx, `mutation($v:[String!]!){lists(id:1,update:{items:$v}){items}}`, "", map[string]any{"v": value}))
		got, _ := json.Marshal(data)
		if string(got) != `{"lists":[{"items":["a,b","中文","'",""]}]}` {
			t.Fatal(string(got))
		}
		data = success(t, e.Execute(ctx, `{lists(where:{items:{overlaps:["a,b"]}}){id}}`, "", nil))
		got, _ = json.Marshal(data)
		if string(got) != `{"lists":[{"id":"1"}]}` {
			t.Fatal(string(got))
		}
	})
}

func TestBigIntArray(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if _, ok := d.(postgres.Dialect); !ok {
			t.Skip("native bigint[]")
		}
		exec(t, db, "CREATE TABLE lists(id INTEGER PRIMARY KEY, items bigint[] NOT NULL)")
		defer exec(t, db, "DROP TABLE lists")
		exec(t, db, "INSERT INTO lists VALUES (1, ARRAY[1,9007199254740993]::bigint[]),(2, ARRAY[2]::bigint[])")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		e := setup(t, db, d, &engine.Config{Policy: policy, Discovery: &engine.Discovery{}})
		vars := map[string]any{"v": []any{json.Number("9007199254740993")}}
		doc := `query($v:[BigInt!]!){lists(where:{items:{overlaps:$v}}){id items}}`
		data := success(t, e.Execute(ctx, doc, "", vars))
		got, _ := json.Marshal(data)
		if string(got) != `{"lists":[{"id":"1","items":["1","9007199254740993"]}]}` {
			t.Fatal(string(got))
		}
		success(t, e.Execute(ctx, `mutation{lists(id:2,update:{items:[1,"9223372036854775807"]}){items}}`, "", nil))
		var same bool
		if err := db.QueryRow("SELECT items=ARRAY[1,9223372036854775807] FROM lists WHERE id=2").Scan(&same); err != nil || !same {
			t.Fatal(err, same)
		}
		for _, bad := range []any{"9223372036854775808", 1.5, float64(1 << 53), true} {
			vars["v"] = []any{bad}
			if len(e.Execute(ctx, doc, "", vars).Errors) == 0 {
				t.Fatal(bad)
			}
		}
	})
}

func TestArrayRelations(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := context.WithValue(t.Context(), identity{}, "A")
		key, kind, storage := "7", "VARCHAR(100)", "SELECT count(*) FROM bundles WHERE tag_ids='[7,7]' AND tenant_id='A'"
		a := engine.Array{Type: gql.Int, Table: "tags"}
		if _, ok := d.(postgres.Dialect); ok {
			key, kind = "9007199254740993", "BIGINT[]"
			storage = "SELECT count(*) FROM bundles WHERE tag_ids=ARRAY[9007199254740993,9007199254740993] AND tenant_id='A'"
			a.Type = nil
		}
		exec(t, db, "CREATE TABLE tags(id BIGINT PRIMARY KEY,tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE tags") })
		exec(t, db, "CREATE TABLE bundles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),tag_ids "+kind+" NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE bundles") })
		exec(t, db, "INSERT INTO tags VALUES("+key+",'A'),(8,'B')")
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "bundles", Arrays: map[string]engine.Array{"tag_ids": a}}}}}
		e := setup(t, db, d, &cfg)
		for _, id := range []string{"1", "2", "3"} {
			values := key + "," + key
			if id == "3" {
				values = ""
			}
			success(t, e.Execute(ctx, "mutation{bundles(insert:{id:"+id+",tags:["+values+"]}){id tags{id}}}", "", nil))
		}
		var n int
		if err := db.QueryRow(storage).Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		counter := &counting{Runner: db}
		result := success(t, e.ExecuteOn(ctx, counter, `{tags{bundles(orderBy:{id:desc},limit:1){id} totals:bundles{countRows}} bundles(id:1){tags{id}}}`, "", nil))
		got, _ := json.Marshal(result)
		if string(got) != `{"bundles":[{"tags":[{"id":"`+key+`"}]}],"tags":[{"bundles":[{"id":"2"}],"totals":[{"countRows":"2"}]}]}` || counter.queries.Load() != 1 {
			t.Fatalf("%s / %d", got, counter.queries.Load())
		}
		for _, doc := range []string{`mutation{bundles(id:1,update:{tags:[8]}){id}}`, `mutation{tags(insert:{id:9,bundles:[{id:5}]}){id}}`, `{bundles{tagIds}}`} {
			if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
				t.Fatal(doc)
			}
		}
		if err := db.QueryRow(storage).Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		// An assignment can outlive the target's membership in the tenant.
		// Neither traversal nor EXISTS nor COUNT may reveal the stale link.
		exec(t, db, "UPDATE tags SET tenant_id='B' WHERE id="+key)
		// The fixture contains exactly two copies of key in each non-empty array.
		if err := db.QueryRow(storage + " AND EXISTS (SELECT 1 FROM tags WHERE id=" + key + " AND tags.tenant_id=bundles.tenant_id)").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		const stale = `{
		  bundles(id:1){tags{id} totals:tags{countRows}}
		  tags(id:%s){bundles{id} totals:bundles{countRows}}
		  forward:bundles(where:{tags:{id:{eq:%s}}}){id}
		  reverse:tags(where:{bundles:{id:{eq:1}}}){id}
		}`
		for tenant, want := range map[string]string{
			"A": `{"bundles":[{"tags":[],"totals":[{"countRows":"0"}]}],"forward":[],"reverse":[],"tags":[]}`,
			"B": `{"bundles":[],"forward":[],"reverse":[],"tags":[{"bundles":[],"totals":[{"countRows":"0"}]}]}`,
		} {
			ctx := context.WithValue(ctx, identity{}, tenant)
			counter := &counting{Runner: db}
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, fmt.Sprintf(stale, key, key), "", nil)))
			if string(got) != want || counter.queries.Load() != 1 {
				t.Fatalf("stale link for %s: %s / %d", tenant, got, counter.queries.Load())
			}
		}
	})
}

func TestTextArrays(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE lists(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),title TEXT,items TEXT,tags VARCHAR(255))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE lists") })
		exec(t, db, `INSERT INTO lists VALUES(1,'A','alpha','[1,2]','["first"]'),(2,'B','beta','[1,2]','["first"]')`)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "lists", Arrays: map[string]engine.Array{"items": {Type: gql.Int}, "tags": {Type: gql.String}}}}}}
		api, err := engine.New(ctx, db, d, cfg)
		if _, native := d.(postgres.Dialect); native {
			if err == nil {
				t.Fatal("untyped text accepted as a native array")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		const read = `{lists(where:{title:{like:"a%"},tags:{containsAll:["first"]},items:{overlaps:[1]}}){title tags items}}`
		got, _ := json.Marshal(success(t, api.Execute(ctx, read, "", nil)))
		if string(got) != `{"lists":[{"items":[1,2],"tags":["first"],"title":"alpha"}]}` {
			t.Fatal(string(got))
		}
		for _, bad := range []string{
			`{lists(where:{title:{overlaps:["first"]}}){id}}`,
			`{lists(where:{items:{like:"%"}}){id}}`,
			`{lists(where:{tags:{eq:"first"}}){id}}`,
			`{lists(orderBy:{tags:asc}){id}}`,
			`{lists(distinct:[items]){countRows}}`,
		} {
			counter := &counting{Runner: db}
			if result := api.ExecuteOn(ctx, counter, bad, "", nil); len(result.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal("invalid array operation", bad, result.Errors)
			}
		}
		got, _ = json.Marshal(success(t, api.Execute(ctx, `mutation($items:[Int!]!,$tags:[String!]!){lists(id:1,update:{items:$items,tags:$tags}){tags items}}`, "", map[string]any{"items": []any{3, 2, 3}, "tags": []any{}})))
		if string(got) != `{"lists":[{"items":[3,2,3],"tags":[]}]}` {
			t.Fatal(string(got))
		}
		var raw string
		if err = db.QueryRow("SELECT items FROM lists WHERE id=1").Scan(&raw); err != nil || raw != "[3,2,3]" {
			t.Fatal(raw, err)
		}
		got, _ = json.Marshal(success(t, api.Execute(ctx, `{lists(where:{items:{overlaps:[2]}}){items}}`, "", nil)))
		if string(got) != `{"lists":[{"items":[3,2,3]}]}` {
			t.Fatal(string(got))
		}
		exec(t, db, "UPDATE lists SET items='bad' WHERE id=1")
		if len(api.Execute(ctx, `{lists{items}}`, "", nil).Errors) == 0 {
			t.Fatal("invalid text decoded as array")
		}
	})
}

func TestStringArrayRelation(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := context.WithValue(t.Context(), identity{}, "A")
		key := engine.Array{Type: gql.String, Table: "labels"}
		kind, read := "VARCHAR(255)", "SELECT label_keys FROM packages WHERE id=1"
		if _, native := d.(postgres.Dialect); native {
			key.Type = nil
			kind, read = "TEXT[]", "SELECT to_json(label_keys) FROM packages WHERE id=1"
		}
		exec(t, db, "CREATE TABLE labels(slug VARCHAR(32) PRIMARY KEY,tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE labels") })
		exec(t, db, "CREATE TABLE packages(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),label_keys "+kind+" NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE packages") })
		exec(t, db, "INSERT INTO labels VALUES('blue','A'),('green','B')")
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "packages", Arrays: map[string]engine.Array{"label_keys": key}}}}}
		api := setup(t, db, d, &cfg)
		got, _ := json.Marshal(success(t, api.Execute(ctx, `mutation{packages(insert:{id:1,labels:["blue","blue"]}){id labels{slug}}}`, "", nil)))
		if string(got) != `{"packages":[{"id":"1","labels":[{"slug":"blue"}]}]}` {
			t.Fatal(string(got))
		}
		if r := api.Execute(ctx, `mutation{packages(id:1,update:{labels:["green"]}){id}}`, "", nil); len(r.Errors) == 0 {
			t.Fatal(r)
		}
		var raw string
		if err := db.QueryRow(read).Scan(&raw); err != nil || raw != `["blue","blue"]` {
			t.Fatal(raw, err)
		}
	})
}

func TestUniqueArrayRelation(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := context.WithValue(t.Context(), identity{}, "A")
		kind, read := "VARCHAR(255)", "SELECT label_keys FROM packages WHERE id=1"
		if _, native := d.(postgres.Dialect); native {
			kind, read = "TEXT[]", "SELECT to_json(label_keys) FROM packages WHERE id=1"
		}
		exec(t, db, "CREATE TABLE labels(id INTEGER PRIMARY KEY, slug VARCHAR(32) UNIQUE NOT NULL, nickname VARCHAR(32) UNIQUE, code VARCHAR(32) NOT NULL,tenant_id VARCHAR(8) NOT NULL, UNIQUE(code,tenant_id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE labels") })
		exec(t, db, "CREATE TABLE packages(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),label_keys "+kind+" NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE packages") })
		exec(t, db, "INSERT INTO labels VALUES(9,'blue',NULL,'x','A'),(2,'red',NULL,'y','A'),(1,'green',NULL,'x','B')")
		keys := map[string]engine.Array{}
		cfg := engine.Config{Policy: policy, Resources: []engine.Resource{
			{Table: "packages", Fields: []string{"id", "label_keys"}, Writable: []string{"label_keys"}, Tenant: "tenant_id", Arrays: keys},
			{Table: "labels", Fields: []string{"id", "slug", "nickname", "code"}, Tenant: "tenant_id"},
		}}
		for _, col := range []string{"id", "missing", "nickname", "code", "tenant_id"} {
			keys["label_keys"] = engine.Array{Type: gql.String, Table: "labels", Column: col}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(col)
			}
		}
		keys["label_keys"] = engine.Array{Type: gql.String, Table: "labels", Column: "slug"}
		fields := cfg.Resources[1].Fields
		cfg.Resources[1].Fields = []string{"id"}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("hidden key accepted")
		}
		cfg.Resources[1].Fields = fields
		live := setup(t, db, d, &cfg)
		api := restoredEngine(t, db, d, cfg, live)
		check := func(doc, want string) {
			got, _ := json.Marshal(success(t, api.Execute(ctx, doc, "", nil)))
			if string(got) != want {
				t.Fatal(string(got))
			}
		}
		check(`{__type(name:"PackagesPatch"){inputFields{name description}}}`, `{"__type":{"inputFields":[{"description":"用可见记录的 Labels.slug 列表整体替换关联。","name":"labels"}]}}`)
		check(`mutation{packages(insert:{id:1,labels:["red","blue","red"]}){id labels(orderBy:{slug:asc}){id slug}}}`, `{"packages":[{"id":"1","labels":[{"id":"9","slug":"blue"},{"id":"2","slug":"red"}]}]}`)
		check(`{labels(orderBy:{slug:asc}){slug packages{id}}}`, `{"labels":[{"packages":[{"id":"1"}],"slug":"blue"},{"packages":[{"id":"1"}],"slug":"red"}]}`)
		for _, slug := range []string{"green", "missing"} {
			r := api.Execute(ctx, fmt.Sprintf(`mutation{packages(id:1,update:{labels:["red",%q]}){id}}`, slug), "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "relation target unavailable" {
				t.Fatal(r.Errors)
			}
		}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName == "labels" {
				key := []string{"slug"}
				if !slices.Equal(a.Filters, key) || !slices.Equal(a.Reads, key) || !slices.Equal(a.Fields(), key) {
					t.Errorf("unexpected target grant: %+v", a)
				}
				return engine.Grant{}, fmt.Errorf("slug denied")
			}
			return policy(ctx, a)
		}
		if r := setup(t, db, d, &cfg).Execute(ctx, `mutation{packages(id:1,update:{labels:["red"]}){id}}`, "", nil); len(r.Errors) == 0 {
			t.Fatal(r)
		}
		var raw string
		if err := db.QueryRow(read).Scan(&raw); err != nil || raw != `["red","blue","red"]` {
			t.Fatal(raw, err)
		}
	})
}
