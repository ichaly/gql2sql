package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func offerTables(t testing.TB, db *sql.DB) []engine.Resource {
	t.Helper()
	exec(t, db, "CREATE TABLE vendors(id INTEGER PRIMARY KEY,tenant VARCHAR(4),floor_price INTEGER)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE vendors") })
	exec(t, db, "CREATE TABLE offers(id INTEGER PRIMARY KEY,tenant VARCHAR(4),vendor_id INTEGER,price INTEGER,label VARCHAR(12), FOREIGN KEY(vendor_id) REFERENCES vendors(id))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE offers") })
	return []engine.Resource{
		{Table: "vendors", Tenant: "tenant", Fields: []string{"id", "floor_price"}},
		{Table: "offers", Tenant: "tenant", Fields: []string{"id", "vendor_id", "price", "label"}, Writable: []string{"label"}, Relations: map[string]string{"vendor": "vendor_id"}},
	}
}

func TestColumnComparison(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		resources := offerTables(t, db)
		exec(t, db, "INSERT INTO vendors VALUES(1,'A',5),(2,'A',NULL),(3,'B',500),(4,'A',8)")
		exec(t, db, `INSERT INTO offers VALUES(11,'A',1,4,'a'),(12,'A',1,7,'b'),(13,'A',NULL,6,'c'),(14,'A',3,2,'d'),
 (15,'A',2,0,'e'),(16,'A',1,NULL,'f'),(17,'B',1,3,'g'),(18,'A',4,5,'h'),(19,'A',4,25,'i')`)
		type deny struct{}
		type scope struct{}
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Resources: resources, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if key, ok := ctx.Value(deny{}).(string); ok && slices.Contains(a.Filters, key) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			g := engine.Grant{Tenant: "A"}
			if ctx.Value(scope{}) != nil && slices.Contains(a.Filters, "floor_price") {
				g.Match = map[string]any{"id": 1}
			}
			return g, nil
		}}
		api := setup(t, db, d, &cfg)
		ctx := t.Context()
		c := &counting{Runner: db}
		const same = "compare:{price:{lt:id}}"
		const via = "compare:{price:{via:{vendor:{lt:floorPrice}}}}"
		const joined = " FROM offers o LEFT JOIN vendors v ON v.id=o.vendor_id AND v.tenant='A' WHERE o.tenant='A' AND "
		const doc = `query($w:OffersWhere!,$a:ID){offers(where:$w,after:$a,orderBy:{id:asc}){id cursor}}`
		w := map[string]any{"compare": map[string]any{"price": map[string]any{"via": map[string]any{"vendor": map[string]any{"lt": "floorPrice"}}}}}
		read := func(doc string, vars map[string]any) []any {
			t.Helper()
			before := c.queries.Load()
			rows := success(t, api.ExecuteOn(ctx, c, doc, "", vars))["offers"].([]any)
			if c.queries.Load() != before+1 {
				t.Fatal("expected one SQL", doc)
			}
			return rows
		}
		for _, tc := range []struct{ filter, sql string }{
			{same, "o.price<o.id"},
			{"compare:{vendorId:{via:{vendor:{eq:id}}}}", "o.vendor_id=v.id"},
			{via, "o.price<v.floor_price"},
			{"not:{" + via + "}", "NOT(o.price<v.floor_price)"},
			{"or:[{" + via + "},{id:{gte:14}}]," + same, "(o.price<v.floor_price OR o.id>=14) AND o.price<o.id"},
			{"compare:{label:{eq:label}}", "o.label=o.label"},
		} {
			rows := read("{offers(where:{"+tc.filter+"},orderBy:{id:asc}){id}}", nil)
			checkWindowSQL(t, db, rows, "id", "SELECT o.id"+joined+tc.sql+" ORDER BY o.id")
		}
		rows := read(doc, map[string]any{"w": w})
		if len(rows) != 2 {
			t.Fatal(rows)
		}
		token := rows[0].(map[string]any)["cursor"]
		vars := map[string]any{"w": w, "a": token}
		if got := read(doc, vars); !reflect.DeepEqual(got, rows[1:]) {
			t.Fatal(got)
		}
		before := c.queries.Load()
		if r := api.ExecuteOn(context.WithValue(ctx, scope{}, true), c, doc, "", vars); len(r.Errors) == 0 {
			t.Fatal("old cursor accepted")
		}
		for _, key := range []string{"price", "floor_price", "vendor_id", "id", "vendor"} {
			if r := api.ExecuteOn(context.WithValue(ctx, deny{}, key), c, "{offers(where:{"+via+"}){label}}", "", nil); len(r.Errors) == 0 {
				t.Fatal(key, r)
			}
		}
		for _, filter := range []string{"{}", "{price:{lt:null}}", "{price:{lt:label}}", "{price:{in:id}}", "{price:{lt:missing}}", "{price:{lt:id,gt:id}}", "{price:{via:{}}}", "{price:{via:{vendor:{lt:tenant}}}}", "{price:{eq:id},id:{lt:price}}"} {
			if r := api.ExecuteOn(ctx, c, "{offers(where:{compare:"+filter+"}){id}}", "", nil); len(r.Errors) == 0 {
				t.Fatal(filter, r)
			}
		}
		if r := api.ExecuteOn(ctx, c, "{vendors(where:{compare:{id:{via:{offers:{eq:id}}}}}){id}}", "", nil); len(r.Errors) == 0 {
			t.Fatal(r)
		}
		if before != c.queries.Load() {
			t.Fatal("invalid comparison reached SQL")
		}
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := api.Subscribe(live, "subscription{offers(where:{"+via+"},orderBy:{id:asc}){id}}", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"offers":[{"id":"11"},{"id":"18"}]}`)
		exec(t, db, "UPDATE vendors SET floor_price=9 WHERE id=1")
		frame(t, stream, `{"offers":[{"id":"11"},{"id":"12"},{"id":"18"}]}`)
		cancel()
		frame(t, stream, "")
		success(t, api.Execute(ctx, `mutation{offers(where:{`+via+`},update:{label:"changed"},expectedCount:3){id}}`, "", nil))
		changed := read(`{offers(where:{label:{eq:"changed"}},orderBy:{id:asc}){id}}`, nil)
		checkWindowSQL(t, db, changed, "id", "SELECT o.id"+joined+"o.price<v.floor_price ORDER BY o.id")
		cfg.Resources[0].PartitionKey = "floor_price"
		guarded := setup(t, db, d, &cfg)
		before = c.queries.Load()
		if r := guarded.ExecuteOn(ctx, c, doc, "", map[string]any{"w": w}); len(r.Errors) == 0 || c.queries.Load() != before {
			t.Fatal(r)
		}
	})
}

// Keep selectivity, projection and the ordered result identical across operands.
func BenchmarkColumnComparison(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		cfg := engine.Config{Policy: policy, NumericScalars: true, Resources: offerTables(b, db)}
		exec(b, db, "INSERT INTO vendors VALUES(5,'A',5)")
		records := make([]string, 10000)
		for i := range records {
			records[i] = fmt.Sprintf("(%d,'A',5,%d,'a')", i+1, i%10)
		}
		exec(b, db, "INSERT INTO offers VALUES "+strings.Join(records, ","))
		api := setup(b, db, d, &cfg)
		ctx := context.WithValue(b.Context(), identity{}, "A")
		for _, tc := range []struct{ name, filter string }{
			{"literal", "price:{lt:5}"},
			{"column", "compare:{price:{lt:vendorId}}"},
			{"relation", "compare:{price:{via:{vendor:{lt:floorPrice}}}}"},
		} {
			b.Run(tc.name, func(b *testing.B) {
				doc := "{offers(where:{" + tc.filter + "},orderBy:{id:asc},limit:50){id}}"
				rows := success(b, api.Execute(ctx, doc, "", nil))["offers"].([]any)
				if len(rows) != 50 {
					b.Fatal(len(rows))
				}
				for i, row := range rows {
					if fmt.Sprint(row.(map[string]any)["id"]) != fmt.Sprint(i/5*10+i%5+1) {
						b.Fatal(i, row)
					}
				}
				count := &counting{Runner: db}
				b.ReportAllocs()
				for b.Loop() {
					success(b, api.ExecuteOn(ctx, count, doc, "", nil))
				}
				b.ReportMetric(float64(count.queries.Load())/float64(b.N), "SQL/op")
			})
		}
	})
}
