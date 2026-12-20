package gql2sql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestTrustedGroups(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),code VARCHAR(30))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE teams") })
		exec(t, db, "INSERT INTO teams VALUES(1,'A','alpha'),(2,'A','beta'),(3,'A','gamma'),(4,'B','alpha'),(5,'A',NULL)")
		type groups struct{}
		e := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			values, _ := ctx.Value(groups{}).(engine.OneOf)
			return engine.Grant{Tenant: "A", Match: map[string]any{"code": values}}, nil
		}})
		ctx := context.WithValue(t.Context(), groups{}, engine.OneOf{"gamma", "alpha", "alpha"})
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM teams WHERE tenant_id='A' AND (code='alpha' OR code='gamma')").Scan(&n); err != nil || n != 2 {
			t.Fatalf("SQL: %d %v", n, err)
		}
		const doc = `{rows:teams{id} total:teams{countRows} blocked:teams(id:2){id}}`
		counter := &counting{Runner: db}
		for _, tc := range []struct {
			ctx  context.Context
			want string
		}{
			{ctx, fmt.Sprintf(`{"blocked":[],"rows":[{"id":"1"},{"id":"3"}],"total":[{"countRows":"%d"}]}`, n)},
			{t.Context(), `{"blocked":[],"rows":[],"total":[{"countRows":"0"}]}`},
			{context.WithValue(t.Context(), groups{}, engine.OneOf{"alpha' OR 1=1 --"}), `{"blocked":[],"rows":[],"total":[{"countRows":"0"}]}`},
		} {
			before := counter.queries.Load()
			got, _ := json.Marshal(success(t, e.ExecuteOn(tc.ctx, counter, doc, "", map[string]any{"user_groups": []string{"beta"}})))
			if string(got) != tc.want || counter.queries.Load() != before+1 {
				t.Fatalf("got %s / SQL %d", got, counter.queries.Load()-before)
			}
		}
		const page = `query($after:ID){teams(limit:1,after:$after){id cursor}}`
		first := success(t, e.ExecuteOn(ctx, counter, page, "", nil))["teams"].([]any)[0].(map[string]any)
		next := map[string]any{"after": first["cursor"]}
		reordered := context.WithValue(ctx, groups{}, engine.OneOf{"alpha", "gamma"})
		if row := success(t, e.ExecuteOn(reordered, counter, page, "", next))["teams"].([]any)[0].(map[string]any); row["id"] != "3" {
			t.Fatalf("wrong group page: %v", row)
		}
		if !slices.Equal(ctx.Value(groups{}).(engine.OneOf), engine.OneOf{"gamma", "alpha", "alpha"}) {
			t.Fatal("identity claims mutated")
		}
		before := counter.queries.Load()
		if len(e.ExecuteOn(context.WithValue(ctx, groups{}, engine.OneOf{"beta"}), counter, page, "", next).Errors) == 0 {
			t.Fatal("cursor reused across group grants")
		}
		if len(e.ExecuteOn(ctx, counter, `mutation{teams(insert:{code:"alpha"}){id}}`, "", nil).Errors) == 0 || len(e.ExecuteOn(context.WithValue(ctx, groups{}, make(engine.OneOf, 201)), counter, doc, "", nil).Errors) == 0 || counter.queries.Load() != before {
			t.Fatal("invalid set accepted")
		}
	})
}

func TestReadRanges(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE branches(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE branches") })
		exec(t, db, "CREATE TABLE deals(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),branch_id INTEGER,price SMALLINT,FOREIGN KEY(branch_id) REFERENCES branches(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE deals") })
		exec(t, db, "INSERT INTO branches VALUES(1,'A'),(2,'A')")
		exec(t, db, "INSERT INTO deals VALUES(1,'A',1,11),(2,'A',1,12),(3,'A',2,13),(99,'A',1,14),(100,'B',1,15)")
		type roles struct{}
		type branchScope struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g := engine.Grant{Tenant: "A"}
			if scope, ok := ctx.Value(branchScope{}).(engine.ReadRanges); ok {
				g.Inherit = true
				if a.Resource == "Branches" {
					g.Match = map[string]any{"id": scope}
				}
			} else if a.Resource == "Deals" {
				g.Match = map[string]any{"id": ctx.Value(roles{}).(engine.ReadRanges)}
			}
			return g, nil
		}}
		e := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		finance := engine.ReadRange{Min: math.MinInt64, Max: 2, Columns: []string{"id", "branch_id", "price"}}
		sales := engine.ReadRange{Min: 99, Max: 100, Columns: []string{"id", "branch_id"}}
		grants := func(r ...engine.ReadRange) context.Context {
			return context.WithValue(t.Context(), roles{}, engine.ReadRanges(r))
		}
		ctx := grants(sales, finance, sales)
		var count int
		if err := db.QueryRow("SELECT count(*) FROM deals WHERE tenant_id='A' AND (id<=2 OR (id>=99 AND id<=100))").Scan(&count); err != nil || count != 3 {
			t.Fatalf("SQL %v / %d", err, count)
		}
		check := func(ctx context.Context, doc, want string) {
			t.Helper()
			before := counter.queries.Load()
			result := e.ExecuteOn(ctx, counter, doc, "", nil)
			if want == "" {
				if len(result.Errors) == 0 || counter.queries.Load() != before {
					t.Fatalf("expected rejection before SQL: %s", doc)
				}
				return
			}
			got, _ := json.Marshal(success(t, result))
			if string(got) != want || counter.queries.Load() != before+1 {
				t.Fatalf("%s: %s / %d", doc, got, counter.queries.Load()-before)
			}
		}
		check(ctx, `{branches{deals{id}} deals{countRows}}`, fmt.Sprintf(`{"branches":[{"deals":[{"id":"1"},{"id":"2"},{"id":"99"}]},{"deals":[]}],"deals":[{"countRows":"%d"}]}`, count))
		// Project a branch grant onto its foreign key, including direct totals
		// that never select the parent. The independent SQL uses a join.
		scoped := context.WithValue(t.Context(), branchScope{}, engine.ReadRanges{{Min: 1, Max: 1}})
		var total int
		if err := db.QueryRow("SELECT COUNT(*), SUM(d.price) FROM deals d JOIN branches b ON b.id=d.branch_id AND b.tenant_id=d.tenant_id WHERE b.id=1 AND b.tenant_id='A'").Scan(&count, &total); err != nil || count != 3 || total != 37 {
			t.Fatalf("foreign key scope: %v / %d / %d", err, count, total)
		}
		check(scoped, `{branches{id deals{id}} deals{countRows sumPrice}}`, fmt.Sprintf(`{"branches":[{"deals":[{"id":"1"},{"id":"2"},{"id":"99"}],"id":"1"}],"deals":[{"countRows":"%d","sumPrice":"%d"}]}`, count, total))
		check(grants(finance), `{deals{price}}`, `{"deals":[{"price":11},{"price":12}]}`)
		check(grants(), `{deals{id}}`, `{"deals":[]}`)
		check(grants(engine.ReadRange{Min: 5, Max: 1}), `{deals{id}}`, "")
		check(grants(finance, engine.ReadRange{Min: 1, Max: 1, Columns: []string{"id"}}), `{deals{price}}`, "")
		for _, doc := range []string{`{deals{price}}`, `{deals{sumPrice}}`, `{deals(where:{price:{gt:10}}){id}}`, `{deals(orderBy:{price:asc}){id}}`, `{branches{deals{price}}}`, `mutation{deals(id:1,update:{price:0}){id}}`} {
			check(ctx, doc, "")
		}
		const page = `query($cursor:ID){deals(limit:1,after:$cursor){id cursor}}`
		first := success(t, e.Execute(ctx, page, "", nil))["deals"].([]any)[0].(map[string]any)
		next := map[string]any{"cursor": first["cursor"]}
		split := grants(finance, engine.ReadRange{Min: 99, Max: 99}, engine.ReadRange{Min: 100, Max: 100})
		if row := success(t, e.Execute(split, page, "", next))["deals"].([]any)[0].(map[string]any); row["id"] != "2" {
			t.Fatal(row)
		}
		if len(e.Execute(grants(finance), page, "", next).Errors) == 0 {
			t.Fatal("cursor scope changed")
		}
	})
}

func TestRelatedScopes(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols, values string }{
			{"teams", "id INTEGER PRIMARY KEY,code VARCHAR(16)", "(1,'blue'),(2,'red')"},
			{"zones", "id INTEGER PRIMARY KEY,region VARCHAR(16)", "(1,'north'),(2,'south')"},
			{"tickets", "id INTEGER PRIMARY KEY,owner_id INTEGER,reviewer_id INTEGER,zone_id INTEGER, FOREIGN KEY(owner_id) REFERENCES teams(id), FOREIGN KEY(reviewer_id) REFERENCES teams(id), FOREIGN KEY(zone_id) REFERENCES zones(id)", "(1,1,2,1),(2,2,1,1),(3,1,1,2),(4,2,2,1),(5,NULL,NULL,1),(6,1,NULL,NULL)"},
			{"notes", "id INTEGER PRIMARY KEY,ticket_id INTEGER, FOREIGN KEY(ticket_id) REFERENCES tickets(id)", "(1,1),(2,2),(3,3),(4,4),(5,5),(6,6)"},
			{"replies", "id INTEGER PRIMARY KEY,note_id INTEGER, FOREIGN KEY(note_id) REFERENCES notes(id)", "(1,1),(2,2),(3,3),(4,4),(5,5),(6,6)"},
			{"attachments", "id INTEGER PRIMARY KEY,reply_id INTEGER,FOREIGN KEY(reply_id) REFERENCES replies(id)", "(1,1),(2,2),(3,3),(4,4),(5,5),(6,6)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"("+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
			exec(t, db, "INSERT INTO "+table.name+" VALUES"+table.values)
		}
		type role struct{}
		e := setup(t, db, d, &engine.Config{Refresh: 20 * time.Millisecond, Revision: func(_ context.Context, _ engine.Runner, deps ...engine.Dependency) (string, error) {
			if slices.Contains(deps, engine.Dependency{Table: "attachments"}) {
				for _, table := range []string{"replies", "notes", "tickets", "zones", "teams"} {
					if !slices.Contains(deps, engine.Dependency{Table: table}) {
						t.Errorf("missing inherited dependency %s in %v", table, deps)
					}
				}
			}
			if len(deps) > 1 {
				return "", nil
			}
			return "fixed", nil
		}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			name, _ := ctx.Value(role{}).(string)
			g := engine.Grant{Inherit: true}
			switch a.Resource {
			case "Teams":
				if name == "deny" {
					return g, fmt.Errorf("internal details: %w", engine.ErrResourceNotFound)
				}
				g.Match = map[string]any{"code": engine.OneOf{name}}
			case "Zones":
				g.Match = map[string]any{"region": "north"}
			case "Tickets":
				g.Inherit = name != "all"
			}
			return g, nil
		}})
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), role{}, "blue"))
		defer cancel()
		counter := &counting{Runner: db}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM tickets t JOIN zones z ON z.id=t.zone_id WHERE z.region='north' AND EXISTS(SELECT 1 FROM teams g WHERE (g.id=t.owner_id OR g.id=t.reviewer_id) AND g.code='blue')").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		const doc = `{tickets{id} notes{countRows} replies{countRows}}`
		check := func(ctx context.Context, want string) {
			t.Helper()
			before := counter.queries.Load()
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, doc, "", nil)))
			if string(got) != want || counter.queries.Load() != before+1 {
				t.Fatalf("%s SQL=%d", got, counter.queries.Load()-before)
			}
		}
		check(ctx, `{"notes":[{"countRows":"2"}],"replies":[{"countRows":"2"}],"tickets":[{"id":"1"},{"id":"2"}]}`)
		check(context.WithValue(ctx, role{}, "all"), `{"notes":[{"countRows":"6"}],"replies":[{"countRows":"6"}],"tickets":[{"id":"1"},{"id":"2"},{"id":"3"},{"id":"4"},{"id":"5"},{"id":"6"}]}`)
		before := counter.queries.Load()
		r := e.ExecuteOn(context.WithValue(ctx, role{}, "deny"), counter, "{tickets{id}}", "", nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != engine.ErrResourceNotFound.Error() || counter.queries.Load() != before {
			t.Fatalf("denial %v", r.Errors)
		}
		const page = `query($after:ID){tickets(limit:1,after:$after){id cursor}}`
		row := success(t, e.Execute(ctx, page, "", nil))["tickets"].([]any)[0].(map[string]any)
		if len(e.Execute(context.WithValue(ctx, role{}, "red"), page, "", map[string]any{"after": row["cursor"]}).Errors) == 0 {
			t.Fatal("cursor crossed inherited scope")
		}
		const flat = "{attachments{id}}"
		for _, doc := range []string{flat, "{attachments{countRows}}", "{attachments(id:3){id}}"} {
			before := counter.queries.Load()
			r := e.ExecuteOn(context.WithValue(ctx, role{}, "deny"), counter, doc, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != engine.ErrResourceNotFound.Error() || counter.queries.Load() != before {
				t.Fatal("deep permission check skipped", doc, r.Errors)
			}
		}
		if err := db.QueryRow(`SELECT count(*) FROM attachments a JOIN replies r ON r.id=a.reply_id JOIN notes n ON n.id=r.note_id JOIN tickets t ON t.id=n.ticket_id JOIN zones z ON z.id=t.zone_id WHERE z.region='north' AND EXISTS(SELECT 1 FROM teams g WHERE g.id IN(t.owner_id,t.reviewer_id) AND g.code='blue')`).Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		before = counter.queries.Load()
		data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, `{attachments{countRows} hidden:attachments(id:3){id} visible:attachments(id:2){id}}`, "", nil)))
		if string(data) != fmt.Sprintf(`{"attachments":[{"countRows":"%d"}],"hidden":[],"visible":[{"id":"2"}]}`, n) || counter.queries.Load() != before+1 {
			t.Fatal(string(data))
		}
		if len(success(t, e.Execute(ctx, flat, "", nil))["attachments"].([]any)) != 2 {
			t.Fatal("initial visibility")
		}
		stream, err := e.Subscribe(ctx, "subscription{attachments{id}}", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"attachments":[{"id":"1"},{"id":"2"}]}`)
		exec(t, db, "UPDATE teams SET code='red' WHERE id=1")
		frame(t, stream, `{"attachments":[]}`)
		if len(success(t, e.Execute(ctx, flat, "", nil))["attachments"].([]any)) != 0 {
			t.Fatal("stale root cache")
		}
		cancel()
		frame(t, stream, "")
	})
}

func TestReadAlternatives(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),kind VARCHAR(8),zone INTEGER,active SMALLINT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE teams") })
		exec(t, db, "CREATE TABLE tickets(id INTEGER PRIMARY KEY,team_id INTEGER,FOREIGN KEY(team_id) REFERENCES teams(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE tickets") })
		exec(t, db, "INSERT INTO teams VALUES(1,'A','shared',NULL,1),(2,'A','local',3,1),(3,'A','local',2,1),(4,'B','local',3,1),(5,'A','shared',NULL,0),(6,'A','other',3,1)")
		exec(t, db, "INSERT INTO tickets VALUES(1,1),(2,2),(3,3),(4,4),(5,5),(6,6)")
		type rules struct{}
		scope := func(branches ...map[string]any) context.Context {
			return context.WithValue(t.Context(), rules{}, branches)
		}
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Resource == "Tickets" {
				return engine.Grant{Inherit: true}, nil
			}
			return engine.Grant{Tenant: "A", Match: map[string]any{"active": 1}, MatchAny: ctx.Value(rules{}).([]map[string]any)}, nil
		}})
		shared := map[string]any{"kind": engine.OneOf{"shared", "global", "shared"}, "zone": nil}
		local := map[string]any{"kind": "local", "zone": engine.ReadRanges{{Min: 3, Max: 4}}}
		ctx := scope(shared, local)
		var count int
		if err := db.QueryRow("SELECT count(*) FROM teams WHERE tenant_id='A' AND active=1 AND ((kind IN ('shared','global') AND zone IS NULL) OR (kind='local' AND zone BETWEEN 3 AND 4))").Scan(&count); err != nil || count != 2 {
			t.Fatal(count, err)
		}
		counter := &counting{Runner: db}
		const doc = `{teams(orderBy:{id:asc}){id} tickets{countRows} total:teams{countRows} hidden:teams(id:3){id}}`
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, counter, doc, "", nil)))
		if string(got) != fmt.Sprintf(`{"hidden":[],"teams":[{"id":"1"},{"id":"2"}],"tickets":[{"countRows":"%d"}],"total":[{"countRows":"%d"}]}`, count, count) || counter.queries.Load() != 1 {
			t.Fatal(string(got), counter.queries.Load())
		}
		if !slices.Equal(shared["kind"].(engine.OneOf), engine.OneOf{"shared", "global", "shared"}) {
			t.Fatal("host grant mutated")
		}
		const page = `query($next:ID){teams(limit:1,after:$next){id cursor}}`
		cursor := success(t, api.ExecuteOn(ctx, counter, page, "", nil))["teams"].([]any)[0].(map[string]any)["cursor"]
		before := counter.queries.Load()
		if r := api.ExecuteOn(scope(shared), counter, page, "", map[string]any{"next": cursor}); len(r.Errors) != 1 || r.Errors[0].Message != "invalid or out-of-scope cursor" || counter.queries.Load() != before {
			t.Fatal(r)
		}
		many := make([]map[string]any, 201)
		for i := range many {
			many[i] = shared
		}
		for _, bad := range []context.Context{scope(nil), scope(map[string]any{}), scope(map[string]any{"tenant_id": "B"}), scope(map[string]any{"invalid": 1}), scope(map[string]any{"kind": engine.ReadRanges{}}), scope(many...)} {
			if r := api.ExecuteOn(bad, counter, page, "", nil); len(r.Errors) == 0 || counter.queries.Load() != before {
				t.Fatal(r)
			}
		}
		if r := api.ExecuteOn(ctx, counter, `mutation{teams(id:1,update:{kind:"other"}){id}}`, "", nil); len(r.Errors) == 0 || counter.queries.Load() != before || counter.execs.Load() != 0 {
			t.Fatal(r)
		}
		comparison := func(op string, value any) engine.ReadComparison {
			return engine.ReadComparison{Operator: op, Value: value}
		}
		patterns := scope(map[string]any{"kind": comparison("startsWith", "sh")}, map[string]any{"kind": "local", "zone": comparison("gt", 2)})
		got, _ = json.Marshal(success(t, api.ExecuteOn(patterns, counter, doc, "", nil)))
		if string(got) != `{"hidden":[],"teams":[{"id":"1"},{"id":"2"}],"tickets":[{"countRows":"2"}],"total":[{"countRows":"2"}]}` || counter.queries.Load() != before+1 {
			t.Fatal(string(got), counter.queries.Load()-before)
		}
		cursor = success(t, api.ExecuteOn(patterns, counter, page, "", nil))["teams"].([]any)[0].(map[string]any)["cursor"]
		before = counter.queries.Load()
		changed := scope(map[string]any{"kind": comparison("like", "sh")}, map[string]any{"kind": "local", "zone": comparison("gt", 2)})
		if r := api.ExecuteOn(changed, counter, page, "", map[string]any{"next": cursor}); len(r.Errors) != 1 || r.Errors[0].Message != "invalid or out-of-scope cursor" || counter.queries.Load() != before {
			t.Fatal(r)
		}
		for _, invalid := range []map[string]any{
			{"zone": comparison("gt", math.NaN())}, {"zone": comparison("lt", nil)}, {"zone": comparison("like", "3%")}, {"kind": comparison("gt", 1)}, {"kind": comparison("missing", "x")}, {"zone": comparison("like", 2)},
		} {
			if r := api.ExecuteOn(scope(invalid), counter, page, "", nil); len(r.Errors) != 1 || r.Data != nil || counter.queries.Load() != before {
				t.Fatal(invalid, r.Errors, r.Data)
			}
		}
		if r := api.ExecuteOn(patterns, counter, `mutation{teams(id:1,update:{active:0}){id}}`, "", nil); len(r.Errors) != 1 || r.Data != nil || counter.queries.Load() != before || counter.execs.Load() != 0 {
			t.Fatal(r)
		}
		if rows := success(t, api.ExecuteOn(scope(map[string]any{"kind": comparison("startsWith", "sh%")}), counter, `{teams{id}}`, "", nil))["teams"].([]any); len(rows) != 0 {
			t.Fatal(rows)
		}
		empty := scope([]map[string]any{}...)
		if rows := success(t, api.ExecuteOn(empty, counter, `{teams{id}}`, "", nil))["teams"].([]any); len(rows) != 0 {
			t.Fatal(rows)
		}
	})
}

func TestInheritanceLimits(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for i := range 18 {
			table := fmt.Sprintf("level%d", i)
			cols, values := "id INTEGER PRIMARY KEY", "1"
			if i > 0 {
				parent := fmt.Sprintf("level%d", i-1)
				cols += ",up_id INTEGER, FOREIGN KEY(up_id) REFERENCES " + parent + "(id)"
				values += ",1"
			}
			exec(t, db, "CREATE TABLE "+table+"("+cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table) })
			exec(t, db, "INSERT INTO "+table+" VALUES("+values+")")
		}
		// 13 parallel foreign keys repeat the remaining 15 ancestors in SQL.
		cols := "id INTEGER PRIMARY KEY"
		for i := range 13 {
			cols += fmt.Sprintf(",link%d_id INTEGER", i)
		}
		for i := range 13 {
			cols += fmt.Sprintf(",FOREIGN KEY(link%d_id) REFERENCES level15(id)", i)
		}
		exec(t, db, "CREATE TABLE branches("+cols+")")
		t.Cleanup(func() { exec(t, db, "DROP TABLE branches") })
		api := setup(t, db, d, &engine.Config{Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			g := engine.Grant{Inherit: true}
			if a.PublicName == "level0" {
				g.Match = map[string]any{"id": 2}
			}
			return g, nil
		}})
		c := &counting{Runner: db}
		data, _ := json.Marshal(success(t, api.ExecuteOn(t.Context(), c, "{level16{id}}", "", nil)))
		if string(data) != `{"level16":[]}` || c.queries.Load() != 1 {
			t.Fatal(string(data))
		}
		for _, doc := range []string{"{level17{id}}", "{branches{id}}"} {
			r := api.ExecuteOn(t.Context(), c, doc, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "inherited scope too complex" || c.queries.Load() != 1 {
				t.Fatal("truncated grant", doc, r)
			}
		}
	})
}

func TestIntegerScope(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),branch INTEGER,code VARCHAR(30))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE teams") })
		exec(t, db, "INSERT INTO teams VALUES(1,'A',3,'x'),(2,'A',2,'x'),(3,'A',1,'x'),(4,'B',3,'x'),(5,'A',NULL,'x')")
		type scope struct{}
		e := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			return engine.Grant{Tenant: "A", Match: ctx.Value(scope{}).(map[string]any)}, nil
		}})
		with := func(column string, ids engine.IDSet) context.Context {
			return context.WithValue(t.Context(), scope{}, map[string]any{column: ids})
		}
		ids := engine.IDSet{3, 1, 3}
		ctx := with("branch", ids)
		c := &counting{Runner: db}
		const page = `query($after:ID){teams(limit:1,after:$after){id cursor}}`
		first := success(t, e.ExecuteOn(ctx, c, page, "", nil))["teams"].([]any)[0].(map[string]any)
		next := map[string]any{"after": first["cursor"]}
		second := success(t, e.ExecuteOn(with("branch", engine.IDSet{1, 3}), c, page, "", next))["teams"].([]any)[0].(map[string]any)
		if first["id"] != "1" || second["id"] != "3" || !slices.Equal(ids, engine.IDSet{3, 1, 3}) || c.queries.Load() != 2 {
			t.Fatal(first, second, ids)
		}
		if len(e.ExecuteOn(with("branch", engine.IDSet{1}), c, page, "", next).Errors) == 0 {
			t.Fatal("cursor scope changed")
		}
		for _, bad := range []context.Context{with("code", ids), with("branch", make(engine.IDSet, 201))} {
			if len(e.ExecuteOn(bad, c, `{teams{id}}`, "", nil).Errors) == 0 {
				t.Fatal("invalid scope")
			}
		}
		if c.queries.Load() != 2 {
			t.Fatal(c.queries.Load())
		}
		for _, doc := range []string{`mutation{teams(insert:{code:"new"}){id}}`, `mutation{teams(id:1,update:{branch:1}){id}}`} {
			if len(e.ExecuteOn(ctx, c, doc, "", nil).Errors) == 0 {
				t.Fatal(doc)
			}
		}
		check := func(ctx context.Context, doc string, expected int) {
			t.Helper()
			rows := success(t, e.ExecuteOn(ctx, c, doc, "", nil))["teams"].([]any)
			if len(rows) != expected {
				t.Fatal(doc, rows)
			}
		}
		check(with("branch", nil), `mutation{teams(where:{id:{gt:0}},delete:true){id}}`, 0)
		check(ctx, `mutation{teams(where:{id:{gt:0}},update:{code:"y"}){id}}`, 2)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM teams WHERE code='y' AND tenant_id='A' AND branch IN (1,3)").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		check(ctx, `mutation{teams(where:{id:{gt:0}},delete:true){id}}`, 2)
		if err := db.QueryRow("SELECT count(*) FROM teams WHERE id IN (2,4,5) AND code='x'").Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
	})
}

func TestMatchAnyWrites(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE jobs(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),zone INTEGER,owner_id INTEGER,active SMALLINT,code VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE jobs") })
		exec(t, db, "INSERT INTO jobs VALUES (1,'A',1,5,1,'x'),(2,'A',2,6,1,'x'),(3,'A',1,6,1,'x'),(4,'A',2,5,1,'x'),(5,'B',1,5,1,'x'),(6,'A',2,6,0,'x')")
		type rules struct{}
		with := func(branches ...map[string]any) context.Context {
			return context.WithValue(t.Context(), rules{}, branches)
		}
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			return engine.Grant{Tenant: "A", Match: map[string]any{"active": 1}, MatchAny: ctx.Value(rules{}).([]map[string]any)}, nil
		}})
		ctx := with(map[string]any{"zone": 1, "owner_id": engine.IDSet{5, 7}}, map[string]any{"zone": 2, "owner_id": 6})
		c := &counting{Runner: db}
		const update = `mutation{jobs(where:{id:{gt:0}},update:{code:"y"}){id}}`
		const remove = `mutation{jobs(where:{id:{gt:0}},delete:true){id}}`
		for _, doc := range []string{`mutation{jobs(insert:{code:"z"}){id}}`, `mutation{jobs(id:1,update:{ownerId:6}){id}}`, `mutation{jobs(id:1,update:{zone:2}){id}}`} {
			if r := api.ExecuteOn(with(map[string]any{"zone": 1}, map[string]any{"owner_id": 6}), c, doc, "", nil); len(r.Errors) == 0 || c.queries.Load() != 0 || c.execs.Load() != 0 {
				t.Fatal(doc, r)
			}
		}
		check := func(ctx context.Context, doc string, want int) {
			t.Helper()
			rows := success(t, api.ExecuteOn(ctx, c, doc, "", nil))["jobs"].([]any)
			if len(rows) != want {
				t.Fatal(doc, rows)
			}
		}
		check(ctx, `{jobs{id}}`, 2)
		check(with([]map[string]any{}...), remove, 0)
		check(ctx, update, 2)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM jobs WHERE code=CASE WHEN id IN (1,2) THEN 'y' ELSE 'x' END").Scan(&n); err != nil || n != 6 {
			t.Fatal(n, err)
		}
		check(ctx, remove, 2)
		if err := db.QueryRow("SELECT count(*) FROM jobs WHERE id IN (3,4,5,6) AND code='x'").Scan(&n); err != nil || n != 4 {
			t.Fatal(n, err)
		}
	})
}

func TestInheritedWrites(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols, rows string }{
			{"zones", "id INTEGER PRIMARY KEY,region VARCHAR(8)", "(1,'east'),(2,'west')"},
			{"teams", "id INTEGER PRIMARY KEY,zone_id INTEGER,FOREIGN KEY(zone_id) REFERENCES zones(id)", "(1,1),(2,2)"},
			{"jobs", "id INTEGER PRIMARY KEY,team_id INTEGER,active SMALLINT,code VARCHAR(8),FOREIGN KEY(team_id) REFERENCES teams(id)", "(1,1,1,'x'),(2,2,1,'x'),(3,1,0,'x'),(4,NULL,1,'x')"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"("+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
			exec(t, db, "INSERT INTO "+table.name+" VALUES"+table.rows)
		}
		type readAll struct{}
		var jobs *engine.Table
		api := setup(t, db, d, &engine.Config{Discovery: &engine.Discovery{}, Extensions: []engine.Extension{func(s *engine.Schema) error { jobs = s.Table("jobs"); return nil }}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			switch a.PublicName {
			case "zones":
				return engine.Grant{Match: map[string]any{"region": engine.OneOf{"east"}}}, nil
			case "teams":
				return engine.Grant{Inherit: true}, nil
			default:
				inherit := ctx.Value(readAll{}) == nil || a.Action == "update" || a.Action == "delete"
				return engine.Grant{Inherit: inherit, Match: map[string]any{"active": 1}}, nil
			}
		}})
		ctx := t.Context()
		check := func(doc string, want int) {
			t.Helper()
			rows := success(t, api.Execute(ctx, doc, "", nil))["jobs"].([]any)
			if len(rows) != want {
				t.Fatal(doc, rows)
			}
		}
		check(`{jobs{id}}`, 1)
		// Read access may be broader than write access. ItemAccess should evaluate
		// the latter on the row without a separate parent lookup.
		wide := context.WithValue(ctx, readAll{}, true)
		c := &counting{Runner: db}
		for _, id := range []int{1, 2, 4} {
			item, err := jobs.ItemAccess(wide, c, id, engine.ItemSelection{Update: true, Delete: true})
			if err != nil || item == nil || item.Delete != (id == 1) || slices.Contains(item.Update, "code") != (id == 1) || slices.Contains(item.Update, "teamId") {
				t.Fatal(id, item, err)
			}
		}
		if c.queries.Load() != 3 || c.execs.Load() != 0 {
			t.Fatal(c.queries.Load(), c.execs.Load())
		}
		check(`mutation{jobs(where:{id:{gt:0}},update:{code:"y"}){id}}`, 1)
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE code=CASE WHEN id=1 THEN 'y' ELSE 'x' END").Scan(&n); err != nil || n != 4 {
			t.Fatal(n, err)
		}
		if jobs.Allowed(ctx, engine.Access{Action: "update", Inputs: []string{"team_id"}}) {
			t.Fatal("inherited link reported writable")
		}
		for doc, want := range map[string]string{
			`mutation{jobs(id:1,update:{team:{connect:2}}){id}}`:                            "cannot assign scoped field team_id",
			`mutation{jobs(changes:[{id:1,patch:{code:"z"}},{id:2,patch:{code:"z"}}]){id}}`: "change target unavailable",
		} {
			if res := api.Execute(ctx, doc, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != want {
				t.Fatal(doc, res)
			}
		}
		check(`mutation{jobs(id:2,delete:true){id}}`, 0)
		exec(t, db, "UPDATE zones SET region=CASE WHEN id=2 THEN 'east' ELSE 'west' END")
		check(`mutation{jobs(where:{id:{gt:0}},delete:true){id}}`, 1)
		if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE (id=1 AND code='y' AND team_id=1) OR (id IN (3,4) AND code='x')").Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
	})
}

// Both policies allow the same jobs. Only the inherited policy follows changes
// to the team code. Neither should query the parent in a separate round trip.
func BenchmarkInheritedItemAccess(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,code TEXT UNIQUE)")
	exec(b, db, "CREATE TABLE jobs(id INTEGER PRIMARY KEY,team_id INTEGER REFERENCES teams(id),name TEXT)")
	exec(b, db, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<200) INSERT INTO teams SELECT i,'T'||i FROM n")
	exec(b, db, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<10000) INSERT INTO jobs SELECT i,(i-1)%200+1,'x' FROM n")
	for _, mode := range []string{"fixed", "inherited"} {
		b.Run(mode, func(b *testing.B) {
			var jobs *engine.Table
			setup(b, db, sqlite.Dialect{}, &engine.Config{
				Discovery:  &engine.Discovery{},
				Extensions: []engine.Extension{func(s *engine.Schema) error { jobs = s.Table("jobs"); return nil }},
				Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
					if a.PublicName == "teams" {
						return engine.Grant{Match: map[string]any{"code": "T1"}}, nil
					}
					if mode == "fixed" {
						return engine.Grant{Match: map[string]any{"team_id": 1}}, nil
					}
					return engine.Grant{Inherit: true}, nil
				},
			})
			c := &counting{Runner: db}
			for b.Loop() {
				item, err := jobs.ItemAccess(b.Context(), c, 1, engine.ItemSelection{Update: true, Delete: true})
				if err != nil || item == nil || !item.Delete || !slices.Equal(item.Update, []string{"name"}) {
					b.Fatal(item, err)
				}
			}
			if int(c.queries.Load()) != b.N {
				b.Fatal(c.queries.Load(), b.N)
			}
		})
	}
}

// A custom scalar can have a collection as its Go representation.
type scopeCode []string

func (my scopeCode) Value() (driver.Value, error) { return my[0], nil }

func TestScopeValues(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,code TEXT); INSERT INTO teams VALUES(1,'alpha'),(2,'beta')")
	type row = map[string]any
	var scope engine.Grant
	api := setup(t, db, sqlite.Dialect{}, &engine.Config{Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return scope, nil }})
	const doc = `{teams{id}}`
	c := &counting{Runner: db}
	for _, v := range []any{row{}, map[string]int{"eq": 1}, []int{1}, []any{}, [1]int{1}, &[]string{"alpha"}} {
		for _, g := range []engine.Grant{{Match: row{"code": v}}, {MatchAny: []row{{"id": 1}, {"code": v}}}} {
			scope = g
			r := api.ExecuteOn(t.Context(), c, doc, "", nil)
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "invalid access scope" || c.queries.Load()+c.execs.Load() != 0 {
				t.Fatalf("%T: %v %v", v, r.Data, r.Errors)
			}
		}
	}
	scope = engine.Grant{Match: row{"code": scopeCode{"alpha"}}}
	got, _ := json.Marshal(success(t, api.ExecuteOn(t.Context(), c, doc, "", nil)))
	if string(got) != `{"teams":[{"id":"1"}]}` || c.queries.Load() != 1 {
		t.Fatal(string(got), c.queries.Load())
	}
}
