package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
)

func TestFlowPath(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor", tenant: "A"})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE app_flows SET state='paused' WHERE tenant_id='A'")
	exec("INSERT INTO app_articles(id,tenant_id,title,body) VALUES(981001,'A','flow-path','present')")
	exec("INSERT INTO app_flows(id,tenant_id,name,event,state,entry_step) VALUES(981002,'A','trace-test','publish','active',201)")
	values := make([]string, 0, 201)
	for i := 1; i <= 201; i++ {
		next := "NULL"
		if i > 1 {
			next = fmt.Sprint(i - 1)
		}
		values = append(values, fmt.Sprintf("(%d,'A',981002,%d,'requireBody',%s)", 982000+i, i, next))
	}
	exec("INSERT INTO app_operations(id,tenant_id,flow_id,step,kind,resolve_step) VALUES " + strings.Join(values, ","))
	counter := &queryCounter{Runner: tx, match: []string{""}}
	if err := runFlows(ctx, counter, d, "A", cmsmeta.Transition{Name: "publish", From: "review", To: "published"}, 981001, nil); err != nil || counter.queries != 1 || counter.writes != 1 {
		t.Fatal(err, counter.queries, counter.writes)
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT trace FROM app_runs WHERE tenant_id='A' AND item_id=981001 AND flow_name='trace-test' AND actor='editor'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var trace []flowTrace
	if err := json.Unmarshal(raw, &trace); err != nil || len(trace) != 201 {
		t.Fatal(err, len(trace))
	}
	for i, visit := range trace {
		if visit != (flowTrace{Position: i + 1, Step: 201 - i, Kind: "requireBody", Status: "resolve"}) {
			t.Fatal(i, visit)
		}
	}
	exec("UPDATE app_operations SET resolve_step=201 WHERE flow_id=981002 AND step=1")
	if err := runFlows(ctx, counter, d, "A", cmsmeta.Transition{Name: "publish", From: "review", To: "published"}, 981001, nil); err == nil || err.Error() != "invalid flow path" || counter.queries != 2 || counter.writes != 1 {
		t.Fatal(err, counter.queries, counter.writes)
	}
}
