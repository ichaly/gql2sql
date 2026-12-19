package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	up "github.com/dosco/graphjin/core/v3"
	gql "github.com/gql-go/graphql"
)

// The original partition suite is PostgreSQL-only. Replay its documents
// against all seed databases without changing the upstream assertion scope.
func checkPartitions(t *testing.T, db *sql.DB, dialect catalog.Dialect, cases inventory) {
	ctx := t.Context()
	rows, err := db.QueryContext(ctx, "SELECT id FROM users WHERE created_at<'2100-01-01' ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var users []map[string]int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		users = append(users, map[string]int{"id": id})
	}
	if err := rows.Err(); err != nil || len(users) != 100 {
		t.Fatal(err, len(users))
	}
	checkAnalyticsPages(t, db, dialect, cases, users)
	for _, tc := range []struct{ key, missing, allowed string }{
		{"created_at", "PartitionRequiredNoFilter", "PartitionSuppliedSucceeds"},
		{"", "ImplicitPartitionFromCreatedAt", "UnrestrictedBypassesImplicitTemporal"},
		{engine.NoPartition, "", "PartitionNoneConfigAllowsUnfiltered"},
	} {
		type reporter struct{}
		cfg := engine.Config{Analytics: true, NumericScalars: true, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "users", PartitionKey: tc.key}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			return engine.Grant{AllowUnboundedRead: a.Unrestricted && ctx.Value(reporter{}) == true}, nil
		}}
		api, err := engine.New(ctx, db, dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		root, _ := findField(schema["Query"].Fields, "users")
		if _, ok := findField(root.Args, "unrestricted"); ok != (tc.key == "") {
			t.Fatal(tc.key, root.Args)
		}
		run := func(suffix string, authorized bool) *gql.Result {
			fn := "TestAnalyticsMode_" + suffix
			op := explicitSample(t, schema, cases, fn)
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(context.WithValue(ctx, reporter{}, authorized), c, op.query, "", op.vars)
			if authorized {
				got, _ := json.Marshal(r.Data)
				want, _ := json.Marshal(map[string]any{"users": users})
				if len(r.Errors) != 0 || c.statements != 1 || result(got, nil, want).status != "matched" {
					t.Fatal(fn, r.Errors, c.statements, string(got))
				}
			} else if len(r.Errors) != 1 || r.Data != nil || c.statements != 0 {
				t.Fatal(fn, r.Errors, c.statements)
			}
			return r
		}
		if tc.missing != "" {
			msg := run(tc.missing, false).Errors[0].Message
			if msg != "users requires a partition filter on createdAt (created_at)" {
				t.Fatal(tc.missing, msg)
			}
		}
		if tc.key == "" {
			if msg := run(tc.allowed, false).Errors[0].Message; msg != "access denied" {
				t.Fatal(msg)
			}
		}
		run(tc.allowed, true)
		cases.verified(t, "TestAnalyticsMode_"+tc.allowed)
		if tc.missing != "" {
			cases.verified(t, "TestAnalyticsMode_"+tc.missing)
		}
	}
}

// runUsersQuery is shared by four upstream tests. Apply the same document
// to the project's default and to the page sizes chosen by the fixture.
func checkAnalyticsPages(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory, users []map[string]int) {
	ctx := t.Context()
	type row = map[string]any
	// The pinned host resolves a database override before building an engine.
	// Keep both instances live and re-read the default after the override.
	var normal, reporting *engine.Engine
	for _, tc := range []struct {
		suffix      string
		size, count int
		analytics   bool
	}{
		{"OffReturns20", 0, 50, false},
		{"ExplicitFalseReturns20", 20, 20, false},
		{"CustomDefaultLimit", 7, 7, false},
		{"OnReturnsAll", 0, 100, true},
	} {
		cfg := engine.Config{DefaultLimit: tc.size, NumericScalars: true, Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		if tc.size == 0 {
			host := up.Config{AnalyticsMode: !tc.analytics, Databases: map[string]up.DatabaseConfig{up.DefaultDBName: {AnalyticsMode: &tc.analytics}}}
			cfg.Analytics = host.EffectiveAnalyticsMode(up.DefaultDBName)
			if host.EffectiveAnalyticsMode("unconfigured") == tc.analytics {
				t.Fatal("lost inherited analytics mode")
			}
		}
		if cfg.Analytics {
			cfg.Discovery.Overrides = []engine.Resource{{Table: "users", PartitionKey: engine.NoPartition}}
		}
		api, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		op := explicitSample(t, schema, cases, "runUsersQuery")
		fn := "TestAnalyticsMode_" + tc.suffix
		checkListResult(t, db, api, fn, op.query, op.vars, row{"users": users[:tc.count]})
		cases.verified(t, fn)
		switch tc.suffix {
		case "OffReturns20":
			normal = api
		case "ExplicitFalseReturns20":
			checkNestedPage(t, db, api, schema, cases)
		case "OnReturnsAll":
			reporting = api
			const group = "TestAnalyticsMode_SingleAggregateQuery"
			op := explicitSample(t, schema, cases, group)
			rows, err := db.QueryContext(ctx, "SELECT disabled,COUNT(id) FROM users GROUP BY disabled ORDER BY disabled")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var groups []row
			total := 0
			for rows.Next() {
				var disabled bool
				var n int
				if err := rows.Scan(&disabled, &n); err != nil {
					t.Fatal(err)
				}
				total += n
				groups = append(groups, row{"disabled": disabled, "count_id": n})
			}
			if rows.Err() != nil || len(groups) != 2 || total != len(users) {
				t.Fatal(rows.Err(), groups)
			}
			checkListResult(t, db, api, group, op.query, op.vars, row{"users": groups})
			cases.verified(t, group)
		}
	}
	const fn = "TestAnalyticsMode_PerDBOverride"
	doc := cases.original(t, "runUsersQuery").query
	for _, instance := range []struct {
		api *engine.Engine
		n   int
	}{{normal, 50}, {reporting, 100}, {normal, 50}} {
		checkListResult(t, db, instance.api, fn, doc, nil, row{"users": users[:instance.n]})
	}
	cases.verified(t, fn)
}

func checkNestedPage(t *testing.T, db *sql.DB, api *engine.Engine, schema clientSchema, cases inventory) {
	const fn = "TestAnalyticsMode_OffNestedHasImplicitLimit"
	op := explicitSample(t, schema, cases, fn)
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Give two parents more than a page each. A global child limit must fail.
	if _, err := tx.ExecContext(ctx, "UPDATE products SET owner_id=CASE WHEN id<=25 THEN 1 ELSE 2 END WHERE id<=50"); err != nil {
		t.Fatal(err)
	}
	const control = `SELECT u.id,p.id FROM (SELECT id FROM users ORDER BY id LIMIT 20) u
 LEFT JOIN (SELECT owner_id,id,ROW_NUMBER() OVER(PARTITION BY owner_id ORDER BY id) AS rn FROM products) p
 ON p.owner_id=u.id AND p.rn<=20 ORDER BY u.id,p.id`
	rows, err := tx.QueryContext(ctx, control)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type item = map[string]int
	type user struct {
		ID       int    `json:"id"`
		Products []item `json:"products"`
	}
	var users []user
	for rows.Next() {
		var id int
		var product *int
		if err := rows.Scan(&id, &product); err != nil {
			t.Fatal(err)
		}
		if len(users) == 0 || users[len(users)-1].ID != id {
			users = append(users, user{id, []item{}})
		}
		if product != nil {
			u := &users[len(users)-1]
			u.Products = append(u.Products, item{"id": *product})
		}
	}
	if rows.Err() != nil || len(users) != 20 || len(users[0].Products) != 20 || len(users[1].Products) != 20 {
		t.Fatal(rows.Err(), users)
	}
	checkListResult(t, tx, api, fn, op.query, op.vars, map[string]any{"users": users})
	cases.verified(t, fn)
}

// The upstream MySQL compiler disallows subscription variables. The project
// uses the same typed arguments and page bounds for both operation kinds.
func checkCompilerPages(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	const prefix = "core/internal/"
	limits := compilerDocuments(t, cases, prefix+"qcode/limit_set_test.go", 3)
	vars := compilerDocuments(t, cases, prefix+"qcode/limit_variable_mysql_test.go", 3)
	sqlVars := compilerDocuments(t, cases, prefix+"psql/limit_variable_mysql_test.go", 1)
	type row = map[string]any
	var scope atomic.Value
	all := engine.Grant{}
	scope.Store(all)
	api, err := engine.New(t.Context(), f.db, d, engine.Config{
		NumericScalars: true, DefaultLimit: 20, MaxLimit: 20, Refresh: 20 * time.Millisecond,
		Resources: []engine.Resource{{Table: "products", Fields: []string{"id", "price"}}, {Table: "users", Fields: []string{"id"}}},
		Policy: func(context.Context, engine.Access) (engine.Grant, error) {
			return scope.Load().(engine.Grant), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), api)
	if err != nil {
		t.Fatal(err)
	}
	control := compilerRows(t, f.db)
	for _, tc := range []struct {
		doc, table, order string
		n, off            int
		args              row
	}{
		{limits[23], "products", "id", 20, 0, nil},
		{limits[24], "products", "price DESC,id", 1, 0, nil},
		{limits[25], "products", "price ASC,id", 3, 0, nil},
		{vars[27], "users", "id", 4, 23, row{"limit": 4, "off": 23}},
		{sqlVars[14], "products", "id", 20, 27, row{"limit": 50, "off": 27}},
		{vars[36], "users", "id", 3, 0, row{"limit": 3}},
		{vars[37], "users", "id", 5, 26, row{"off": 26}},
	} {
		t.Run(tc.doc, func(t *testing.T) {
			doc, err := schema.explicit(strings.Replace(tc.doc, "first:", "limit:", 1), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			page := func(where string, count int) row {
				q := fmt.Sprintf("SELECT id FROM %s %s ORDER BY %s LIMIT %d OFFSET %d", tc.table, where, tc.order, tc.n, tc.off)
				return row{tc.table: control(q, count, "id")}
			}
			want := page("", tc.n)
			if !strings.HasPrefix(tc.doc, "subscription") {
				checkListResult(t, f.db, api, tc.doc, doc, tc.args, want)
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer scope.Store(all)
			defer cancel()
			stream, err := api.Subscribe(ctx, doc, "", tc.args)
			if err != nil {
				t.Fatal(err)
			}
			checkFrame(t, ctx, stream, want)
			// The caller owns the input map. A refresh must retain the original
			// page bounds but apply the current row grant before slicing.
			for key := range tc.args {
				tc.args[key] = 1
			}
			scope.Store(engine.Grant{Match: row{"id": engine.ReadRanges{{Min: 2, Max: 29}}}})
			checkFrame(t, ctx, stream, page("WHERE id BETWEEN 2 AND 29", min(tc.n, 28-tc.off)))
			scope.Store(engine.Grant{Match: row{"id": engine.ReadRanges{}}})
			checkFrame(t, ctx, stream, page("WHERE 1=0", 0))
			scope.Store(all)
			checkFrame(t, ctx, stream, want)
			stopStream(t, cancel, stream)
		})
	}
}

// GraphJin TestDiscovery/EnrichmentForSeededTable. Sample and measure
// through ordinary authorized roots, never through administrative access.
func checkDiscoveryProfile(t *testing.T, db *sql.DB, d catalog.Dialect) {
	type restricted struct{}
	type row = map[string]any
	ctx := t.Context()
	api, err := engine.New(ctx, db, d, engine.Config{
		NumericScalars: true, Resources: []engine.Resource{{Name: "Product", Table: "products", Fields: []string{"id", "name", "price"}, Sums: []string{"price"}}},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(restricted{}) != nil {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{MatchAny: []row{{"id": 2}, {"id": 7}, {"id": 15}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	const scope = " FROM products WHERE id IN (2,7,15)"
	var count int
	var low, high, avg float64
	if err = db.QueryRowContext(ctx, "SELECT COUNT(price),MIN(price),MAX(price),AVG(price)"+scope).Scan(&count, &low, &high, &avg); err != nil || count != 3 || low >= high {
		t.Fatal(err, count, low, high)
	}
	rows, err := db.QueryContext(ctx, "SELECT id,name,price"+scope+" ORDER BY id LIMIT 2")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var samples []row
	for rows.Next() {
		var id int
		var name string
		var price float64
		if err = rows.Scan(&id, &name, &price); err != nil {
			t.Fatal(err)
		}
		samples = append(samples, row{"id": id, "name": name, "price": price})
	}
	if rows.Err() != nil || len(samples) != 2 {
		t.Fatal(rows.Err(), samples)
	}
	for doc, want := range map[string][]row{
		`{products(limit:2,orderBy:{id:asc}){id name price}}`: samples,
		`{products{countPrice minPrice maxPrice avgPrice}}`:   {{"countPrice": count, "minPrice": low, "maxPrice": high, "avgPrice": avg}},
	} {
		checkListResult(t, db, api, "EnrichmentForSeededTable", doc, nil, row{"products": want})
		checkDenied(t, api, context.WithValue(ctx, restricted{}, true), db, doc, nil, 0)
	}
}
