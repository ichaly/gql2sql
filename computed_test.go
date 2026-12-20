package gql2sql_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
)

func TestComputedContract(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, `CREATE TABLE authors(id INTEGER PRIMARY KEY,tenant_id TEXT,name TEXT);
 CREATE TABLE books(id INTEGER PRIMARY KEY,tenant_id TEXT,title TEXT,author_id INTEGER REFERENCES authors(id));
 INSERT INTO authors VALUES(1,'A','Ada'),(2,'B','Hidden');
 INSERT INTO books VALUES(1,'A','春',1),(2,'A','夏',2);`)
	type denied struct{}
	revisions := 0
	fields := map[string]engine.Computed{}
	cfg := engine.Config{
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if deny, _ := ctx.Value(denied{}).(string); deny != "" && slices.Contains(a.Fields(), deny) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		},
		Revision: func(_ context.Context, _ engine.Runner, deps ...engine.Dependency) (string, error) {
			if len(deps) != 2 || !slices.Contains(deps, engine.Dependency{Table: "authors", Tenant: "A"}) {
				t.Fatalf("dependencies %v", deps)
			}
			revisions++
			return "", nil
		},
		Discovery:  &engine.Discovery{Overrides: []engine.Resource{{Table: "books", Computed: fields}}},
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"books": {Display: "title", Fields: map[string]cmsmeta.Label{"byline": {Zh: "署名", En: "Byline"}}}}, nil)},
	}
	ctx := context.WithValue(t.Context(), identity{}, "A")
	byline := engine.Computed{Column: "name", Relation: "author", Description: "可见作者的名称。"}
	for name, bad := range map[string]engine.Computed{
		"title": byline, "author": byline, "authorId": byline, "cursor": byline, "countRows": byline,
		"raw":     {Column: "title", Description: "重复列。"},
		"missing": {Column: "name", Relation: "unknown", Description: "未知关系。"},
		"tenant":  {Column: "tenant_id", Relation: "author", Description: "隐藏列。"},
		"badArg":  {Column: "title", Type: gql.String, Description: "参数冲突。", SQL: func(c string, _ func(string) string) string { return c }, Args: map[string]engine.Parameter{"__x": {Type: gql.Int, Description: "参数"}}},
	} {
		fields[name] = bad
		if _, err := engine.New(ctx, db, sqlite.Dialect{}, cfg); err == nil {
			t.Fatalf("accepted %s", name)
		}
		delete(fields, name)
	}
	fields["byline"] = byline
	fields["caption"] = engine.Computed{Column: "title", Type: gql.String, Description: "加前缀。", Args: map[string]engine.Parameter{"prefix": {Type: gql.String, Description: "前缀。"}}, SQL: func(col string, bind func(string) string) string { return bind("prefix") + "||" + col }}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	delete(fields["caption"].Args, "prefix")
	clear(fields)
	check := func(doc string, want string) {
		t.Helper()
		got, _ := json.Marshal(success(t, e.Execute(ctx, doc, "", nil)))
		if string(got) != want {
			t.Fatalf("%s: %s", doc, got)
		}
	}
	for _, key := range []string{"", "author", "author_id", "name", "byline"} {
		data := success(t, e.Execute(context.WithValue(ctx, denied{}, key), `{cms{fields{name writable creatable sortable operators}}}`, "", nil))
		b, _ := json.Marshal(data)
		if strings.Contains(string(b), `"byline"`) != (key == "") || strings.Contains(string(b), `"caption"`) {
			t.Fatal(key, string(b))
		}
	}
	check(`{books{byline}}`, `{"books":[{"byline":"Ada"},{"byline":null}]}`)
	exec(t, db, "UPDATE authors SET name='Grace' WHERE id=1")
	check(`{books{byline}}`, `{"books":[{"byline":"Grace"},{"byline":null}]}`)
	if revisions != 2 {
		t.Fatal("related field reused source revision")
	}
	check(`{books(id:1){caption(prefix:"a'")}}`, `{"books":[{"caption":"a'春"}]}`)
	check(`{books(id:1){caption(prefix:"b")}}`, `{"books":[{"caption":"b春"}]}`)
	check(`mutation{books(id:1,update:{title:"冬"}){caption(prefix:"初") byline}}`, `{"books":[{"byline":"Grace","caption":"初冬"}]}`)
	for _, doc := range []string{`mutation{books(id:1,update:{byline:"x"}){id}}`, `{books(where:{byline:{eq:"Ada"}}){id}}`, `{books(orderBy:{byline:asc}){id}}`} {
		if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal(doc)
		}
	}
}
