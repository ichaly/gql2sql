package gql2sql_test

import (
	"context"
	"database/sql"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/textfilter"
	gql "github.com/gql-go/graphql"
)

func TestStructuredTextInput(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE rules(id INTEGER PRIMARY KEY, expression TEXT NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE rules") })
		calls := 0
		input := engine.TextInput{Type: textfilter.Input(), Description: "文本条件。", Resolve: func(_ context.Context, _ engine.Runner, raw string) (string, error) {
			calls++
			_, err := textfilter.Compile(raw)
			return raw, err
		}}
		api := setup(t, db, d, &engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "rules", TextInputs: map[string]engine.TextInput{"expression": input}}}}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const insert = `mutation{rules(insert:{id:1,expression:{contains:"news"}}){id}}`
		if r := api.Execute(t.Context(), insert, "", nil); len(r.Errors) == 0 || calls != 0 {
			t.Fatal(r.Errors, calls)
		}
		success(t, api.Execute(ctx, insert, "", nil))
		for _, q := range []string{
			`mutation{rules(id:1,update:{expression:"plain"}){id}}`,
			`mutation{rules(id:1,update:{expression:{invalid:"x"}}){id}}`,
			`mutation{rules(changes:[{id:1,patch:{expression:{and:[]}}}]){id}}`,
		} {
			if len(api.Execute(ctx, q, "", nil).Errors) == 0 {
				t.Fatal(q)
			}
		}
		if calls != 2 {
			t.Fatal(calls)
		}
		const update = `mutation($old:String!){rules(where:{expression:{eq:$old}},update:{expression:{not:{endsWith:"draft"}}}){id}}`
		for _, old := range []string{"stale", `{"contains":"news"}`} {
			success(t, api.Execute(ctx, update, "", map[string]any{"old": old}))
		}
		var got string
		if err := db.QueryRow("SELECT expression FROM rules WHERE id=1").Scan(&got); err != nil || got != `{"not":{"endsWith":"draft"}}` || calls != 3 {
			t.Fatal(err, got, calls)
		}
	})
}

func TestEnumTextInput(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE labels(id INTEGER PRIMARY KEY, shade VARCHAR(20) NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE labels") })
		fields := map[string]engine.TextInput{}
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "labels", TextInputs: fields}}}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		enum := func(value any) *gql.Enum {
			return gql.NewEnum(gql.EnumConfig{Name: "Shade", Values: gql.EnumValueConfigMap{"light": {Value: value}, "dark": {Value: "D"}}})
		}
		for _, invalid := range []gql.Input{enum(1), gql.Int, (*gql.Enum)(nil)} {
			fields["shade"] = engine.TextInput{Type: invalid, Description: "色调"}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal("invalid type accepted")
			}
		}
		fields["shade"] = engine.TextInput{Type: enum("L"), Description: "色调"}
		api := setup(t, db, d, &cfg)
		success(t, api.Execute(ctx, `mutation{labels(insert:{id:1,shade:light}){id}}`, "", nil))
		const change = `mutation($v:Shade!){labels(changes:[{id:1,expected:{shade:{eq:"L"}},patch:{shade:$v}}]){id shade}}`
		for _, v := range []string{"D", "unknown"} {
			if len(api.Execute(ctx, change, "", map[string]any{"v": v}).Errors) == 0 {
				t.Fatal("accepted", v)
			}
		}
		success(t, api.Execute(ctx, change, "", map[string]any{"v": "dark"}))
		var got string
		if err := db.QueryRow("SELECT shade FROM labels WHERE id=1").Scan(&got); err != nil || got != "D" {
			t.Fatal(err, got)
		}
	})
}
