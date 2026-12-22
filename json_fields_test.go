package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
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
		for _, invalid := range []string{"has", "has_any", "remove_keys", "bad.key", "id", "weightGrams", "is_null"} {
			keys[invalid] = engine.JSONKey{Type: gql.Int}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatalf("accepted invalid JSON member %s", invalid)
			}
			delete(keys, invalid)
		}
		resource := &cfg.Discovery.Overrides[0]
		resource.Search.CrossField = true
		for _, invalid := range []string{"attrs.other", "attrs.weightGrams", "attrs.label.extra", "id.label"} {
			resource.Search.Columns = []string{invalid}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal("accepted undeclared search path", invalid)
			}
		}
		resource.Search.Columns = []string{"attrs.weight_grams", "attrs.label"}
		type checkMember struct{}
		var records *engine.Table
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			records = s.Table("records")
			return s.OnWrite("records", "A supplied weight must be positive.", engine.WriteHooks{ValidateInput: func(ctx context.Context, in engine.WriteInput) error {
				if ctx.Value(checkMember{}) == nil {
					return nil
				}
				if v, ok := in.Value("attrs.weight_grams"); ok && (v == nil || v.(int) <= 0) {
					return errors.New("invalid weight")
				}
				return nil
			}})
		}}
		type restricted struct{}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(restricted{}) != nil {
				if !a.CoversFields(a.Inputs, map[string]bool{"label": true}) {
					return engine.Grant{}, errors.New("restricted member")
				}
				for field := range a.PublicFields(a.Filters) {
					if field == "weightGrams" {
						return engine.Grant{}, engine.ErrFieldDenied
					}
				}
				for field := range a.PublicFields(a.Reads) {
					if field == "attrs" {
						return engine.Grant{}, errors.New("whole JSON")
					}
				}
			}
			return policy(ctx, a)
		}
		e := setup(t, db, d, &cfg)
		clear(keys)
		limited := context.WithValue(ctx, restricted{}, true)
		for _, tc := range []struct {
			ctx  context.Context
			want []string
		}{{ctx, []string{"label", "weightGrams"}}, {limited, []string{"label"}}} {
			r := &counting{Runner: db}
			access, err := records.ItemAccess(tc.ctx, r, 1, engine.ItemSelection{Update: true})
			if err != nil || access == nil || !slices.Equal(access.Update, tc.want) || r.queries.Load() != 1 {
				t.Fatal("unexpected writable JSON members", access, err, r.queries.Load())
			}
		}
		counter := &counting{Runner: db}
		denied := e.ExecuteOn(limited, counter, `mutation{other:records(id:1,update:{mergeAttrs:{label:"x",weightGrams:33}}){id}}`, "", nil)
		if len(denied.Errors) != 1 || denied.Errors[0].Message != "access denied" || counter.queries.Load() != 0 || counter.execs.Load() != 0 {
			t.Fatal(denied, counter.queries.Load(), counter.execs.Load())
		}
		if res := e.ExecuteOn(limited, counter, `{records{attrs label}}`, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "access denied" || counter.queries.Load() != 0 {
			t.Fatal(res.Errors, counter.queries.Load())
		}
		checked := context.WithValue(ctx, checkMember{}, true)
		for _, patch := range []string{"weightGrams:null", "weightGrams:0", "removeKeys:[weightGrams]"} {
			res := e.ExecuteOn(checked, counter, "mutation{records(id:1,update:{mergeAttrs:{"+patch+"}}){id}}", "", nil)
			if len(res.Errors) != 1 || res.Errors[0].Message != "invalid weight" || counter.queries.Load()+counter.execs.Load() != 0 {
				t.Fatal(patch, res.Errors, counter.queries.Load(), counter.execs.Load())
			}
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, patch := range []string{`weightGrams:10`, `label:"杯"`} {
			wg.Go(func() {
				<-start
				res := e.Execute(checked, `mutation{records(id:1,update:{mergeAttrs:{`+patch+`}}){id}}`, "", nil)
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
		for _, tc := range []struct {
			ctx  context.Context
			term string
			want int
		}{{ctx, "10", 1}, {limited, "10", 0}, {limited, "杯", 1}, {ctx, "true", 0}} {
			result := success(t, e.Execute(tc.ctx, `query($q:String!){records(search:$q){id}}`, "", map[string]any{"q": tc.term}))
			if len(result["records"].([]any)) != tc.want {
				t.Fatal(tc.term, result)
			}
		}
		data := success(t, e.Execute(limited, `mutation{records(changes:[{id:1,patch:{mergeAttrs:{label:null}}}]){label weightGrams}}`, "", nil))
		if got, _ := json.Marshal(data); string(got) != `{"records":[{"label":null,"weightGrams":10}]}` {
			t.Fatal(string(got))
		}
		for args, want := range map[string]string{
			`insert:[{id:71,attrs:{label:"a"}},{id:72,attrs:{}}]`: `["insert",1,"attrs"]`,
			`changes:[{id:1,patch:{mergeAttrs:{removeKeys:[]}}}]`: `["changes",0,"patch","mergeAttrs"]`,
		} {
			res := e.Execute(ctx, "mutation{records("+args+"){id}}", "", nil)
			if len(res.Errors) != 1 {
				t.Fatal(res)
			}
			if got, _ := json.Marshal(res.Errors[0].Extensions["inputPath"]); string(got) != want {
				t.Fatal(args, res.Errors, string(got))
			}
		}
		for _, bad := range []string{"removeKeys:[]", "removeKeys:null", "removeKeys:[missing]", "removeKeys:[label],label:null"} {
			if r := e.Execute(ctx, "mutation{records(id:1,update:{mergeAttrs:{"+bad+"}}){id}}", "", nil); len(r.Errors) == 0 {
				t.Fatal(bad, r)
			}
		}
		if r := e.ExecuteOn(limited, counter, `mutation{records(id:1,update:{mergeAttrs:{removeKeys:[weightGrams]}}){id}}`, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || counter.queries.Load() != 0 || counter.execs.Load() != 0 {
			t.Fatal(r)
		}
		const remove = `mutation($keys:[RecordsAttrsKey!]!){records(id:1,update:{mergeAttrs:{removeKeys:$keys,weightGrams:11}}){label weightGrams}}`
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		success(t, e.ExecuteOn(ctx, c, remove, "", map[string]any{"keys": []any{"label", "label"}}))
		var writes int32
		if _, ok := d.(mysql.Dialect); ok {
			writes = 1
		}
		if c.queries.Load() != 1 || c.execs.Load() != writes {
			t.Fatalf("JSON merge and remove: %d queries %d execs", c.queries.Load(), c.execs.Load())
		}
		check := func(want string) {
			t.Helper()
			if err := tx.QueryRow("SELECT attrs FROM records WHERE id=1").Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var values map[string]any
			if err := json.Unmarshal(raw, &values); err != nil {
				t.Fatal(err)
			}
			if got, _ := json.Marshal(values); string(got) != want {
				t.Fatalf("%s vs %s", got, want)
			}
		}
		check(`{"other":true,"weight_grams":11}`)
		success(t, e.ExecuteOn(ctx, c, `mutation{records(changes:[{id:1,patch:{mergeAttrs:{removeKeys:[weightGrams,label]}}}]){id}}`, "", nil))
		check(`{"other":true}`)

	})
}

func TestJSONFloat(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE ratings(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), doc JSON)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE ratings") })
		exec(t, db, `INSERT INTO ratings VALUES (1,'A','{"score":10,"active":true}'),(2,'A','{"score":2.5,"active":false}'),(3,'A','{"score":"8.5","active":"true"}'),(4,'A','{}'),(5,'A','{"score":null,"active":1}'),(6,'B','{"score":99,"active":true}')`)
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "ratings", JSONKeys: map[string]map[string]engine.JSONKey{"doc": {"score": {Type: gql.Float, Aggregate: true}, "active": {Type: gql.Boolean}}}}}}}
		e := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		check := func(doc, want string) {
			t.Helper()
			got, _ := json.Marshal(success(t, e.Execute(ctx, doc, "", nil)))
			if string(got) != want {
				t.Fatalf("%s got %s", doc, got)
			}
		}
		check(`{ratings{active}}`, `{"ratings":[{"active":true},{"active":false},{"active":null},{"active":null},{"active":null}]}`)
		check(`{ratings(where:{doc:{active:{eq:false}}}){id}}`, `{"ratings":[{"id":"2"}]}`)
		check(`mutation{ratings(id:4,update:{mergeDoc:{active:true}}){active}}`, `{"ratings":[{"active":true}]}`)
		check(`{ratings(where:{doc:{hasAny:[active],active:{eq:true}}},orderBy:{id:asc}){id}}`, `{"ratings":[{"id":"1"},{"id":"4"}]}`)
		check(`{ratings(where:{doc:{score:{in:[2.5,10]}}},orderBy:{score:asc}){id score}}`, `{"ratings":[{"id":"2","score":2.5},{"id":"1","score":10}]}`)
		check(`{ratings(where:{doc:{score:{isNull:true}}}){id}}`, `{"ratings":[{"id":"3"},{"id":"4"},{"id":"5"}]}`)
		check(`{ratings{countScore sumScore}}`, `{"ratings":[{"countScore":"2","sumScore":"12.5"}]}`)
		check(`mutation{ratings(id:4,update:{mergeDoc:{score:1.75}}){score}}`, `{"ratings":[{"score":1.75}]}`)
		const doc = `query($after:ID){ratings(orderBy:{score:descNullsLast},limit:1,after:$after){id cursor}}`
		var vars map[string]any
		for _, id := range []string{"1", "2", "4", "3", "5"} {
			rows := success(t, e.Execute(ctx, doc, "", vars))["ratings"].([]any)
			if len(rows) != 1 || rows[0].(map[string]any)["id"] != id {
				t.Fatal("cursor missed rating", id)
			}
			vars = map[string]any{"after": rows[0].(map[string]any)["cursor"]}
		}
		exec(t, db, "INSERT INTO ratings VALUES (7,'A',NULL)")
		check(`mutation{ratings(id:7,update:{mergeDoc:{removeKeys:[score]}}){score}}`, `{"ratings":[{"score":null}]}`)
		check(`{ratings(where:{doc:{isNull:true}}){id}}`, `{"ratings":[{"id":"7"}]}`)
		check(`mutation{ratings(id:4,update:{mergeDoc:{removeKeys:[active],score:2.75}}){score active}}`, `{"ratings":[{"active":null,"score":2.75}]}`)
		check(`mutation{ratings(id:4,update:{mergeDoc:{removeKeys:[score]}}){score}}`, `{"ratings":[{"score":null}]}`)
		var doc4 string
		if err := db.QueryRow("SELECT doc FROM ratings WHERE id=4").Scan(&doc4); err != nil || doc4 != "{}" {
			t.Fatal(doc4, err)
		}
	})
}

func TestNestedJSONMember(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE signals(id INTEGER PRIMARY KEY,tenant_id VARCHAR(4), payload JSON, expected SMALLINT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE signals") })
		exec(t, db, `INSERT INTO signals VALUES
 (1,'A','{"event":{"data":{"value":4,"label":"a"}}}',4),
 (2,'A','{"event":{"data":{"value":null}}}',NULL),
 (3,'A','{"event":{"data":{"value":"7"}}}',NULL),
 (4,'A','{"event":{"data":{"value":0}}}',0),
 (5,'A','{"data":{"value":17}}',NULL),
 (6,'B','{"event":{"data":{"value":23}}}',23)`)
		const path = "payload.event.data.value"
		type denied struct{}
		keys := map[string]engine.JSONKey{"event.data.value": {Type: gql.Float, Aggregate: true}, "event.data.label": {Type: gql.String}}
		cfg := engine.Config{Resources: []engine.Resource{{Table: "signals", Tenant: "tenant_id", Fields: []string{"id", "payload"}, JSONKeys: map[string]map[string]engine.JSONKey{"payload": keys}}},
			Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if ctx.Value(denied{}) != nil && slices.Contains(a.Fields(), path) {
					if a.PublicField(path) != "eventDataValue" || !slices.Contains(a.Fields(), "payload") {
						t.Error(a.Fields())
					}
					return engine.Grant{}, errors.New("hidden path")
				}
				return policy(ctx, a)
			}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		for _, bad := range []string{".name", "event.", "event..value", "event.data-value", "eventDataValue"} {
			keys[bad] = engine.JSONKey{Type: gql.Int}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(bad)
			}
			delete(keys, bad)
		}
		e := setup(t, db, d, &cfg)
		clear(keys)
		const q = `{signals{
 n:aggregate(expr:{count:{column:eventDataValue}})
 total:aggregate(expr:{sum:{cast:{as:decimal,expr:{column:eventDataValue}}}})
 filled:aggregate(expr:{sum:{coalesce:[{column:eventDataValue},{value:2}]}})
}}`
		const filter = `{signals(where:{payload:{has:[eventDataValue]}},orderBy:{eventDataValue:ascNullsLast}){id eventDataValue eventDataLabel}}`
		checkSpecClient(t, e, map[string][]string{"members": {"", "", q, "{}"}, "filter": {"", "", filter, "{}"}}, "members", "filter")
		counter := &counting{Runner: db}
		got := success(t, e.ExecuteOn(ctx, counter, q, "", nil))["signals"].([]any)
		checkWindowSQL(t, db, got, "n total filled", "SELECT COUNT(expected),SUM(expected),SUM(COALESCE(expected,2)) FROM signals WHERE tenant_id='A'")
		rows, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, filter, "", nil))["signals"])
		if string(rows) != `[{"eventDataLabel":null,"eventDataValue":0,"id":"4"},{"eventDataLabel":"a","eventDataValue":4,"id":"1"},{"eventDataLabel":null,"eventDataValue":null,"id":"2"},{"eventDataLabel":null,"eventDataValue":null,"id":"3"}]` {
			t.Fatal(string(rows))
		}
		for _, doc := range []string{q, filter, "{signals{payload}}", "{signals{eventDataValue}}", "{signals{aggregate(expr:{sum:{column:expected}})}}"} {
			if len(e.ExecuteOn(context.WithValue(ctx, denied{}, true), counter, doc, "", nil).Errors) == 0 {
				t.Fatal(doc)
			}
		}
		if counter.queries.Load() != 2 {
			t.Fatal(counter.queries.Load())
		}
	})
}
