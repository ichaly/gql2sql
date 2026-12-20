package gql2sql_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/dialect/postgres"
)

// TestPostgresSoak covers HTTP serialization, tenant filtering, the connection
// pool and concurrent reads. Run against a disposable PostgreSQL database.
func TestPostgresSoak(t *testing.T) {
	dsn, duration := os.Getenv("GQL2SQL_TEST_POSTGRES"), os.Getenv("GQL2SQL_SOAK")
	if dsn == "" || duration == "" {
		t.Skip("requires disposable PostgreSQL and GQL2SQL_SOAK duration")
	}
	period, err := time.ParseDuration(duration)
	if err != nil || period <= 0 {
		t.Fatal("invalid duration")
	}
	db := database(t, "pgx", dsn)
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	exec(t, db, "CREATE TABLE soak_products(id integer primary key,tenant text not null,name text not null)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE soak_products") })
	exec(t, db, "CREATE INDEX soak_tenant_key ON soak_products(tenant,id)")
	exec(t, db, "INSERT INTO soak_products SELECT n,'tenant'||(n%16),'item'||n FROM generate_series(1,100000) n")
	exec(t, db, "ANALYZE soak_products")
	c := configured()
	c.OnError = func(_ context.Context, err error) { t.Log(err) }
	c.Resources[0].Table = "soak_products"
	c.StripTablePrefixes = []string{"soak_"}
	e := setup(t, db, postgres.Dialect{}, c)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, r.Header.Get("X-Test-Tenant"))))
	}))
	defer srv.Close()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 16
	transport.MaxConnsPerHost = 16
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	client.Timeout = 10 * time.Second
	var samples []time.Duration
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := time.Now()
	deadline := start.Add(period)
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tenant := fmt.Sprintf("tenant%d", worker)
			var local []time.Duration
			for time.Now().Before(deadline) {
				after := (worker*6217 + len(local)*113) % 90000
				query := fmt.Sprintf(`{"query":"query($after:ID){products(limit:50,after:$after){id name}}","variables":{"after":"%d"}}`, after)
				req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL, strings.NewReader(query))
				if err != nil {
					t.Error(err)
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Test-Tenant", tenant)
				began := time.Now()
				res, err := client.Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				var reply struct {
					Data struct {
						Products []struct {
							ID   string
							Name string
						}
					}
					Errors []any
				}
				err = json.NewDecoder(res.Body).Decode(&reply)
				_, drainErr := io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if drainErr != nil {
					t.Error(drainErr)
					return
				}
				if err != nil || res.StatusCode != 200 || len(reply.Errors) != 0 || len(reply.Data.Products) != 50 {
					t.Errorf("bad response: status %d, rows %d, errors %v, decode %v", res.StatusCode, len(reply.Data.Products), reply.Errors, err)
					return
				}
				first := after + 1 + (worker+15-after%16)%16
				for i, row := range reply.Data.Products {
					id, err := strconv.Atoi(row.ID)
					if err != nil || id%16 != worker || id != first+i*16 || row.Name != "item"+row.ID {
						t.Errorf("invalid row for tenant %d", worker)
						return
					}
				}
				local = append(local, time.Since(began))
			}
			mu.Lock()
			samples = append(samples, local...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(samples) == 0 {
		t.Fatal("no samples")
	}
	elapsed := time.Since(start)
	slices.Sort(samples)
	p := func(q int) time.Duration { return samples[(len(samples)-1)*q/100] }
	t.Logf("100k rows / 16 tenants / 16 clients / %d requests in %v / %.0f req/s / p50 %v / p95 %v / p99 %v", len(samples), elapsed, float64(len(samples))/elapsed.Seconds(), p(50), p(95), p(99))
	if value := os.Getenv("GQL2SQL_P95_BUDGET"); value != "" {
		budget, err := time.ParseDuration(value)
		if err != nil || p(95) > budget {
			t.Fatalf("p95 %v exceeds budget %s", p(95), value)
		}
	}
}
