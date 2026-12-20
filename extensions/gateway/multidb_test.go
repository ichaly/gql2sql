package gateway_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
)

// Exercise GraphJin's DashboardData, FilteredDashboard and FullDashboard with
// the three SQL backends. The upstream events service uses MongoDB.
func TestMultiDBDashboard(t *testing.T) {
	type dataset struct {
		table, root, column, field, extra, public, values string
		db                                                *sql.DB
	}
	sets := map[string]*dataset{
		"pgx":     {"users", "users", "full_name", "fullName", "email", "email", "(2,'User 2','user2@test.com'),(1,'User 1','user1@test.com')", nil},
		"sqlite3": {"audit_logs", "auditLogs", "action", "action", "entity_type", "entityType", "(2,'UPDATE','user'),(1,'CREATE','product')", nil},
		"mysql":   {"events", "events", "type", "type", "", "", "(2,'click'),(1,'page_view')", nil},
	}
	var cfg gateway.Config
	for _, source := range gatewayDatabases() {
		s := sets[source.driver]
		db := source.open(t)
		s.db = db
		fields := []string{"id", s.column}
		if s.extra != "" {
			fields = append(fields, s.extra)
		}
		if _, err := db.Exec("CREATE TABLE " + s.table + "(id INTEGER PRIMARY KEY," + strings.Join(fields[1:], " VARCHAR(24),") + " VARCHAR(24))"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + s.table); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.Exec("INSERT INTO " + s.table + " VALUES" + s.values); err != nil {
			t.Fatal(err)
		}
		e, err := engine.New(t.Context(), db, source.d, engine.Config{
			Resources: []engine.Resource{{Table: s.table, Fields: fields}},
			Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Services = append(cfg.Services, gateway.Service{Name: source.driver, Local: e})
	}
	first := cfg.Services[0]
	if h, err := gateway.Compose(t.Context(), gateway.Config{Services: []gateway.Service{first, first}}); h != nil || err == nil || err.Error() != "invalid or duplicate service "+strconv.Quote(first.Name) {
		t.Fatalf("duplicate service: %v", err)
	}
	h, err := gateway.Compose(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	checkGuide(t, h, "Dashboard")
	// Pin one connection from every single-connection pool simultaneously.
	t.Run("pools", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for driver, s := range sets {
			conn, err := s.db.Conn(ctx)
			if err != nil {
				t.Fatal(driver, err)
			}
			defer conn.Close()
			if err := conn.PingContext(ctx); err != nil {
				t.Fatal(driver, err)
			}
		}
	})
	// Different operator sets must compose without downgrading either service.
	const mixed = `query Mixed($pg:SimilarTextComparison!,$pattern:RegexTextComparison!,$literal:TextComparison!){
 users(where:{fullName:$pg}){id}
 auditLogs(where:{action:$literal}){id}
 events(where:{type:$pattern}){id}
 }`
	pattern := map[string]any{"regex": "^(User 1|page_view)$"}
	got := request(t, h, "staff", mixed, map[string]any{"pg": pattern, "pattern": pattern, "literal": map[string]any{"eq": "CREATE"}})
	var result struct {
		Data   map[string][]map[string]string
		Errors []struct{ Message string }
	}
	wantMixed := map[string][]map[string]string{
		"users": {{"id": "1"}}, "auditLogs": {{"id": "1"}}, "events": {{"id": "1"}},
	}
	if err := json.Unmarshal([]byte(got), &result); err != nil || len(result.Errors) != 0 || !reflect.DeepEqual(result.Data, wantMixed) {
		t.Fatal(got)
	}
	var pages atomic.Int32
	rejected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := engine.WithQueryObserver(r.Context(), engine.QueryObserver{Page: func(engine.PageInfo) { pages.Add(1) }})
		h.ServeHTTP(w, r.WithContext(ctx))
	})
	got = request(t, rejected, "staff", `{users{id} auditLogs(where:{action:{regex:"CREATE"}}){id}}`, nil)
	result.Data = nil
	if err := json.Unmarshal([]byte(got), &result); err != nil || result.Data != nil || len(result.Errors) != 1 || !strings.Contains(result.Errors[0].Message, "regex") || pages.Load() != 0 {
		t.Fatalf("%s, pages %d", got, pages.Load())
	}
	const usersDetail = `query Latest{users(limit:1,orderBy:{id:asc}){id fullName email}}`
	const logsDetail = `query Latest{auditLogs(limit:1,orderBy:{id:asc}){id action entityType}}`
	const filtered = `query FilteredDashboard($userLimit:Int!,$logLimit:Int!){
 users(limit:$userLimit,orderBy:{id:asc}){id fullName}
 auditLogs(limit:$logLimit,orderBy:{id:asc}){id action}}`
	for _, test := range []struct {
		doc                 string
		users, logs, events int
	}{
		{usersDetail, 1, 0, 0},
		{logsDetail, 0, 1, 0},
		// Reusing the operation name across different documents must not reuse the first plan.
		{`query Latest{users(limit:1,orderBy:{id:asc}){id fullName}}`, 1, 0, 0},
		{`query Latest{auditLogs(limit:1,orderBy:{id:asc}){id action}}`, 0, 1, 0},
		{`query Latest{events(limit:1,orderBy:{id:asc}){id type}}`, 0, 0, 1},
		{`query Latest{users(limit:1,orderBy:{id:asc}){id fullName}}`, 1, 0, 0},
		{`query DashboardData{users(limit:1,orderBy:{id:asc}){id fullName} auditLogs(limit:1,orderBy:{id:asc}){id action}}`, 1, 1, 0},
		{filtered, 2, 1, 0}, {filtered, 1, 2, 0},
		{`query FullDashboard{users(limit:1,orderBy:{id:asc}){id fullName} auditLogs(limit:1,orderBy:{id:asc}){id action} events(limit:1,orderBy:{id:asc}){id type}}`, 1, 1, 1},
	} {
		want := map[string][]map[string]string{}
		for driver, n := range map[string]int{"pgx": test.users, "sqlite3": test.logs, "mysql": test.events} {
			if n == 0 {
				continue
			}
			s := sets[driver]
			columns := s.column
			withExtra := test.doc == usersDetail || test.doc == logsDetail
			if withExtra {
				columns += "," + s.extra
			}
			rows, err := s.db.Query("SELECT id," + columns + " FROM " + s.table + " ORDER BY id LIMIT " + strconv.Itoa(n))
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var id, value, extra string
				dest := []any{&id, &value}
				if withExtra {
					dest = append(dest, &extra)
				}
				if err = rows.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				row := map[string]string{"id": id, s.field: value}
				if withExtra {
					row[s.public] = extra
				}
				want[s.root] = append(want[s.root], row)
			}
			rows.Close()
			if err = rows.Err(); err != nil {
				t.Fatal(err)
			}
		}
		// A sequential plan cannot finish the first root until the other roots run.
		var count atomic.Int32
		ready := make(chan struct{})
		observed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			ctx = engine.WithQueryObserver(ctx, engine.QueryObserver{Page: func(page engine.PageInfo) {
				if count.Add(1) == int32(len(want)) {
					close(ready)
				}
				select {
				case <-ready:
				case <-ctx.Done():
					t.Error("roots did not execute concurrently")
				}
			}})
			h.ServeHTTP(w, r.WithContext(ctx))
		})
		got := request(t, observed, "staff", test.doc, map[string]any{"userLimit": test.users, "logLimit": test.logs})
		var resp struct {
			Data   map[string][]map[string]string
			Errors []any
		}
		if err = json.Unmarshal([]byte(got), &resp); err != nil || len(resp.Errors) > 0 || !reflect.DeepEqual(resp.Data, want) || int(count.Load()) != len(want) {
			t.Fatalf("%s, want %v, pages %d", got, want, count.Load())
		}
	}
}
