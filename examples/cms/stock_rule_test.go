package main

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/examples/runs"
)

// Only the host picks the operation, cap, actor and notification text.
func TestStockRule(t *testing.T) {
	db, d := storageDB(t)
	setupTasks(t, db)
	db.SetMaxOpenConns(1)
	ctx := session{id: "publisher"}.context(t.Context())
	if _, err := db.Exec("INSERT INTO app_products(id,tenant_id,name,price,stock) VALUES(981101,'A','first',1,0),(981102,'A','second',1,0),(981103,'B','other',1,0)"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_events WHERE item_id BETWEEN 981101 AND 981103")
	defer db.Exec("DELETE FROM app_products WHERE id BETWEEN 981101 AND 981103")
	defer db.Exec("DELETE FROM app_notifications WHERE subject='自动补货'")
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	store := runs.New(db, d, "__gql2sql_task_runs", "__gql2sql_task_events")
	type row = map[string]any
	rule := runs.Rule{Action: "update", Resource: "products", MaxRows: 1, Write: func(ctx context.Context, tx *sql.Tx) ([]any, error) {
		res := api.ExecuteOn(ctx, tx, `mutation{products(where:{id:{in:[981101,981102,981103]},stock:{eq:0}},update:{stock:10}){id stock}}`, "", nil)
		if len(res.Errors) > 0 {
			return nil, res.Errors[0]
		}
		return res.Data.(row)["products"].([]any), nil
	}, Notify: func(ctx context.Context, tx *sql.Tx, c runs.Change) error {
		res := api.ExecuteOn(ctx, tx, `mutation Note($text:String!,$request:ID!){sendNotification(requestId:$request,recipients:["editor"],subject:"自动补货",message:$text)}`, "", row{"request": c.RunID, "text": fmt.Sprintf("已按规则更新 %d 件商品的库存。", c.Rows)})
		if len(res.Errors) != 0 || !reflect.DeepEqual(res.Data, row{"sendNotification": true}) {
			return fmt.Errorf("notice: %v", res.Errors)
		}
		return nil
	}}
	owner := digest("A\x00publisher")
	check := func(total, events, notes int) {
		t.Helper()
		var stock, foreign, n, m int
		err := db.QueryRow("SELECT SUM(stock),MAX(CASE WHEN tenant_id='B' THEN stock ELSE 0 END),(SELECT COUNT(*) FROM app_events WHERE item_id BETWEEN 981101 AND 981103 AND actor='publisher'),(SELECT COUNT(*) FROM app_notifications WHERE recipient='editor' AND subject='自动补货' AND message='已按规则更新 2 件商品的库存。') FROM app_products WHERE id BETWEEN 981101 AND 981103").Scan(&stock, &foreign, &n, &m)
		if err != nil || foreign != 0 || stock != total || n != events || m != notes {
			t.Fatal(err, stock, foreign, n, m)
		}
	}
	held, err := store.Submit(ctx, owner, "stock", time.Minute, rule)
	if err != nil || held.Rows != 2 || held.DecidedBy != "" {
		t.Fatal(held, err)
	}
	check(0, 0, 0)
	if err := store.Cancel(ctx, owner, held.RunID); err != nil {
		t.Fatal(err)
	}
	rule.MaxRows = 2
	auto, err := store.Submit(ctx, owner, "stock", time.Minute, rule)
	if err != nil || auto.Rows != 2 || auto.DecidedBy != "autonomy:update:products" {
		t.Fatal(auto, err)
	}
	check(20, 2, 1)
}
