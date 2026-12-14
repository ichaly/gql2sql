package main

import (
	"context"
	"errors"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/cms"
)

const flowDDL = `
CREATE TABLE app_flows(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(100) NOT NULL CHECK(trim(name)<>''),event VARCHAR(32) NOT NULL CHECK(event IN ('submitReview','publish','rejectReview','unpublish')),state VARCHAR(12) NOT NULL DEFAULT 'paused' CHECK(state IN ('active','paused')),UNIQUE(id,tenant_id));
CREATE INDEX flow_event ON app_flows(tenant_id,event,state,id);
CREATE TABLE app_operations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,flow_id INTEGER NOT NULL,step SMALLINT NOT NULL CHECK(step>0),kind VARCHAR(32) NOT NULL CHECK(kind IN ('requireBody','requireDate','notifyEditor','notifyPublisher','notifyReader')),UNIQUE(tenant_id,flow_id,step),FOREIGN KEY(flow_id) REFERENCES app_flows(id) ON DELETE CASCADE,FOREIGN KEY(flow_id,tenant_id) REFERENCES app_flows(id,tenant_id) ON DELETE CASCADE);
CREATE TABLE app_runs(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,flow_name VARCHAR(100) NOT NULL,event VARCHAR(32) NOT NULL,article_id INTEGER NOT NULL,actor VARCHAR(32) NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX run_log ON app_runs(tenant_id,id);
INSERT INTO app_flows VALUES(1,'A','送审通知','submitReview','active'),(2,'A','发布通知','publish','active'),(3,'A','驳回通知','rejectReview','active'),(4,'A','撤回通知','unpublish','active');
INSERT INTO app_operations VALUES(1,'A',1,1,'notifyPublisher'),(2,'A',2,1,'notifyEditor'),(3,'A',3,1,'notifyEditor'),(4,'A',4,1,'notifyEditor');
`

func registerFlows(cfg *engine.Config, collections map[string]cms.Collection, steps []cms.Transition) {
	events := make([]string, len(steps))
	for i, s := range steps {
		events[i] = s.Name
	}
	event := cms.Label{Zh: "触发事件", En: "Trigger", Options: events}
	collections["app_flows"] = cms.Collection{Zh: "自动化流程", En: "Flows", Display: "name", Fields: map[string]cms.Label{
		"name": {Zh: "流程名称", En: "Flow name"}, "event": event, "state": {Zh: "运行状态", En: "Status", Options: []string{"paused", "active"}},
	}}
	collections["app_operations"] = cms.Collection{Zh: "流程操作", En: "Operations", Display: "kind", Fields: map[string]cms.Label{
		"flow_id": {Zh: "所属流程", En: "Flow"}, "step": {Zh: "执行顺序", En: "Sequence"}, "kind": {Zh: "操作类型", En: "Operation", Options: []string{"requireBody", "requireDate", "notifyEditor", "notifyPublisher", "notifyReader"}},
	}}
	collections["app_runs"] = cms.Collection{Zh: "执行记录", En: "Flow logs", Display: "flow_name", Fields: map[string]cms.Label{
		"flow_name": {Zh: "流程名称", En: "Flow name"}, "event": event, "article_id": {Zh: "文章编号", En: "Article ID"}, "actor": {Zh: "触发人", En: "Initiator"}, "created_at": {Zh: "执行时间", En: "Executed at"},
	}}
	cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "app_runs", Operations: []string{"get", "list", "count"}})
}

// 在状态变更的事务内读取一次有序操作，关闭游标后再写入，避免占用第二条连接。
func runFlows(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant, event string, id any) error {
	rows, err := r.QueryContext(ctx, `SELECT f.id,f.name,o.kind,CASE WHEN trim(coalesce(a.body,''))='' THEN 0 ELSE 1 END,CASE WHEN trim(coalesce(a.date,''))='' THEN 0 ELSE 1 END
 FROM app_flows f JOIN app_operations o ON o.flow_id=f.id AND o.tenant_id=f.tenant_id
 JOIN app_articles a ON a.tenant_id=f.tenant_id AND a.id=`+d.Bind(1)+` WHERE f.tenant_id=`+d.Bind(2)+" AND f.event="+d.Bind(3)+" AND f.state='active' ORDER BY f.id,o.step", id, tenant, event)
	if err != nil {
		return err
	}
	defer rows.Close()
	type operation struct {
		flow       int64
		name, kind string
	}
	var ops []operation
	var body, date int
	for rows.Next() {
		var op operation
		if err := rows.Scan(&op.flow, &op.name, &op.kind, &body, &date); err != nil {
			return err
		}
		ops = append(ops, op)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, op := range ops {
		switch op.kind {
		case "requireBody", "requireDate":
			if op.kind == "requireBody" && body == 0 || op.kind == "requireDate" && date == 0 {
				return errors.New("flow condition failed")
			}
		default:
			role, ok := map[string]string{"notifyReader": "reader", "notifyEditor": "editor", "notifyPublisher": "publisher"}[op.kind]
			if !ok {
				return errors.New("invalid operation")
			}
			if _, err := r.ExecContext(ctx, "INSERT INTO app_notifications(tenant_id,recipient,article_id,subject) SELECT tenant_id,id,"+d.Bind(1)+","+d.Bind(2)+" FROM app_accounts WHERE tenant_id="+d.Bind(3)+" AND role="+d.Bind(4)+" AND status='active'", id, event, tenant, role); err != nil {
				return err
			}
		}
		if i+1 == len(ops) || ops[i+1].flow != op.flow {
			if _, err := r.ExecContext(ctx, "INSERT INTO app_runs(tenant_id,flow_name,event,article_id,actor) VALUES("+d.Bind(1)+","+d.Bind(2)+","+d.Bind(3)+","+d.Bind(4)+","+d.Bind(5)+")", tenant, op.name, event, id, ctx.Value(identity{}).(session).id); err != nil {
				return err
			}
		}
	}
	return nil
}
