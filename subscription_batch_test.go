package gql2sql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

type pollConnector struct {
	d       driver.Driver
	dsn     string
	queries atomic.Int32
	active  atomic.Bool
	started chan int
	release chan struct{}
}

func (my *pollConnector) Driver() driver.Driver { return my.d }
func (my *pollConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := my.d.Open(my.dsn)
	if err != nil {
		return nil, err
	}
	return &pollConn{conn, my}, nil
}

type pollConn struct {
	driver.Conn
	counter *pollConnector
}

func (my *pollConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c := my.counter
	if c.active.Load() && strings.Contains(query, "feed_rows") {
		if c.queries.Add(1) == 1 {
			c.started <- len(args)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-c.release:
			}
		}
	}
	return my.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func TestSubscriptionBatch(t *testing.T) {
	testDatabases(t, func(t *testing.T, base *sql.DB, d catalog.Dialect) {
		driverName := t.Name()[strings.LastIndex(t.Name(), "/")+1:]
		synctest.Test(t, func(t *testing.T) {
			counter := &pollConnector{d: base.Driver(), dsn: map[string]string{"sqlite3": ":memory:", "pgx": os.Getenv("GQL2SQL_TEST_POSTGRES"), "mysql": os.Getenv("GQL2SQL_TEST_MYSQL")}[driverName], started: make(chan int, 1), release: make(chan struct{})}
			db := sql.OpenDB(counter)
			db.SetMaxOpenConns(1)
			defer db.Close()
			exec(t, db, "CREATE TABLE feed_rows(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),val SMALLINT)")
			defer exec(t, db, "DROP TABLE feed_rows")
			exec(t, db, "INSERT INTO feed_rows VALUES (1,'A',100),(2,'A',200),(3,'B',300),(4,'B',400)")
			const n = 8
			type subscriber struct{}
			var calls [n]atomic.Int32
			gate := make(chan struct{})
			ready := make(chan struct{}, n)
			cfg := engine.Config{Policy: policy, Refresh: 100 * time.Millisecond, Authenticate: func(ctx context.Context, _ engine.Runner) (context.Context, error) {
				i := ctx.Value(subscriber{}).(int)
				switch calls[i].Add(1) {
				case 1:
				case 2:
					ready <- struct{}{}
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-gate:
					}
					if i == 6 {
						return context.WithValue(ctx, identity{}, "B"), nil
					}
					if i == 7 {
						return nil, nil
					}
				default:
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return ctx, nil
			}}
			e := setup(t, db, d, &cfg)
			defer e.Retire()
			const doc = `subscription Changes($id:ID!){feedRows(id:$id){id val}}`
			view, err := e.WithDocuments([]string{doc})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			ids := [n]int{1, 2, 3, 4, 1, 3, 1, 1}
			var streams [n]<-chan *gql.Result
			var stop context.CancelFunc
			want := func(i, delta int) string {
				return fmt.Sprintf(`{"feedRows":[{"id":"%d","val":%d}]}`, ids[i], ids[i]*100+delta)
			}
			for i, id := range ids {
				tenant := "A"
				if id >= 3 {
					tenant = "B"
				}
				c := context.WithValue(context.WithValue(ctx, identity{}, tenant), subscriber{}, i)
				if i == 0 {
					c, stop = context.WithCancel(c)
					defer stop()
				}
				api := e
				if i%2 == 1 {
					api = view
				}
				streams[i], err = api.Subscribe(c, doc, "Changes", map[string]any{"id": id})
				if err != nil {
					t.Fatal(err)
				}
				frame(t, streams[i], want(i, 0))
			}
			for range n {
				select {
				case <-ready:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			exec(t, db, "UPDATE feed_rows SET val=val+1")
			counter.active.Store(true)
			close(gate)
			var binds int
			select {
			case binds = <-counter.started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			stop()
			frame(t, streams[0], "")
			close(counter.release)
			for i := 1; i <= 5; i++ {
				frame(t, streams[i], want(i, 1))
			}
			frame(t, streams[6], `{"feedRows":[]}`)
			select {
			case failure := <-streams[7]:
				if failure == nil || len(failure.Errors) != 1 || failure.Errors[0].Message != "session expired" {
					t.Fatal(failure)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// Four unique keys plus one reauthorized under a different tenant. Each binds ID, tenant and LIMIT.
			if count := counter.queries.Load(); count != 1 || binds != 5*3 {
				t.Fatalf("queries %d, parameters %d", count, binds)
			}
			cancel()
			for i := 1; i < n; i++ {
				frame(t, streams[i], "")
			}
			if n := db.Stats().InUse; n != 0 {
				t.Fatal(n)
			}
		})
	})
}

func TestSubscriptionFollowPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		counter := &pollConnector{d: database(t, "sqlite3", ":memory:").Driver(), dsn: ":memory:", started: make(chan int, 1), release: make(chan struct{})}
		close(counter.release)
		db := sql.OpenDB(counter)
		db.SetMaxOpenConns(1)
		defer db.Close()
		exec(t, db, "CREATE TABLE feed_rows(id INTEGER PRIMARY KEY,tenant_id TEXT)")
		exec(t, db, "INSERT INTO feed_rows VALUES(1,'A'),(2,'B'),(3,'A'),(4,'B'),(5,'A'),(6,'B')")
		type private struct{}
		e := setup(t, db, sqlite.Dialect{}, &engine.Config{Refresh: 100 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if ctx.Value(private{}) == true {
				g.Partition = "local"
			}
			return g, err
		}})
		defer e.Retire()
		plan, err := e.PrepareSubscription(t.Context(), `subscription{feedRows(follow:true,limit:1,orderBy:{id:asc}){id}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		start := func(tenant string, local bool) <-chan *gql.Result {
			stream, err := plan.Start(context.WithValue(context.WithValue(t.Context(), identity{}, tenant), private{}, local))
			if err != nil {
				t.Fatal(err)
			}
			return stream
		}
		a, b, c := start("A", false), start("B", false), start("A", true)
		frame(t, a, `{"feedRows":[{"id":"1"}]}`)
		frame(t, b, `{"feedRows":[{"id":"2"}]}`)
		frame(t, c, `{"feedRows":[{"id":"1"}]}`)
		counter.active.Store(true)
		for i := range 2 {
			frame(t, a, fmt.Sprintf(`{"feedRows":[{"id":"%d"}]}`, 3+2*i))
			frame(t, b, fmt.Sprintf(`{"feedRows":[{"id":"%d"}]}`, 4+2*i))
			frame(t, c, fmt.Sprintf(`{"feedRows":[{"id":"%d"}]}`, 3+2*i))
			if got := counter.queries.Load(); int(got) != (i+1)*2 {
				t.Fatal(got)
			}
		}
		e.Retire()
		for _, s := range []<-chan *gql.Result{a, b, c} {
			frame(t, s, "")
		}
	})
}
