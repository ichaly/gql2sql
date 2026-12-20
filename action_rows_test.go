package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func TestActionRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE ar_groups(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),label VARCHAR(40))")
		defer exec(t, db, "DROP TABLE ar_groups")
		exec(t, db, "CREATE TABLE ar_items(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),title VARCHAR(40),group_id INTEGER,FOREIGN KEY(group_id) REFERENCES ar_groups(id))")
		defer exec(t, db, "DROP TABLE ar_items")
		exec(t, db, "INSERT INTO ar_groups VALUES(1,'A','group A')")
		exec(t, db, "INSERT INTO ar_items VALUES(1,'A','one',1),(2,'A','two',1),(3,'B','three',1)")
		exec(t, db, "CREATE VIEW ar_duplicates AS SELECT id,tenant_id,title FROM ar_items UNION ALL SELECT id,tenant_id,title FROM ar_items WHERE id=1")
		defer exec(t, db, "DROP VIEW ar_duplicates")
		var ids []any
		action := engine.Action{Resource: "Item", Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) ([]any, error) {
			if g.Tenant != "A" || len(args) != 0 {
				return nil, errors.New("invalid action input")
			}
			_, err := r.ExecContext(ctx, "UPDATE ar_items SET title='changed' WHERE tenant_id='A' AND id=2")
			return ids, err
		}}
		view := action
		view.Resource = "Duplicate"
		var deny string
		cfg := engine.Config{DefaultLimit: 1, MaxLimit: 1, Resources: []engine.Resource{
			{Table: "ar_groups", Name: "Group", Tenant: "tenant_id", Fields: []string{"id", "label"}},
			{Table: "ar_items", Name: "Item", Tenant: "tenant_id", Fields: []string{"id", "title", "group_id"}, Joins: map[string]engine.Join{"team": {Table: "ar_groups", Column: "group_id"}}},
			{Table: "ar_duplicates", Name: "Duplicate", Tenant: "tenant_id", Fields: []string{"id", "title"}, View: &engine.View{Key: "id"}},
		}, Actions: map[string]engine.Action{"revise": action, "duplicateRows": view},
			Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				g := engine.Grant{Tenant: "A"}
				if a.Custom && (len(a.Inputs) > 0 || deny == "action") || deny == "field" && slices.Contains(a.Reads, "title") || deny == "relation" && a.Resource == "Group" {
					return g, errors.New("denied")
				}
				if deny == "scope" && a.Custom {
					g.Match = map[string]any{"id": 1}
				}
				return g, nil
			}}
		api := setup(t, db, d, &cfg)
		schema, err := api.Introspect(ctx)
		if err != nil || !strings.Contains(string(schema), `"revise"`) {
			t.Fatal(err)
		}
		const doc = `mutation {result:revise {...Fields team {label}}} fragment Fields on ArItems {text:title}`
		ids = []any{2, "1"}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		data := success(t, api.ExecuteOn(ctx, c, doc, "", nil))
		if fmt.Sprint(data["result"]) != "[map[team:map[label:group A] text:changed] map[team:map[label:group A] text:one]]" || c.queries.Load() != 1 || c.execs.Load() != 1 {
			t.Fatal(data, c)
		}
		for _, q := range []string{`mutation{revise(returnRows:false){id}}`, `mutation{revise{title}}`} {
			got := success(t, api.ExecuteOn(ctx, c, q, "", nil))
			if len(got["revise"].([]any)) != 0 || c.queries.Load() != 1 {
				t.Fatal(got, c)
			}
			ids = nil
		}
		// The compiler's regular page cap is one. Exercise a whole batch with
		// no selected key, and verify order against the independent fixture.
		values := make([]string, 200)
		for i := range values {
			values[i] = fmt.Sprintf("(%d,'A','row %d',1)", i+4, i)
			ids = append(ids, 203-i)
		}
		if _, err := tx.Exec("INSERT INTO ar_items VALUES " + strings.Join(values, ",")); err != nil {
			t.Fatal(err)
		}
		batch := success(t, api.ExecuteOn(ctx, c, `mutation{revise{title}}`, "", nil))["revise"].([]any)
		if len(batch) != len(ids) || c.queries.Load() != 2 || c.execs.Load() != 4 {
			t.Fatal(len(batch), c)
		}
		for i, row := range batch {
			if row.(map[string]any)["title"] != fmt.Sprintf("row %d", 199-i) {
				t.Fatal(i, row)
			}
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		reject := func(q string, keys ...any) {
			t.Helper()
			ids = keys
			if res := api.Execute(ctx, q, "", nil); len(res.Errors) == 0 {
				t.Fatal("unexpected success", q, res.Data)
			}
			var s string
			if err := db.QueryRow("SELECT title FROM ar_items WHERE id=2").Scan(&s); err != nil || s != "two" {
				t.Fatal(s, err)
			}
		}
		for _, reason := range []string{"action", "field", "scope", "relation"} {
			deny = reason
			reject(doc, 2)
		}
		deny = ""
		reject(doc, 1, "1")
		reject(doc, 3)
		reject(doc, 4)
		reject(doc, nil)
		reject(doc, make([]any, 201)...)
		reject(`mutation{duplicateRows{title}}`, 1, 4)
		reject(`mutation{revise}`, 2)
		ids = []any{"2", "1"}
		data = success(t, api.Execute(ctx, `mutation{revise{key:id title}}`, "", nil))
		if fmt.Sprint(data["revise"]) != "[map[key:2 title:changed] map[key:1 title:one]]" {
			t.Fatal(data)
		}
		for _, edit := range []func(*engine.Action){func(a *engine.Action) { a.Type = gql.Boolean }, func(a *engine.Action) { a.Args = gql.FieldConfigArgument{"returnRows": {Type: gql.Boolean}} }} {
			bad := action
			edit(&bad)
			cfg.Actions["revise"] = bad
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal("invalid row action")
			}
		}
		cfg.Actions = nil
		cfg.Queries = map[string]engine.Action{"revise": action}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("query accepted write handler")
		}
	})
}

func TestActionSelector(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),label VARCHAR(20))")
		defer exec(t, db, "DROP TABLE teams")
		exec(t, db, "INSERT INTO teams VALUES(1,'A','z'),(2,'B','b'),(3,'A','a')")
		exec(t, db, "CREATE TABLE targets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),title VARCHAR(30),team_id INTEGER REFERENCES teams(id))")
		defer exec(t, db, "DROP TABLE targets")
		exec(t, db, "INSERT INTO targets VALUES(1,'A','first',1),(2,'B','other',NULL),(3,'A','last',3),(204,'A',NULL,2)")
		exec(t, db, "CREATE VIEW duplicate_targets AS SELECT * FROM targets UNION ALL SELECT * FROM targets")
		defer exec(t, db, "DROP VIEW duplicate_targets")
		var mode string
		var calls int
		var got []any
		remove := engine.Action{Resource: "Target", ByQuery: true, Type: gql.NewNonNull(gql.Boolean), Args: gql.FieldConfigArgument{"ids": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(gql.ID)))}},
			Run: func(_ context.Context, _ engine.Runner, _ engine.Grant, args map[string]any) (any, error) {
				calls++
				got = args["ids"].([]any)
				return len(args) == 1 && !(mode == "failLast" && len(got) == 1), nil
			}}
		patch := gql.NewInputObject(gql.InputObjectConfig{Name: "ReviewPatch", Fields: gql.InputObjectConfigFieldMap{"label": {Type: gql.String}}})
		change := gql.NewInputObject(gql.InputObjectConfig{Name: "ReviewChange", Fields: gql.InputObjectConfigFieldMap{"id": {Type: gql.NewNonNull(gql.ID)}, "patch": {Type: gql.NewNonNull(patch)}}})
		review := engine.Action{Resource: "Target", ByQuery: true, Args: gql.FieldConfigArgument{"changes": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(change)))}},
			Rows: func(_ context.Context, _ engine.Runner, _ engine.Grant, args map[string]any) ([]any, error) {
				calls++
				changes := args["changes"].([]any)
				var ids []any
				for _, raw := range changes {
					item := raw.(map[string]any)
					data := item["patch"].(map[string]any)
					if len(args) != 1 || data["label"] != "accepted" {
						return nil, errors.New("unexpected action input")
					}
					delete(data, "label")
					ids = append(ids, item["id"].(string))
				}
				if mode == "duplicateLast" && len(ids) == 1 {
					ids[0] = "1"
				}
				return ids, nil
			}}
		duplicate := remove
		duplicate.Resource = "Duplicates"
		cfg := engine.Config{MaxLimit: 1, DefaultLimit: 1, Resources: []engine.Resource{
			{Table: "teams", Name: "Team", Fields: []string{"id", "label"}, Tenant: "tenant_id"},
			{Table: "targets", Name: "Target", Fields: []string{"id", "title", "team_id"}, Search: engine.Search{CrossField: true, Columns: []string{"id", "title"}}, Tenant: "tenant_id", Joins: map[string]engine.Join{"team": {Table: "teams", Column: "team_id"}}},
			{Table: "duplicate_targets", Name: "Duplicates", Fields: []string{"id", "title"}, Tenant: "tenant_id", View: &engine.View{Key: "id"}},
		}, Actions: map[string]engine.Action{"review": review, "archive": remove, "duplicate": duplicate}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			g := engine.Grant{Tenant: "A"}
			if a.Custom {
				key := "ids"
				if a.Action == "review" {
					key = "changes"
				}
				if !slices.Equal(a.Inputs, []string{key}) || mode == "deny" {
					return g, errors.New("denied")
				}
				if mode == "scope" {
					g.Match = map[string]any{"id": 3}
				}
			} else if mode == "hiddenTitle" && slices.Contains(a.Fields(), "title") {
				return g, engine.ErrFieldDenied
			} else if mode == "relation" && slices.Contains(a.Filters, "label") {
				return g, errors.New("denied")
			} else if mode == "filter" && slices.Contains(a.Filters, "title") || mode == "key" && slices.Contains(a.Reads, "id") {
				return g, errors.New("denied")
			}
			return g, nil
		}}
		api := setup(t, db, d, &cfg)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		result := success(t, api.ExecuteOn(ctx, c, `mutation{review(where:{id:{lt:10}},patch:{label:"accepted"},orderBy:{id:desc},expectedCount:2){title}}`, "", nil))
		if fmt.Sprint(result["review"]) != "[map[title:last] map[title:first]]" || calls != 1 || c.queries.Load() != 2 {
			t.Fatal(result, calls, c.queries.Load())
		}
		run := func(doc string, want string, queries int32) {
			t.Helper()
			before, n := calls, c.queries.Load()
			res := api.ExecuteOn(ctx, c, doc, "", nil)
			if (len(res.Errors) > 0) != (want == "error") || c.queries.Load()-n != queries {
				t.Fatal(doc, res.Errors, c.queries.Load()-n)
			}
			if want == "error" || want == "" {
				if before != calls {
					t.Fatal(doc, got)
				}
			} else if calls != before+1 || fmt.Sprint(got) != want || res.Data.(map[string]any)["archive"] != true {
				t.Fatal(doc, got, res)
			}
		}
		const search = `mutation{archive(search:"first")}`
		run(search, "[1]", 1)
		mode = "hiddenTitle"
		run(search, "", 1)
		run(`mutation{archive(search:"first",expectedCount:1)}`, "error", 1)
		run(`mutation{archive(search:"204")}`, "[204]", 1)
		mode = ""
		const all = `mutation{archive(where:{title:{iContains:"s"}})}`
		run(all, "[1 3]", 1)
		const byTeam = `mutation{archive(where:{id:{gt:0}},orderBy:{team:{label:ascNullsLast}})}`
		run(byTeam, "[3 1 204]", 1)
		run(`mutation{archive(where:{id:{gt:0}},orderBy:{team:{label:descNullsFirst}},offset:1,limit:1)}`, "[1]", 1)
		mode = "relation"
		run(byTeam, "error", 0)
		mode = ""
		const sorted = `mutation{archive(where:{id:{gt:0}},orderBy:[{title:descNullsFirst}],limit:2,expectedCount:2)}`
		run(sorted, "[204 3]", 1)
		run(`mutation{archive(where:{id:{gt:0}},orderBy:{title:ascNullsLast},offset:1,limit:2)}`, "[3 204]", 1)
		run(`mutation{archive(where:{id:{gt:0}},orderBy:{id:desc},limit:1)}`, "[204]", 1)
		mode = "filter"
		run(sorted, "error", 0)
		mode = ""
		for _, args := range []string{"limit:0", "limit:-1", "offset:1", "limit:1,offset:-1", "orderBy:{id:asc,title:desc}", "orderBy:{}"} {
			run("mutation{archive(where:{id:{gt:0}},"+args+")}", "error", 0)
		}
		run(`mutation{archive(ids:[1],limit:1)}`, "error", 0)
		run(`mutation{archive(ids:[3,1])}`, "[3 1]", 0)
		run(`mutation{archive(where:{id:{eq:2}})}`, "", 1)
		run(`mutation{archive(where:{id:{in:[1,2,3]}},expectedCount:1)}`, "error", 1)
		run(`mutation{duplicate(where:{id:{eq:1}})}`, "error", 1)
		for _, doc := range []string{`mutation{archive}`, `mutation{archive(ids:[])}`, `mutation{archive(where:{})}`, `mutation{archive(ids:[1],where:{id:{eq:1}})}`, `mutation{archive(ids:[1],expectedCount:1)}`, `mutation{archive(where:{id:{eq:1}},expectedCount:0)}`, `mutation($n:Int){archive(where:{id:{eq:1}},expectedCount:$n)}`} {
			run(doc, "error", 0)
		}
		mode = "scope"
		run(all, "[3]", 1)
		for _, mode = range []string{"filter", "key", "deny"} {
			run(all, "error", 0)
		}
		mode = ""
		values := make([]string, 199)
		for i := range values {
			values[i] = fmt.Sprintf("(%d,'A','test',NULL)", i+4)
		}
		if _, err = tx.Exec("INSERT INTO targets VALUES " + strings.Join(values, ",")); err != nil {
			t.Fatal(err)
		}
		// A query matches 201 rows. Resolve all keys before batching, keep
		// descending result order, and skip both readbacks on write-only calls.
		run(`mutation{archive(where:{id:{gt:0}},expectedCount:201)}`, "error", 1)
		run(`mutation{archive(search:"s",expectedCount:200)}`, "error", 1)
		for _, mode = range []string{"failLast", "duplicateLast"} {
			doc := `mutation{archive(search:"s",limit:201)}`
			if mode == "duplicateLast" {
				doc = `mutation{review(search:"s",patch:{label:"accepted"},returnRows:false,expectedCount:201){id}}`
			}
			before, n := calls, c.queries.Load()
			if res := api.ExecuteOn(ctx, c, doc, "", nil); len(res.Errors) == 0 || calls-before != 2 || c.queries.Load()-n != 1 {
				t.Fatal(doc, res.Errors, calls-before, c.queries.Load()-n)
			}
		}
		mode = ""
		for _, discard := range []bool{false, true} {
			before, n := calls, c.queries.Load()
			doc := fmt.Sprintf(`mutation{review(search:"s",orderBy:{id:desc},expectedCount:201,patch:{label:"accepted"},returnRows:%t){id}}`, !discard)
			rows := success(t, api.ExecuteOn(ctx, c, doc, "", nil))["review"].([]any)
			if calls != before+2 {
				t.Fatal(calls - before)
			}
			if discard {
				if len(rows) != 0 || c.queries.Load()-n != 1 {
					t.Fatal(rows, c.queries.Load()-n)
				}
				continue
			}
			if len(rows) != 201 || c.queries.Load()-n != 3 {
				t.Fatal(len(rows), c.queries.Load()-n)
			}
			for i, row := range rows {
				want := 202 - i
				if want == 2 {
					want = 1
				}
				if row.(map[string]any)["id"] != fmt.Sprint(want) {
					t.Fatal(i, row)
				}
			}
		}
		run(all, "error", 1)
		run(`mutation{archive(where:{title:{eq:"test"}},orderBy:{title:asc},limit:2,offset:7)}`, "[11 12]", 1)
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		remove.Args = gql.FieldConfigArgument{"ids": {Type: gql.NewList(gql.ID)}}
		cfg.Actions["archive"] = remove
		if _, err = engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("nullable targets accepted")
		}
	})
}

func TestActionTargetFields(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE labels(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), title VARCHAR(20), editable INTEGER DEFAULT 1)")
		defer exec(t, db, "DROP TABLE labels")
		exec(t, db, "INSERT INTO labels(id,tenant_id,title) VALUES(1,'A','one'),(2,'B','other'),(3,'A',NULL)")
		item := gql.NewInputObject(gql.InputObjectConfig{Name: "LabelSnapshot", Fields: gql.InputObjectConfigFieldMap{
			"id": {Type: gql.NewNonNull(gql.ID)}, "before": {Type: gql.String},
		}})
		var got map[string]any
		var denied, denyWrite, restrictWrite bool
		a := engine.Action{Resource: "Label", ByQuery: true, TargetFields: map[string]string{"before": "title"}, Type: gql.NewNonNull(gql.Boolean), Args: gql.FieldConfigArgument{
			"items": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(item)))},
			"apply": {Type: gql.Boolean},
		}, Run: func(_ context.Context, _ engine.Runner, _ engine.Grant, args map[string]any) (any, error) {
			if got != nil {
				t.Fatal("split target set")
			}
			got = args
			return args["apply"], nil
		}}
		cfg := engine.Config{Actions: map[string]engine.Action{"mark": a}, Resources: []engine.Resource{{Name: "Label", Table: "labels", Fields: []string{"id", "title"}, Writable: []string{"title"}, Tenant: "tenant_id"}}, Policy: func(_ context.Context, access engine.Access) (engine.Grant, error) {
			if access.Custom && !slices.Equal(access.Inputs, []string{"apply", "items"}) {
				t.Fatal(access.Inputs)
			}
			if denied && slices.Contains(access.Reads, "title") || denyWrite && access.Action == "update" {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			if restrictWrite && access.Action == "update" {
				return engine.Grant{Tenant: "A", Match: map[string]any{"editable": 1}}, nil
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		api := setup(t, db, d, &cfg)
		const doc = `mutation{mark(where:{id:{gt:0}},expectedCount:2,orderBy:{id:desc},apply:true)}`
		c := &counting{Runner: db}
		denied = true
		if r := api.ExecuteOn(ctx, c, doc, "", nil); len(r.Errors) != 1 || r.Data != nil || got != nil || c.queries.Load() != 0 {
			t.Fatal(r, got, c.queries.Load())
		}
		denied = false
		success(t, api.ExecuteOn(ctx, c, doc, "", nil))
		if c.queries.Load() != 1 || fmt.Sprint(got) != "map[apply:true items:[map[before:<nil> id:3] map[before:one id:1]]]" {
			t.Fatal(got, c.queries.Load())
		}
		got = nil
		for _, args := range []string{`items:[{id:1}],limit:1`, `items:[{id:1}],where:{id:{eq:1}}`, `where:{id:{eq:2}},expectedCount:1`} {
			if r := api.ExecuteOn(ctx, c, "mutation{mark(apply:true,"+args+")}", "", nil); len(r.Errors) != 1 || got != nil {
				t.Fatal(args, r, got)
			}
		}
		const edit = `mutation{mark(where:{id:{gt:0}},expectedCount:2,patch:{title:"done"},apply:true)}`
		if r := api.Execute(ctx, edit, "", nil); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "patch") || got != nil {
			t.Fatal(r, got)
		}
		a.UpdateTargets = true
		cfg.Actions["mark"] = a
		api = setup(t, db, d, &cfg)
		for _, invalid := range []string{
			strings.Replace(edit, "expectedCount:2,", "", 1),
			strings.Replace(edit, "expectedCount:2", "expectedCount:3", 1),
			strings.Replace(edit, "where:{id:{gt:0}},expectedCount:2", "items:[{id:1}]", 1),
			strings.Replace(edit, `{title:"done"}`, "{}", 1),
		} {
			if r := api.Execute(ctx, invalid, "", nil); len(r.Errors) != 1 || got != nil {
				t.Fatal(invalid, r, got)
			}
		}
		denyWrite = true
		if r := api.Execute(ctx, edit, "", nil); len(r.Errors) != 1 || got != nil {
			t.Fatal(r, got)
		}
		denyWrite = false
		check := func(condition string, want int) {
			t.Helper()
			var n int
			if err := db.QueryRow("SELECT count(*) FROM labels WHERE " + condition).Scan(&n); err != nil || n != want {
				t.Fatal(n, err)
			}
		}
		if r := api.Execute(ctx, strings.Replace(edit, "apply:true", "apply:false", 1), "", nil); len(r.Errors) != 1 || got == nil {
			t.Fatal(r, got)
		}
		check("(id=1 AND title='one') OR (id=3 AND title IS NULL)", 2)
		got = nil
		success(t, api.Execute(ctx, edit, "", nil))
		if fmt.Sprint(got) != "map[apply:true items:[map[before:one id:1] map[before:<nil> id:3]]]" {
			t.Fatal(got)
		}
		check("tenant_id='A' AND title='done'", 2)
		check("tenant_id='B' AND title='other'", 1)
		// The last row is readable and actionable, but outside the update
		// scope. A failed second chunk must roll back the first 200 writes.
		values := []string{"(202,'A','locked')"}
		for id := 4; id < 202; id++ {
			values = append(values, fmt.Sprintf("(%d,'A','done')", id))
		}
		exec(t, db, "INSERT INTO labels(id,tenant_id,title) VALUES "+strings.Join(values, ","))
		exec(t, db, "UPDATE labels SET editable=0 WHERE id=202")
		got, restrictWrite = nil, true
		const many = `mutation{mark(where:{id:{gt:0}},expectedCount:201,patch:{title:"new"},apply:true)}`
		if r := api.Execute(ctx, many, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" || got != nil {
			t.Fatal(r, got)
		}
		check("tenant_id='A' AND title='done'", 200)
		check("id=202 AND title='locked'", 1)
		restrictWrite = false
		c = &counting{Runner: db}
		success(t, api.ExecuteOn(ctx, c, many, "", nil))
		items := got["items"].([]any)
		if len(items) != 201 || items[200].(map[string]any)["before"] != "locked" || c.queries.Load() != 3 || c.execs.Load() != 2 {
			t.Fatal(len(items), c.queries.Load(), c.execs.Load())
		}
		check("tenant_id='A' AND title='new'", 201)
		check("tenant_id='B' AND title='other'", 1)
		for _, mapping := range []map[string]string{{}, {"before": "tenant_id"}, {"before": "id"}, {"wrong": "title"}} {
			a.TargetFields = mapping
			cfg.Actions["mark"] = a
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(mapping)
			}
		}
	})
}

func TestActionReadKeys(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE ak_items(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),title VARCHAR(40))")
		defer exec(t, db, "DROP TABLE ak_items")
		exec(t, db, "INSERT INTO ak_items VALUES(1,'A','one'),(2,'A','two'),(3,'B','three')")
		keys := make([]any, 201)
		values := make([]string, len(keys))
		for i := range keys {
			keys[i] = fmt.Sprint(300 - i)
			values[i] = fmt.Sprintf("(%d,'A','batch')", 300-i)
		}
		exec(t, db, "INSERT INTO ak_items VALUES "+strings.Join(values, ","))
		var deny string
		calls := 0
		cfg := engine.Config{Resources: []engine.Resource{{Name: "Item", Table: "ak_items", Tenant: "tenant_id", Fields: []string{"id", "title"}}}, Actions: map[string]engine.Action{
			"inspectItems": {Resource: "Item", ReadKeys: []string{"title"}, Type: gql.String, Run: func(_ context.Context, _ engine.Runner, _ engine.Grant, args map[string]any) (any, error) {
				calls++
				return fmt.Sprint(args["keys"]), nil
			}},
		}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			g := engine.Grant{Tenant: "A"}
			if deny == "field" && slices.Contains(a.Reads, "title") {
				return g, errors.New("denied")
			}
			if deny == "union" && a.Action == "list" {
				g.MatchAny = []map[string]any{{"id": 1}, {"id": 3}}
			}
			if deny == a.Action {
				g.Match = map[string]any{"id": 1}
			}
			return g, nil
		}}
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			args, out := s.ActionSignature("ak_items", "inspectItems")
			if len(args) != 1 || args["keys"] == nil || args["keys"].Type.String() != "[ID!]!" || out != gql.String {
				return errors.New("missing keys signature")
			}
			return nil
		}}
		optional := cfg.Actions["inspectItems"]
		optional.AllowEmptyKeys = true
		cfg.Actions["optionalItems"] = optional
		api := setup(t, db, d, &cfg)
		ctx := t.Context()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		const doc = "mutation($keys:[ID!]!){inspectItems(keys:$keys)}"
		run := func(ids ...any) *gql.Result { return api.ExecuteOn(ctx, c, doc, "", map[string]any{"keys": ids}) }
		if got := success(t, run("2", "1")); got["inspectItems"] != "[2 1]" || calls != 1 || c.queries.Load() != 1 {
			t.Fatal(got, calls, c)
		}
		for _, ids := range [][]any{{}, {"1", "1"}, {"1", "3"}, {"1", "4"}, {"01"}} {
			if r := run(ids...); len(r.Errors) == 0 || calls != 1 {
				t.Fatal(ids, r, calls)
			}
		}
		for _, deny = range []string{"get", "list", "inspectItems", "field", "union"} {
			if r := run("1", "2"); len(r.Errors) == 0 || calls != 1 {
				t.Fatal(deny, r, calls)
			}
		}
		deny = ""
		before := c.queries.Load()
		if got := success(t, run(keys[:200]...)); got["inspectItems"] != fmt.Sprint(keys[:200]) || calls != 2 || c.queries.Load() != before+1 {
			t.Fatal(got, calls, c)
		}
		if got := run(keys...); len(got.Errors) != 1 || calls != 2 || c.queries.Load() != before+1 {
			t.Fatal(got, calls, c)
		}
		const empty = "mutation{optionalItems(keys:[])}"
		before = c.queries.Load()
		deny = "field"
		if result := api.ExecuteOn(ctx, c, empty, "", nil); len(result.Errors) != 1 || calls != 2 || c.queries.Load() != before {
			t.Fatal(result, calls)
		}
		deny = ""
		if got := success(t, api.ExecuteOn(ctx, c, empty, "", nil)); got["optionalItems"] != "[]" || calls != 3 || c.queries.Load() != before {
			t.Fatal(got, calls)
		}
		if got := api.ExecuteOn(ctx, c, "mutation{optionalItems(keys:[1,3])}", "", nil); len(got.Errors) != 1 || calls != 3 || c.queries.Load() != before+1 {
			t.Fatal(got, calls)
		}

	})
}
