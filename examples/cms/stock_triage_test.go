package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
	"golang.org/x/time/rate"
)

// GraphJin serv/watch_flow_test.go:66-162,192. No stock data leaves the test.
func TestStockTriage(t *testing.T) {
	db, d := storageDB(t)
	box, err := watch.NewInbox(db, d, "app_stock_watches", "app_stock_events", 1024)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM app_products WHERE tenant_id='A' AND stock<20").Scan(&count); err != nil || count == 0 {
		t.Fatal(err, count)
	}
	var calls atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string              `json:"model"`
			Tier     string              `json:"service_tier"`
			Format   map[string]string   `json:"response_format"`
			Messages []map[string]string `json:"messages"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&request); err != nil || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || request.Model != "local" || request.Tier != "standard" || !reflect.DeepEqual(request.Format, map[string]string{"type": "json_object"}) || len(request.Messages) != 2 || request.Messages[0]["role"] != "system" || !reflect.DeepEqual(request.Messages[1], map[string]string{"role": "user", "content": fmt.Sprintf(`{"count":%d}`, count)}) {
			t.Errorf("unexpected provider input %v %v", request, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		severity := "warn"
		if calls.Add(1) == 1 {
			severity = "invalid"
		}
		content := fmt.Sprintf(`{"verdict":"notify","severity":%q,"summary":"需要补货"}`, severity)
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, content)
	}))
	defer provider.Close()
	limit := rate.NewLimiter(rate.Every(time.Minute), 3)
	cfg := watch.TriageConfig{Endpoint: provider.URL, Model: "local", ServiceTier: "standard", Instruction: "检查补货数量", Window: time.Hour}
	flow, err := watch.NewTriage(cfg, provider.Client().Transport, limit.Wait)
	if err != nil {
		t.Fatal(err)
	}
	hash := flow.Hash()
	if _, err := db.Exec("INSERT INTO app_stock_watches(id,owner_ref,fence,cursor_value,flow_hash,action_hash) VALUES('triage','editor','v1','',"+d.Bind(1)+",'')", hash); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_stock_watches WHERE id='triage'")
	host := config(d, security{}, nil)
	host.Actions["reviewStockFlow"] = box.ReviewFlow("AppStockWatch", watch.FlowPreview{
		Resolve: func(context.Context, engine.Runner, string, string) (string, error) { return hash, nil },
		Sample:  gql.NewInputObject(gql.InputObjectConfig{Name: "StockSample", Fields: gql.InputObjectConfigFieldMap{"count": {Type: gql.NewNonNull(gql.Int)}}}),
		Run: func(ctx context.Context, owner, id, h string, sample map[string]any) (string, error) {
			if owner != "editor" || id != "triage" {
				return "", unavailable
			}
			frame, err := flow.Run(ctx, h, sample)
			return frame.Verdict(), err
		},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	api, err := engine.New(ctx, db, d, host)
	if err != nil {
		t.Fatal(err)
	}
	const approve = `mutation Review($hash:String!,$count:Int!){reviewStockFlow(keys:["triage"],decision:approve,expectedFlowHash:$hash,samples:[{count:$count}]){id approvedFlowHash}}`
	type row = map[string]any
	review := func(owner, h string) *gql.Result {
		return api.Execute(session{id: owner}.context(ctx), approve, "", row{"hash": h, "count": count})
	}
	for _, tc := range []struct{ owner, h, message string }{{"other", hash, "action targets unavailable"}, {"editor", "old", "operation failed"}} {
		r := review(tc.owner, tc.h)
		if len(r.Errors) != 1 || r.Errors[0].Message != tc.message || r.Data != nil || calls.Load() != 0 {
			t.Fatal(r, calls.Load())
		}
	}
	for i, want := range []any{nil, hash} {
		r := review("editor", hash)
		if len(r.Errors) != 0 || !reflect.DeepEqual(r.Data, row{"reviewStockFlow": []any{row{"id": "triage", "approvedFlowHash": want}}}) {
			t.Fatal(r)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM app_stock_events WHERE watch_id='triage'").Scan(&n); err != nil || n != 0 {
			t.Fatal(err, n)
		}
		if i == 0 {
			if _, err := box.Load(ctx, "editor", "triage", "v1"); err != watch.ErrStale {
				t.Fatal(err)
			}
		}
	}
	pos, err := box.Load(ctx, "editor", "triage", "v1")
	if err != nil {
		t.Fatal(err)
	}
	result := api.Execute(session{id: "editor"}.context(ctx), stockSelection, "", nil)
	if len(result.Errors) != 0 || !reflect.DeepEqual(result.Data, row{"lowStock": []any{row{"countRows": fmt.Sprint(count)}}}) {
		t.Fatal(result)
	}
	actual, err := strconv.Atoi(result.Data.(row)["lowStock"].([]any)[0].(row)["countRows"].(string))
	if err != nil {
		t.Fatal(err)
	}
	sample := row{"count": actual}
	frame, err := flow.Run(ctx, hash, sample)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := pos.Record(ctx, result, frame); err != nil || !ok {
		t.Fatal(err, ok)
	}
	item, wait, err := box.Take(ctx, time.Minute, nil)
	if err != nil || wait != 0 || item.Owner != "editor" || item.WatchID != "triage" || item.Summary != "需要补货" || item.Verdict != "notify" || item.Severity != "warn" {
		t.Fatal(item, err, wait)
	}
	if err := item.Complete(ctx, db, true, 1, row{"checked": true}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM app_stock_events WHERE owner_ref='editor' AND watch_id='triage' AND severity='warn' AND summary='需要补货' AND delivery_status='delivered' AND delivery_attempts=1 AND retry_at IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	cfg.Instruction = "检查分类"
	other, err := watch.NewTriage(cfg, provider.Client().Transport, limit.Wait)
	if err != nil {
		t.Fatal(err)
	}
	if failed, err := other.Run(ctx, other.Hash(), sample); err == nil || failed.Outcome != watch.FlowFailed || calls.Load() != 3 {
		t.Fatal(failed, err, calls.Load())
	}
}
