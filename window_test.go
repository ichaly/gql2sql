package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestWindowFields(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE readings(id INTEGER PRIMARY KEY,tenant VARCHAR(4),sensor INTEGER,reading INTEGER,stamp INTEGER NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE readings") })
		exec(t, db, "INSERT INTO readings VALUES(1,'A',1,8,1),(2,'A',1,8,1),(3,'B',1,99,2),(4,'A',2,12,1),(5,'A',1,4,3),(6,'A',1,NULL,4),(7,'A',1,20,0)")
		fields := map[string]engine.Computed{}
		for _, fn := range []string{"rowNumber", "rank", "denseRank", "previous", "next", "first", "last", "sum", "count", "max", "min", "avg"} {
			w := &engine.Window{Function: fn, PartitionBy: []string{"sensor"}, OrderBy: []engine.WindowOrder{{Column: "stamp"}}}
			switch fn {
			case "rank", "denseRank":
				w.OrderBy = []engine.WindowOrder{{Column: "reading", Descending: true}}
			case "avg", "max", "min", "count":
				w.Frame = &engine.WindowFrame{Start: new(-1), End: new(0)}
			}
			fields[fn+"Value"] = engine.Computed{Column: "reading", Description: fn, Window: w}
		}
		frame := &engine.WindowFrame{Start: new(-1), End: new(1), Range: true}
		for name, w := range map[string]*engine.Window{
			"band":   {Function: "sum", Frame: frame},
			"ties":   {Function: "count", Frame: &engine.WindowFrame{Start: new(0), End: new(0), Range: true}},
			"ahead":  {Function: "max", Frame: &engine.WindowFrame{Start: new(1)}},
			"behind": {Function: "last", Frame: &engine.WindowFrame{End: new(-1)}},
			"around": {Function: "sum", Frame: &engine.WindowFrame{Start: new(-1), End: new(1)}},
		} {
			w.PartitionBy = []string{"sensor"}
			w.OrderBy = []engine.WindowOrder{{Column: "stamp"}}
			fields[name] = engine.Computed{Column: "reading", Description: name, Window: w}
		}
		order := []engine.WindowOrder{{Column: "stamp"}, {Column: "sensor", Descending: true}, {Column: "reading", Descending: true}}
		for _, fn := range []string{"rank", "rowNumber", "sum", "previous"} {
			fields[fn+"Ordered"] = engine.Computed{Column: "reading", Description: fn, Window: &engine.Window{Function: fn, OrderBy: order}}
		}
		type denied struct{}
		cfg := engine.Config{Resources: []engine.Resource{{Table: "readings", Tenant: "tenant", Fields: []string{"id", "sensor", "reading", "stamp"}, Sums: []string{"reading"}, Computed: fields}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if key, _ := ctx.Value(denied{}).(string); key != "" && (slices.Contains(a.Reads, key) || key == "measure" && slices.Contains(a.Measures, "reading")) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		api := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		*frame.Start = 100 // Bound values were compiled during schema construction.
		const selectFields = "id rowNumberValue rankValue denseRankValue previousValue nextValue firstValue lastValue sumValue countValue minValue maxValue avgValue band ties ahead behind around"
		const query = "{readings(where:{id:{lt:7}},orderBy:{id:asc},offset:1){" + selectFields + "}}"
		schema, err := api.Introspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for name := range fields {
			if !strings.Contains(string(schema), `"name":"`+name+`"`) {
				t.Fatal(name)
			}
		}
		count := &counting{Runner: db}
		trace := &recordQuery{Runner: count}
		data := success(t, api.ExecuteOn(ctx, trace, query, "", nil))["readings"].([]any)
		if strings.Contains(trace.query, d.Quote("stamp")+" IS NULL") || !strings.Contains(trace.query, d.Quote("reading")+" IS NULL") {
			t.Fatal(trace.query)
		}
		if count.queries.Load() != 1 || len(data) != 4 {
			t.Fatal(data, count.queries.Load())
		}
		checkWindowSQL(t, db, data, selectFields, `SELECT id, ROW_NUMBER() OVER seqw, RANK() OVER scores, DENSE_RANK() OVER scores,
 LAG(reading) OVER seqw, LEAD(reading) OVER seqw, FIRST_VALUE(reading) OVER wholew, LAST_VALUE(reading) OVER wholew,
 SUM(reading) OVER seqw, COUNT(reading) OVER trail, MIN(reading) OVER trail, MAX(reading) OVER trail, AVG(reading) OVER trail,
 SUM(reading) OVER (PARTITION BY sensor ORDER BY stamp RANGE BETWEEN 1 PRECEDING AND 1 FOLLOWING),
 COUNT(reading) OVER (PARTITION BY sensor ORDER BY stamp RANGE BETWEEN CURRENT ROW AND CURRENT ROW),
 MAX(reading) OVER (PARTITION BY sensor ORDER BY stamp,id ROWS BETWEEN 1 FOLLOWING AND UNBOUNDED FOLLOWING),
 LAST_VALUE(reading) OVER (PARTITION BY sensor ORDER BY stamp,id ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),
 SUM(reading) OVER (PARTITION BY sensor ORDER BY stamp,id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING)
 FROM readings WHERE tenant='A' AND id<7
 WINDOW seqw AS (PARTITION BY sensor ORDER BY stamp,id),
 scores AS (PARTITION BY sensor ORDER BY CASE WHEN reading IS NULL THEN 1 ELSE 0 END,reading DESC),
 wholew AS (PARTITION BY sensor ORDER BY stamp,id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING),
 trail AS (PARTITION BY sensor ORDER BY stamp,id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW)
 ORDER BY id LIMIT 10 OFFSET 1`)
		for _, key := range []string{"sensor", "stamp", "reading", "id", "measure", "sumValue"} {
			if r := api.ExecuteOn(context.WithValue(ctx, denied{}, key), count, "{readings{sumValue}}", "", nil); len(r.Errors) == 0 {
				t.Fatal(key, r.Data)
			}
		}
		for _, doc := range []string{"{readings(after:1,offset:1){sumValue}}", "{readings(id:1){sumValue cursor}}", "{readings{countRows rankValue}}"} {
			if r := api.ExecuteOn(ctx, count, doc, "", nil); len(r.Errors) == 0 {
				t.Fatal(doc, r.Data)
			}
		}
		if count.queries.Load() != 1 {
			t.Fatal(count.queries.Load())
		}
		t.Run("multi-column", func(t *testing.T) {
			exec(t, db, "INSERT INTO readings VALUES(8,'A',1,NULL,1),(9,'A',1,11,1)")
			saved := order[1]
			order[1].Column = "tenant"
			defer func() { order[1] = saved }()
			const cols = "id rankOrdered rowNumberOrdered sumOrdered previousOrdered"
			const doc = "{readings(orderBy:{id:asc}){" + cols + "}}"
			checkSpecClient(t, api, map[string][]string{"multi": {"", "", doc, "{}"}}, "multi")
			before := count.queries.Load()
			rows := success(t, api.ExecuteOn(ctx, count, doc, "", nil))["readings"].([]any)
			if len(rows) != 8 || count.queries.Load() != before+1 {
				t.Fatal(rows)
			}
			checkWindowSQL(t, db, rows, cols, `SELECT id,RANK() OVER peersw,ROW_NUMBER() OVER seqw,SUM(reading) OVER seqw,LAG(reading) OVER seqw
 FROM readings WHERE tenant='A'
 WINDOW peersw AS (ORDER BY stamp,sensor IS NULL,sensor DESC,reading IS NULL,reading DESC),
 seqw AS (ORDER BY stamp,sensor IS NULL,sensor DESC,reading IS NULL,reading DESC,id)
 ORDER BY id`)
			if r := api.ExecuteOn(context.WithValue(ctx, denied{}, "sensor"), count, "{readings{rankOrdered}}", "", nil); len(r.Errors) == 0 || count.queries.Load() != before+1 {
				t.Fatal("unapproved secondary key", r)
			}
		})
		for _, w := range []engine.Window{
			{Function: "rank", OrderBy: []engine.WindowOrder{{Column: "stamp"}, {Column: "stamp", Descending: true}}},
			{Function: "rank", OrderBy: []engine.WindowOrder{{Column: "stamp"}, {Column: "tenant"}}},
			{Function: "rank", OrderBy: []engine.WindowOrder{{Column: "stamp"}, {}}},
			{Function: "sum", OrderBy: []engine.WindowOrder{{Column: "stamp"}, {Column: "id"}}, Frame: &engine.WindowFrame{Range: true, Start: new(-1)}},
			{Function: "other"},
			{Function: "sum", Frame: &engine.WindowFrame{Start: new(-2147483648)}},
			{Function: "sum", Frame: &engine.WindowFrame{Start: new(2), End: new(1)}},
			{Function: "sum", Frame: &engine.WindowFrame{Range: true, Start: new(-1)}},
			{Function: "first", OrderBy: []engine.WindowOrder{{Column: "stamp"}}, Frame: &engine.WindowFrame{Range: true}},
			{Function: "rank", Frame: &engine.WindowFrame{}},
			{Function: "previous", OrderBy: []engine.WindowOrder{{Column: "tenant"}}},
			{Function: "sum", PartitionBy: []string{"missing"}},
		} {
			fields["invalid"] = engine.Computed{Column: "reading", Description: "invalid", Window: &w}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(w)
			}
		}
	})
}

// GraphJin qcode/window_frame_test.go normalizes text. Exercise the distinct
// executable frames through typed fields, comparing each row with native SQL.
func TestWindowFrameBounds(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE samples(id INTEGER PRIMARY KEY,tenant VARCHAR(4),stamp INTEGER NOT NULL,reading INTEGER)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE samples") })
		exec(t, db, "INSERT INTO samples VALUES(1,'A',1,4),(2,'A',1,8),(3,'B',1,999),(4,'A',2,NULL),(5,'A',4,1),(6,'A',5,2),(7,'A',8,7),(8,'A',9,3),(9,'A',9,5),(10,'A',10,6)")
		fields := map[string]engine.Computed{}
		names, control := "id", "SELECT id"
		for i, tc := range []struct {
			start, end *int
			clause     string
		}{
			{nil, new(0), "ROWS UNBOUNDED PRECEDING"},
			{new(0), new(0), "ROWS CURRENT ROW"},
			{new(-5), new(0), "ROWS 5 PRECEDING"},
			{nil, nil, "ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING"},
			{new(0), nil, "ROWS BETWEEN CURRENT ROW AND UNBOUNDED FOLLOWING"},
			{new(-5), new(5), "ROWS BETWEEN 5 PRECEDING AND 5 FOLLOWING"},
			{nil, new(1), "ROWS BETWEEN UNBOUNDED PRECEDING AND 1 FOLLOWING"},
			{new(-3), nil, "ROWS BETWEEN 3 PRECEDING AND UNBOUNDED FOLLOWING"},
			{new(0), new(7), "ROWS BETWEEN CURRENT ROW AND 7 FOLLOWING"},
			{nil, new(0), "RANGE UNBOUNDED PRECEDING"},
			{new(0), new(0), "RANGE CURRENT ROW"},
			{new(-1), new(1), "RANGE BETWEEN 1 PRECEDING AND 1 FOLLOWING"},
		} {
			name := "frame" + strconv.Itoa(i)
			frame := &engine.WindowFrame{Start: tc.start, End: tc.end, Range: strings.HasPrefix(tc.clause, "RANGE")}
			fields[name] = engine.Computed{Column: "reading", Description: tc.clause, Window: &engine.Window{Function: "sum", OrderBy: []engine.WindowOrder{{Column: "stamp"}}, Frame: frame}}
			order := "stamp"
			if !frame.Range {
				order += ",id"
			}
			names += " " + name
			control += ",SUM(reading) OVER (ORDER BY " + order + " " + tc.clause + ")"
		}
		api := setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "samples", Tenant: "tenant", Fields: []string{"id", "stamp", "reading"}, Sums: []string{"reading"}, Computed: fields}}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		count := &counting{Runner: db}
		data := success(t, api.ExecuteOn(ctx, count, "{samples(limit:10){"+names+"}}", "", nil))["samples"].([]any)
		if len(data) != 9 || count.queries.Load() != 1 {
			t.Fatal(data, count.queries.Load())
		}
		checkWindowSQL(t, db, data, names, control+" FROM samples WHERE tenant='A' ORDER BY id")
	})
}

func checkWindowSQL(t testing.TB, db *sql.DB, data []any, selectFields, query string) {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names := strings.Fields(selectFields)
	values := make([]any, len(names))
	for i := range values {
		values[i] = new(sql.NullFloat64)
	}
	for _, v := range data {
		if !rows.Next() {
			t.Fatal(rows.Err())
		}
		if err := rows.Scan(values...); err != nil {
			t.Fatal(err)
		}
		for i, name := range names {
			want := values[i].(*sql.NullFloat64)
			got, ok := v.(map[string]any)[name]
			var n float64
			_, err := fmt.Sscan(fmt.Sprint(got), &n)
			if !ok || !want.Valid && got != nil || want.Valid && (err != nil || n != want.Float64) {
				t.Fatalf("%s: got %v want %v", name, got, want)
			}
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal(rows.Err())
	}
}

func TestWindowFieldsGrouped(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE shipments(id INTEGER PRIMARY KEY,tenant VARCHAR(4),region INTEGER NOT NULL,channel INTEGER NOT NULL,period INTEGER,units INTEGER)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE shipments") })
		exec(t, db, `INSERT INTO shipments VALUES(1,'A',1,1,1,5),(2,'A',1,1,1,3),(3,'A',1,1,2,8),
 (4,'A',1,1,3,10),(5,'A',1,2,1,5),(6,'A',1,2,2,4),(7,'A',2,1,1,3),
 (8,'B',1,1,1,999),(9,'A',1,1,1,500)`)
		keys := []string{"region", "channel"}
		fields := map[string]engine.Computed{
			"unitsRank":     {Column: "sumUnits", Description: "分区排名", Window: &engine.Window{Function: "rank", PartitionBy: keys, OrderBy: []engine.WindowOrder{{Column: "sumUnits", Descending: true}}}},
			"channelTotal":  {Column: "sumUnits", Description: "渠道累计", Window: &engine.Window{Function: "sum", PartitionBy: []string{"region"}, OrderBy: []engine.WindowOrder{{Column: "channel"}}}},
			"channelBand":   {Column: "sumUnits", Description: "本渠道及上一排序值", Window: &engine.Window{Function: "sum", PartitionBy: []string{"region"}, OrderBy: []engine.WindowOrder{{Column: "channel", Descending: true}}, Frame: &engine.WindowFrame{Range: true, Start: new(-1), End: new(0)}}},
			"futureUnits":   {Column: "sumUnits", Description: "后续合计", Window: &engine.Window{Function: "sum", PartitionBy: keys, OrderBy: []engine.WindowOrder{{Column: "period"}}, Frame: &engine.WindowFrame{Start: new(1)}}},
			"runningUnits":  {Column: "sumUnits", Description: "分区累计", Window: &engine.Window{Function: "sum", PartitionBy: keys, OrderBy: []engine.WindowOrder{{Column: "period"}}}},
			"position":      {Column: "sumUnits", Description: "全局序号", Window: &engine.Window{Function: "rowNumber", OrderBy: []engine.WindowOrder{{Column: "sumUnits", Descending: true}}}},
			"previousCount": {Column: "countRows", Description: "上一期数量", Window: &engine.Window{Function: "previous", PartitionBy: keys, OrderBy: []engine.WindowOrder{{Column: "period"}}}},
			"itemNumber":    {Column: "units", Description: "分区明细序号", Window: &engine.Window{Function: "rowNumber", PartitionBy: keys, OrderBy: []engine.WindowOrder{{Column: "period"}}}},
		}
		type denied struct{}
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Resources: []engine.Resource{{Table: "shipments", Tenant: "tenant", Fields: []string{"id", "region", "channel", "period", "units"}, Groups: []string{"region", "channel", "period"}, Sums: []string{"units"}, Computed: fields}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if key, _ := ctx.Value(denied{}).(string); key != "" && (key == a.Action || slices.Contains(a.Measures, key) || slices.Contains(a.Reads, key)) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return policy(ctx, a)
		}}
		api := setup(t, db, d, &cfg)
		keys[1] = "missing" // Built schemas own a snapshot of the partition list.
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const names = "region channel period sumUnits unitsRank runningUnits position previousCount futureUnits channelBand"
		const query = `{shipments(where:{id:{lt:9}},orderBy:[{region:asc},{channel:asc},{period:asc}]){` + names + `}}`
		count := &counting{Runner: db}
		trace := &recordQuery{Runner: count}
		get := func(doc string) []any {
			before := count.queries.Load()
			data := success(t, api.ExecuteOn(ctx, trace, doc, "", nil))["shipments"].([]any)
			if count.queries.Load() != before+1 {
				t.Fatal(count.queries.Load())
			}
			return data
		}
		const totals = `WITH totals AS (SELECT region,channel,period,SUM(units) AS total,COUNT(*) AS n FROM shipments
 WHERE tenant='A' AND id<9 GROUP BY region,channel,period) `
		checkWindowSQL(t, db, get(query), names, totals+`SELECT region,channel,period,total,
 RANK() OVER (PARTITION BY region,channel ORDER BY total DESC),
 SUM(total) OVER (PARTITION BY region,channel ORDER BY period),
 ROW_NUMBER() OVER (ORDER BY total DESC,channel,period,region),
 LAG(n) OVER (PARTITION BY region,channel ORDER BY period), SUM(total) OVER (PARTITION BY region,channel ORDER BY period ROWS BETWEEN 1 FOLLOWING AND UNBOUNDED FOLLOWING),
 SUM(total) OVER (PARTITION BY region ORDER BY channel DESC RANGE BETWEEN 1 PRECEDING AND CURRENT ROW)
 FROM totals ORDER BY region,channel,period`)
		checkWindowSQL(t, db, get("{shipments(where:{id:{lt:9}},orderBy:[{region:asc},{channel:asc}]){region channel channelTotal}}"), "region channel channelTotal",
			`SELECT region,channel,SUM(SUM(units)) OVER (PARTITION BY region ORDER BY channel ROWS UNBOUNDED PRECEDING)
 FROM shipments WHERE tenant='A' AND id<9 GROUP BY region,channel ORDER BY region,channel`)
		if !strings.Contains(trace.query, "GROUP BY _t0."+d.Quote("region")+",_t0."+d.Quote("channel")) || strings.Contains(trace.query, d.Quote("channel")+" IS NULL") {
			t.Fatal(trace.query)
		}
		_, rowSeek := d.(catalog.PartitionSeek)
		// Both sides of every boundary preserve the complete partition, including
		// when a second window uses all groups or the order changes direction.
		for _, tc := range []struct {
			order, fields string
			tuple         bool
		}{
			{"{region:asc},{channel:asc},{period:asc}", "region channel period runningUnits unitsRank previousCount", true},
			{"{region:desc},{channel:desc},{period:desc}", "region channel period runningUnits previousCount", true},
			{"{region:desc},{channel:asc},{period:desc}", "region channel period runningUnits previousCount", false},
			{"{region:asc},{channel:asc},{period:asc}", names, false},
			{"{channel:asc},{region:asc},{period:desc}", "region channel period id itemNumber", true},
			{"{region:asc},{channel:asc},{period:asc}", "region channel period sumUnits", false},
		} {
			body := "shipments(where:{id:{lt:9}},orderBy:[" + tc.order + "]){" + tc.fields + " cursor}"
			all := get("{" + body + "}")
			for i, row := range all {
				token := row.(map[string]any)["cursor"].(string)
				for _, page := range []struct {
					arg  string
					want []any
				}{{"after", all[i+1:]}, {"before", all[:i]}} {
					doc := "{" + strings.Replace(body, "where:", page.arg+":"+strconv.Quote(token)+",where:", 1) + "}"
					if got := get(doc); !reflect.DeepEqual(got, page.want) {
						t.Fatalf("%s %s at %d got %d rows, want %d", tc.fields, page.arg, i, len(got), len(page.want))
					}
					tuple := strings.Contains(trace.query, ")>=(") || strings.Contains(trace.query, ")<=(")
					if tuple != (rowSeek && tc.tuple) {
						t.Fatal(trace.query)
					}
				}
			}
		}
		const hidden = `{shipments(where:{id:{lt:9}},distinct:[region,channel,period],orderBy:{sumUnits:desc},limit:3,offset:1){region channel period position}}`
		checkWindowSQL(t, db, get(hidden), "region channel period position", totals+`SELECT region,channel,period,ROW_NUMBER() OVER (ORDER BY total DESC,region,channel,period) FROM totals ORDER BY total DESC,region,channel,period LIMIT 3 OFFSET 1`)
		checkWindowSQL(t, db, get("{shipments(orderBy:{id:asc}){id itemNumber}}"), "id itemNumber", `SELECT id,ROW_NUMBER() OVER (PARTITION BY region,channel ORDER BY period,id) FROM shipments WHERE tenant='A' ORDER BY id`)
		checkWindowSQL(t, db, get("{shipments{period position}}"), "period position", `SELECT period,ROW_NUMBER() OVER (ORDER BY SUM(units) DESC,period) FROM shipments WHERE tenant='A' GROUP BY period ORDER BY period`)
		beforeDenied := count.queries.Load()
		for _, doc := range []string{"{shipments{position}}", "{shipments{region period unitsRank}}", "{shipments{region channel runningUnits}}", "{shipments{period position itemNumber}}", "{shipments{period position units}}"} {
			if r := api.ExecuteOn(ctx, count, doc, "", nil); len(r.Errors) == 0 {
				t.Fatal(doc, r.Data)
			}
		}
		for _, key := range []string{"region", "channel", "period", "units", "stats", "position"} {
			if r := api.ExecuteOn(context.WithValue(ctx, denied{}, key), count, hidden, "", nil); len(r.Errors) == 0 {
				t.Fatal(key, r.Data)
			}
		}
		if count.queries.Load() != beforeDenied {
			t.Fatal(count.queries.Load())
		}
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := api.Subscribe(live, `subscription{shipments(where:{id:{lt:9}},distinct:[period],orderBy:{period:asc}){position}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"shipments":[{"position":"1"},{"position":"2"},{"position":"3"}]}`)
		exec(t, db, "UPDATE shipments SET units=0 WHERE id=5")
		frame(t, stream, `{"shipments":[{"position":"2"},{"position":"1"},{"position":"3"}]}`)
		cancel()
		frame(t, stream, "")
		keys[1] = "channel"
		for _, bad := range [][]string{{"region", "region"}, {""}, {"tenant"}, {"id"}} {
			fields["bad"] = engine.Computed{Column: "sumUnits", Description: "invalid", Window: &engine.Window{Function: "rank", PartitionBy: bad}}
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(bad)
			}
		}
	})
}

// BenchmarkWindowPage separates the cost of calculating a running total
// from fetching the same page without a window, for rows and groups.
func BenchmarkWindowPage(b *testing.B) {
	benchmarkDatabases(b, func(b *testing.B, db *sql.DB, d catalog.Dialect) {
		exec(b, db, "CREATE TABLE bench_readings(id INTEGER PRIMARY KEY,tenant VARCHAR(4),site INTEGER NOT NULL,sensor INTEGER NOT NULL,period INTEGER NOT NULL,units INTEGER)")
		b.Cleanup(func() { exec(b, db, "DROP TABLE bench_readings") })
		rows := make([]string, 10000)
		for i := range rows {
			rows[i] = fmt.Sprintf("(%d,'A',%d,%d,%d,%d)", i+1, i%5, i/5%4, i/20%50, i%17)
		}
		exec(b, db, "INSERT INTO bench_readings VALUES "+strings.Join(rows, ","))
		exec(b, db, "CREATE INDEX bench_reading_time ON bench_readings(tenant,site,sensor,period,id)")
		w := &engine.Window{Function: "sum", PartitionBy: []string{"site", "sensor"}, OrderBy: []engine.WindowOrder{{Column: "period"}}}
		r := engine.Resource{Table: "bench_readings", Tenant: "tenant", Fields: []string{"id", "site", "sensor", "period", "units"},
			Groups: []string{"site", "sensor", "period"}, Sums: []string{"units"}, Computed: map[string]engine.Computed{
				"running":    {Column: "units", Window: w, Description: "累计"},
				"groupTotal": {Column: "sumUnits", Window: w, Description: "分期累计"},
			}}
		api := setup(b, db, d, &engine.Config{Resources: []engine.Resource{r}, Policy: policy})
		ctx := context.WithValue(b.Context(), identity{}, "A")
		for _, tc := range []struct{ name, selection string }{
			{"rows", "id units"}, {"rowsWindow", "id units running"},
			{"groups", "sumUnits"}, {"groupsWindow", "sumUnits groupTotal"},
			{"rowsWindowAfter", "id units running"}, {"groupsWindowAfter", "sumUnits groupTotal"},
			{"rowsWindowLate", "id units running"}, {"groupsWindowLate", "sumUnits groupTotal"},
		} {
			b.Run(tc.name, func(b *testing.B) {
				doc := "{benchReadings(orderBy:[{site:asc},{sensor:asc},{period:asc}],limit:50){site sensor period " + tc.selection + "}}"
				var vars map[string]any
				if strings.HasSuffix(tc.name, "After") || strings.HasSuffix(tc.name, "Late") {
					initial := strings.Replace(doc, "}}", " cursor}}", 1)
					if strings.HasSuffix(tc.name, "Late") {
						offset := 8950
						if strings.HasPrefix(tc.name, "groups") {
							offset = 850
						}
						initial = strings.Replace(initial, "limit:", fmt.Sprintf("offset:%d,limit:", offset), 1)
					}
					first := success(b, api.Execute(ctx, initial, "", nil))["benchReadings"].([]any)
					vars = map[string]any{"c": first[49].(map[string]any)["cursor"]}
					doc = "query($c:ID!)" + strings.Replace(doc, "orderBy:", "after:$c,orderBy:", 1)
				}
				if got := success(b, api.Execute(ctx, doc, "", vars))["benchReadings"].([]any); len(got) != 50 {
					b.Fatal(len(got))
				}
				count := &counting{Runner: db}
				b.ReportAllocs()
				for b.Loop() {
					success(b, api.ExecuteOn(ctx, count, doc, "", vars))
				}
				b.ReportMetric(float64(count.queries.Load())/float64(b.N), "SQL/op")
			})
		}
	})
}

func TestWindowPages(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE stations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE stations") })
		exec(t, db, "CREATE TABLE readings(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),station_id INTEGER,units INTEGER,stamp DATE,FOREIGN KEY(station_id) REFERENCES stations(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE readings") })
		exec(t, db, "INSERT INTO stations VALUES(1,'A'),(2,'A'),(3,'A'),(4,'A'),(5,'A')")
		exec(t, db, `INSERT INTO readings VALUES(1,'A',1,6,'2026-01-01'),(2,'B',1,900,'2026-01-01'),
 (3,'A',1,4,'2026-01-03'),(4,'A',2,10,'2026-02-01'),(5,'A',3,3,'2026-02-02'),
 (6,'A',4,NULL,'2026-03-01'),(7,'A',5,12,'2026-03-02'),(8,'A',1,800,'2026-04-01')`)
		fields := map[string]engine.Computed{}
		for _, fn := range []string{"previous", "next", "sum", "rowNumber"} {
			fields[fn+"Value"] = engine.Computed{Column: "units", Description: fn, Window: &engine.Window{Function: fn, OrderBy: []engine.WindowOrder{{Column: "id"}}}}
		}
		fields["stationUnitOrder"] = engine.Computed{Column: "units", Description: "站点明细顺序", Window: &engine.Window{Function: "rowNumber", PartitionBy: []string{"station_id", "units"}, OrderBy: []engine.WindowOrder{{Column: "id"}}}}
		fields["unitOrder"] = engine.Computed{Column: "units", Description: "明细顺序", Window: &engine.Window{Function: "rowNumber", PartitionBy: []string{"units"}, OrderBy: []engine.WindowOrder{{Column: "id"}}}}
		fields["position"] = engine.Computed{Column: "sumUnits", Description: "排名", Window: &engine.Window{Function: "rank", OrderBy: []engine.WindowOrder{{Column: "sumUnits", Descending: true}}}}
		type deny struct{}
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "readings", Computed: fields}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(deny{}) != nil && slices.Contains(a.Measures, "units") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return policy(ctx, a)
		}}
		var table *engine.Table
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error { table = s.Table("readings"); return nil }}
		api := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		if got := maps.Collect(table.GroupRanks(ctx)); !maps.Equal(got, map[string]string{"sumUnits": "position"}) {
			t.Fatal(got)
		}
		if got := maps.Collect(table.GroupRanks(context.WithValue(ctx, deny{}, true))); len(got) != 0 {
			t.Fatal(got)
		}
		counter := &counting{Runner: db}
		read := func(t *testing.T, doc string, vars map[string]any) map[string]any {
			t.Helper()
			before := counter.queries.Load()
			data := success(t, api.ExecuteOn(ctx, counter, doc, "", vars))
			if counter.queries.Load() != before+1 {
				t.Fatal(doc, counter.queries.Load())
			}
			return data
		}
		const detail = "id previousValue nextValue sumValue rowNumberValue"
		const rows = " FROM readings WHERE tenant_id='A' AND id<8 "
		const values = "SELECT id,LAG(units) OVER seqw,LEAD(units) OVER seqw,SUM(units) OVER seqw,ROW_NUMBER() OVER seqw" + rows + "WINDOW seqw AS (ORDER BY id)"
		const grouped = "stationId sumUnits position"
		const totals = "WITH totals AS (SELECT station_id,SUM(units) AS total" + rows + "GROUP BY station_id) SELECT station_id,total,RANK() OVER(ORDER BY (total IS NULL),total DESC) FROM totals ORDER BY (total IS NULL),total DESC,station_id"
		const filter = "where:{id:{lt:8}}"
		const measured = "orderBy:{sumUnits:descNullsLast}"
		var groupCursor any
		for _, tc := range []struct{ by, names, sql string }{
			{"orderBy:{units:descNullsLast}", detail, values + " ORDER BY (units IS NULL),units DESC,id"},
			{"orderBy:{units:ascNullsFirst}", "id unitOrder", "SELECT id,ROW_NUMBER() OVER(PARTITION BY units ORDER BY id)" + rows + " ORDER BY (units IS NOT NULL),units,id"},
			{"orderBy:[{stationId:asc},{units:ascNullsFirst}]", "id stationUnitOrder", "SELECT id,ROW_NUMBER() OVER(PARTITION BY station_id,units ORDER BY id)" + rows + " ORDER BY station_id,(units IS NOT NULL),units,id"},
			{measured, grouped, totals},
			{"orderBy:{countRows:desc}", "stationId countRows", "SELECT station_id,COUNT(*)" + rows + "GROUP BY station_id ORDER BY COUNT(*) DESC,station_id"},
		} {
			t.Run(tc.by, func(t *testing.T) {
				const args = "query($a:ID,$b:ID,$n:Int){readings(after:$a,before:$b,limit:$n,"
				doc := args + filter + "," + tc.by + "){" + tc.names + " cursor}}"
				page := func(a, b any, n int) []any {
					return read(t, doc, map[string]any{"a": a, "b": b, "n": n})["readings"].([]any)
				}
				all := page(nil, nil, 20)
				checkWindowSQL(t, db, all, tc.names, tc.sql)
				cursor := func(i int) any { return all[i].(map[string]any)["cursor"] }
				for i := range all {
					for _, pair := range [][2][]any{{page(cursor(i), nil, 2), all[i+1 : min(len(all), i+3)]}, {page(nil, cursor(i), 2), all[max(0, i-2):i]}} {
						if !reflect.DeepEqual(pair[0], pair[1]) {
							t.Fatalf("boundary %d got %v want %v", i, pair[0], pair[1])
						}
					}
				}
				if tc.by == measured {
					groupCursor = cursor(1)
				}
			})
		}
		batch := read(t, `query($g:ID!){
 forward:readings(after:1,limit:2,where:{id:{lt:8}}){`+detail+`}
 back:readings(before:6,limit:2,where:{id:{lt:8}}){`+detail+`}
 stats:readings(after:$g,where:{id:{lt:8}},orderBy:{sumUnits:descNullsLast}){stationId position}
 }`, map[string]any{"g": groupCursor})
		checkWindowSQL(t, db, batch["forward"].([]any), detail, values+" ORDER BY id LIMIT 2 OFFSET 1")
		checkWindowSQL(t, db, batch["back"].([]any), detail, values+" ORDER BY id LIMIT 2 OFFSET 2")
		checkWindowSQL(t, db, batch["stats"].([]any), "stationId position", strings.Replace(totals, "station_id,total,RANK", "station_id,RANK", 1)+" LIMIT 10 OFFSET 2")
		nested := read(t, "{stations(id:1){readings(after:1,where:{id:{lt:8}}){"+detail+"}}}", nil)
		checkWindowSQL(t, db, nested["stations"].([]any)[0].(map[string]any)["readings"].([]any), detail, strings.Replace(values, "WINDOW", "AND station_id=1 WINDOW", 1)+" ORDER BY id LIMIT 1 OFFSET 1")
		const dated = `query($c:ID){readings(after:$c,limit:1,bucket:{stamp:month},orderBy:{stamp:asc}){stamp sumUnits cursor}}`
		first := read(t, dated, nil)["readings"].([]any)[0].(map[string]any)
		vars := map[string]any{"c": first["cursor"]}
		second := read(t, dated, vars)["readings"].([]any)[0].(map[string]any)
		if first["stamp"] != "2026-01" || second["stamp"] != "2026-02" {
			t.Fatal(first, second)
		}
		hidden := read(t, `query($c:ID!){readings(after:$c,where:{id:{lt:8}},distinct:[stationId],orderBy:{sumUnits:descNullsLast}){__typename}}`, map[string]any{"c": groupCursor})
		if len(hidden["readings"].([]any)) != 3 {
			t.Fatal(hidden)
		}
		streamCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := api.Subscribe(streamCtx, `subscription{readings(where:{id:{lt:8}},follow:true,limit:2){id sumValue}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"readings":[{"id":"1","sumValue":"6"},{"id":"3","sumValue":"10"}]}`)
		frame(t, stream, `{"readings":[{"id":"4","sumValue":"20"},{"id":"5","sumValue":"23"}]}`)
		frame(t, stream, `{"readings":[{"id":"6","sumValue":"23"},{"id":"7","sumValue":"35"}]}`)
		cancel()
		frame(t, stream, "")
		before := counter.queries.Load()
		for _, bad := range []struct {
			ctx    context.Context
			doc    string
			cursor any
		}{
			{ctx, strings.Replace(dated, "month", "day", 1), first["cursor"]},
			{ctx, dated, groupCursor},
			{ctx, `query($c:ID){readings(after:$c,where:{id:{lt:8}},orderBy:{sumUnits:descNullsLast}){stamp sumUnits}}`, groupCursor},
			{context.WithValue(ctx, deny{}, true), `query($c:ID){readings(after:$c,where:{id:{lt:8}},orderBy:{sumUnits:descNullsLast}){stationId position}}`, groupCursor},
			{ctx, "{readings(after:1){stationId sumUnits}}", nil},
			{ctx, "{readings{countRows cursor}}", nil},
		} {
			if r := api.ExecuteOn(bad.ctx, counter, bad.doc, "", map[string]any{"c": bad.cursor}); len(r.Errors) == 0 {
				t.Fatal(bad.doc, r.Data)
			}
		}
		if counter.queries.Load() != before {
			t.Fatal(counter.queries.Load())
		}
	})
}
