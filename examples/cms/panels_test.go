package main

import (
	"context"
	"fmt"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestPanelLayout(t *testing.T) {
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor"})
	if _, err = db.Exec("INSERT INTO app_dashboards(id,tenant_id,name) VALUES(75201,'A','layout-test')"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_dashboards WHERE id=75201")
	if _, err = db.Exec("INSERT INTO app_panels(id,tenant_id,dashboard_id,title,source,metric,position_x,position_y,width,height) VALUES(75201,'A',75201,'left','products','count',0,0,3,3),(75202,'A',75201,'right','products','count',6,0,3,3)"); err != nil {
		t.Fatal(err)
	}
	move := func(id, x int) string {
		return fmt.Sprintf("panels(id:%d,update:{positionX:%d},returnRows:false){id}", id, x)
	}
	check := func(want bool, doc string) {
		t.Helper()
		result := api.Execute(ctx, "mutation{"+doc+"}", "", nil)
		if (len(result.Errors) == 0) != want || !want && (result.Data != nil || result.Errors[0].Message != "panel overlap") {
			t.Fatal(doc, result)
		}
	}
	check(false, move(75201, 4))
	check(true, "a:"+move(75201, 6)+" b:"+move(75202, 0))
	check(false, "panels(changes:[{id:75201,patch:{positionX:5}},{id:75202,patch:{positionX:3}}]){id}")
	check(true, move(75202, 0))
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan bool, 2)
	for _, id := range []int{75201, 75202} {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer conn.Close()
			<-start
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer tx.Rollback()
			res := api.ExecuteOn(ctx, tx, "mutation{"+move(id, 3)+"}", "", nil)
			if len(res.Errors) > 0 {
				results <- false
				return
			}
			if err := tx.Commit(); err != nil {
				t.Error(err)
				return
			}
			results <- true
		})
	}
	close(start)
	wg.Wait()
	close(results)
	var successes int
	for ok := range results {
		if ok {
			successes++
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM app_panels WHERE dashboard_id=75201 AND position_x=3").Scan(&count); err != nil || count != 1 || successes != 1 {
		t.Fatal(err, count, successes)
	}
}
