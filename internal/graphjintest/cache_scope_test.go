package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/mattn/go-sqlite3"
)

// Verify observable hits and row isolation instead of a private key encoding.
// ExecuteOn deliberately bypasses the cache. Use Execute and the HTTP APQ path.
func TestSourceCacheScope(t *testing.T) {
	docs := compilerDocuments(t, checkedInventory(t), "core/cache_key_test.go", 18)
	type actor struct{}
	type row = map[string]any
	fixture := func(first int) func(int, string, row, string, bool) {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		for _, table := range []string{"users", "user", "orders", "profile", "items"} {
			if _, err = db.Exec("CREATE TABLE "+table+"(id INTEGER PRIMARY KEY, name TEXT); INSERT INTO "+table+" VALUES(?, 'one'),(2,'two'),(3,'admin/super'),(4,'admin:super'),(5,'admin super')", first); err != nil {
				t.Fatal(err)
			}
		}
		api, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{
			// The two upstream documents target distinct user and users tables.
			// Assign separate policy identifiers without renaming their public roots.
			Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "user", Name: "UserRecord"}}},
			Revision:  func(context.Context, engine.Runner, string, string) (string, error) { return "same", nil },
			Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
				key, _ := ctx.Value(actor{}).(string)
				if key == "denied" {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				if key == "12345" {
					return engine.Grant{Partition: key, Match: row{"name": "one"}}, nil
				}
				if key == "" {
					return engine.Grant{}, nil
				}
				return engine.Grant{Match: row{"name": key}}, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		read := watchReads(t, db)
		client := candidate{api: api}
		return func(line int, scope string, vars row, want string, miss bool) {
			t.Helper()
			doc := strings.Replace(docs[line], "$id: Int!", "$id: ID!", 1)
			read.Store(false)
			ctx := context.WithValue(t.Context(), actor{}, scope)
			if line == 12 {
				for _, q := range []string{doc, ""} {
					r, err := client.persisted(ctx, "getUser", q, nil)
					if err != nil {
						t.Fatal(err)
					}
					if v := result(r.Data, nil, []byte(want)); v.status != "matched" || read.Load() != miss {
						t.Fatal(line, v, read.Load())
					}
				}
				return
			}
			r := api.Execute(ctx, doc, "", vars)
			if scope == "denied" {
				if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil || read.Load() {
					t.Fatal(line, r, read.Load())
				}
				return
			}
			raw, err := json.Marshal(r.Data)
			if len(r.Errors) != 0 || err != nil || string(raw) != want || read.Load() != miss {
				t.Fatalf("line %d %v %s read=%t, want %s read=%t", line, r.Errors, raw, read.Load(), want, miss)
			}
		}
	}
	check := fixture(1)
	const one = `{"users":[{"id":"1"}]}`
	const all = `{"users":[{"id":"1"},{"id":"2"},{"id":"3"},{"id":"4"},{"id":"5"}]}`
	check(32, "one", nil, one, true)
	check(32, "one", nil, one, false)
	check(246, "one", nil, one, false)
	check(247, "one", nil, `{"users":[{"id":"1","name":"one"}]}`, true)
	check(262, "one", nil, one, false)
	check(263, "one", nil, one, false)
	check(150, "one", row{}, one, false)
	check(176, "", nil, all, true)
	check(187, "", nil, all, false)
	check(187, "one", nil, one, false)
	check(32, "denied", nil, "", false)
	for i, key := range []string{"admin/super", "admin:super", "admin super"} {
		want := fmt.Sprintf(`{"users":[{"id":"%d"}]}`, i+3)
		check(205, key, nil, want, true)
		check(205, key, nil, want, false)
	}
	check(91, "one", nil, `{"orders":[{"id":"1"}]}`, true)
	check(91, "two", nil, `{"orders":[{"id":"2"}]}`, true)
	check(104, "one", nil, `{"profile":[{"id":"1"}]}`, true)
	check(104, "two", nil, `{"profile":[{"id":"2"}]}`, true)
	check(104, "one", nil, `{"profile":[{"id":"1"}]}`, false)
	check(56, "one", nil, `{"user":[{"id":"1"}]}`, true)
	check(56, "one", nil, `{"user":[{"id":"1"}]}`, false)
	check(12, "one", nil, `{"user":[{"id":"1"}]}`, false)
	for i, key := range []any{12345, "12345"} {
		check(225, fmt.Sprint(key), nil, `{"profile":[{"id":"1"}]}`, i == 0)
	}
	check(69, "", row{"id": 1}, `{"user":[{"id":"1"}]}`, true)
	check(69, "", row{"id": 2}, `{"user":[{"id":"2"}]}`, true)
	check(69, "", row{"id": 1}, `{"user":[{"id":"1"}]}`, false)
	for i := range 3 {
		check(129, "one", row{"limit": 10, "offset": 0}, `{"items":[{"id":"1"}]}`, i == 0)
	}
	other := fixture(9)
	check(340, "one", nil, one, false)
	other(340, "one", nil, `{"users":[{"id":"9"}]}`, true)
	check(352, "one", nil, one, false)
	other(352, "one", nil, `{"users":[{"id":"9"}]}`, false)
}

func watchReads(t *testing.T, db *sql.DB) *atomic.Bool {
	t.Helper()
	var read atomic.Bool
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Raw(func(v any) error {
		v.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(code int, table, column, source string) int {
			if code == sqlite3.SQLITE_READ {
				read.Store(true)
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	})
	defer conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	return &read
}

// SQL result caching follows the committed resource version even for unnamed
// documents. Unlike the upstream SWR provider it cannot return stale rows.
func TestSourceCacheRevision(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/swr_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		version := "1"
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		for table, columns := range map[string]string{"swr_users": "id INTEGER PRIMARY KEY", "swr_files": d.dialect.Quote("key") + " VARCHAR(25) PRIMARY KEY,url VARCHAR(32)"} {
			exec("CREATE TABLE " + table + "(" + columns + ")")
			t.Cleanup(func() { exec("DROP TABLE " + table) })
		}
		exec("INSERT INTO swr_files VALUES('one','a')")
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{
			Resources: []engine.Resource{
				{Table: "swr_users", PublicName: "users", Fields: []string{"id"}},
				{Table: "swr_files", PublicName: "files", Fields: []string{"key", "url"}},
			},
			Policy:   func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Revision: func(context.Context, engine.Runner, string, string) (string, error) { return version, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		var read *atomic.Bool
		if d.name == "sqlite" {
			read = watchReads(t, db)
		}
		check := func(line int, want string, miss bool) {
			t.Helper()
			if read != nil {
				read.Store(false)
			}
			res := api.Execute(t.Context(), docs[line], "", nil)
			data, err := json.Marshal(res.Data)
			if err != nil || len(res.Errors) != 0 || string(data) != want || read != nil && read.Load() != miss {
				t.Fatalf("line %d: %s %v, want %s read=%v", line, data, res.Errors, want, miss)
			}
		}
		const empty = `{"users":[]}`
		check(84, empty, true)
		check(115, empty, false)
		check(135, empty, false)
		exec("INSERT INTO swr_users VALUES(7)")
		version = "2"
		var id string
		if err := db.QueryRow("SELECT id FROM swr_users").Scan(&id); err != nil {
			t.Fatal(err)
		}
		current := fmt.Sprintf(`{"users":[{"id":%q}]}`, id)
		check(84, current, true)
		check(170, current, false)
		version = ""
		check(157, current, true)
		check(157, current, true)
		version = "3"
		const file = `{"files":[{"key":"one","url":"a"}]}`
		check(234, file, true)
		check(202, file, false)
		exec("DELETE FROM swr_files")
		version = "4"
		check(202, `{"files":[]}`, true)
		check(234, `{"files":[]}`, false)
	})
}
