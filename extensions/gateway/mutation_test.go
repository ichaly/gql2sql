package gateway_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	gql "github.com/gql-go/graphql"
)

// GraphJin core/cross_database_mutation_test.go. The service order here is
// document order, so put tickets first when testing a committed first write.
func TestServiceMutations(t *testing.T) {
	for _, source := range gatewayDatabases() {
		t.Run(source.driver, func(t *testing.T) {
			ctx := t.Context()
			var cfg gateway.Config
			var calls atomic.Int32
			open := func(d gatewayDB, name, table, column string) *sql.DB {
				db := d.open(t)
				if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY," + column + " VARCHAR(32) NOT NULL)"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if _, err := db.Exec("DROP TABLE " + table); err != nil {
						t.Error(err)
					}
				})
				var extensions []engine.Extension
				var actions map[string]engine.Action
				if name == "ledger" {
					actions = map[string]engine.Action{"confirmNote": {Resource: "Notes", Exclusive: true, Type: gql.Boolean, Run: func(context.Context, engine.Runner, engine.Grant, map[string]any) (any, error) {
						calls.Add(1)
						return true, nil
					}}}
					extensions = []engine.Extension{func(s *engine.Schema) error {
						return s.ExternalMutation("sendNote", "Send note", nil, gql.Fields{"sent": {Type: gql.Boolean}}, func(gql.ResolveParams) (any, error) { calls.Add(1); return map[string]any{"sent": true}, nil })
					}}
				}
				api, err := engine.New(ctx, db, d.d, engine.Config{Actions: actions, Extensions: extensions, Resources: []engine.Resource{{Table: table, Fields: []string{"id", column}, Writable: []string{column}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
				if err != nil {
					t.Fatal(err)
				}
				cfg.Services = append(cfg.Services, gateway.Service{Name: name, Local: api})
				return db
			}
			tickets := open(source, "app", "tickets", "status")
			notes := open(gatewayDatabases()[0], "ledger", "notes", "body")
			if _, err := tickets.Exec("INSERT INTO tickets VALUES(1,'open'),(2,'open')"); err != nil {
				t.Fatal(err)
			}
			if _, err := notes.Exec("INSERT INTO notes VALUES(1,'original')"); err != nil {
				t.Fatal(err)
			}
			t.Run("held", func(t *testing.T) {
				t.Cleanup(func() {
					if _, err := tickets.Exec("UPDATE tickets SET status='open' WHERE id=1"); err != nil {
						t.Error(err)
					}
				})
				var requests atomic.Int32
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					cfg.Services[0].Local.ServeHTTP(w, r)
				}))
				defer srv.Close()
				h, err := gateway.Compose(ctx, gateway.Config{Transport: srv.Client().Transport, Services: []gateway.Service{{Name: "app", URL: srv.URL}, cfg.Services[1]}})
				if err != nil {
					t.Fatal(err)
				}
				held := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					h.ServeHTTP(w, r.WithContext(engine.WithWritesHeld(r.Context())))
				})
				requests.Store(0)
				if got := request(t, held, "staff", `query mutation{tickets(id:1){status}}`, nil); !strings.Contains(got, `"tickets":[{"status":"open"}]`) || strings.Contains(got, "errors") || requests.Load() != 1 {
					t.Fatal(got, requests.Load())
				}
				const update = `mutation Close{...Change} fragment Change on Mutation{edit:tickets(id:1,update:{status:"closed"}){id}}`
				for _, doc := range []string{update, update, `mutation{tickets(id:1,update:{status:"closed"}){id} notes(id:1,update:{body:"changed"}){id}}`, `mutation{ok:sendNote{sent}}`} {
					got := request(t, held, "staff", doc, nil)
					var r struct {
						Data   any
						Errors []struct{ Message string }
					}
					if err := json.Unmarshal([]byte(got), &r); err != nil || !strings.Contains(got, `"data":null`) || r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "mutation requires approval" || requests.Load() != 1 || calls.Load() != 0 {
						t.Fatal(got, requests.Load(), calls.Load())
					}
				}
				var status string
				if err := tickets.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&status); err != nil || status != "open" {
					t.Fatal(status, err)
				}
				if got := request(t, h, "staff", update, nil); !strings.Contains(got, `"edit":[{"id":"1"}]`) || strings.Contains(got, "errors") || requests.Load() != 2 {
					t.Fatal(got, requests.Load())
				}
				if err := tickets.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&status); err != nil || status != "closed" {
					t.Fatal(status, err)
				}

			})
			h, err := gateway.Compose(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if checkGuide(t, h, "ResolveAndNote") {
				for db, statements := range map[*sql.DB][2]string{
					tickets: {"SELECT COUNT(*) FROM tickets WHERE id=1 AND status='resolved'", "UPDATE tickets SET status='open' WHERE id=1"},
					notes:   {"SELECT COUNT(*) FROM notes WHERE id=2 AND body='sorted out'", "DELETE FROM notes WHERE id=2"},
				} {
					var n int
					if err := db.QueryRow(statements[0]).Scan(&n); err != nil || n != 1 {
						t.Fatal(n, err)
					}
					if _, err := db.Exec(statements[1]); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, doc := range []string{
				`mutation{tickets(id:1,update:{status:"closed"}){id} ...Review} fragment Review on Mutation{ok:confirmNote}`,
				`mutation{confirmNote ... on Mutation{tickets(id:1,update:{status:"closed"}){id}}}`,
			} {
				got := request(t, h, "staff", doc, nil)
				var status string
				if err := tickets.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&status); err != nil || status != "open" || calls.Load() != 0 || !strings.Contains(got, "exclusive action cannot be combined with other mutations") {
					t.Fatal(got, err, status, calls.Load())
				}
			}
			for _, doc := range []string{
				`mutation{tickets(id:1,update:{status:"closed"}){id} ...Send} fragment Send on Mutation{sent:sendNote{sent}}`,
				`mutation{sendNote{sent} tickets(id:1,update:{status:"closed"}){id}}`,
			} {
				got := request(t, h, "staff", doc, nil)
				var status string
				if err := tickets.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&status); err != nil || status != "open" || calls.Load() != 0 || !strings.Contains(got, "external mutation must execute alone") {
					t.Fatal(got, err, status, calls.Load())
				}
			}
			if got := request(t, h, "staff", `mutation{ok:sendNote{sent}}`, nil); !strings.Contains(got, `"sent":true`) || calls.Load() != 1 {
				t.Fatal(got, calls.Load())
			}
			check := func(doc string, vars map[string]any, want, problem string, status string, count int) {
				t.Helper()
				got := request(t, h, "staff", doc, vars)
				var res struct {
					Data   json.RawMessage
					Errors []struct {
						Message    string
						Extensions struct {
							CompletedServices []string
							FailedService     string
						}
					}
				}
				if err := json.Unmarshal([]byte(got), &res); err != nil {
					t.Fatal(got, err)
				}
				if string(res.Data) != want || (problem == "") != (len(res.Errors) == 0) || problem != "" && !strings.Contains(got, problem) {
					t.Fatal(doc, got)
				}
				if problem == "failedService" {
					info := res.Errors[0].Extensions
					applied := []string{}
					if want != "null" {
						applied = []string{"app"}
					}
					if info.FailedService != "ledger" || !reflect.DeepEqual(info.CompletedServices, applied) {
						t.Fatal(got)
					}
				}
				var actual string
				var n int
				if err := tickets.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&actual); err != nil || actual != status {
					t.Fatal(doc, actual, err)
				}
				if err := notes.QueryRow("SELECT count(*) FROM notes").Scan(&n); err != nil || n != count {
					t.Fatal(doc, n, err)
				}
				if err := notes.QueryRow("SELECT body FROM notes WHERE id=1").Scan(&actual); err != nil || actual != "original" {
					t.Fatal(doc, actual, err)
				}
			}
			const update = `tickets(where:{id:{eq:1}},update:{status:"resolved"}){id status}`
			const duplicate = `notes(insert:{id:1,body:"again"}){id}`
			const insert = `notes(insert:{id:2,body:"sorted out"}){id}`
			writable := h
			for _, readOnly := range []bool{true, false} {
				resource := engine.Resource{Table: "notes", Fields: []string{"id", "body"}}
				if readOnly {
					resource.Writable = []string{"body"}
				}
				reader, err := engine.New(ctx, notes, gatewayDatabases()[0].d, engine.Config{ReadOnly: readOnly, Resources: []engine.Resource{resource}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
				if err != nil {
					t.Fatal(err)
				}
				cfg.Services[1].Local = reader
				h, err = gateway.Compose(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				check("mutation{"+update+" "+insert+"}", nil, "null", "notes", "open", 1)
			}
			h = writable
			check("mutation{"+update+" notes(insert:{id:2,noSuchColumn:1}){id}}", nil, "null", "noSuchColumn", "open", 1)
			check("mutation{"+update+" "+insert+" again:"+update+"}", nil, "null", "separate mutations", "open", 1)
			check("mutation($take:Boolean!){"+update+` notes(insert:{id:2,body:"sorted out"}) @include(if:$take){id}}`, map[string]any{"take": "invalid"}, "null", "Boolean", "open", 1)
			check("mutation{"+duplicate+" "+update+"}", nil, "null", "failedService", "open", 1)
			check("mutation{"+update+" "+duplicate+"}", nil, `{"tickets":[{"id":"1","status":"resolved"}]}`, "failedService", "resolved", 1)
			check("mutation{"+insert+" "+update+"}", nil, `{"notes":[{"id":"2"}],"tickets":[{"id":"1","status":"resolved"}]}`, "", "resolved", 2)
			const skipped = `mutation($skip:Boolean!){...Roots} fragment Roots on Mutation{write:notes(insert:{id:1,body:"again"}) @skip(if:$skip){id} done:tickets(id:1,update:{status:"closed"}){id status}}`
			check(skipped, map[string]any{"skip": true}, `{"done":[{"id":"1","status":"closed"}]}`, "", "closed", 2)
			check(skipped, map[string]any{"skip": false}, "null", "failedService", "closed", 2)
			var body string
			var wg sync.WaitGroup
			for i := range 8 {
				wg.Go(func() {
					got := request(t, h, "staff", skipped, map[string]any{"skip": i%2 == 0})
					if i%2 == 0 && (!strings.Contains(got, `"done":[{"id":"1","status":"closed"}]`) || strings.Contains(got, "errors")) || i%2 == 1 && (!strings.Contains(got, `"failedService":"ledger"`) || !strings.Contains(got, `"data":null`)) {
						t.Error(got)
					}
				})
			}
			wg.Wait()
			check(`mutation{tickets(id:2,update:{status:"resolved"}){id status}}`, nil, `{"tickets":[{"id":"2","status":"resolved"}]}`, "", "closed", 2)
			if err := tickets.QueryRow("SELECT status FROM tickets WHERE id=2").Scan(&body); err != nil || body != "resolved" {
				t.Fatal(body, err)
			}
			if err := notes.QueryRow("SELECT body FROM notes WHERE id=2").Scan(&body); err != nil || body != "sorted out" {
				t.Fatal(body, err)
			}
		})
	}
}

// GraphJin serv/cross_database_lock_test.go: both pools must be reusable
// after restart even when SQLite's shared cache is enabled.
func TestServiceMutationReopen(t *testing.T) {
	ctx := t.Context()
	var cfg gateway.Config
	type store struct {
		name, table, column, initial, committed string
		source                                  gatewayDB
		db                                      *sql.DB
	}
	stores := []store{
		{name: "app", table: "tickets", column: "status", initial: "INSERT INTO tickets VALUES(1,'open'),(2,'open')", committed: "resolved"},
		{name: "ledger", table: "notes", column: "body", committed: "sorted out"},
	}
	dir := t.TempDir()
	for i := range stores {
		s := &stores[i]
		s.source = gatewayDatabases()[0]
		s.source.dsn = "file:" + filepath.Join(dir, s.name+".db") + "?cache=shared&_pragma=busy_timeout(5000)"
		s.db = s.source.open(t)
		if _, err := s.db.Exec("CREATE TABLE " + s.table + "(id INTEGER PRIMARY KEY," + s.column + " TEXT NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		if s.initial != "" {
			if _, err := s.db.Exec(s.initial); err != nil {
				t.Fatal(err)
			}
		}
		api, err := engine.New(ctx, s.db, s.source.d, engine.Config{Resources: []engine.Resource{{Table: s.table, Fields: []string{"id", s.column}, Writable: []string{s.column}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Services = append(cfg.Services, gateway.Service{Name: s.name, Local: api})
	}
	h, err := gateway.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := request(t, h, "staff", `mutation {
		notes(insert:{id:1,body:"sorted out"}){id}
		tickets(where:{id:{eq:1}},update:{status:"resolved"}){id status}
	}`, nil)
	var res struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if err := json.Unmarshal([]byte(got), &res); err != nil || len(res.Errors) != 0 || string(res.Data) != `{"notes":[{"id":"1"}],"tickets":[{"id":"1","status":"resolved"}]}` {
		t.Fatal(got, err)
	}
	for _, s := range stores {
		if n := s.db.Stats().InUse; n != 0 {
			t.Fatal(s.name, n)
		}
		if err := s.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range stores {
		db := s.source.open(t)
		var value string
		if err := db.QueryRow("SELECT " + s.column + " FROM " + s.table + " WHERE id=1").Scan(&value); err != nil || value != s.committed {
			t.Fatal(s.name, value, err)
		}
		id := 1
		if s.name == "app" {
			id = 2
		}
		done := make(chan error, 1)
		go func() {
			_, err := db.Exec("UPDATE "+s.table+" SET "+s.column+"='closed' WHERE id=?", id)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(s.name, err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal(s.name, "write blocked after reopen")
		}
		if err := db.QueryRow("SELECT "+s.column+" FROM "+s.table+" WHERE id=?", id).Scan(&value); err != nil || value != "closed" {
			t.Fatal(s.name, value, err)
		}
	}
}
