package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Hold two physical connections, even on SQLite where BEGIN IMMEDIATE
// serializes the writers. Roll back each test transaction after inspection.
func TestActivityIdentity(t *testing.T) {
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, id := range []string{"other", "editor"} {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer conn.Close()
			<-start
			ctx := context.WithValue(t.Context(), identity{}, session{id: id})
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer tx.Rollback()
			res := api.ExecuteOn(ctx, tx, `mutation{products(insert:{name:"scope probe",price:1}){id}}`, "", nil)
			if len(res.Errors) > 0 {
				t.Error(res.Errors)
				return
			}
			product := res.Data.(map[string]any)["products"].([]any)[0].(map[string]any)["id"]
			if _, err = tx.ExecContext(ctx, "UPDATE app_products SET price=2 WHERE id="+d.Bind(1), product); err != nil {
				t.Error(err)
				return
			}
			rows, err := tx.QueryContext(ctx, "SELECT actor,ip,operation_id FROM app_events WHERE collection='products' AND item_id="+d.Bind(1)+" ORDER BY id", product)
			if err != nil {
				t.Error(err)
				return
			}
			defer rows.Close()
			for _, want := range []sql.NullString{{String: id, Valid: true}, {}} {
				var actor, ip, operation sql.NullString
				if !rows.Next() {
					t.Error("missing activity", rows.Err())
					return
				}
				if err := rows.Scan(&actor, &ip, &operation); err != nil || actor != want || ip.Valid || (operation.String != "") != want.Valid {
					t.Error(err, actor, ip, want)
				}
			}
			if rows.Next() || rows.Err() != nil {
				t.Error("unexpected activity", rows.Err())
			}
		})
	}
	close(start)
	wg.Wait()
}

// Use the same mutation and trigger for both paths. Roll back the batch to
// exclude commit latency and leave the seed unchanged.
func BenchmarkActivityScope(b *testing.B) {
	db, d := storageDB(b)
	ctx := context.WithValue(b.Context(), identity{}, session{id: "editor"})
	for _, withActor := range []bool{false, true} {
		cfg := config(db, d, security{}, nil)
		label := "actor"
		if !withActor {
			cfg.MutationScope = nil
			label = "trigger"
		}
		b.Run(label, func(b *testing.B) {
			api, err := engine.New(ctx, db, d, cfg)
			if err != nil {
				b.Fatal(err)
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			const doc = `mutation{products(id:1,update:{price:39}){id}}`
			b.ReportAllocs()
			for b.Loop() {
				if r := api.ExecuteOn(ctx, tx, doc, "", nil); len(r.Errors) > 0 {
					b.Fatal(r.Errors)
				}
			}
			var total, attributed int
			if err := tx.QueryRow("SELECT COUNT(*),COUNT(actor) FROM app_events WHERE collection='products' AND item_id=1 AND event='UPDATE'").Scan(&total, &attributed); err != nil || total != b.N || withActor && attributed != total || !withActor && attributed != 0 {
				b.Fatal(err, total, attributed, b.N)
			}
		})
	}
}

func TestActivityChanges(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	run := func(doc string) []any {
		t.Helper()
		r := api.ExecuteOn(ctx, tx, doc, "", nil)
		if len(r.Errors) > 0 {
			t.Fatal(r.Errors)
		}
		return r.Data.(map[string]any)["rows"].([]any)
	}
	article := run(`mutation{rows:articles(insert:{title:"audit-probe",body:"Text"}){id}}`)[0].(map[string]any)["id"]
	for _, patch := range []string{`date:"2026-12-14"`, `body:"text"`, `body:""`, `body:null`} {
		run(fmt.Sprintf("mutation{rows:articles(id:%v,update:{%s}){id}}", article, patch))
	}
	var raw string
	if err = tx.QueryRow("SELECT change_data FROM app_events WHERE collection='articles' AND event='UPDATE' AND item_id="+d.Bind(1)+" ORDER BY id LIMIT 1", article).Scan(&raw); err != nil || strings.Contains(raw, "Text") {
		t.Fatal(raw, err)
	}
	const history = `{rows:events(where:{label:{eq:"audit-probe"},event:{eq:"UPDATE"}},orderBy:{id:asc}){changes{field before after}}}`
	got, _ := json.Marshal(run(history))
	if string(got) != `[{"changes":[{"after":"2026-12-14","before":null,"field":"date"}]},{"changes":[{"after":"text","before":"Text","field":"body"}]},{"changes":[{"after":"","before":"text","field":"body"}]},{"changes":[{"after":null,"before":"","field":"body"}]}]` {
		t.Fatal(string(got))
	}
	if _, err = tx.Exec("INSERT INTO app_restrictions(tenant_id,role,collection,operation,field_name) VALUES ('A','publisher','articles','access','body')"); err != nil {
		t.Fatal(err)
	}
	hidden, _ := json.Marshal(run(history))
	if strings.Contains(string(hidden), "body") || !strings.Contains(string(hidden), "date") {
		t.Fatal(string(hidden))
	}
}

func TestActivityClient(t *testing.T) {
	r := httptest.NewRequest("POST", "/graphql", nil)
	r.RemoteAddr = "[::1]:9000"
	r.Header.Set("X-Forwarded-For", "192.0.2.1")
	agent := strings.Repeat("a", 512)
	r.Header.Set("User-Agent", agent)
	r.Header.Set("Origin", "https://example.org:8443")
	if got := requestClient(r); got != (clientInfo{"::1", agent, "https://example.org:8443"}) {
		t.Fatal(got)
	}
	for _, raw := range []string{"null", "https://u@example.org", "https://example.org/path", "https://example.org?x", "https://example.org#", "file://example.org", "https://" + agent} {
		r.Header.Set("Origin", raw)
		if requestClient(r).origin != "" {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{agent + "a", "a\x00b", "\xff"} {
		r.Header.Set("User-Agent", raw)
		if requestClient(r).agent != "" {
			t.Fatal("invalid user agent accepted")
		}
	}
}

func TestActivityMembership(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	res := api.Execute(ctx, `mutation{products(insert:{name:"membership probe",price:1}){id}}`, "", nil)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	id := res.Data.(map[string]any)["products"].([]any)[0].(map[string]any)["id"]
	defer func() {
		for _, q := range []string{"DELETE FROM app_products WHERE id=", "DELETE FROM app_events WHERE collection='products' AND item_id="} {
			if _, err := db.Exec(q+d.Bind(1), id); err != nil {
				t.Error(err)
			}
		}
	}()
	start := make(chan struct{})
	results := make(chan string, 2)
	for _, tag := range []string{"1", "2"} {
		go func() {
			<-start
			r := api.Execute(ctx, fmt.Sprintf("mutation{setProductTags(changes:[{id:%v,expectedIds:[],ids:[%s]}])}", id, tag), "", nil)
			if len(r.Errors) > 0 {
				results <- ""
				return
			}
			results <- tag
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a == "") == (b == "") {
		t.Fatal(a, b)
	}
	var count int
	var stored, data string
	q := "SELECT COUNT(*), MIN(j.tag_id), MIN(e.change_data) FROM app_product_tags j JOIN app_events e ON e.item_id=j.product_id AND e.tenant_id=j.tenant_id WHERE e.collection='products' AND e.event='UPDATE' AND j.product_id=" + d.Bind(1)
	if err := db.QueryRow(q, id).Scan(&count, &stored, &data); err != nil {
		t.Fatal(err)
	}
	var snapshot struct{ After struct{ Tags []string } }
	if err := json.Unmarshal([]byte(data), &snapshot); err != nil || count != 1 || stored != a+b || len(snapshot.After.Tags) != 1 || snapshot.After.Tags[0] != stored {
		t.Fatal(count, stored, data, err)
	}
	// Reverse the order used by the editor. A failed second root must also
	// discard the association and its event when the association ran first.
	for _, price := range []int{9, 1} {
		r := api.Execute(ctx, fmt.Sprintf(`mutation{
			setProductTags(changes:[{id:%[1]v,expectedIds:[%[2]s],ids:[]}])
			products(changes:[{id:%[1]v,expected:{price:{eq:%[3]d}},patch:{price:2}}]){id}
		}`, id, stored, price), "", nil)
		if price == 9 {
			if len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" {
				t.Fatal(r.Errors)
			}
		} else if len(r.Errors) != 0 {
			t.Fatal(r.Errors)
		}
	}
	var groups int
	q = "SELECT COUNT(*),COUNT(DISTINCT operation_id) FROM app_events WHERE collection='products' AND item_id=" + d.Bind(1)
	if err := db.QueryRow(q, id).Scan(&count, &groups); err != nil || count != 4 || groups != 3 {
		t.Fatal(count, groups, err)
	}
}

func TestActivityItemIDs(t *testing.T) {
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	r := api.Execute(ctx, `{__type(name:"ItemIds"){name}}`, "", nil)
	if len(r.Errors) != 0 || r.Data.(map[string]any)["__type"] != nil {
		t.Fatal(r.Errors, r.Data)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const insert = "INSERT INTO app_products(id,tenant_id,name,price) VALUES(901,'A','reserved',1)"
	for _, q := range []string{
		"SAVEPOINT probe", insert, "ROLLBACK TO SAVEPOINT probe", insert,
		"INSERT INTO app_tags(id,tenant_id,name) VALUES(901,'A','same ID')",
		"DELETE FROM app_products WHERE id IN (1,901)",
		"SAVEPOINT removed",
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	for _, id := range []int{1, 901} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO app_products(id,tenant_id,name,price) VALUES("+d.Bind(1)+",'A','replacement',2)", id); err == nil {
			t.Fatal("reused", id)
		}
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT removed"); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM app_item_ids WHERE collection IN ('products','tags') AND item_id IN (1,901)").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}

// Direct SQL can create junction rows outside the application's tenant
// checks. The audit snapshot must still exclude both kinds of mismatch.
func TestActivityProductCascade(t *testing.T) {
	testActivityCascade(t, "products", "tags", `["11","2"]`,
		"INSERT INTO app_products(id,tenant_id,name,price) VALUES(701,'A','cascade probe',2),(702,'A','empty probe',3)",
		"INSERT INTO app_tags(id,tenant_id,name) VALUES(11,'A','cascade probe')",
		"INSERT INTO app_product_tags(product_id,tag_id,tenant_id) VALUES(701,2,'A'),(701,11,'A'),(701,1,'B'),(701,3,'A')",
		"DELETE FROM app_products WHERE id IN (701,702)",
		"SELECT COUNT(*) FROM app_product_tags WHERE product_id=701")
}

func TestActivityTagCascade(t *testing.T) {
	testActivityCascade(t, "tags", "products", `["71001","71002"]`,
		"INSERT INTO app_products(id,tenant_id,name,price,category_id) VALUES(71001,'A','a',2,NULL),(71002,'A','b',3,3),(71003,'B','c',2,NULL),(71004,'A','d',2,NULL),(71005,'a','e',2,NULL)",
		"INSERT INTO app_tags(id,tenant_id,name) VALUES(71001,'A','cascade probe'),(71002,'A','empty probe')",
		"INSERT INTO app_product_tags(product_id,tag_id,tenant_id) VALUES(71001,71001,'A'),(71002,71001,'A'),(71003,71001,'A'),(71004,71001,'a'),(71005,71001,'A')",
		"DELETE FROM app_tags WHERE id IN (71001,71002)",
		"SELECT COUNT(*) FROM app_product_tags WHERE tag_id=71001")
}

func testActivityCascade(t *testing.T, collection, field, want, products, tags, links, remove, count string) {
	t.Helper()
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, q := range []string{products, tags, links, remove} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := tx.QueryRow(count).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	reader := activityReader(tx)
	res := api.ExecuteOn(ctx, reader, `{events(where:{collection:{eq:"`+collection+`"},event:{eq:"DELETE"}},orderBy:{id:desc},limit:2){label changes{field before after reversible}}}`, "", nil)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if reader.queries != 1 || len(res.Data.(map[string]any)["events"].([]any)) != 2 {
		t.Fatal(reader.queries, res.Data)
	}
	seen := 0
	for _, v := range res.Data.(map[string]any)["events"].([]any) {
		event := v.(map[string]any)
		for _, item := range event["changes"].([]any) {
			c := item.(map[string]any)
			if c["field"] != field {
				continue
			}
			seen++
			if event["label"] != "cascade probe" || c["before"] != want || c["after"] != nil || c["reversible"] != false {
				t.Fatal(event)
			}
		}
	}
	if seen != 1 {
		t.Fatal(res.Data)
	}
}

func activityReader(r engine.Runner) *queryCounter {
	return &queryCounter{Runner: r, match: []string{"app_events", "app_product", "app_tags"}}
}

type queryCounter struct {
	engine.Runner
	match           []string
	queries, writes int
}

func (my *queryCounter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	my.writes++
	return my.Runner.ExecContext(ctx, query, args...)
}

func (my *queryCounter) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	for _, part := range my.match {
		if strings.Contains(query, part) {
			my.queries++
			break
		}
	}
	return my.Runner.QueryContext(ctx, query, args...)
}

func TestActivityOperationVisibility(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// A hidden product blocks the whole product batch. A different tenant
	// and collection do not block an otherwise complete operation.
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_events(tenant_id,collection,item_id,event,label,operation_id,category_at_event) VALUES
		('A','products',1,'UPDATE','probe','visibility',3),
		('A','products',1,'UPDATE','probe','visibility',NULL),
		('A','products',2,'UPDATE','probe','visibility',3),
		('A','products',2,'UPDATE','probe','visible',3),
		('B','products',2,'UPDATE','probe','visible',2),
		('A','articles',2,'UPDATE','probe','visible',NULL)`); err != nil {
		t.Fatal(err)
	}
	const doc = `{events(where:{operationId:{in:["visibility","visible"]},collection:{eq:"products"}},orderBy:{id:asc}){operationVisible}}`
	for i, want := range []string{
		`[{"operationVisible":true},{"operationVisible":true},{"operationVisible":true},{"operationVisible":true}]`,
		`[{"operationVisible":false},{"operationVisible":false},{"operationVisible":true}]`,
	} {
		if i == 1 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO app_restrictions(tenant_id,role,collection,operation,field_name,category_id) VALUES ('A','publisher','products','scope','*',3)"); err != nil {
				t.Fatal(err)
			}
		}
		reader := activityReader(tx)
		r := api.ExecuteOn(ctx, reader, doc, "", nil)
		if len(r.Errors) > 0 {
			t.Fatal(r.Errors)
		}
		got, _ := json.Marshal(r.Data.(map[string]any)["events"])
		if string(got) != want || reader.queries != i+1 {
			t.Fatal(string(got), reader.queries)
		}
	}
}

func TestActivityTagRace(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	created := api.Execute(ctx, `mutation{products(insert:{name:"race probe",price:1}){id} tags(insert:{name:"race probe"}){id}}`, "", nil)
	if len(created.Errors) > 0 {
		t.Fatal(created.Errors)
	}
	id := func(key string) string {
		return fmt.Sprint(created.Data.(map[string]any)[key].([]any)[0].(map[string]any)["id"])
	}
	product, tag := id("products"), id("tags")
	defer func() {
		for table, key := range map[string]string{"products": product, "tags": tag} {
			for _, q := range []string{"DELETE FROM app_" + table + " WHERE id=", "DELETE FROM app_events WHERE collection='" + table + "' AND item_id="} {
				if _, err := db.Exec(q+d.Bind(1), key); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	start := make(chan struct{})
	run := func(doc string) <-chan bool {
		done := make(chan bool, 1)
		go func() {
			<-start
			done <- len(api.Execute(ctx, doc, "", nil).Errors) == 0
		}()
		return done
	}
	remove := "mutation{tags(id:" + tag + ",delete:true){id}}"
	added := run("mutation{setProductTags(changes:[{id:" + product + ",expectedIds:[],ids:[" + tag + "]}])}")
	deleted := run(remove)
	close(start)
	ok := <-added
	if !<-deleted && (!ok || !<-run(remove)) {
		t.Fatal("tag deletion failed")
	}
	var events, links, updates int
	var data string
	q := "SELECT COUNT(*), MIN(change_data), (SELECT COUNT(*) FROM app_product_tags WHERE tag_id=" + d.Bind(1) + "), (SELECT COUNT(*) FROM app_events WHERE collection='products' AND event='UPDATE' AND item_id=" + d.Bind(2) + ") FROM app_events WHERE collection='tags' AND event='DELETE' AND item_id=" + d.Bind(3)
	if err := db.QueryRow(q, tag, product, tag).Scan(&events, &data, &links, &updates); err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Before struct{ Products map[string]json.RawMessage }
	}
	if err := json.Unmarshal([]byte(data), &snapshot); err != nil {
		t.Fatal(err)
	}
	_, captured := snapshot.Before.Products[product]
	if events != 1 || links != 0 || updates != len(snapshot.Before.Products) || ok != captured {
		t.Fatal(ok, events, links, updates, data)
	}
}

// Direct changes are edge deltas. Even a single SQL UPDATE can remove a
// membership from one product and add it to another in a different category.
func TestActivityExternalTags(t *testing.T) {
	db, _ := storageDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	run := func(q string) {
		t.Helper()
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	run("INSERT INTO app_products(id,tenant_id,name,category_id,price) VALUES(72001,'A','from',3,1),(72002,'A','to',2,1),(72003,'B','hidden',NULL,1)")
	run("INSERT INTO app_tags(id,tenant_id,name) VALUES(72001,'A','external one'),(72002,'A','external two'),(72003,'B','hidden tag')")
	const add = "INSERT INTO app_product_tags(product_id,tag_id,tenant_id) VALUES"
	run("SAVEPOINT probe")
	run(add + "(72001,72002,'A')")
	run("ROLLBACK TO probe")
	run(add + "(72001,72003,'A'),(72003,72001,'A'),(72001,72002,'a')")
	run("DELETE FROM app_product_tags WHERE product_id IN (72001,72003)")
	run(add + "(72001,72001,'A')")
	run("UPDATE app_product_tags SET tag_id=tag_id WHERE product_id=72001")
	run("UPDATE app_product_tags SET tag_id=72002 WHERE product_id=72001")
	run("UPDATE app_product_tags SET product_id=72002 WHERE product_id=72001")
	run("DELETE FROM app_product_tags WHERE product_id=72002")
	run(add + "(72001,72001,'A'),(72002,72002,'A')")
	run("DELETE FROM app_tags WHERE id=72001")
	run("DELETE FROM app_products WHERE id=72002")
	rows, err := tx.Query(`SELECT item_id,category_at_event,change_data,actor,operation_id FROM app_events
 WHERE collection='products' AND event='UPDATE' AND item_id IN (72001,72002,72003) ORDER BY item_id,id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var product, category int
		var raw string
		var actor, operation sql.NullString
		if err := rows.Scan(&product, &category, &raw, &actor, &operation); err != nil {
			t.Fatal(err)
		}
		var edge struct {
			Source        string
			Before, After struct{ TagID json.RawMessage }
		}
		if err := json.Unmarshal([]byte(raw), &edge); err != nil || actor.Valid || operation.Valid || edge.Source != "products" {
			t.Fatal(err, actor, operation, raw)
		}
		got = append(got, fmt.Sprintf("%d/%d:%s>%s", product, category, edge.Before.TagID, edge.After.TagID))
	}
	const want = "72001/3:null>72001 72001/3:72001>72002 72001/3:72002>null 72001/3:null>72001 72002/2:null>72002 72002/2:72002>null 72002/2:null>72002"
	if err := rows.Err(); err != nil || strings.Join(got, " ") != want {
		t.Fatal(err, got)
	}
}
