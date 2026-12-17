package graphjintest

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// The identity lookup is a host-owned document on a private schema.
// Its result is never returned by the application schema.
func TestCompilerRoleLookup(t *testing.T) {
	inv := checkedInventory(t)
	repro := compilerDocuments(t, inv, "core/repro_sub_test.go", 4)
	compilerDatabases(t, inv, "core/role_query_graphql_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		exec("CREATE TABLE lookup_users(id INTEGER PRIMARY KEY,email VARCHAR(80),role VARCHAR(40))")
		defer exec("DROP TABLE lookup_users")
		exec("INSERT INTO lookup_users VALUES (1,'admin@test.com','the_admin_dude'),(20,'member@test.com','member'),(30,'role-name-only@test.com','admin'),(5,'low@example.invalid','member'),(40,'high@example.invalid','the_admin_dude')")
		type uid struct{}
		type admin struct{}
		type row = map[string]any
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		build := func(fields []string, cfg engine.Config) *engine.Engine {
			t.Helper()
			cfg.ReadOnly = true
			cfg.Resources = []engine.Resource{{Table: "lookup_users", PublicName: "users", Fields: fields}}
			api, err := engine.New(ctx, db, d.dialect, cfg)
			if err != nil {
				t.Fatal(err)
			}
			return api
		}
		private := build([]string{"id", "role"}, engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		ambiguous := errors.New("ambiguous identity")
		var reported error
		public := func(line int) *engine.Engine {
			doc := strings.Replace(docs[line], "query {", "query Identity($user_id:ID!){", 1)
			return build([]string{"id", "email"}, engine.Config{Refresh: 15 * time.Millisecond,
				OnError: func(_ context.Context, err error) { reported = err },
				Authenticate: func(ctx context.Context, r engine.Runner) (context.Context, error) {
					result := private.ExecuteOn(ctx, r, doc, "", row{"user_id": ctx.Value(uid{})})
					if len(result.Errors) > 0 {
						return nil, result.Errors[0]
					}
					rows := result.Data.(row)["users"].([]any)
					if len(rows) > 1 {
						return nil, ambiguous
					}
					if len(rows) == 0 {
						return nil, nil
					}
					record := rows[0].(row)
					id, err := strconv.Atoi(record["userid"].(string))
					if err != nil {
						return nil, err
					}
					return context.WithValue(ctx, admin{}, record["role"] == "the_admin_dude" || id < 10), nil
				},
				Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
					if ctx.Value(admin{}) == true {
						return engine.Grant{}, nil
					}
					return engine.Grant{Match: row{"id": 20}}, nil
				}})
		}
		api := public(149)
		var first row
		for _, id := range []int{1, 5, 20, 30, 40} {
			user := context.WithValue(ctx, uid{}, id)
			for line, target := range map[int]int{26: 1, 57: 20} {
				const visible = "SELECT u.email FROM lookup_users a JOIN lookup_users u ON (a.role='the_admin_dude' OR a.id<10 OR u.id=20) WHERE a.id="
				var email string
				err := db.QueryRowContext(ctx, visible+d.dialect.Bind(1)+" AND u.id="+d.dialect.Bind(2), id, target).Scan(&email)
				rows := []any{}
				if err == nil {
					rows = append(rows, row{"id": strconv.Itoa(target), "email": email})
				} else if err != sql.ErrNoRows {
					t.Fatal(err)
				}
				expected := row{"users": rows}
				counter := &queryCounter{Runner: db}
				result := api.ExecuteOn(user, counter, docs[line], "", nil)
				if len(result.Errors) != 0 || counter.statements != 2 || !reflect.DeepEqual(result.Data, expected) {
					t.Fatal(id, docs[line], result, counter.statements, expected)
				}
				if id == 1 && target == 1 {
					first = expected
				}
			}
		}
		for _, tc := range []struct {
			client   *engine.Engine
			id, line int
			message  string
		}{{api, 999, 57, "session expired"}, {public(75), 0, 92, "operation failed"}} {
			counter := &queryCounter{Runner: db}
			result := tc.client.ExecuteOn(context.WithValue(ctx, uid{}, tc.id), counter, docs[tc.line], "", nil)
			if len(result.Errors) != 1 || result.Errors[0].Message != tc.message || result.Data != nil || counter.statements != 1 {
				t.Fatal(tc.line, result, counter.statements)
			}
		}
		if !errors.Is(reported, ambiguous) {
			t.Fatal("wrong cause", reported)
		}
		// Whole typed filter inputs are supported, but are copied on subscribe.
		for _, line := range []int{131, 173, 211} {
			c, end := context.WithCancel(context.WithValue(ctx, uid{}, 1))
			q := strings.Replace(repro[line], "UsersWhereInput", "UsersWhere", 1)
			filter := row{"eq": 1}
			var vars row
			if line == 173 {
				vars = row{"where": row{"id": filter}}
			}
			ch, err := api.Subscribe(c, q, "", vars)
			if err != nil {
				end()
				t.Fatal(line, err)
			}
			filter["eq"] = 20
			checkFrame(t, ctx, ch, first)
			stopStream(t, end, ch)
		}
		user, stop := context.WithCancel(context.WithValue(ctx, uid{}, 1))
		defer stop()
		stream, err := api.Subscribe(user, docs[137], "", nil)
		if err != nil {
			t.Fatal(err)
		}
		checkFrame(t, ctx, stream, first)
		exec("DELETE FROM lookup_users WHERE id=1")
		select {
		case r := <-stream:
			if r == nil || len(r.Errors) != 1 || r.Errors[0].Message != "session expired" || r.Data != nil {
				t.Fatal(r)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		stopStream(t, stop, stream)
		checkChatStream(t, db, d, repro[63])
	})
}

// Backlog and later inserts must each advance one row without a separate cursor root.
func checkChatStream(t *testing.T, db *sql.DB, d database, doc string) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if _, err := db.Exec("CREATE TABLE msg_chats(id INTEGER PRIMARY KEY,body VARCHAR(30))"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE msg_chats")
	insert := func(i int) {
		if _, err := db.Exec("INSERT INTO msg_chats(id,body) VALUES "+catalog.BindRows(d.dialect, 1, 2, 0), i, "msg "+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 5; i++ {
		insert(i)
	}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{Resources: []engine.Resource{{Table: "msg_chats", PublicName: "chats", Fields: []string{"id", "body"}}}, Refresh: 10 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	q := strings.NewReplacer("subscription {", "subscription($cursor:ID){", "first: 1", "follow:true, limit:1", "body", "body cursor").Replace(doc)
	ch, err := api.Subscribe(ctx, q, "", map[string]any{"cursor": nil})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i := 1; i <= 9; i++ {
		if i > 5 {
			insert(i)
		}
		var id, body string
		if err := db.QueryRowContext(ctx, "SELECT id,body FROM msg_chats WHERE id="+d.dialect.Bind(1), i).Scan(&id, &body); err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-ch:
			if result == nil || len(result.Errors) > 0 {
				t.Fatal(i, result)
			}
			rows := result.Data.(map[string]any)["chats"].([]any)
			if len(rows) != 1 {
				t.Fatal(i, rows)
			}
			row := rows[0].(map[string]any)
			token, _ := row["cursor"].(string)
			if len(row) != 3 || row["id"] != id || row["body"] != body || token == "" || seen[token] {
				t.Fatal(i, row)
			}
			seen[token] = true
		case <-ctx.Done():
			t.Fatal(i, ctx.Err())
		}
	}
	stopStream(t, stop, ch)
}
