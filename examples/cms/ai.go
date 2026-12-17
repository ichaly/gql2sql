package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	"gitee.com/ichaly/gql2sql/extensions/runs"
	gql "github.com/gql-go/graphql"
)

const aiDDL = `
CREATE TABLE __gql2sql_ai_runs(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(64) NOT NULL,active_key VARCHAR(40),lease_until BIGINT,state VARCHAR(16) NOT NULL,revision BIGINT NOT NULL,UNIQUE(owner_ref,active_key));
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

type generation struct {
	endpoint, key, model string
	transport            http.RoundTripper
}

func (my generation) register(lifetime context.Context, cfg *engine.Config, db *sql.DB, d catalog.Dialect) error {
	const ttl = 15 * time.Second
	store := runs.New(db, d, "__gql2sql_ai_runs", "__gql2sql_ai_events")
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
	cfg.Extensions = append(cfg.Extensions, store.Events("aiEvents", aiOwner), func(s *engine.Schema) error {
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
		args := gql.FieldConfigArgument{
			"model":           {Type: gql.NewNonNull(gql.String), DefaultValue: my.model, Description: "当前启用的模型。"},
			"prompt":          {Type: gql.NewNonNull(gql.String)},
			"outputSchema":    {Type: gql.NewNonNull(engine.JSONScalar()), Description: "JSON Schema Draft 7 对象结构。"},
			"maxOutputTokens": {Type: gql.NewNonNull(gql.Int), DefaultValue: 2048, Description: "输出上限，256 到 8192。"},
		}
		return s.ExternalMutation("aiObject", "生成结构化对象，使用 aiEvents 跟随或重放。", args, fields, func(p gql.ResolveParams) (any, error) {
			owner, err := aiOwner(p.Context)
			if err != nil {
				return nil, err
			}
			tokens := p.Args["maxOutputTokens"].(int)
			if p.Args["model"] != my.model || tokens > 8192 {
				return nil, unavailable
			}
			task, err := ai.PrepareObject(my.endpoint, my.key, my.model, p.Args["prompt"].(string), p.Args["outputSchema"].(string), tokens, my.transport)
			if err != nil {
				return nil, err
			}
			id, err := store.Start(p.Context, owner, "object", my.model, ttl)
			if err != nil {
				return nil, err
			}
			go func() {
				ctx, cancel := context.WithTimeout(lifetime, 2*time.Minute)
				defer cancel()
				if err := store.Work(ctx, id, ttl, task.Run); err != nil && !errors.Is(err, runs.ErrInactive) && !errors.Is(err, context.Canceled) {
					log.Print("结构化生成未完成")
				}
			}()
			return map[string]any{"runId": id}, nil
		})
	})
	return nil
}
