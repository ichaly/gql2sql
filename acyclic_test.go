package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestAcyclic(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE units(code VARCHAR(12) PRIMARY KEY,org VARCHAR(12) NOT NULL,trunk_ref VARCHAR(12),label VARCHAR(20),FOREIGN KEY(trunk_ref) REFERENCES units(code))")
		defer exec(t, db, "DROP TABLE units")
		exec(t, db, "INSERT INTO units VALUES('a','A',NULL,'root'),('b','A','a',NULL),('c','A','b',NULL),('d','B',NULL,NULL),('e','A','d',NULL)")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		resource := engine.Resource{Table: "units", Tenant: "org", Relations: map[string]string{"trunk": "trunk_ref"}}
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{resource}}}
		for _, cols := range [][]string{{"label"}, {"trunkRef"}, {"trunk_ref", "trunk_ref"}} {
			cfg.Discovery.Overrides[0].Acyclic = cols
			if _, err := engine.New(ctx, db, d, cfg); err == nil || !strings.Contains(err.Error(), "invalid acyclic relation") {
				t.Fatal(cols, err)
			}
		}
		var called int
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			return s.OnWrite("units", "校验记录。", engine.WriteHooks{ValidateRows: func(_ context.Context, _ engine.Runner, ids []any) error { called += len(ids); return nil }})
		}}
		cfg.Discovery.Overrides[0].Acyclic = []string{"trunk_ref"}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		info := success(t, api.Execute(ctx, `{__schema{mutationType{fields{name description}}}}`, "", nil))
		if text := fmt.Sprint(info); !strings.Contains(text, "trunkRef") || !strings.Contains(text, "校验记录") || strings.Contains(text, "trunk_ref") {
			t.Fatal(info)
		}
		for _, doc := range []string{
			`units(id:"a",update:{trunkRef:"a"}){code}`,
			`units(id:"a",update:{trunkRef:"c"},returnRows:false){code}`,
			`units(upsert:{code:"a",trunkRef:"b"}){code}`,
			`units(id:"b",update:{label:"changed"},related:{trunk:{update:{trunkRef:"c"}}}){code}`,
			`units(changes:[{id:"a",patch:{trunkRef:"b"}},{id:"c",patch:{label:"changed"}}]){code}`,
			`x:units(insert:{code:"f",trunkRef:"c"}){code} y:units(id:"a",update:{trunkRef:"f"}){code}`,
			`units(id:"a",update:{trunkRef:"e"}){code}`,
		} {
			res := api.Execute(ctx, "mutation{"+doc+"}", "", nil)
			if len(res.Errors) != 1 || res.Errors[0].Message != "invalid ancestor path" || res.Data != nil || called != 0 {
				t.Fatal(doc, res.Errors, res.Data, called)
			}
		}
		res := api.Execute(ctx, `mutation{units(id:"a",update:{trunkRef:"d"}){code}}`, "", nil)
		if len(res.Errors) != 1 || res.Errors[0].Message != "relation target unavailable" || res.Data != nil {
			t.Fatal(res.Errors, res.Data)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM units WHERE (code='a' AND (trunk_ref IS NOT NULL OR label<>'root')) OR code='f' OR label='changed'").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		// A temporary cycle is valid if a later root breaks it before commit.
		success(t, api.Execute(ctx, `mutation{x:units(id:"a",update:{trunkRef:"c"}){code} y:units(id:"b",update:{trunkRef:null}){code}}`, "", nil))
		if err := db.QueryRow("SELECT COUNT(*) FROM units WHERE (code='a' AND trunk_ref='c') OR (code='b' AND trunk_ref IS NULL)").Scan(&n); err != nil || n != 2 || called != 2 {
			t.Fatal(n, err, called)
		}
	})
}

func TestAcyclicBatch(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE sections(num INTEGER PRIMARY KEY,superior INTEGER,FOREIGN KEY(superior) REFERENCES sections(num))")
		defer exec(t, db, "DROP TABLE sections")
		values := []string{"(1,NULL)"}
		for i := 2; i <= 202; i++ {
			values = append(values, fmt.Sprintf("(%d,%d)", i, i-1))
		}
		exec(t, db, "INSERT INTO sections VALUES"+strings.Join(values, ","))
		ctx := context.WithValue(t.Context(), identity{}, "A")
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "sections", Acyclic: []string{"superior"}}}}}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		for _, doc := range []string{`id:1,update:{superior:202}`, `where:{num:{lte:201}},expectedCount:201,update:{superior:201},returnRows:false`} {
			res := api.Execute(ctx, "mutation{sections("+doc+"){num}}", "", nil)
			if len(res.Errors) != 1 || res.Errors[0].Message != "invalid ancestor path" || res.Data != nil {
				t.Fatal(doc, res.Errors, res.Data)
			}
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM sections WHERE (num=1 AND superior IS NULL) OR num=superior+1").Scan(&n); err != nil || n != 202 {
			t.Fatal(n, err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, size := range []int{1, 200, 201} {
			r := &counting{Runner: tx}
			doc := fmt.Sprintf("mutation{sections(where:{num:{gt:1,lte:%d}},expectedCount:%d,update:{superior:1},returnRows:false){num}}", size+1, size)
			success(t, api.ExecuteOn(ctx, r, doc, "", nil))
			batches := int32((size + 199) / 200)
			if r.queries.Load() != 2+batches || r.execs.Load() != batches {
				t.Fatal(size, r.queries.Load(), r.execs.Load())
			}
		}
	})
}

func TestAcyclicIndependent(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(num INTEGER PRIMARY KEY,manager INTEGER DEFAULT 77,mentor INTEGER,title VARCHAR(12))")
		defer exec(t, db, "DROP TABLE teams")
		exec(t, db, "INSERT INTO teams VALUES(1,NULL,2,NULL),(2,1,NULL,NULL)")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		res := engine.Resource{Name: "Team", Table: "teams", Fields: []string{"num", "manager", "mentor", "title"}, Writable: []string{"manager", "mentor", "title"}, Joins: map[string]engine.Join{
			"supervisor": {Table: "teams", Column: "manager"}, "tutor": {Table: "teams", Column: "mentor"},
		}}
		for _, cols := range [][]string{nil, {"manager", "mentor"}} {
			res.Acyclic = cols
			api := setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{res}})
			defer api.Retire()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for _, tc := range []struct {
				doc   string
				reads int32
			}{
				{`id:1,update:{title:"changed"}`, 0},
				{`changes:[{id:1,patch:{title:"new"}}]`, 1},
				{`id:1,update:{mentor:2}`, 1},
			} {
				r := &counting{Runner: tx}
				success(t, api.ExecuteOn(ctx, r, "mutation{teams("+tc.doc+",returnRows:false){num}}", "", nil))
				want := tc.reads
				if len(cols) > 0 && strings.Contains(tc.doc, "mentor") {
					want += 2
				}
				if r.execs.Load() != 1 || r.queries.Load() != want {
					t.Fatal(cols, tc.doc, r.queries.Load(), r.execs.Load())
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			for _, doc := range []string{"id:1,update:{manager:2}", "id:2,update:{mentor:1}", "insert:{num:77},returnRows:false"} {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				result := api.ExecuteOn(ctx, tx, "mutation{teams("+doc+"){num}}", "", nil)
				if err := tx.Rollback(); err != nil {
					t.Fatal(err)
				}
				if len(cols) == 0 {
					success(t, result)
				} else if len(result.Errors) != 1 || result.Errors[0].Message != "invalid ancestor path" || result.Data != nil {
					t.Fatal(doc, result.Errors, result.Data)
				}
			}
		}
	})
}

func TestAcyclicConcurrent(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(num INTEGER PRIMARY KEY,manager INTEGER,FOREIGN KEY(manager) REFERENCES teams(num))")
		defer exec(t, db, "DROP TABLE teams")
		exec(t, db, "INSERT INTO teams VALUES(1,NULL),(2,NULL),(3,1),(4,2)")
		api := setup(t, db, d, &engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "teams", Acyclic: []string{"manager"}}}}})
		defer api.Retire()
		ctx := context.WithValue(t.Context(), identity{}, "A")
		start := make(chan struct{})
		result := make(chan bool, 2)
		// Disjoint immediate targets. Only locking the whole ancestor chain
		// detects the other writer's change.
		for _, doc := range []string{"id:1,update:{manager:4}", "id:2,update:{manager:3}"} {
			go func() {
				<-start
				res := api.Execute(ctx, "mutation{teams("+doc+",returnRows:false){num}}", "", nil)
				result <- len(res.Errors) == 0
			}()
		}
		close(start)
		if a, b := <-result, <-result; a == b {
			t.Fatal("expected one commit", a, b)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM teams WHERE (num=1 AND manager=4) OR (num=2 AND manager=3)").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	})
}
