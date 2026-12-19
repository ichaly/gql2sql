package graphjintest

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise the server side of the CLI examples over a real SSE connection.
// SQL controls run on the same one-connection pool as the subscription.
func TestServiceStream(t *testing.T) {
	cases := checkedInventory(t)
	cli := compilerDocuments(t, cases, "cmd/subscribe_test.go", 3)
	compilerDatabases(t, cases, "cmd/subscribe_live_test.go", 1, func(t *testing.T, db *sql.DB, d database, live map[int]string) {
		cfg := exampleConfig("stream_")
		cfg.Refresh = 20 * time.Millisecond
		addAgentTables(t, db, &cfg,
			agentFixture{"chats", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),body VARCHAR(12)", "(1,'A','first'),(3,'B','hidden')", "id body"},
			agentFixture{"users", "id INTEGER PRIMARY KEY,tenant VARCHAR(2)", "(1,'A'),(3,'B')", "id"})
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			doc, root, fields, tail, change string
			status                          int
		}{
			{cli[167], "invalid", "", "", "", http.StatusBadRequest},
			{live[133], "chats", "id body", "ORDER BY id DESC LIMIT 1", "INSERT INTO stream_chats VALUES(2,'A','msg 2')", http.StatusOK},
			{cli[80], "users", "id", "", "UPDATE stream_users SET id=2 WHERE tenant='A'", http.StatusOK},
		} {
			t.Run(tc.root, func(t *testing.T) {
				finished := make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					api.ServeHTTP(w, r)
					close(finished)
				}))
				defer srv.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
				defer cancel()
				q := tc.doc
				if tc.status == http.StatusOK {
					var err error
					q, err = schema.explicit(tc.doc, nil)
					if err != nil {
						t.Fatal(err)
					}
				}
				body, _ := json.Marshal(map[string]string{"query": q})
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Accept", "text/event-stream")
				req.Header.Set("Content-Type", "application/json")
				res, err := srv.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				if res.StatusCode != tc.status {
					t.Fatal(q, res.Status)
				}
				if tc.status != http.StatusOK {
					raw, err := io.ReadAll(res.Body)
					if err != nil || !bytes.Contains(raw, []byte(`Cannot query field "x"`)) || bytes.Contains(raw, []byte("event: next")) {
						t.Fatal(err, string(raw))
					}
				} else {
					if res.Header.Get("Content-Type") != "text/event-stream" {
						t.Fatal(res.Header)
					}
					reader := bufio.NewReader(res.Body)
					event := func(name string, want any) {
						t.Helper()
						expected, _ := json.Marshal(want)
						for _, line := range []string{"event: " + name + "\n", "data: " + string(expected) + "\n", "\n"} {
							got, err := reader.ReadString('\n')
							if err != nil || got != line {
								t.Fatalf("%v got %q want %q", err, got, line)
							}
						}
					}
					for i := range 2 {
						if i == 1 {
							if _, err := db.ExecContext(ctx, tc.change); err != nil {
								t.Fatal(err)
							}
						}
						rows := exampleRows(t, db, tc.fields, "stream_"+tc.root+" r WHERE tenant='A' "+tc.tail, 1)
						event("next", map[string]any{"data": map[string]any{tc.root: rows}})
					}
					if tc.root == "users" {
						api.Retire()
						event("complete", struct{}{})
						if _, err := reader.ReadByte(); err != io.EOF {
							t.Fatal("expected end of stream", err)
						}
					} else {
						cancel()
					}
				}
				select {
				case <-finished:
				case <-time.After(2 * time.Second):
					t.Fatal("SSE handler did not exit")
				}
			})
		}
	})
}

// Aggregate snapshots need no row cursor. Scheduling and threshold crossing
// are owned by the host that consumes the query or subscription.
func TestServiceMetric(t *testing.T) {
	cases := checkedInventory(t)
	routine := compilerDocuments(t, cases, "serv/watch_routine_test.go", 5)
	seed := compilerDocuments(t, cases, "serv/watch_seed_test.go", 1)
	compilerDatabases(t, cases, "serv/metric_watch_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := exampleConfig("metric_")
		cfg.Refresh = 20 * time.Millisecond
		addAgentTables(t, db, &cfg,
			agentFixture{"orders", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),status VARCHAR(8)", "(1,'A','open'),(2,'A','closed'),(3,'B','open')", "id status"},
			agentFixture{"users", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),name VARCHAR(8)", "(1,'A','Ada')", "id name"})
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		explicit := func(doc string) string {
			t.Helper()
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(doc, err)
			}
			return q
		}
		count := func(condition string) map[string]any {
			return map[string]any{"orders": compilerRows(t, db)("SELECT COUNT(id) FROM metric_orders WHERE tenant='A' "+condition, 1, "count_id")}
		}
		for _, doc := range []string{docs[217], routine[26], routine[145], routine[243]} {
			checkListResult(t, db, api, doc, explicit(doc), nil, count("AND status='open'"))
		}
		for _, doc := range []string{routine[396], docs[269]} {
			if msg := rejectDocument(t, db, api, doc); !strings.Contains(msg, "nope") {
				t.Fatal(msg)
			}
		}
		if msg := rejectDocument(t, db, api, explicit(docs[267])); msg != "expected a query or mutation" {
			t.Fatal(msg)
		}
		if _, err := api.PrepareSubscription(t.Context(), seed[170], "", nil); err == nil || err.Error() != "expected subscription" {
			t.Fatal(err)
		}
		q := strings.NewReplacer("subscription w {", "subscription w($cursor:ID) {", "first:", "limit:", " users_cursor", "").Replace(routine[392])
		plan, err := api.PrepareSubscription(t.Context(), q, "", nil)
		if err != nil || plan.Field != "users" {
			t.Fatal(plan, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		stream, err := api.Subscribe(ctx, explicit(docs[279]), "aggSub", nil)
		if err != nil {
			t.Fatal(err)
		}
		checkFrame(t, ctx, stream, count(""))
		for _, stmt := range []string{"DELETE FROM metric_orders WHERE tenant='A'", "INSERT INTO metric_orders VALUES(4,'A','open')"} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
			checkFrame(t, ctx, stream, count(""))
		}
		stopStream(t, cancel, stream)
	})
}
