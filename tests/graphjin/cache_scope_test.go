package graphjintest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// ExecuteOn bypasses the result cache. Observe QueryContext on the pooled
// connection instead, counting a driver.ErrSkip prepare fallback only once.
type readConnector struct {
	base  driver.Driver
	dsn   string
	reads atomic.Int64
}

func (my *readConnector) Driver() driver.Driver { return my.base }
func (my *readConnector) Connect(_ context.Context) (driver.Conn, error) {
	conn, err := my.base.Open(my.dsn)
	if err != nil {
		return nil, err
	}
	return &readConn{conn, &my.reads}, nil
}

type readConn struct {
	driver.Conn
	reads *atomic.Int64
}

func (my *readConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	my.reads.Add(1)
	return my.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func observeReads(t *testing.T, base *sql.DB, d database) (*sql.DB, *atomic.Int64) {
	t.Helper()
	c := &readConnector{base: base.Driver(), dsn: d.testDSN()}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db, &c.reads
}

func checkReads(t *testing.T, reads *atomic.Int64, line int, miss bool) {
	t.Helper()
	var want int64
	if miss {
		want = 1
	}
	if got := reads.Load(); got != want {
		t.Fatalf("line %d: %d SQL queries, want %d", line, got, want)
	}
}

// Verify observable hits and row isolation instead of a private key encoding.
// ExecuteOn deliberately bypasses the cache. Use Execute and the HTTP APQ path.
func TestSourceCacheScope(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/cache_key_test.go", 18, checkCacheScope)
}

func checkCacheScope(t *testing.T, base *sql.DB, d database, docs map[int]string) {
	type actor struct{}
	type row = map[string]any
	fixture := func(first int) func(int, string, row, string, bool) {
		db, reads := observeReads(t, base, d)
		prefix := "ck_"
		if first != 1 && d.name != "sqlite" {
			prefix = "other_ck_"
		}
		var probes atomic.Int64
		cfg := engine.Config{StripTablePrefixes: []string{prefix},
			Revision: func(context.Context, engine.Runner, ...engine.Dependency) (string, error) {
				probes.Add(1)
				return "same", nil
			},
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
			}}
		values := fmt.Sprintf("(%d,'one'),(2,'two'),(3,'admin/super'),(4,'admin:super'),(5,'admin super')", first)
		for _, name := range []string{"users", "user", "orders", "profile", "items"} {
			addAgentTables(t, db, &cfg, agentFixture{name, "id INTEGER PRIMARY KEY,name VARCHAR(50)", values, "id name"})
		}
		// Keep user and users as separate upstream tables and public names.
		for i, r := range cfg.Resources {
			if r.Table == prefix+"user" {
				cfg.Resources[i].Name = "UserRecord"
			}
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		client := candidate{api: api}
		return func(line int, scope string, vars row, want string, miss bool) {
			t.Helper()
			doc := strings.Replace(docs[line], "$id: Int!", "$id: ID!", 1)
			if line == 0 {
				doc = "query Page($limit:Int!,$offset:Int!){items(limit:$limit,offset:$offset){id}}"
			}
			ctx := context.WithValue(t.Context(), actor{}, scope)
			if line == 12 {
				for i, q := range []string{doc, ""} {
					reads.Store(0)
					r, err := client.persisted(ctx, "getUser", q, nil)
					checkReads(t, reads, line, i == 0 && miss)
					if err != nil {
						t.Fatal(err)
					}
					if v := result(r.Data, nil, []byte(want)); v.status != "matched" {
						t.Fatal(line, v)
					}
				}
				return
			}
			reads.Store(0)
			probes.Store(0)
			r := api.Execute(ctx, doc, "", vars)
			checkReads(t, reads, line, miss)
			if line == 69 && probes.Load() != 0 {
				t.Fatal("primary key lookup probed revision")
			}
			if scope == "denied" {
				if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
					t.Fatal(line, r)
				}
				return
			}
			raw, err := json.Marshal(r.Data)
			if len(r.Errors) != 0 || err != nil || string(raw) != want {
				t.Fatalf("line %d %v %s, want %s", line, r.Errors, raw, want)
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
	check(12, "two", nil, `{"user":[{"id":"2"}]}`, true)
	check(12, "one", nil, `{"user":[{"id":"1"}]}`, false)
	for i, key := range []any{12345, "12345"} {
		check(225, fmt.Sprint(key), nil, `{"profile":[{"id":"1"}]}`, i == 0)
	}
	check(69, "", row{"id": 1}, `{"user":[{"id":"1"}]}`, true)
	check(69, "", row{"id": 2}, `{"user":[{"id":"2"}]}`, true)
	check(69, "", row{"id": 1}, `{"user":[{"id":"1"}]}`, true)
	// Cacheable list queries still partition by input and reuse an earlier page.
	check(0, "one", row{"limit": 5, "offset": 0}, `{"items":[{"id":"1"}]}`, true)
	check(0, "one", row{"limit": 5, "offset": 1}, `{"items":[]}`, true)
	check(0, "one", row{"limit": 5, "offset": 0}, `{"items":[{"id":"1"}]}`, false)
	for i := range 3 {
		check(129, "one", row{"limit": 10, "offset": 0}, `{"items":[{"id":"1"}]}`, i == 0)
	}
	other := fixture(9)
	check(340, "one", nil, one, false)
	other(340, "one", nil, `{"users":[{"id":"9"}]}`, true)
	check(352, "one", nil, one, false)
	other(352, "one", nil, `{"users":[{"id":"9"}]}`, false)
}

// SQL result caching follows the committed resource version even for unnamed
// documents. Unlike the upstream SWR provider it cannot return stale rows.
func TestSourceCacheRevision(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/swr_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		db, reads := observeReads(t, db, d)
		version := "1"
		offline := errors.New("revision unavailable")
		var failure error
		var reports []error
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
		cfg := engine.Config{
			Resources: []engine.Resource{
				{Table: "swr_users", PublicName: "users", Fields: []string{"id"}},
				{Table: "swr_files", PublicName: "files", Fields: []string{"key", "url"}},
			},
			Policy:   func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Revision: func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return version, failure },
			OnError:  func(_ context.Context, err error) { reports = append(reports, err) },
		}
		open := func() *engine.Engine {
			t.Helper()
			api, err := engine.New(t.Context(), db, d.dialect, cfg)
			if err != nil {
				t.Fatal(err)
			}
			return api
		}
		api := open()
		check := func(line int, want string, miss bool) {
			t.Helper()
			reports = nil
			reads.Store(0)
			res := api.Execute(t.Context(), docs[line], "", nil)
			checkReads(t, reads, line, miss)
			if failure == nil && len(reports) != 0 || failure != nil && (len(reports) != 1 || reports[0] != failure) {
				t.Fatalf("line %d: revision failure %v, reports %v", line, failure, reports)
			}
			data, err := json.Marshal(res.Data)
			if err != nil || len(res.Errors) != 0 || string(data) != want {
				t.Fatalf("line %d: %s %v, want %s", line, data, res.Errors, want)
			}
		}
		const empty = `{"users":[]}`
		check(84, empty, true)
		check(115, empty, false)
		check(135, empty, false)
		exec("INSERT INTO swr_users VALUES(7)")
		var id string
		if err := db.QueryRow("SELECT id FROM swr_users").Scan(&id); err != nil {
			t.Fatal(err)
		}
		current := fmt.Sprintf(`{"users":[{"id":%q}]}`, id)
		// A failed version lookup may return the previous token. It must
		// neither serve the old empty page nor populate a replacement.
		failure = offline
		check(84, current, true)
		check(115, current, true)
		failure = nil
		version = "2"
		check(84, current, true)
		check(170, current, false)
		// Same physical SQL, grant, version and pool. A new engine is cold.
		api = open()
		check(84, current, true)
		check(115, current, false)
		version = ""
		check(157, current, true)
		check(157, current, true)
		version = "3"
		const file = `{"files":[{"key":"one","url":"a"}]}`
		check(234, file, true)
		check(202, file, false)
		exec("DELETE FROM swr_files")
		failure = offline
		check(202, `{"files":[]}`, true)
		failure = nil
		version = "4"
		check(202, `{"files":[]}`, true)
		check(234, `{"files":[]}`, false)
	})
}
