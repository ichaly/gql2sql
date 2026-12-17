package gql2sql_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestQueryExamples(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE ex_people(id INTEGER PRIMARY KEY,manager_id INTEGER,label VARCHAR(20),FOREIGN KEY(manager_id) REFERENCES ex_people(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE ex_people") })
		exec(t, db, "CREATE TABLE ex_transfers(id INTEGER PRIMARY KEY,from_id INTEGER,to_id INTEGER,secret INTEGER,FOREIGN KEY(from_id) REFERENCES ex_people(id),FOREIGN KEY(to_id) REFERENCES ex_people(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE ex_transfers") })
		exec(t, db, "INSERT INTO ex_people VALUES(1,NULL,'manager')")
		exec(t, db, "INSERT INTO ex_transfers VALUES(1,1,1,99)")
		cfg := engine.Config{MaxLimit: 2, NumericScalars: true, StripTablePrefixes: []string{"ex_"}, Discovery: &engine.Discovery{Exclude: []string{"ex_transfers.secret"}, Overrides: []engine.Resource{{Table: "ex_people", Operations: []string{"list"}}}}, Extensions: []engine.Extension{func(s *engine.Schema) error { _, err := s.Display("ex_people", "label"); return err }}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		api := setup(t, db, d, &cfg)
		c := &counting{Runner: db}
		ctx := t.Context()
		intro := success(t, api.ExecuteOn(ctx, c, `{__schema{queryType{fields{name description}}} people:__type(name:"People"){fields{name description}} transfers:__type(name:"Transfers"){fields{name description}}}`, "", nil))
		type row = map[string]any
		for _, key := range []string{"people", "transfers"} {
			for _, f := range intro[key].(row)["fields"].([]any) {
				if strings.Contains(f.(row)["description"].(string), "`{ ") {
					t.Fatal("ambiguous or recursive relationship", f)
				}
			}
		}
		if c.queries.Load() != 0 || c.execs.Load() != 0 {
			t.Fatal("introspection ran SQL")
		}
		want := map[string][]string{"people": {"{ people(limit: 2) { id label managerId } }"}, "transfers": {"{ transfers(limit: 2) { id fromId toId } }", "{ transfers { countId } }"}}
		for _, v := range intro["__schema"].(row)["queryType"].(row)["fields"].([]any) {
			f := v.(row)
			name := f["name"].(string)
			docs, ok := want[name]
			if !ok {
				continue
			}
			parts := strings.Split(f["description"].(string), "`")
			if len(parts) != 2*len(docs)+1 {
				t.Fatal(parts)
			}
			for i, doc := range docs {
				if parts[2*i+1] != doc {
					t.Fatal(doc, parts)
				}
				data := success(t, api.ExecuteOn(ctx, c, doc, "", nil))
				if len(data[name].([]any)) != 1 {
					t.Fatal(data)
				}
			}
			delete(want, name)
		}
		if len(want) != 0 || c.queries.Load() != 3 || c.execs.Load() != 0 {
			t.Fatal(want, c.queries.Load())
		}
	})
}
