package gateway

import (
	"errors"
	"maps"

	"gitee.com/ichaly/gql2sql/internal/approval"
	collect "github.com/99designs/gqlgen/graphql"
	federation "github.com/nautilus/gateway"
	"github.com/nautilus/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/validator"
)

type execution struct {
	federation.ParallelExecutor
	owners map[string]string
}

// Nautilus groups roots by service. Keep the service transaction intact,
// but never let its map iteration order schedule independent writes.
func (my *execution) Execute(ctx *federation.ExecutionContext) (map[string]any, error) {
	plan := ctx.Plan
	if plan.Operation.Operation != ast.Mutation {
		return my.ParallelExecutor.Execute(ctx)
	}
	// Plans are shared. Check the selected operation on each request before
	// dispatch, since the host context does not travel over HTTP.
	if err := approval.Check(ctx.RequestContext); err != nil {
		return nil, err
	}
	steps := plan.RootStep.Then
	if len(steps) < 2 {
		return my.ParallelExecutor.Execute(ctx)
	}
	byService := make(map[string]*federation.QueryPlanStep, len(steps))
	var schema *ast.Schema
	for _, step := range steps {
		source, ok := step.Queryer.(joined)
		if !ok || byService[source.service] != nil {
			return nil, errors.New("cannot group mutation roots into service transactions")
		}
		schema = source.composed
		byService[source.service] = step
	}
	vars, err := validator.VariableValues(schema, plan.Operation, ctx.Variables)
	if err != nil {
		return nil, err
	}
	op := &collect.OperationContext{Operation: plan.Operation, Doc: &ast.QueryDocument{Fragments: plan.FragmentDefinitions}, Variables: vars}
	order := make([]string, 0, len(steps))
	ordered := make([]*federation.QueryPlanStep, 0, len(steps))
	for _, field := range collect.CollectFields(op, plan.Operation.SelectionSet, []string{"Mutation", ""}) {
		name := my.owners["Mutation."+field.Name]
		if len(order) > 0 && order[len(order)-1] == name {
			continue
		}
		step := byService[name]
		if step == nil {
			return nil, errors.New("keep each service's mutation fields together or split into separate mutations")
		}
		order = append(order, name)
		ordered = append(ordered, step)
		delete(byService, name)
	}
	// Copy only the plan spine. Published plans and their steps are shared.
	run, one, root := *ctx, *plan, *plan.RootStep
	run.Plan, one.RootStep = &one, &root
	data := map[string]any{}
	for i, name := range order {
		root.Then = ordered[i : i+1 : i+1]
		result, err := my.ParallelExecutor.Execute(&run)
		maps.Copy(data, result)
		if err != nil {
			return data, serviceFailure(err, name, order[:i])
		}
	}
	return data, nil
}

func serviceFailure(err error, name string, completed []string) error {
	issues, ok := errors.AsType[graphql.ErrorList](err)
	if !ok {
		issues = graphql.ErrorList{err}
	}
	out := make(graphql.ErrorList, len(issues))
	for i, issue := range issues {
		e := graphql.Error{Message: issue.Error()}
		if detail, ok := errors.AsType[*graphql.Error](issue); ok {
			e = *detail
		}
		ext := make(map[string]any, len(e.Extensions)+2)
		maps.Copy(ext, e.Extensions)
		ext["failedService"] = name
		ext["completedServices"] = completed
		e.Extensions = ext
		out[i] = &e
	}
	return out
}
