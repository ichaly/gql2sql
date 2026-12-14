package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestJSONMerge(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		kind := "JSON"
		switch d.(type) {
		case sqlite.Dialect:
			db = sqliteDB(t)
		case postgres.Dialect:
			kind = "JSONB"
		}
		exec(t, db, "CREATE TABLE records(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), attrs "+kind+")")
		t.Cleanup(func() { exec(t, db, "DROP TABLE records") })
		exec(t, db, `INSERT INTO records VALUES(1,'A','{"other":true}')`)
		keys := map[string]engine.JSONKey{"weight_grams": {Type: gql.Int}, "label": {Type: gql.String}}
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "records", JSONKeys: map[string]map[string]engine.JSONKey{"attrs": keys}}}}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		for _, invalid := range []string{"has", "bad.key", "id", "weightGrams", "is_null"} {
			keys[invalid] = engine.JSONKey{Type: gql.Int}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatalf("accepted invalid JSON member %s", invalid)
			}
			delete(keys, invalid)
		}
		e := setup(t, db, d, &cfg)
		clear(keys)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, patch := range []string{`weightGrams:10`, `label:"杯"`} {
			wg.Go(func() {
				<-start
				res := e.Execute(ctx, `mutation{records(id:1,update:{mergeAttrs:{`+patch+`}}){id}}`, "", nil)
				if len(res.Errors) != 0 {
					t.Error(res.Errors)
				}
			})
		}
		close(start)
		wg.Wait()
		var raw []byte
		if err := db.QueryRow("SELECT attrs FROM records WHERE id=1").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var obj map[string]any
		if json.Unmarshal(raw, &obj) != nil || obj["weight_grams"] != float64(10) || obj["other"] != true || obj["label"] != "杯" {
			t.Fatalf("lost update: %s", raw)
		}
		data := success(t, e.Execute(ctx, `mutation{records(changes:[{id:1,patch:{mergeAttrs:{label:null}}}]){label weightGrams}}`, "", nil))
		if got, _ := json.Marshal(data); string(got) != `{"records":[{"label":null,"weightGrams":10}]}` {
			t.Fatal(string(got))
		}
	})
}
