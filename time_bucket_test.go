package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestTimeBucket(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE sites(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE sites") })
		exec(t, db, "INSERT INTO sites VALUES(1,'A')")
		exec(t, db, "CREATE TABLE visits(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),seen_at TIMESTAMP NULL,amount SMALLINT,site_id INTEGER DEFAULT 1, FOREIGN KEY(site_id) REFERENCES sites(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE visits") })
		exec(t, db, "INSERT INTO visits(id,tenant_id,seen_at,amount) VALUES(1,'A','2024-02-01 13:10:00',2),(2,'A','2024-02-29 23:59:59',3),(3,'A','2025-01-01 00:00:00',7),(4,'B','2024-02-01 12:00:00',99),(5,'A',NULL,6)")
		type denied struct{}
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(denied{}) != nil && a.Action == "stats" && slices.Contains(a.Measures, "seen_at") && slices.Contains(a.Reads, "seen_at") {
				return engine.Grant{}, errors.New("restricted")
			}
			return policy(ctx, a)
		}}
		e := setup(t, db, d, &cfg)
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		counter := &counting{Runner: db}
		var sum, n int
		if err := db.QueryRow("SELECT SUM(amount), COUNT(*) FROM visits WHERE tenant_id='A' AND seen_at >= '2024-02-01' AND seen_at < '2024-03-01'").Scan(&sum, &n); err != nil {
			t.Fatal(err)
		}
		const q = `{visits(bucket:{seenAt:$unit},where:{seenAt:{isNull:false}},orderBy:{seenAt:asc}){period:seenAt countRows sumAmount}}`
		vars := map[string]any{"unit": "month"}
		doc := "query($unit:CalendarUnit!)" + q
		got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, doc, "", vars)))
		want := fmt.Sprintf(`{"visits":[{"countRows":"%d","period":"2024-02","sumAmount":"%d"},{"countRows":"1","period":"2025-01","sumAmount":"7"}]}`, n, sum)
		if string(got) != want || counter.queries.Load() != 1 {
			t.Fatalf("%s / %d", got, counter.queries.Load())
		}
		if len(e.ExecuteOn(context.WithValue(ctx, denied{}, true), counter, doc, "", vars).Errors) == 0 {
			t.Fatal("skipped authorization")
		}
		for _, bad := range []string{`{visits(bucket:{}){seenAt countRows}}`, `{visits(bucket:{seenAt:month}){seenAt}}`, `{visits(bucket:{seenAt:month}){countRows}}`, `{visits(bucket:{amount:year}){amount countRows}}`, `{visits(bucket:{seenAt:decade}){seenAt countRows}}`, `{visits(bucket:{seenAt:null}){seenAt countRows}}`} {
			if len(e.ExecuteOn(ctx, counter, bad, "", nil).Errors) == 0 {
				t.Fatal(bad)
			}
		}
		if counter.queries.Load() != 1 {
			t.Fatal("invalid query reached database")
		}
		const midnight = `{sites(id:1){visits(bucket:{seenAt:month},timeZone:"Asia/Kathmandu",where:{seenAt:{gte:"2024-02-29",lt:"2024-03-01"}}){seenAt countRows}}}`
		got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, counter, midnight, "", nil)))
		if string(got) != `{"sites":[{"visits":[{"countRows":"1","seenAt":"2024-03"}]}]}` || counter.queries.Load() != 2 {
			t.Fatalf("zoned relation: %s", got)
		}
		if len(e.ExecuteOn(context.WithValue(ctx, denied{}, true), counter, midnight, "", nil).Errors) == 0 {
			t.Fatal("skipped related stats authorization")
		}
		const nested = `{sites(id:1){visits(bucket:{seenAt:day},where:{seenAt:{gte:"2024-02-29 12:00:00",lt:"2025-01-01 00:00:00"}},orderBy:{seenAt:desc}){seenAt countRows}}}`
		got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, counter, nested, "", nil)))
		if string(got) != `{"sites":[{"visits":[{"countRows":"1","seenAt":"2024-02-29"}]}]}` || counter.queries.Load() != 3 {
			t.Fatalf("nested: %s / %d", got, counter.queries.Load())
		}
		for _, tc := range []struct{ unit, periods string }{
			{"quarter", "2024-Q1,2025-Q1"},
			{"week", "2024-01-29,2024-02-26,2024-12-30"},
			{"hour", "2024-02-01T13:00,2024-02-29T23:00,2025-01-01T00:00"},
			{"minute", "2024-02-01T13:10,2024-02-29T23:59,2025-01-01T00:00"},
		} {
			before := counter.queries.Load()
			rows := success(t, e.ExecuteOn(ctx, counter, doc, "", map[string]any{"unit": tc.unit}))["visits"].([]any)
			var periods []string
			for _, row := range rows {
				periods = append(periods, row.(map[string]any)["period"].(string))
			}
			if strings.Join(periods, ",") != tc.periods || counter.queries.Load() != before+1 {
				t.Fatal(tc.unit, rows)
			}
		}
		stream, err := e.Subscribe(ctx, `subscription{visits(bucket:{seenAt:year},orderBy:{seenAt:ascNullsLast}){seenAt countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"visits":[{"countRows":"2","seenAt":"2024"},{"countRows":"1","seenAt":"2025"},{"countRows":"1","seenAt":null}]}`)
		exec(t, db, "UPDATE visits SET seen_at='2025-01-02 00:00:00' WHERE id=5")
		frame(t, stream, `{"visits":[{"countRows":"2","seenAt":"2024"},{"countRows":"2","seenAt":"2025"}]}`)
	})
}

func TestCheckCalendarRange(t *testing.T) {
	for _, tc := range []struct {
		zone, first, last string
		valid             bool
	}{
		{"Asia/Shanghai", "", "", true},
		{"Etc/GMT-8", "", "", true},
		{"America/New_York", "", "", false},
		{"America/New_York", "2024-03-10", "2024-03-10", true},
		{"America/New_York", "2040-01-01", "2041-12-31", true},
		{"America/New_York", "2024-03-10", "", false},
		{"Asia/Shanghai", "2024-02-30", "", false},
		{"Asia/Shanghai", "", "2024-02-30", false},
		{"Asia/Shanghai", "2024-01-02", "2024-01-01", false},
		{"Local", "", "", false},
	} {
		if err := engine.CheckCalendarRange(tc.zone, tc.first, tc.last); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestZonedBucket(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE readings(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),observed TIMESTAMP)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE readings") })
		exec(t, db, `INSERT INTO readings VALUES
 (1,'A','2024-03-10 04:59:59'),(2,'A','2024-03-10 05:00:00'),(3,'A','2024-03-11 03:59:59'),(4,'A','2024-03-11 04:00:00'),
 (5,'A','2024-11-03 04:00:00'),(6,'A','2024-11-03 05:30:00'),(7,'A','2024-11-03 06:30:00'),(8,'A','2024-11-04 04:59:59'),(9,'A','2024-11-04 05:00:00'),(10,'B','2024-03-10 07:00:00')`)
		e := setup(t, db, d, &engine.Config{Policy: policy, Refresh: 20 * time.Millisecond})
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		c := &counting{Runner: db}
		const doc = `query($tz:String!){readings(bucket:{observed:day},timeZone:$tz,where:{observed:{gte:"2024-03-10 05:00:00",lt:"2024-11-04 05:00:00"}},orderBy:{observed:asc}){observed countRows}}`
		var spring, fall int
		if err := db.QueryRow(`SELECT SUM(CASE WHEN observed>='2024-03-10 05:00:00' AND observed<'2024-03-11 04:00:00' THEN 1 ELSE 0 END),
 SUM(CASE WHEN observed>='2024-11-03 04:00:00' AND observed<'2024-11-04 05:00:00' THEN 1 ELSE 0 END) FROM readings WHERE tenant_id='A'`).Scan(&spring, &fall); err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, c, doc, "", map[string]any{"tz": "America/New_York"})))
		want := fmt.Sprintf(`{"readings":[{"countRows":"%d","observed":"2024-03-10"},{"countRows":"1","observed":"2024-03-11"},{"countRows":"%d","observed":"2024-11-03"}]}`, spring, fall)
		if string(got) != want || spring != 2 || fall != 4 {
			t.Fatalf("got %s want %s", got, want)
		}
		for _, zone := range []string{"Local", "", "Unknown/Region", "../bad"} {
			if len(e.ExecuteOn(ctx, c, doc, "", map[string]any{"tz": zone}).Errors) == 0 {
				t.Fatal(zone)
			}
		}
		for _, bad := range []string{
			`{readings(timeZone:"UTC"){id}}`,
			`{readings(timeZone:"America/New_York",bucket:{observed:day}){observed countRows}}`,
			`{readings(timeZone:"Asia/Shanghai",bucket:{observed:day},where:{observed:{gte:"2025-01-01",lt:"2024-01-01"}}){observed countRows}}`,
			`{readings(timeZone:"Asia/Shanghai",bucket:{observed:day},where:{observed:{lt:"2024-02-30"}}){observed countRows}}`,
		} {
			if len(e.ExecuteOn(ctx, c, bad, "", nil).Errors) == 0 {
				t.Fatal(bad)
			}
		}
		if c.queries.Load() != 1 {
			t.Fatal(c.queries.Load())
		}
		const overlap = `{readings(bucket:{observed:minute},timeZone:"America/New_York",where:{observed:{gte:"2024-11-03 05:00:00",lt:"2024-11-03 07:00:00"}}){observed countRows}}`
		got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, c, overlap, "", nil)))
		if string(got) != `{"readings":[{"countRows":"2","observed":"2024-11-03T01:30"}]}` || c.queries.Load() != 2 {
			t.Fatal(string(got))
		}
		// Shanghai used UTC+9 in July 1990, UTC+8 in July 2024.
		exec(t, db, `INSERT INTO readings VALUES(11,'A','1990-07-01 15:30:00'),(12,'A','2024-07-01 15:30:00')`)
		const open = `query($filter:ReadingsWhere){readings(bucket:{observed:day},timeZone:"Asia/Shanghai",where:$filter,orderBy:{observed:asc}){observed countRows}}`
		for _, tc := range []struct {
			filter map[string]any
			want   string
		}{
			{nil, `{"readings":[{"countRows":"1","observed":"1990-07-02"},{"countRows":"2","observed":"2024-03-10"},{"countRows":"2","observed":"2024-03-11"},{"countRows":"1","observed":"2024-07-01"},{"countRows":"3","observed":"2024-11-03"},{"countRows":"2","observed":"2024-11-04"}]}`},
			{map[string]any{"gte": "2024-11-03"}, `{"readings":[{"countRows":"3","observed":"2024-11-03"},{"countRows":"2","observed":"2024-11-04"}]}`},
			{map[string]any{"lt": "2024-03-11"}, `{"readings":[{"countRows":"1","observed":"1990-07-02"},{"countRows":"2","observed":"2024-03-10"}]}`},
		} {
			before := c.queries.Load()
			args := map[string]any{}
			if tc.filter != nil {
				args["filter"] = map[string]any{"observed": tc.filter}
			}
			got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, c, open, "", args)))
			if string(got) != tc.want || c.queries.Load() != before+1 {
				t.Fatal(string(got))
			}
		}
		// Exactly at the clock change, the new offset applies.
		exec(t, db, `INSERT INTO readings VALUES(13,'A','2024-11-03 06:00:00')`)
		const cutover = `{readings(bucket:{observed:minute},timeZone:"America/New_York",where:{observed:{gte:"2024-11-03 05:30:00",lt:"2024-11-03 06:30:00"}},orderBy:{observed:asc}){observed countRows}}`
		got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, c, cutover, "", nil)))
		if string(got) != `{"readings":[{"countRows":"1","observed":"2024-11-03T01:00"},{"countRows":"1","observed":"2024-11-03T01:30"}]}` {
			t.Fatal(string(got))
		}
		stream, err := e.Subscribe(ctx, `subscription{readings(bucket:{observed:day},timeZone:"America/New_York",where:{observed:{gte:"2024-03-10 05:00:00",lt:"2024-03-11 04:00:00"}}){observed countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"readings":[{"countRows":"2","observed":"2024-03-10"}]}`)
		exec(t, db, "UPDATE readings SET observed='2024-03-10 07:00:00' WHERE id=4")
		frame(t, stream, `{"readings":[{"countRows":"3","observed":"2024-03-10"}]}`)
	})
}

func TestDateBucket(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE calendar_events(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),starts DATE)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE calendar_events") })
		exec(t, db, "INSERT INTO calendar_events VALUES(1,'A','2024-12-29'),(2,'A','2024-12-30'),(3,'A','2025-01-05'),(4,'B','2025-01-01'),(5,'A',NULL)")
		e := setup(t, db, d, &engine.Config{Policy: policy})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		c := &counting{Runner: db}
		const doc = `query($unit:DateUnit!){calendarEvents(bucket:{starts:$unit},orderBy:{starts:ascNullsLast}){starts countRows}}`
		var n int
		if err := db.QueryRow("SELECT count(*) FROM calendar_events WHERE tenant_id='A' AND starts>='2024-12-30' AND starts<'2025-01-06'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		for unit, want := range map[string]string{
			"week":    fmt.Sprintf(`{"calendarEvents":[{"countRows":"1","starts":"2024-12-23"},{"countRows":"%d","starts":"2024-12-30"},{"countRows":"1","starts":null}]}`, n),
			"quarter": `{"calendarEvents":[{"countRows":"2","starts":"2024-Q4"},{"countRows":"1","starts":"2025-Q1"},{"countRows":"1","starts":null}]}`,
		} {
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, c, doc, "", map[string]any{"unit": unit})))
			if string(got) != want {
				t.Fatalf("%s: %s", unit, got)
			}
		}
		for _, unit := range []string{"minute", "hour"} {
			if len(e.ExecuteOn(ctx, c, doc, "", map[string]any{"unit": unit}).Errors) == 0 {
				t.Fatal(unit)
			}
		}
		if c.queries.Load() != 2 {
			t.Fatal(c.queries.Load())
		}
	})
}

func BenchmarkTimeBucket(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE visits(id INTEGER PRIMARY KEY,tenant_id TEXT,seen_at TIMESTAMP,amount INTEGER)")
	exec(b, db, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1000) INSERT INTO visits SELECT i,'A',datetime('2024-01-01','+'||i||' hours'),i FROM n")
	e := setup(b, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(b.Context(), identity{}, "A")
	const doc = `{visits(bucket:{seenAt:month}){seenAt countRows sumAmount}}`
	success(b, e.Execute(ctx, doc, "", nil))
	b.ReportAllocs()
	for b.Loop() {
		success(b, e.Execute(ctx, doc, "", nil))
	}
}

func BenchmarkCalendarZone(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE visits(id INTEGER PRIMARY KEY,tenant_id TEXT,seen_at TIMESTAMP,amount INTEGER)")
	exec(b, db, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1000) INSERT INTO visits SELECT i,'A',datetime('2024-03-01','+'||i||' hours'),i FROM n")
	e := setup(b, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(b.Context(), identity{}, "A")
	const doc = `query($zone:String!,$where:VisitsWhere){visits(bucket:{seenAt:month},timeZone:$zone,where:$where){seenAt countRows sumAmount}}`
	bounds := map[string]any{"seenAt": map[string]any{"gte": "2024-03-01", "lt": "2024-05-01"}}
	for _, zone := range []string{"UTC", "Asia/Shanghai", "America/New_York", "Asia/Shanghai/open"} {
		b.Run(zone, func(b *testing.B) {
			name, open := strings.CutSuffix(zone, "/open")
			vars := map[string]any{"zone": name}
			if !open {
				vars["where"] = bounds
			}
			success(b, e.Execute(ctx, doc, "", vars))
			b.ReportAllocs()
			for b.Loop() {
				success(b, e.Execute(ctx, doc, "", vars))
			}
		})
	}
}

func TestTemporalExtrema(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE visits(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),site INTEGER,day_key DATE,seen_at TIMESTAMP NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE visits") })
		exec(t, db, `INSERT INTO visits VALUES
    (1,'A',1,'2025-01-03','2025-01-03 04:05:06'),(2,'A',1,'2025-01-08','2025-01-08 12:13:14'),
    (3,'A',2,'2025-01-07','2025-01-07 10:11:12'),(4,'A',3,NULL,NULL),
    (5,'B',1,'2026-01-01','2026-01-01 00:00:00'),(6,'A',4,'2025-01-07','2025-01-07 10:11:12')`)
		type deny struct{}
		api := setup(t, db, d, &engine.Config{NumericScalars: true, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(deny{}) != nil && a.Action == "stats" && slices.Contains(a.Measures, "seen_at") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		counter := &counting{Runner: db}
		read := func(q string, vars map[string]any) []any {
			t.Helper()
			before := counter.queries.Load()
			data := success(t, api.ExecuteOn(ctx, counter, q, "", vars))
			if counter.queries.Load() != before+1 {
				t.Fatal(counter.queries.Load())
			}
			return data["visits"].([]any)
		}
		const fields = "minSeenAt maxSeenAt minDayKey maxDayKey"
		got := read("{visits{"+fields+"}}", nil)[0].(map[string]any)
		var earliest, latest string
		if err := db.QueryRow("SELECT MIN(seen_at),MAX(seen_at) FROM visits WHERE tenant_id='A'").Scan(&earliest, &latest); err != nil {
			t.Fatal(err)
		}
		for key, timeValue := range map[string]string{"minSeenAt": earliest, "maxSeenAt": latest, "minDayKey": "2025-01-03", "maxDayKey": "2025-01-08"} {
			date := strings.Replace(timeValue, " ", "T", 1)
			if !strings.HasPrefix(strings.Replace(fmt.Sprint(got[key]), " ", "T", 1), date[:min(19, len(date))]) {
				t.Fatal(key, got, timeValue)
			}
		}
		for _, v := range read("{visits(where:{site:{eq:3}}){"+fields+"}}", nil)[0].(map[string]any) {
			if v != nil {
				t.Fatal(v)
			}
		}
		const page = `query($p:ID){visits(after:$p,orderBy:{maxSeenAt:descNullsLast},limit:1){site maxSeenAt cursor} all:visits{countRows}}`
		var after any
		for _, site := range []string{"1", "2", "4", "3"} {
			row := read(page, map[string]any{"p": after})[0].(map[string]any)
			if fmt.Sprint(row["site"]) != site {
				t.Fatal(site, row["site"])
			}
			after = row["cursor"]
		}
		if len(read(page, map[string]any{"p": after})) != 0 {
			t.Fatal("expected empty page")
		}
		before := counter.queries.Load()
		for _, doc := range []string{"{visits{maxSeenAt}}", "{visits(orderBy:{minSeenAt:asc}){site countRows}}", "{visits{sumSeenAt}}"} {
			if res := api.ExecuteOn(context.WithValue(ctx, deny{}, true), counter, doc, "", nil); len(res.Errors) == 0 || counter.queries.Load() != before {
				t.Fatal(doc, res.Data)
			}
		}
	})
}

func TestSQLiteExtremaStorage(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE epochs(id INTEGER PRIMARY KEY,tenant_id TEXT,site INTEGER,stamp TIMESTAMP)")
	exec(t, db, `INSERT INTO epochs VALUES(1,'A',1,1700000000),(2,'A',2,'2026-10-02 00:00:00'),(3,'A',3,1700000000001)`)
	api := setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(t.Context(), identity{}, "A")
	const doc = `query($p:ID){epochs(orderBy:{maxStamp:asc},after:$p,limit:1){site maxStamp cursor}}`
	rows, err := db.Query("SELECT site FROM epochs GROUP BY site ORDER BY MAX(stamp),site")
	if err != nil {
		t.Fatal(err)
	}
	var sites []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		sites = append(sites, id)
	}
	if err = rows.Err(); err != nil || len(sites) != 3 {
		t.Fatal(err, sites)
	}
	var token any
	for _, site := range sites {
		page := success(t, api.Execute(ctx, doc, "", map[string]any{"p": token}))["epochs"].([]any)
		if len(page) != 1 || fmt.Sprint(page[0].(map[string]any)["site"]) != site {
			t.Fatalf("expected site %s; got %d rows", site, len(page))
		}
		token = page[0].(map[string]any)["cursor"]
	}
}
