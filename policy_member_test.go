package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestMemberOf(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		table := func(name, fields string) {
			exec(t, db, "CREATE TABLE "+name+"("+fields+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+name) })
		}
		table("teams", "id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,kind VARCHAR(12) NOT NULL")
		table("people", "id VARCHAR(8) PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL")
		table("team_people", "tenant_id VARCHAR(8) NOT NULL, team_id INTEGER NOT NULL, person_id VARCHAR(8) NOT NULL, active INTEGER NOT NULL, PRIMARY KEY(tenant_id,person_id,team_id),FOREIGN KEY(team_id) REFERENCES teams(id),FOREIGN KEY(person_id) REFERENCES people(id)")
		table("tickets", "id INTEGER PRIMARY KEY,team_id INTEGER NOT NULL,FOREIGN KEY(team_id) REFERENCES teams(id)")
		exec(t, db, "INSERT INTO teams VALUES(1,'A','shared'),(2,'A','local'),(3,'A','local'),(4,'B','local'),(5,'A','local')")
		exec(t, db, "INSERT INTO people VALUES('blue','A'),('red','A')")
		exec(t, db, "INSERT INTO team_people VALUES('A',2,'blue',1),('A',3,'red',1),('A',3,'blue',0),('A',4,'blue',1),('B',5,'blue',1)")
		exec(t, db, "INSERT INTO tickets VALUES(1,1),(2,2),(3,3),(4,4),(5,5)")
		type identity struct{}
		with := func(id string) context.Context { return context.WithValue(t.Context(), identity{}, id) }
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Revision: func(_ context.Context, _ engine.Runner, deps ...engine.Dependency) (string, error) {
			for _, name := range []string{"teams", "team_people"} {
				if !slices.Contains(deps, engine.Dependency{Table: name, Tenant: "A"}) {
					t.Errorf("missing membership dependency %s: %v", name, deps)
				}
			}
			return "", nil
		}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			id := ctx.Value(identity{}).(string)
			g := engine.Grant{Tenant: "A"}
			switch a.Resource {
			case "Tickets":
				g.Inherit = true
			case "TeamPeople":
				if id == "denied" {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				if id == "foreign" {
					g.Tenant = "B"
				}
				g.Match = map[string]any{"active": 1}
			case "Teams":
				member := engine.MemberOf{Field: "people", ID: id}
				if id == "bad" {
					member.Field = "missing"
				}
				if id == "direct" {
					g.Match = map[string]any{"id": engine.MemberOf{Field: "people", ID: "blue"}}
					break
				}
				g.MatchAny = []map[string]any{{"kind": "shared"}, {"id": member}}
			}
			return g, nil
		}}
		api := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		const query = `{teams{id} tickets{id} total:teams{countRows} hidden:teams(id:5){id}}`
		for _, tc := range []struct {
			id   string
			team int
		}{{"blue", 2}, {"red", 3}} {
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM teams t WHERE t.tenant_id='A' AND (t.kind='shared' OR EXISTS(SELECT 1 FROM team_people j WHERE j.team_id=t.id AND j.tenant_id=t.tenant_id AND j.person_id="+d.Bind(1)+" AND j.active=1))", tc.id).Scan(&n); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			before := counter.queries.Load()
			got, _ := json.Marshal(success(t, api.ExecuteOn(with(tc.id), counter, query, "", nil)))
			if string(got) != fmt.Sprintf(`{"hidden":[],"teams":[{"id":"1"},{"id":"%d"}],"tickets":[{"id":"1"},{"id":"%d"}],"total":[{"countRows":"%d"}]}`, tc.team, tc.team, n) || counter.queries.Load() != before+1 {
				t.Fatal(string(got), counter.queries.Load())
			}
		}
		direct, _ := json.Marshal(success(t, api.ExecuteOn(with("direct"), counter, `{teams{id}}`, "", nil)))
		if string(direct) != `{"teams":[{"id":"2"}]}` {
			t.Fatal(string(direct))
		}
		const page = `query($next:ID){teams(limit:1,after:$next){id cursor}}`
		cursor := success(t, api.ExecuteOn(with("blue"), counter, page, "", nil))["teams"].([]any)[0].(map[string]any)["cursor"]
		before := counter.queries.Load()
		for _, id := range []string{"red", "denied", "foreign", "bad", ""} {
			var vars map[string]any
			if id == "red" {
				vars = map[string]any{"next": cursor}
			}
			if r := api.ExecuteOn(with(id), counter, page, "", vars); len(r.Errors) == 0 || counter.queries.Load() != before {
				t.Fatal(id, r)
			}
		}
		if r := api.ExecuteOn(with("blue"), counter, `mutation{teams(id:2,update:{kind:"other"}){id}}`, "", nil); len(r.Errors) == 0 || counter.execs.Load() != 0 || counter.queries.Load() != before {
			t.Fatal(r)
		}
		ctx, cancel := context.WithTimeout(with("blue"), 4*time.Second)
		defer cancel()
		stream, err := api.Subscribe(ctx, `subscription{teams{id}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{`{"teams":[{"id":"1"},{"id":"2"}]}`, `{"teams":[{"id":"1"}]}`} {
			if i == 1 {
				exec(t, db, "DELETE FROM team_people WHERE person_id='blue' AND team_id=2")
			}
			select {
			case r, ok := <-stream:
				if !ok {
					t.Fatal("subscription closed")
				}
				got, _ := json.Marshal(success(t, r))
				if string(got) != want {
					t.Fatal(string(got))
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		cancel()
		for range stream {
		}
	})
}
