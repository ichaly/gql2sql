package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"strconv"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/watch"
	gql "github.com/gql-go/graphql"
)

const stockWatchDDL = `
CREATE TABLE app_stock_watches(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(32) NOT NULL UNIQUE,fence VARCHAR(40) NOT NULL,
 revision BIGINT NOT NULL DEFAULT 0,state VARCHAR(12) NOT NULL DEFAULT 'active',
 data_hash VARCHAR(64) NOT NULL DEFAULT '',cursor_value TEXT NOT NULL,last_error VARCHAR(160),last_data_at BIGINT NOT NULL DEFAULT 0,absence_at BIGINT NOT NULL DEFAULT 0,absence_count BIGINT NOT NULL DEFAULT 0,failure_count INT4 NOT NULL DEFAULT 0,retry_at BIGINT,
 updated_at BIGINT NOT NULL DEFAULT 0,expires_at BIGINT,action_hash VARCHAR(64) NOT NULL,flow_hash VARCHAR(64) NOT NULL,approved_flow_hash VARCHAR(64),rejected_flow_hash VARCHAR(64),flow_preview TEXT,approved_hash VARCHAR(64),rejected_hash VARCHAR(64),FOREIGN KEY(owner_ref) REFERENCES app_accounts(id) ON DELETE CASCADE);
CREATE TABLE app_stock_events(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(32) NOT NULL,watch_id VARCHAR(40) NOT NULL,
 revision BIGINT NOT NULL,data_hash VARCHAR(64) NOT NULL,data_json TEXT NOT NULL,data_truncated BOOLEAN NOT NULL,
 action_hash VARCHAR(64) NOT NULL,delivery_status VARCHAR(20) NOT NULL,
 retry_at BIGINT,delivery_attempts INT4 NOT NULL DEFAULT 0,receipt_json TEXT,completed_at BIGINT,seen BOOLEAN NOT NULL DEFAULT FALSE,
 created_at BIGINT NOT NULL,digest_at BIGINT,window_ms BIGINT,severity VARCHAR(8),summary TEXT,is_digest BOOLEAN NOT NULL DEFAULT FALSE,is_absence BOOLEAN NOT NULL DEFAULT FALSE,
 UNIQUE(owner_ref,watch_id,revision,is_digest),FOREIGN KEY(watch_id) REFERENCES app_stock_watches(id) ON DELETE CASCADE);
CREATE INDEX stock_event_due ON app_stock_events(retry_at,id);
CREATE INDEX stock_digest_due ON app_stock_events(digest_at,id);
CREATE INDEX stock_history ON app_stock_events(owner_ref,watch_id,is_digest,is_absence,data_truncated,created_at,revision);
`

const stockSelection = `{ lowStock { countRows } }`

var stockAbsence = watch.Absence{Window: 24 * time.Hour}

const stockDoc = "subscription Stock " + stockSelection

type stockWatch struct {
	*watch.Inbox
	db           *sql.DB
	d            catalog.Dialect
	flow, action string
	notices      mailWake
}

func registerStockWatch(cfg *engine.Config, db *sql.DB, d catalog.Dialect, notices mailWake) (*stockWatch, error) {
	box, err := watch.NewInbox(db, d, "app_stock_watches", "app_stock_events", 1024)
	if err != nil {
		return nil, err
	}
	flow := digest("lowStock.countRows > 0")
	action, err := (watch.Definition{Document: stockDoc, Absence: stockAbsence}).ActionHash("stockNotice.v1", map[string]any{"flow": flow})
	if err != nil {
		return nil, err
	}
	w := &stockWatch{box, db, d, flow, action, notices}
	const resource = "AppStockWatches"
	b := d.Bind
	cfg.Actions["createStockWatch"] = engine.Action{Resource: resource, Type: gql.NewNonNull(gql.ID), Description: "为本人创建一条待审核的补货提醒。", Run: func(ctx context.Context, r engine.Runner, g engine.Grant, _ map[string]any) (any, error) {
		id := rand.Text()
		_, err := r.ExecContext(ctx, "INSERT INTO app_stock_watches(id,owner_ref,fence,cursor_value,flow_hash,action_hash) VALUES("+b(1)+","+b(2)+","+b(3)+",'',"+b(4)+","+b(5)+")", id, g.Tenant, rand.Text(), flow, action)
		return id, err
	}}
	cfg.Actions["restartStockWatch"] = box.Restart(resource)
	cfg.Actions["pauseStockWatch"] = box.Pause(resource)
	cfg.Actions["resumeStockWatch"] = box.Resume(resource)
	cfg.Actions["reviewStockAction"] = box.ReviewAction(resource, w.resolve)
	cfg.Actions["reviewStockFlow"] = box.ReviewFlow(resource, watch.FlowPreview{
		Resolve: func(context.Context, engine.Runner, string, string) (string, error) { return flow, nil },
		Sample:  gql.NewInputObject(gql.InputObjectConfig{Name: "StockSample", Fields: gql.InputObjectConfigFieldMap{"count": {Type: gql.NewNonNull(gql.Int), Description: "当前可见的低库存商品数量。"}}}),
		Run: func(_ context.Context, _, _, _ string, sample map[string]any) (string, error) {
			return stockVerdict(sample)
		},
	})
	return w, nil
}

func (my *stockWatch) resolve(context.Context, engine.Runner, string, string) (string, error) {
	return my.action, nil
}

func stockVerdict(sample map[string]any) (string, error) {
	count, ok := sample["count"].(int)
	if !ok {
		list, _ := sample["lowStock"].([]any)
		if len(list) != 1 {
			return "", unavailable
		}
		item, _ := list[0].(map[string]any)
		raw, _ := item["countRows"].(string)
		n, err := strconv.Atoi(raw)
		if err != nil {
			return "", err
		}
		count = n
	}
	if count < 0 {
		return "", unavailable
	}
	if count == 0 {
		return "discard", nil
	}
	return "notify", nil
}

func (my *stockWatch) observe(ctx context.Context, plan *engine.PreparedSubscription, rule watch.Assignment, wake mailWake) (err error) {
	ctx, cancel := context.WithCancel(session{id: rule.Owner}.context(ctx))
	defer cancel()
	p, err := my.Load(ctx, rule.Owner, rule.ID, rule.Fence)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && ctx.Err() == nil && !errors.Is(err, watch.ErrStale) {
			if _, saveErr := p.Fail(ctx, 0); saveErr != nil {
				err = errors.Join(err, saveErr)
			}
		}
	}()
	stream, err := plan.Start(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	timer := time.NewTimer(stockAbsence.Window)
	defer timer.Stop()
	var alarm <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-alarm:
			var sent bool
			p, sent, err = p.CheckAbsence(ctx, start, now, stockAbsence)
			if err != nil {
				return err
			}
			if sent {
				wake.notify()
			}
			alarm = nil
		case result, ok := <-stream:
			if !ok {
				return ctx.Err()
			}
			if len(result.Errors) > 0 {
				return unavailable
			}
			data, _ := result.Data.(map[string]any)
			verdict, err := stockVerdict(data)
			var frame watch.Frame
			if err != nil {
				frame.Outcome = watch.FlowFailed
			} else if verdict == "discard" {
				frame.Outcome = watch.Suppressed
			}
			var inserted bool
			p, inserted, err = p.Record(ctx, result, frame)
			if err != nil {
				return err
			}
			alarm = nil
			if frame.Outcome == watch.Deliver {
				if inserted {
					wake.notify()
				}
				if due := p.NextAbsence(start, stockAbsence); !due.IsZero() {
					timer.Reset(time.Until(due))
					alarm = timer.C
				}
			}
		}
	}
}

func (my *stockWatch) deliver(ctx context.Context, api *engine.Engine, item watch.Delivery) error {
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Re-evaluate the same selection in the receipt transaction. A revoked
	// account, narrower scope or empty list must not enqueue a stale notice.
	result := api.ExecuteOn(session{id: item.Owner}.context(ctx), tx, stockSelection, "", nil)
	var notify bool
	if len(result.Errors) > 0 {
		switch result.Errors[0].Message {
		case "session expired", engine.ErrFieldDenied.Error():
		default:
			return result.Errors[0]
		}
	} else {
		data, _ := result.Data.(map[string]any)
		verdict, err := stockVerdict(data)
		if err != nil {
			return err
		}
		notify = verdict == "notify"
	}
	if notify {
		res, err := tx.ExecContext(ctx, `INSERT INTO app_notifications(tenant_id,recipient,subject)
 SELECT tenant_id,id,CASE WHEN ui_language='en-US' THEN 'Check the low stock list' ELSE '请查看补货清单' END
 FROM app_accounts WHERE status='active' AND id=`+my.d.Bind(1), item.Owner)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		notify = n == 1
	}
	if err = item.Complete(ctx, tx, notify, 1, map[string]any{"notified": notify}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if notify {
		my.notices.notify()
	}
	return nil
}

func (my *stockWatch) run(ctx context.Context, api *engine.Engine) {
	plan, err := api.PrepareSubscription(ctx, stockDoc, "", nil)
	if err != nil {
		log.Print("补货订阅配置无效", err)
		return
	}
	wake := make(mailWake, 1)
	report := func(err error) {
		if !errors.Is(err, watch.ErrStale) && !errors.Is(err, context.Canceled) {
			log.Print("补货提醒处理失败", err)
		}
	}
	stopped := make(chan struct{})
	defer func() { <-stopped }()
	go func() {
		defer close(stopped)
		report(my.Run(ctx, watch.Worker{Lease: 30 * time.Second, Sweep: time.Minute, Wake: wake, Resolve: my.resolve, Handle: func(ctx context.Context, item watch.Delivery) error { return my.deliver(ctx, api, item) }, Report: report}))
	}()
	watch.Supervise(ctx, 3*time.Second, func(ctx context.Context) ([]watch.Assignment, error) { return my.Active(ctx, my.action, my.flow) }, func(ctx context.Context, rule watch.Assignment) error { return my.observe(ctx, plan, rule, wake) }, report)
}
