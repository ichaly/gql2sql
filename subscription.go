package gql2sql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// streamPosition belongs to one subscription worker. A successful nonempty
// page advances even when its visible fields equal the preceding page.
type streamPosition struct {
	after                string
	advanced, done, poll bool
}

func liveField(root *gql.Field, follow bool) *gql.Field {
	live := *root
	live.Description += " 订阅先返回当前快照，之后仅推送变化，每次刷新重新鉴权。"
	if follow {
		live.Args = maps.Clone(root.Args)
		live.Args["follow"] = inputArg(gql.Boolean, "按排序从上一批末行继续读取，适用于追加数据。不能与 before、offset、分组或零页长混用。选择 cursor 可在断线后续读。")
	}
	return &live
}

func followPosition(p gql.ResolveParams) (*streamPosition, error) {
	if p.Args["follow"] != true {
		return nil, nil
	}
	pos := executionFrom(p.Context).position
	offset, _ := p.Args["offset"].(int)
	if n, _ := p.Args["limit"].(int); pos == nil || offset != 0 || n <= 0 {
		return nil, errors.New("follow requires a subscription with positive limit and no offset")
	}
	if p.Args["before"] != nil {
		return nil, errors.New("before cannot be combined with after or follow")
	}
	if pos.after != "" {
		p.Args["after"] = pos.after
	}
	return pos, nil
}

func (my *streamPosition) advance(token string) {
	my.after = token
	my.advanced = true
}

// CursorPage is one authorized page. For follow subscriptions Cursor must
// identify the last returned row. Done marks a permanent end, even when
// resuming after the last row. An idle source leaves Done false.
type CursorPage struct {
	Rows   []any
	Cursor string
	Done   bool
}

// CursorQuery publishes a paged extension list. The resolver must authorize
// every page and respect after and limit, including on reconnect.
func (my *Schema) CursorQuery(name string, field gql.Field, run func(gql.ResolveParams, Runner) (CursorPage, error)) error {
	if _, ok := field.Type.(*gql.List); !ok || run == nil || field.Args["after"] == nil || field.Args["limit"] == nil || field.Args["follow"] != nil {
		return errors.New("invalid cursor query")
	}
	if err := my.Query(name, field, func(p gql.ResolveParams, r Runner) (any, error) {
		page, err := run(p, r)
		return page.Rows, err
	}); err != nil {
		return err
	}
	e := my.engine
	if e.refresh <= 0 {
		return nil
	}
	root := my.queries[name]
	live := liveField(root, true)
	live.Resolve = func(p gql.ResolveParams) (any, error) {
		pos, err := followPosition(p)
		if err != nil {
			return nil, err
		}
		if pos == nil {
			return root.Resolve(p)
		}
		page, err := run(p, executionFrom(p.Context).runner)
		if err != nil {
			return nil, e.failed(p.Context, err)
		}
		if len(page.Rows) > 0 {
			if page.Cursor == "" || page.Cursor == p.Args["after"] {
				return nil, errors.New("cursor did not advance")
			}
			pos.advance(page.Cursor)
		}
		pos.done = page.Done
		return page.Rows, nil
	}
	my.subscriptions[name] = live
	return nil
}

// PreparedSubscription holds the captured inputs of one subscription.
// Field and Args describe its resolved root and are read-only, not authorization.
type PreparedSubscription struct {
	Field   string
	Args    map[string]any
	engine  *Engine
	name    string
	doc     *preparedDocument
	vars    map[string]any
	control bool
}

func (my *Engine) planSubscription(req *operationRequest) (*PreparedSubscription, error) {
	if my.refresh == 0 && my.lifetime.Err() == nil {
		return nil, errors.New("subscriptions disabled")
	}
	const expected = "expected subscription"
	if result := my.selectOperation(req, expected); result != nil {
		return nil, result.Errors[0]
	}
	parsed, op := req.doc, req.op
	if op.Operation != ast.OperationTypeSubscription {
		return nil, errors.New(expected)
	}
	if req.unregistered && !req.control() {
		return nil, errors.New("unregistered document")
	}
	vars, err := subscriptionVariables(op, req.Variables)
	if err != nil {
		return nil, err
	}
	if err := my.validateVariables(op, vars); err != nil {
		return nil, err
	}
	return &PreparedSubscription{engine: my, name: req.Operation, doc: parsed.variableDefaults(vars), vars: vars, control: req.control()}, nil
}

// Use graphql-go's subscription source step to coerce arguments without
// resolving a single event. Polling reuses the selected operation plan.
func inspectSource(p gql.ResolveParams) (any, error) {
	root := p.Source.(*PreparedSubscription)
	root.Field, root.Args = p.Info.FieldName, p.Args
	empty := make(chan any)
	close(empty)
	return empty, nil
}

// PrepareSubscription validates a subscription and resolves its root inputs
// without starting a polling worker, authenticating or executing any data resolver.
func (my *Engine) PrepareSubscription(ctx context.Context, doc, name string, vars map[string]any) (*PreparedSubscription, error) {
	plan, err := my.planSubscription(&operationRequest{Query: doc, Operation: name, Variables: vars})
	if err != nil {
		return nil, err
	}
	for result := range gql.ExecuteSubscription(gql.ExecuteParams{Context: ctx, Schema: my.schema, AST: plan.doc.Document, OperationName: name, Args: plan.vars, Root: plan}) {
		if len(result.Errors) > 0 {
			return nil, result.Errors[0]
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if plan.Field == "" {
		return nil, errors.New("missing subscription root")
	}
	return plan, nil
}

// Subscribe emits changed snapshots, or successive pages with follow. Each
// refresh reauthorizes the caller. Cancelling ctx releases the worker even
// if the subscriber stops receiving. Errors terminate the stream.
// JSON variables are captured once before returning to the caller.
func (my *Engine) Subscribe(ctx context.Context, doc, name string, vars map[string]any) (<-chan *gql.Result, error) {
	return my.subscribe(ctx, &operationRequest{Query: doc, Operation: name, Variables: vars})
}

func (my *Engine) subscribe(ctx context.Context, req *operationRequest) (<-chan *gql.Result, error) {
	plan, err := my.planSubscription(req)
	if err != nil {
		return nil, err
	}
	return plan.Start(ctx)
}

// Start uses the same engine generation and variable snapshot as preparation.
// The caller is authenticated and authorized afresh on each poll.
func (my *PreparedSubscription) Start(ctx context.Context) (<-chan *gql.Result, error) {
	e := my.engine
	if e == nil || e.lifetime.Err() != nil {
		return nil, errors.New(retiredMessage)
	}
	select {
	case e.streams <- struct{}{}:
	default:
		return nil, errors.New("subscription capacity reached")
	}
	stream := make(chan *gql.Result)
	pos := &streamPosition{}
	go func() {
		defer func() { <-e.streams; close(stream) }()
		if !my.control {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			stop := context.AfterFunc(e.lifetime, cancel)
			defer stop()
			defer cancel()
		}
		timer := time.NewTimer(e.refresh)
		defer timer.Stop()
		var last []byte
		for ctx.Err() == nil && (my.control || e.lifetime.Err() == nil) {
			pos.advanced = false
			result := e.execute(ctx, &execution{runner: e.db, pooled: true, position: pos}, my.doc, my.name, my.vars)
			send := pos.advanced || len(result.Errors) > 0
			if !send && pos.after == "" {
				encoded, err := json.Marshal(result)
				if err != nil {
					result = failure("response encoding failed")
				}
				send = err != nil || !bytes.Equal(last, encoded)
				last = encoded
			}
			if send {
				// If cancellation interrupted the snapshot, both select cases can
				// be ready. Never publish that snapshot as a terminal error.
				if ctx.Err() != nil || !my.control && e.lifetime.Err() != nil {
					return
				}
				select {
				case stream <- result:
				case <-ctx.Done():
					return
				}
			}
			if pos.done || len(result.Errors) > 0 {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				pos.poll = !my.control
				// Align subsequent refreshes even when clients joined at different times.
				wait := e.refresh
				if pos.poll && len(e.streams) > 1 {
					wait -= time.Since(e.polls.epoch) % wait
				}
				timer.Reset(wait)
			}
		}
	}()
	return stream, nil
}

// Retain only declared variables. The common cursor-only subscription needs
// no serialization. Snapshot composite inputs once, never on refresh.
func subscriptionVariables(op *ast.OperationDefinition, vars map[string]any) (map[string]any, error) {
	if len(vars) == 0 || len(op.VariableDefinitions) == 0 {
		return nil, nil
	}
	inputs := make(map[string]any, len(op.VariableDefinitions))
	composite := false
	for _, def := range op.VariableDefinitions {
		key := def.Variable.Name.Value
		if value, ok := vars[key]; ok {
			inputs[key] = value
			switch value.(type) {
			case nil, string, bool, json.Number, float64, int, int64:
			default:
				composite = true
			}
		}
	}
	if !composite {
		return inputs, nil
	}
	raw, err := json.Marshal(inputs)
	if err != nil {
		return nil, errors.New("invalid subscription variables")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var snapshot map[string]any
	if err = decoder.Decode(&snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}
