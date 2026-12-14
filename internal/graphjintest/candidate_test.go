package graphjintest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	up "github.com/dosco/graphjin/core/v3"
	gql "github.com/gql-go/graphql"
)

// The original functions receive a fresh disposable database per invocation.
// Record whether the assertion actually went through the candidate engine;
// some upstream examples print their expected output on skipped dialects.
var db *sql.DB
var dbType string
var SpatialiteAvailable bool
var eventMu sync.Mutex

func auditEvent(event string) {
	path := os.Getenv("GRAPHJIN_CASE_AUDIT")
	if path == "" {
		return
	}
	eventMu.Lock()
	defer eventMu.Unlock()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		panic(err)
	}
	_, err = fmt.Fprintln(f, event)
	if err != nil {
		panic(err)
	}
	if err = f.Close(); err != nil {
		panic(err)
	}
}

func TestMain(m *testing.M) {
	dbType = os.Getenv("GRAPHJIN_CASE_DIALECT")
	if dbType != "" {
		driver := map[string]string{"sqlite": "sqlite3", "postgres": "pgx", "mysql": "mysql"}[dbType]
		var err error
		db, err = sql.Open(driver, os.Getenv("GRAPHJIN_CASE_DSN"))
		if err != nil {
			panic(err)
		}
	}
	code := m.Run()
	if db != nil {
		db.Close()
	}
	os.Exit(code)
}

// The upstream SQL oracle uses its own pool calls, outside this counter.
type queryCounter struct {
	engine.Runner
	statements int
}

func (my *queryCounter) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	my.statements++
	return my.Runner.QueryContext(ctx, q, args...)
}
func (my *queryCounter) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	my.statements++
	return my.Runner.ExecContext(ctx, q, args...)
}

type candidate struct {
	api    *engine.Engine
	schema clientSchema
	cancel context.CancelFunc
	life   context.Context
}

func newCandidate(conf *up.Config, pool *sql.DB, opts ...up.Option) (*candidate, error) {
	cfg := *conf
	cfg.DBType = ""
	cfg.Debug = false // Verbose upstream logging does not affect results.
	cfg.DisableAllowList = false
	cfg.DBSchemaPollDuration = 0
	cfg.SubsPollDuration = 0
	cfg.DefaultLimit = 0
	// Reject a host configuration that was never mapped. A false-positive
	// pass from running a role test with an unrestricted policy is worse than a gap.
	if len(opts) != 0 || !reflect.ValueOf(cfg).IsZero() {
		var keys []string
		for i := range reflect.ValueOf(cfg).NumField() {
			field := reflect.ValueOf(cfg).Field(i)
			if !field.IsZero() {
				keys = append(keys, reflect.TypeOf(cfg).Field(i).Name)
			}
		}
		reason := "unmapped upstream configuration: " + strings.Join(keys, ",")
		auditEvent(reason)
		return nil, errors.New(reason)
	}
	n := conf.DefaultLimit
	if n == 0 {
		n = 20
	}
	d := map[string]catalog.Dialect{"sqlite": sqlite.Dialect{}, "postgres": postgres.Dialect{}, "mysql": mysql.Dialect{}}[dbType]
	config := engine.Config{NumericScalars: true, DefaultLimit: n, Refresh: 20 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	if os.Getenv("GRAPHJIN_CASE_ADVENTUREWORKS") == "1" {
		scoped, err := postgres.WithSchemas(context.Background(), pool, "sales", "person", "production", "humanresources", "purchasing")
		if err != nil {
			return nil, err
		}
		d = scoped
		config.Discovery = &engine.Discovery{CompositeReads: true, TableRelationNames: true, Overrides: []engine.Resource{
			{Table: "person", Joins: map[string]engine.Join{"salesperson": {Column: "businessentityid", Table: "salesperson"}}},
			{Table: "businessentityaddress", Joins: map[string]engine.Join{"person": {Column: "businessentityid", Table: "person"}}},
		}}
	}
	e, err := engine.New(context.Background(), pool, d, config)
	if err != nil {
		return nil, err
	}
	s, err := discover(context.Background(), e)
	if err != nil {
		return nil, err
	}
	ctx, close := context.WithCancel(context.Background())
	return &candidate{e, s, close, ctx}, nil
}
func (my *candidate) Close() { my.cancel() }

func (my *candidate) prepare(ctx context.Context, q string, vars json.RawMessage) (string, map[string]any, error) {
	var v map[string]any
	if len(vars) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(vars))
		decoder.UseNumber()
		if err := decoder.Decode(&v); err != nil {
			return "", nil, err
		}
	}
	if os.Getenv("GRAPHJIN_CASE_LANE") == "explicit" {
		x, err := my.schema.explicit(q, v)
		if err != nil {
			return "", nil, err
		}
		q = x
		if id := ctx.Value(up.UserIDKey); id != nil && strings.Contains(q, "$user_id:") {
			if v == nil {
				v = map[string]any{}
			}
			v["user_id"] = id
		}
	}
	if path := os.Getenv("GRAPHJIN_CASE_DOCUMENTS"); path != "" {
		eventMu.Lock()
		defer eventMu.Unlock()
		out, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return "", nil, err
		}
		err = json.NewEncoder(out).Encode(map[string]any{"query": q, "variables": v})
		closeErr := out.Close()
		if err != nil || closeErr != nil {
			return "", nil, errors.Join(err, closeErr)
		}
	}
	return q, v, nil
}
func bridgeResult(r *gql.Result) (*up.Result, error) {
	if r == nil {
		return &up.Result{}, errors.New("missing result")
	}
	b, err := json.Marshal(r.Data)
	if len(r.Errors) > 0 {
		err = r.Errors[0]
	}
	if err == nil {
		auditEvent("result")
	}
	return &up.Result{Data: b}, err
}
func (my *candidate) GraphQL(c context.Context, q string, vars json.RawMessage, rc *up.RequestConfig) (*up.Result, error) {
	return my.GraphQLTx(c, nil, q, vars, rc)
}
func (my *candidate) GraphQLTx(c context.Context, tx *sql.Tx, q string, vars json.RawMessage, rc *up.RequestConfig) (*up.Result, error) {
	auditEvent("operation")
	if rc != nil {
		auditEvent("unmapped upstream request configuration")
		return &up.Result{}, errors.New("unmapped request configuration")
	}
	q, v, err := my.prepare(c, q, vars)
	if err != nil {
		return &up.Result{}, err
	}
	if os.Getenv("GRAPHJIN_CASE_ADVENTUREWORKS") == "1" {
		counter := &queryCounter{Runner: db}
		if tx != nil {
			counter.Runner = tx
		}
		result := my.api.ExecuteOn(c, counter, q, "", v)
		if len(result.Errors) == 0 && counter.statements != 1 {
			return &up.Result{}, fmt.Errorf("expected one data SQL statement, observed %d", counter.statements)
		}
		return bridgeResult(result)
	}
	if tx != nil {
		return bridgeResult(my.api.ExecuteOn(c, tx, q, "", v))
	}
	return bridgeResult(my.api.Execute(c, q, "", v))
}

func (my *candidate) GraphQLByName(_ context.Context, _ string, _ json.RawMessage, _ *up.RequestConfig) (*up.Result, error) {
	const reason = "unmapped upstream named document registry"
	auditEvent(reason)
	return &up.Result{}, errors.New(reason)
}

type member struct {
	Result chan *up.Result
	cancel context.CancelFunc
}

func (my *member) Unsubscribe() { my.cancel() }
func (my *candidate) Subscribe(c context.Context, q string, vars json.RawMessage, rc *up.RequestConfig) (*member, error) {
	auditEvent("operation")
	if rc != nil {
		auditEvent("unmapped upstream request configuration")
		return nil, errors.New("unmapped request configuration")
	}
	q, v, err := my.prepare(c, q, vars)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(c)
	stop := context.AfterFunc(my.life, cancel)
	ch, err := my.api.Subscribe(ctx, q, "", v)
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	m := &member{make(chan *up.Result), cancel}
	go func() {
		defer stop()
		defer cancel()
		defer close(m.Result)
		for r := range ch {
			resp, err := bridgeResult(r)
			if err != nil {
				auditEvent("subscription error: " + err.Error())
				return
			}
			select {
			case m.Result <- resp:
			case <-ctx.Done():
				return
			}
		}
	}()
	return m, nil
}

// The upstream examples call this Snowflake-only diagnostic after an error.
func logSnowflakeQueryFailure(*candidate, string, json.RawMessage, error) {}
