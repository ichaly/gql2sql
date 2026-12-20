package graphjintest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func checkConflictConstraints(t *testing.T, f fixture, d database, cases inventory) {
	const fn = "TestInsertOnConflictGetPreservesUnrelatedConstraintErrors"
	ctx := t.Context()
	var cause error
	api, err := engine.New(ctx, f.db, d.dialect, engine.Config{
		NumericScalars: true, Discovery: &engine.Discovery{},
		Policy:  func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		OnError: func(_ context.Context, err error) { cause = err },
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"id": 9000190, "name": strings.Repeat("x", 101)}
	doc, err := f.schema.explicit(cases.original(t, fn).query, vars)
	if err != nil {
		t.Fatal(err)
	}
	const control = " FROM categories WHERE id=9000190"
	r := api.Execute(ctx, doc, "", vars)
	if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" {
		t.Fatal(doc, r.Data, r.Errors, cause)
	}
	switch d.name {
	case "postgres":
		if e, ok := errors.AsType[*pgconn.PgError](cause); !ok || e.Code != "23514" || e.ConstraintName != "categories_name_check" {
			t.Fatal(cause)
		}
	case "mysql":
		if e, ok := errors.AsType[*mysql.MySQLError](cause); !ok || e.Number != 3819 || !strings.Contains(e.Message, "categories_chk_1") {
			t.Fatal(cause)
		}
	case "sqlite":
		if e, ok := errors.AsType[*sqlite.Error](cause); !ok || e.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK || !strings.Contains(e.Error(), "length(name) < 100") {
			t.Fatal(cause)
		}
	default:
		t.Fatal(d.name)
	}
	var n int
	if err = f.db.QueryRowContext(ctx, "SELECT count(*)"+control).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	t.Cleanup(func() {
		if _, err := f.db.Exec("DELETE" + control); err != nil {
			t.Error(err)
		}
	})
	for _, name := range []string{"stored", "ignored"} {
		vars["name"] = name
		r = api.Execute(ctx, doc, "", vars)
		got, err := json.Marshal(r.Data)
		if v := result(got, err, []byte(`{"categories":[{"id":9000190,"name":"stored"}]}`)); len(r.Errors) != 0 || v.status != "matched" {
			t.Fatal(v, r.Errors, string(got))
		}
		var stored string
		if err = f.db.QueryRowContext(ctx, "SELECT name"+control).Scan(&stored); err != nil || stored != "stored" {
			t.Fatal(stored, err)
		}
	}
	cases.verified(t, fn)
}

func checkConflictWinners(t *testing.T, f fixture, d database, cases inventory) {
	const stored = "TestInsertOnConflictGetReturnsStoredRowUnchanged"
	const concurrent = "TestInsertOnConflictGetHandlesConcurrentSQLiteWinner"
	const blocked = "TestInsertOnConflictGetRetriesPostgresStatementSnapshotRace"
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	exec := func(q string) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	cleanup := func(q string) {
		t.Cleanup(func() {
			if _, err := f.db.Exec(q); err != nil {
				t.Error(err)
			}
		})
	}
	table := "users"
	switch d.name {
	case "mysql":
		table = "conflict_users"
		exec("CREATE TABLE conflict_users LIKE users")
		cleanup("DROP TABLE conflict_users")
		exec("ALTER TABLE conflict_users MODIFY id BIGINT NOT NULL AUTO_INCREMENT")
		exec("CREATE TRIGGER reject_update BEFORE UPDATE ON conflict_users FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='unexpected update'")
		var err error
		f.api, err = engine.New(ctx, f.db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Name: "users", PublicName: "users", Table: table, Fields: []string{"id", "email", "full_name"}, Writable: []string{"email", "full_name"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		f.schema, err = discover(ctx, f.api)
		if err != nil {
			t.Fatal(err)
		}
	case "postgres":
		exec("SELECT setval(pg_get_serial_sequence('users','id'), MAX(id)+1,false) FROM users")
		exec("CREATE FUNCTION reject_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'unexpected update'; END $$")
		cleanup("DROP FUNCTION reject_update()")
		exec("CREATE TRIGGER reject_update BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION reject_update()")
		cleanup("DROP TRIGGER reject_update ON users")
	case "sqlite":
		exec("CREATE TRIGGER reject_update BEFORE UPDATE ON users BEGIN SELECT RAISE(ABORT,'unexpected update'); END")
		cleanup("DROP TRIGGER reject_update")
	}
	type row = map[string]any
	type request struct {
		doc  string
		vars row
	}
	prepare := func(fn, email, name string) request {
		vars := row{"email": email, "fullName": name}
		if fn != blocked {
			vars = row{"data": row{"email": email, "full_name": name}}
		}
		doc, err := f.schema.explicit(cases.original(t, fn).query, vars)
		if err != nil {
			t.Fatal(fn, err)
		}
		return request{doc, vars}
	}
	verify := func(email, name string, results ...*gql.Result) {
		t.Helper()
		var count, id int64
		var actual string
		err := f.db.QueryRowContext(ctx, "SELECT count(*),min(id),min(full_name) FROM "+table+" WHERE email='"+email+"'").Scan(&count, &id, &actual)
		if err != nil || count != 1 || id <= 0 {
			t.Fatal(count, id, actual, err)
		}
		if name == "" {
			if len(actual) != len("Candidate 0") || !strings.HasPrefix(actual, "Candidate ") || actual[len(actual)-1] < '0' || actual[len(actual)-1] > '5' {
				t.Fatal(actual)
			}
		} else if actual != name || name == "Committed Winner" && id != 9800100 {
			t.Fatal(id, actual)
		}
		want, _ := json.Marshal(row{"users": []row{{"id": id, "email": email, "full_name": actual}}})
		for _, r := range results {
			got, err := json.Marshal(r.Data)
			if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" {
				t.Fatal(v, r.Errors, string(got), string(want))
			}
		}
	}
	const first = "stored@example.invalid"
	const race = "race@example.invalid"
	const wait = "wait@example.invalid"
	if d.name != "mysql" {
		cleanup("DELETE FROM users WHERE email IN ('" + first + "','" + race + "','" + wait + "')")
	}
	for _, name := range []string{"Stored Name", "Submitted But Not Stored"} {
		q := prepare(stored, first, name)
		verify(first, "Stored Name", f.api.Execute(ctx, q.doc, "", q.vars))
	}
	cases.verified(t, stored)
	start := make(chan struct{})
	results := make([]*gql.Result, 6)
	var wg sync.WaitGroup
	for i := range results {
		q := prepare(concurrent, race, fmt.Sprintf("Candidate %d", i))
		wg.Go(func() { <-start; results[i] = f.api.Execute(ctx, q.doc, "", q.vars) })
	}
	close(start)
	wg.Wait()
	verify(race, "", results...)
	cases.verified(t, concurrent)
	q := prepare(blocked, wait, "Blocked Inserter")
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO "+table+"(id,email,full_name) VALUES(9800100,'"+wait+"','Committed Winner')"); err != nil {
		t.Fatal(err)
	}
	loser, err := f.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer loser.Close()
	var observed string
	prepared := make(chan struct{}, 1)
	switch d.name {
	case "postgres":
		observed = "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid()=ANY(pg_blocking_pids(pid)))"
	case "mysql":
		observed = "SELECT EXISTS(SELECT 1 FROM performance_schema.data_lock_waits w JOIN information_schema.innodb_trx t ON t.trx_id=w.blocking_engine_transaction_id WHERE t.trx_mysql_thread_id=connection_id())"
	case "sqlite":
		if err = loser.Raw(func(conn any) error {
			return conn.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(op sqlite.AuthorizerActionCode, a, _, _, _ string) sqlite.AuthorizerReturnCode {
				if op == sqlite.AuthInsert && a == table {
					select {
					case prepared <- struct{}{}:
					default:
					}
				}
				return sqlite.AuthorizerOK
			})
		}); err != nil {
			t.Fatal(err)
		}
		defer loser.Raw(func(conn any) error { return conn.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(nil) })
	}
	done := make(chan *gql.Result, 1)
	go func() { done <- f.api.ExecuteOn(ctx, loser, q.doc, "", q.vars) }()
waitForInsert:
	for {
		if observed != "" {
			var waiting bool
			if err = tx.QueryRowContext(ctx, observed).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
		}
		select {
		case <-prepared:
			select {
			case r := <-done:
				t.Fatal("insert did not wait", r.Errors)
			case <-time.After(25 * time.Millisecond):
			}
			break waitForInsert
		case r := <-done:
			t.Fatal("insert did not wait", r.Errors)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	verify(wait, "Committed Winner", <-done)
	cases.verified(t, blocked)
}
