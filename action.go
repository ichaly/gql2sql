package gql2sql

import (
	"context"
	"errors"
	"maps"
	"slices"

	gql "github.com/gql-go/graphql"
)

const actionBatch = 200

// Action extends the query or mutation root. Query handlers must be read-only. A successful standalone action commits one
// transaction. ExecuteOn leaves the surrounding transaction to its caller.
type Action struct {
	Description string
	Resource    string
	// Exclusive permits only aliases of this same action in a mutation.
	// All aliases still run in the normal SQL transaction.
	Exclusive bool
	// ReadKeys adds keys: [ID!]! to a mutation. Lock all requested rows
	// under the action and list/get scopes before Run. Non-nil declares
	// the additional physical columns read by the handler.
	ReadKeys []string
	// AllowEmptyKeys permits an explicit empty selection after read authorization.
	// It never implies a selection of every row.
	AllowEmptyKeys bool
	// ByQuery adds list filtering, search, ordering, paging and expectedCount for a batch
	// with a single ids (Boolean!) or changes (Rows) argument. Large selections
	// invoke the handler in ordered batches of up to 200 in the same transaction.
	ByQuery bool
	// TargetFields maps fields of items (besides id) to readable physical
	// columns. With ByQuery, Run receives the whole locked selection once.
	TargetFields map[string]string
	// UpdateTargets permits a checked query selection to apply a normal table
	// patch before Run. The callback still receives the original snapshots.
	UpdateTargets bool
	targets       []actionField
	options       gql.FieldConfigArgument
	Type          gql.Output
	Args          gql.FieldConfigArgument
	// Rows is a mutation handler returning up to 200 distinct primary keys
	// in result order. The engine derives the output and performs the read.
	// Use it instead of Type and Run when returning this resource's rows.
	Rows func(context.Context, Runner, Grant, map[string]any) ([]any, error)
	Run  func(context.Context, Runner, Grant, map[string]any) (any, error)
}

func (my *Engine) action(name string, t *tableSchema, a Action) *gql.Field {
	m := t.model
	if a.Rows != nil {
		a.Type = required(gql.NewList(required(t.row)))
		args := make(gql.FieldConfigArgument, len(a.Args)+1)
		maps.Copy(args, a.Args)
		args["returnRows"] = &gql.ArgumentConfig{Type: gql.Boolean, DefaultValue: true, Description: "设为 false 时不回读记录，成功后返回空列表。"}
		a.Args = args
	}
	description := a.Description
	if description == "" {
		description = "执行 " + m.Name + " 的业务动作 " + name + "。"
	}
	if a.Exclusive {
		my.rules[name] = ExclusiveMutation
		description = ExclusivePrefix + description
	}
	return &gql.Field{Description: description, Type: a.Type, Args: a.Args, Resolve: func(p gql.ResolveParams) (any, error) {
		discard := a.Rows != nil && p.Args["returnRows"] == false
		if a.Rows != nil {
			delete(p.Args, "returnRows")
		}
		var inputs []string
		if a.ByQuery {
			inputs = []string{a.batchArgument()}
			for k := range a.options {
				if _, ok := p.Args[k]; ok {
					inputs = append(inputs, k)
				}
			}
			slices.Sort(inputs)
		} else {
			inputs = slices.Sorted(maps.Keys(p.Args))
		}
		grant, err := my.authorize(p.Context, m, Access{Action: name, Custom: true, Inputs: inputs})
		if err != nil {
			return nil, errors.New("access denied")
		}
		runner := executionFrom(p.Context).runner
		if a.ReadKeys != nil {
			ids, _ := p.Args["keys"].([]any)
			if err := t.checkActionKeys(p.Context, my, runner, grant, ids, a); err != nil {
				return nil, err
			}
		}
		batches := slices.Values([]map[string]any{p.Args})
		if a.ByQuery {
			batches, err = t.selectActionKeys(my, p, runner, grant, a)
			if err != nil {
				return nil, err
			}
		}
		// Read back only after all writes. Later batches can change relations
		// selected on the first rows.
		var ids []any
		for args := range batches {
			if a.Rows == nil {
				value, err := a.Run(p.Context, runner, grant, args)
				if err != nil {
					return nil, my.failed(p.Context, err)
				}
				if !a.ByQuery {
					return value, nil
				}
				if value != true {
					return nil, errors.New("action did not complete")
				}
				continue
			}
			keys, err := a.Rows(p.Context, runner, grant, args)
			if err != nil {
				return nil, my.failed(p.Context, err)
			}
			if len(keys) > actionBatch {
				return nil, errors.New("action returned more than 200 keys")
			}
			if ids == nil {
				ids = slices.Clip(keys)
			} else {
				ids = append(ids, keys...)
			}
		}
		if a.Rows == nil {
			return true, nil
		}
		return t.actionRows(my, p, runner, grant, ids, discard)
	}}
}

func (my *tableSchema) actionRows(e *Engine, p gql.ResolveParams, runner Runner, grant Grant, ids []any, discard bool) ([]map[string]any, error) {
	if len(ids) == 0 {
		return []map[string]any{}, nil
	}
	positions, err := actionPositions(ids)
	if err != nil {
		return nil, err
	}
	if discard {
		return []map[string]any{}, nil
	}
	// Business arguments must not act as table filters or ordering.
	p.Args = nil
	ordered := make([]map[string]any, len(ids))
	for batch := range slices.Chunk(ids, actionBatch) {
		rows, err := my.returnSelection(e, p, runner, batch, nil, true, grant)
		if err != nil {
			return nil, err
		}
		if len(rows) != len(batch) {
			return nil, errors.New("action result does not match its keys")
		}
		for _, row := range rows {
			i, ok := positions[loaderKey(row[my.model.key])]
			if !ok || ordered[i] != nil {
				return nil, errors.New("action result does not match its keys")
			}
			ordered[i] = row
		}
	}
	return ordered, nil
}

func actionPositions(ids []any) (map[string]int, error) {
	positions := make(map[string]int, len(ids))
	for i, id := range ids {
		if id == nil {
			return nil, errors.New("action returned a null key")
		}
		positions[loaderKey(id)] = i
	}
	if len(positions) != len(ids) {
		return nil, errors.New("action returned duplicate keys")
	}
	return positions, nil
}

// AfterCommit registers a synchronous notification from a mutation resolver.
// Call it before returning from the resolver. External transactions must be
// observed by their owner. Persist any durable work in the transaction itself.
func AfterCommit(ctx context.Context, notify func()) error {
	scope := executionFrom(ctx)
	if scope == nil || !scope.owned || notify == nil {
		return errors.New("after commit requires an engine-owned mutation and callback")
	}
	scope.committed = append(scope.committed, notify)
	return nil
}

// A committed write cannot be reported as rolled back or safely retried.
func (my *Engine) notifyCommitted(ctx context.Context, notify func()) {
	defer func() {
		if recover() != nil && my.report != nil {
			my.report(ctx, errors.New("after commit callback panicked"))
		}
	}()
	notify()
}

func (my Action) keyArgs() gql.FieldConfigArgument {
	args := make(gql.FieldConfigArgument, len(my.Args)+1)
	maps.Copy(args, my.Args)
	description := "按输入顺序传入 1 至 200 个不同的可读主键。"
	if my.AllowEmptyKeys {
		description += " 允许无选择的动作可传空列表，不代表全部记录。"
	}
	args["keys"] = inputArg(required(gql.NewList(required(gql.ID))), description)
	return args
}

func (my *tableSchema) checkActionKeys(ctx context.Context, e *Engine, r Runner, g Grant, ids []any, action Action) error {
	denied := errors.New("action targets unavailable")
	if len(ids) == 0 && !action.AllowEmptyKeys || len(ids) > actionBatch {
		return denied
	}
	positions, err := actionPositions(ids)
	if err != nil {
		return denied
	}
	table := Table{engine: e, schema: my}
	list, get, ok := table.itemVisibility(ctx, action.ReadKeys...)
	if !ok || my.requirePartition(g, nil, my.model.key == my.model.PartitionKey) != nil {
		return denied
	}
	if len(ids) == 0 {
		return nil
	}
	s := statement{dialect: e.dialect}
	s.conditions = []string{inList(&s, e.dialect.Quote(my.model.key), ids)}
	s.restrictGrants(g, list, get)
	keys, err := my.lockKeys(ctx, e, r, &s)
	if err != nil {
		return err
	}
	for _, key := range keys {
		delete(positions, loaderKey(key))
	}
	if len(positions) != 0 || len(keys) != len(ids) {
		return denied
	}
	return nil
}
