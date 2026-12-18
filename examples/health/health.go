// Package health adds scoped dependency checks to the GraphQL query root.
package health

import (
	"context"
	"errors"
	"slices"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// Check must honor cancellation. Errors affect status but are never exposed.
type Check struct {
	Name, Component string
	WarnAfter       time.Duration
	Run             func(context.Context, engine.Runner) error
}

type Source struct {
	ReleaseID, ServiceID string
	// Info grants access to version and query limits. Details separately
	// grants access to per-dependency diagnostics.
	Info, Details func(context.Context) bool
	Timeout       time.Duration
	Checks        []Check
}

// Database reads through the request runner, including within ExecuteOn.
func Database(ctx context.Context, r engine.Runner) error {
	rows, err := r.QueryContext(ctx, "SELECT 1")
	if err != nil {
		return err
	}
	var n int
	if !rows.Next() || rows.Scan(&n) != nil || n != 1 {
		rows.Close()
		return errors.New("database unavailable")
	}
	return rows.Close()
}

func (my Source) Register(s *engine.Schema) error {
	if len(my.Checks) == 0 || my.Timeout <= 0 {
		return errors.New("health checks require a positive timeout and at least one dependency")
	}
	my.Checks = slices.Clone(my.Checks)
	names := make(map[string]bool, len(my.Checks))
	for _, c := range my.Checks {
		if c.Run == nil || c.Name == "" || names[c.Name] || c.Component == "" || c.WarnAfter < 0 {
			return errors.New("invalid health check")
		}
		names[c.Name] = true
	}
	req := gql.NewNonNull
	status := gql.NewEnum(gql.EnumConfig{Name: "HealthStatus", Values: gql.EnumValueConfigMap{"ok": {Value: "ok"}, "warn": {Value: "warn"}, "error": {Value: "error"}}})
	check := gql.NewObject(gql.ObjectConfig{Name: "HealthCheck", Fields: gql.Fields{
		"name": {Type: req(gql.String)}, "componentType": {Type: req(gql.String)}, "status": {Type: req(status)},
		"responseTimeMs": {Type: req(gql.Float)}, "thresholdMs": {Type: gql.Float},
	}})
	health := gql.NewObject(gql.ObjectConfig{Name: "ServerHealth", Fields: gql.Fields{
		"status": {Type: req(status)}, "checks": {Type: gql.NewList(req(check)), Description: "按登记顺序返回检查结果，仅限获授权的调用方。"},
		"serviceId": {Type: gql.String}, "releaseId": {Type: gql.String},
	}})
	if err := s.Query("ping", gql.Field{Type: req(gql.String), Description: "确认当前 GraphQL 请求能够执行，不运行依赖检查。"}, func(gql.ResolveParams, engine.Runner) (any, error) { return "pong", nil }); err != nil {
		return err
	}
	limits := gql.NewObject(gql.ObjectConfig{Name: "ServerQueryLimit", Fields: gql.Fields{
		"default": {Type: gql.Int, Description: "省略 limit 时的行数，分析模式为 null。"},
		"max":     {Type: req(gql.Int), Description: "显式分页时的实际行数上限。"},
	}})
	info := gql.NewObject(gql.ObjectConfig{Name: "ServerInfo", Fields: gql.Fields{
		"version": {Type: gql.String}, "queryLimit": {Type: req(limits)}, "readOnly": {Type: req(gql.Boolean)},
	}})
	size, maximum := s.PageLimits()
	page := map[string]any{"max": maximum}
	if size > 0 {
		page["default"] = size
	}
	values := map[string]any{"readOnly": s.ReadOnly(), "queryLimit": page}
	if my.ReleaseID != "" {
		values["version"] = my.ReleaseID
	}
	if err := s.Query("serverInfo", gql.Field{Type: info, Description: "读取实例版本和分页配置，未授权时返回 null。"}, func(p gql.ResolveParams, _ engine.Runner) (any, error) {
		if my.Info == nil || !my.Info(p.Context) {
			return nil, nil
		}
		return values, nil
	}); err != nil {
		return err
	}
	return s.Query("serverHealth", gql.Field{Type: req(health), Description: "检查已登记的服务，返回最严重的状态。"}, my.probe)
}

func (my Source) probe(p gql.ResolveParams, r engine.Runner) (any, error) {
	selected := engine.Projection(p.Info)
	out := map[string]any{}
	details := (selected("checks") || selected("serviceId") || selected("releaseId")) && my.Details != nil && my.Details(p.Context)
	if details {
		if my.ReleaseID != "" {
			out["releaseId"] = my.ReleaseID
		}
		if my.ServiceID != "" {
			out["serviceId"] = my.ServiceID
		}
	}
	withChecks := details && selected("checks")
	if !withChecks && !selected("status") {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(p.Context, my.Timeout)
	defer cancel()
	overall := "ok"
	var checks []map[string]any
	for _, check := range my.Checks {
		start := time.Now()
		err := ctx.Err()
		if err == nil {
			err = check.Run(ctx, r)
		}
		elapsed := time.Since(start)
		state := "ok"
		if err != nil || ctx.Err() != nil {
			state, overall = "error", "error"
			if !withChecks {
				break
			}
		} else if check.WarnAfter > 0 && elapsed > check.WarnAfter {
			state = "warn"
			if overall == "ok" {
				overall = state
			}
		}
		if withChecks {
			row := map[string]any{"name": check.Name, "componentType": check.Component, "status": state, "responseTimeMs": float64(elapsed) / float64(time.Millisecond)}
			if check.WarnAfter > 0 {
				row["thresholdMs"] = float64(check.WarnAfter) / float64(time.Millisecond)
			}
			checks = append(checks, row)
		}
	}
	out["status"] = overall
	if withChecks {
		out["checks"] = checks
	}
	return out, nil
}
