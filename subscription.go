package gql2sql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// Subscribe emits the first snapshot, followed by changed snapshots. Each
// refresh reauthorizes the caller. Cancelling ctx releases the worker even
// if the subscriber stops receiving. Errors terminate the stream.
func (my *Engine) Subscribe(ctx context.Context, doc, name string, vars map[string]any) (<-chan *gql.Result, error) {
	if my.refresh == 0 {
		return nil, errors.New("subscriptions disabled")
	}
	if len(my.documents) > 0 && !my.documents[doc] {
		return nil, errors.New("unregistered document")
	}
	parsed, errs := my.prepare(doc)
	if len(errs) > 0 {
		return nil, errs[0]
	}
	op, err := operation(parsed, name)
	if err != nil || op.Operation != ast.OperationTypeSubscription {
		return nil, errors.New("expected subscription")
	}
	select {
	case my.streams <- struct{}{}:
	default:
		return nil, errors.New("subscription capacity reached")
	}
	parsed = variableDefaults(parsed, vars)
	stream := make(chan *gql.Result)
	ctx = context.WithValue(ctx, executionKey{}, execution{my.db, true})
	go func() {
		defer func() { <-my.streams; close(stream) }()
		timer := time.NewTicker(my.refresh)
		defer timer.Stop()
		var last []byte
		for ctx.Err() == nil {
			result := gql.Execute(gql.ExecuteParams{Context: my.readContext(ctx), Schema: my.schema, AST: parsed, OperationName: name, Args: vars})
			encoded, err := json.Marshal(result)
			if err != nil {
				result = failure("response encoding failed")
			}
			if err != nil || !bytes.Equal(last, encoded) {
				select {
				case stream <- result:
				case <-ctx.Done():
					return
				}
				last = encoded
			}
			if len(result.Errors) > 0 {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
	}()
	return stream, nil
}
