package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	"gitee.com/ichaly/gql2sql/extensions/cms"
	"gitee.com/ichaly/gql2sql/extensions/runs"
	gql "github.com/gql-go/graphql"
)

const aiDDL = `
CREATE TABLE __gql2sql_ai_threads(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(64) NOT NULL,slot INTEGER NOT NULL,title VARCHAR(100) NOT NULL,turn_no INT NOT NULL,CONSTRAINT __gql2sql_ai_threads_slot UNIQUE(owner_ref,slot));
CREATE TABLE __gql2sql_ai_runs(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(64) NOT NULL,active_key VARCHAR(40),lease_until BIGINT,state VARCHAR(16) NOT NULL,revision BIGINT NOT NULL,thread_id VARCHAR(40),turn_no INT,UNIQUE(owner_ref,active_key),UNIQUE(thread_id,turn_no),FOREIGN KEY(thread_id) REFERENCES __gql2sql_ai_threads(id) ON DELETE CASCADE);
CREATE INDEX ai_expiry ON __gql2sql_ai_runs(lease_until,id);
CREATE TABLE __gql2sql_ai_events(run_id VARCHAR(40) NOT NULL,revision BIGINT NOT NULL,kind VARCHAR(16) NOT NULL,body TEXT NOT NULL,PRIMARY KEY(run_id,revision),FOREIGN KEY(run_id) REFERENCES __gql2sql_ai_runs(id) ON DELETE CASCADE);
`

func aiOwner(ctx context.Context) (string, error) {
	who, _ := ctx.Value(identity{}).(session)
	if who.id == "" || who.share != "" || !who.read {
		return "", unavailable
	}
	return digest(who.tenant + "\x00" + who.id), nil
}

type toolOwner struct{}

var contextSources = cms.Sources{
	"articles":   {"title", "body", "status", "date"},
	"products":   {"name", "price", "stock"},
	"categories": {"name"},
	"tags":       {"name"},
}

type generation struct {
	api                  *engine.Engine
	endpoint, key, model string
	transport            http.RoundTripper
}

func reviewStore(db *sql.DB, d catalog.Dialect) *runs.Store {
	store := runs.New(db, d, "__gql2sql_ai_runs", "__gql2sql_ai_events")
	b := d.Bind
	// Never include arguments or model output in the inbox.
	insert := `INSERT INTO app_notifications(tenant_id,recipient,review_run,subject)
 SELECT a.tenant_id,a.id,r.id,CASE WHEN a.ui_language='en-US' THEN 'AI approval requested' ELSE 'AI 操作待确认' END
 FROM app_accounts a JOIN __gql2sql_ai_runs r ON r.owner_ref=` + b(1) + `
 WHERE r.id=` + b(2) + " AND a.id=" + b(3) + " AND a.tenant_id=" + b(4) + " AND a.status='active'"
	store.OnReview = func(ctx context.Context, tx *sql.Tx, id string) error {
		owner, err := aiOwner(ctx)
		if err != nil {
			return err
		}
		who := ctx.Value(identity{}).(session)
		result, err := tx.ExecContext(ctx, insert, owner, id, who.id, who.tenant)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return unavailable
		}
		return nil
	}
	return store
}

func (my *generation) register(lifetime context.Context, cfg *engine.Config, db *sql.DB, d catalog.Dialect) error {
	const ttl = 15 * time.Second
	store := reviewStore(db, d)
	threads, err := store.Threads("__gql2sql_ai_threads", 3)
	if err != nil {
		return err
	}
	if err := db.QueryRowContext(lifetime, "SELECT COUNT(t.turn_no)+COUNT(t.slot)+COUNT(t.title)+COUNT(r.turn_no) FROM __gql2sql_ai_threads t JOIN __gql2sql_ai_runs r ON r.thread_id=t.id WHERE 1=0").Scan(new(int)); err != nil {
		return errors.Join(errors.New("请先迁移对话与任务表"), err)
	}
	if _, err := store.Sweep(lifetime); err != nil {
		return errors.Join(errors.New("无法回收生成任务，请检查数据库与任务表"), err)
	}
	go func() {
		ticker := time.NewTicker(ttl)
		defer ticker.Stop()
		for {
			select {
			case <-lifetime.Done():
				return
			case <-ticker.C:
				if _, err := store.Sweep(lifetime); err != nil && lifetime.Err() == nil {
					log.Print("生成任务回收失败")
				}
			}
		}
	}()
	// A queued tool must still belong to the same active user and tenant.
	authenticate := cfg.Authenticate
	cfg.Authenticate = func(ctx context.Context, r engine.Runner) (context.Context, error) {
		expected, _ := ctx.Value(toolOwner{}).(string)
		fresh, err := authenticate(ctx, r)
		if err != nil || fresh == nil || expected == "" {
			return fresh, err
		}
		if got, err := aiOwner(fresh); err != nil || got != expected {
			return nil, unavailable
		}
		return fresh, nil
	}
	cfg.Extensions = append(cfg.Extensions, store.Events("aiEvents", aiOwner), store.Review("reviewAiTool", "aiPendingTools", "aiEvents", aiOwner), func(s *engine.Schema) error {
		fields := gql.Fields{"runId": {Type: gql.NewNonNull(gql.ID)}}
		if err := s.ExternalMutation("cancelAiRun", "请求取消本人尚未完成的生成任务。", gql.FieldConfigArgument{"runId": {Type: gql.NewNonNull(gql.ID)}}, fields, func(p gql.ResolveParams) (any, error) {
			owner, err := aiOwner(p.Context)
			if err != nil {
				return nil, err
			}
			id := p.Args["runId"].(string)
			return map[string]any{"runId": id}, store.Cancel(p.Context, owner, id)
		}); err != nil {
			return err
		}
		if err := registerThreads(s, threads); err != nil {
			return err
		}
		launch := func(id string, run func(context.Context, func(string) error) (string, error)) {
			go func() {
				ctx, cancel := context.WithTimeout(lifetime, 2*time.Minute)
				defer cancel()
				if err := store.Work(engine.WithWritesHeld(ctx), id, ttl, run); err != nil && !errors.Is(err, runs.ErrInactive) && !errors.Is(err, context.Canceled) {
					log.Print("生成未完成")
				}
			}()
		}
		bindFile, err := my.registerFile(s, cfg, db)
		if err != nil {
			return err
		}
		for _, chat := range []bool{false, true} {
			args := gql.FieldConfigArgument{
				"model":           {Type: gql.NewNonNull(gql.String), DefaultValue: my.model, Description: "当前启用的模型。"},
				"prompt":          {Type: gql.NewNonNull(gql.String)},
				"maxOutputTokens": {Type: gql.NewNonNull(gql.Int), DefaultValue: 2048, Description: "输出上限，256 到 8192。"},
			}
			name, desc, out := "aiObject", "生成结构化对象，使用 aiEvents 跟随或重放。", fields
			if chat {
				name, desc = "aiChat", "发送一条消息，省略 threadId 创建对话，沿用最近 20 轮成功历史。"
				if bindFile != nil {
					args["files"] = &gql.ArgumentConfig{Type: gql.NewList(gql.NewNonNull(gql.ID)), Description: "本轮按顺序提供 1 至 10 个不同的 PDF 引用，来自 aiFileUpload。无附件时省略。"}
				}
				args["context"] = &gql.ArgumentConfig{Type: contextSources.Input("Ai"), Description: "仅本轮使用，发送前按当前权限读取。"}
				args["stockTool"] = &gql.ArgumentConfig{Type: gql.NewNonNull(gql.NewEnum(gql.EnumConfig{Name: "AiToolApproval", Values: gql.EnumValueConfigMap{"disabled": {Value: "disabled"}, "ask": {Value: "ask"}, "always": {Value: "always"}}})), DefaultValue: "disabled", Description: "按商品编号查询库存并将结果发送给模型。仅本次提问有效。"}
				args["threadId"] = &gql.ArgumentConfig{Type: gql.ID}
				out = gql.Fields{"runId": {Type: gql.NewNonNull(gql.ID)}, "threadId": {Type: gql.NewNonNull(gql.ID)}}
			} else {
				args["outputSchema"] = &gql.ArgumentConfig{Type: gql.NewNonNull(engine.JSONScalar()), Description: "JSON Schema Draft 7 对象结构。"}
			}
			if err := s.ExternalMutation(name, desc, args, out, func(p gql.ResolveParams) (any, error) {
				owner, err := aiOwner(p.Context)
				if err != nil {
					return nil, err
				}
				req := ai.Request{Endpoint: my.endpoint, Key: my.key, Model: my.model, Transport: my.transport, Prompt: p.Args["prompt"].(string), Tokens: p.Args["maxOutputTokens"].(int)}
				if p.Args["model"] != my.model || req.Tokens > 8192 {
					return nil, unavailable
				}
				if !chat {
					req.OutputSchema = p.Args["outputSchema"].(string)
					task, err := req.Prepare(nil)
					if err != nil {
						return nil, err
					}
					id, err := store.Start(p.Context, owner, "object", my.model, ttl)
					if err != nil {
						return nil, err
					}
					launch(id, task.Run)
					return map[string]any{"runId": id}, nil
				}
				if err := req.Validate(); err != nil {
					return nil, err
				}
				id, provided := p.Args["threadId"].(string)
				if provided && id == "" {
					return nil, unavailable
				}
				mode := p.Args["stockTool"].(string)
				who, _ := p.Context.Value(identity{}).(session)
				actor := session{id: who.id, hash: who.hash}
				issuer := session{id: who.id, tenant: who.tenant, read: who.read}
				if files, ok := p.Args["files"].([]any); ok {
					req.FileIDs, err = bindFile(actor, owner, files)
					if err != nil {
						return nil, err
					}
				}
				if input, ok := p.Args["context"].(map[string]any); ok {
					resolve, err := contextSources.Bind(my.api, db, input)
					if err != nil {
						return nil, err
					}
					req.Context = func(ctx context.Context) (any, error) {
						return resolve(context.WithValue(actor.context(ctx), toolOwner{}, owner))
					}
				}
				if mode != "disabled" && my.api == nil {
					return nil, unavailable
				}
				turn, err := threads.Start(p.Context, owner, id, req.Prompt, ttl)
				if err != nil {
					return nil, err
				}
				launch(turn.RunID, func(ctx context.Context, emit func(string) error) (string, error) {
					if mode != "disabled" {
						req.Tools = []ai.Tool{my.stockTool(actor, owner, mode)}
						req.Approve = func(ctx context.Context, c ai.Call) (bool, error) {
							return store.Ask(issuer.context(ctx), turn.RunID, c.Arguments)
						}
					}
					previous, err := threads.Messages(ctx, db, owner, turn.ThreadID, 0, 20, true)
					if err != nil {
						return "", err
					}
					history := make([]ai.Message, len(previous))
					for i, m := range previous {
						history[i] = ai.Message{Role: m.Role, Content: m.Body}
					}
					task, err := req.Prepare(history)
					if err != nil {
						return "", err
					}
					return task.Run(ctx, emit)
				})
				return turn, nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return nil
}

func registerThreads(s *engine.Schema, threads *runs.Threads) error {
	id, text, number := gql.NewNonNull(gql.ID), gql.NewNonNull(gql.String), gql.NewNonNull(gql.Int)
	thread := gql.NewObject(gql.ObjectConfig{Name: "AiThread", Fields: gql.Fields{"id": {Type: id}, "title": {Type: text}, "turns": {Type: number}, "activeRunId": {Type: gql.ID, Description: "空字符串表示当前空闲。"}}})
	if err := s.Query("aiThreads", gql.Field{Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(thread))), Description: "当前账号的对话，最多三个。"}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
		owner, err := aiOwner(p.Context)
		if err != nil {
			return nil, err
		}
		return threads.List(p.Context, r, owner)
	}); err != nil {
		return err
	}
	message := gql.NewObject(gql.ObjectConfig{Name: "AiMessage", Fields: gql.Fields{"runId": {Type: id}, "turn": {Type: number}, "role": {Type: text}, "body": {Type: text}, "status": {Type: text}}})
	args := gql.FieldConfigArgument{"threadId": {Type: id}, "before": {Type: gql.Int}, "limit": {Type: gql.Int, DefaultValue: 20}}
	if err := s.Query("aiMessages", gql.Field{Args: args, Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(message))), Description: "从指定轮次之前取最近的完整对话轮次，按时间顺序返回，包含未完成的提问。"}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
		owner, err := aiOwner(p.Context)
		if err != nil {
			return nil, err
		}
		before, _ := p.Args["before"].(int)
		limit, _ := p.Args["limit"].(int)
		return threads.Messages(p.Context, r, owner, p.Args["threadId"].(string), before, limit, false)
	}); err != nil {
		return err
	}
	return s.ExternalMutation("deleteAiThread", "删除本人空闲对话及所属任务和消息。", gql.FieldConfigArgument{"threadId": {Type: id}}, gql.Fields{"threadId": {Type: id}}, func(p gql.ResolveParams) (any, error) {
		owner, err := aiOwner(p.Context)
		if err != nil {
			return nil, err
		}
		key := p.Args["threadId"].(string)
		return map[string]any{"threadId": key}, threads.Delete(p.Context, owner, key)
	})
}

// Only the host selects the document. Execute reauthenticates the original
// session and rechecks row and field access after the decision.
func (my *generation) stockTool(actor session, owner, mode string) ai.Tool {
	return ai.Tool{Name: "productStock", Description: "Read the available stock of one product by ID.", Approval: mode,
		InputSchema: `{"type":"object","properties":{"id":{"type":"string","pattern":"^[1-9][0-9]{0,17}$"}},"required":["id"]}`,
		Execute: func(ctx context.Context, c ai.Call) (string, error) {
			var vars map[string]any
			if err := json.Unmarshal([]byte(c.Arguments), &vars); err != nil {
				return "", err
			}
			res := my.api.Execute(context.WithValue(actor.context(ctx), toolOwner{}, owner), `query Stock($id:ID!){products(id:$id){id stock}}`, "", vars)
			if len(res.Errors) != 0 {
				return "", unavailable
			}
			data, err := json.Marshal(res.Data)
			return string(data), err
		}}
}
