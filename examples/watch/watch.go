// Package watch checks event subscriptions before a host enables them.
package watch

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// Definition is an ordinary Subscribe request. Document may be omitted for
// an operation registered by name.
type Definition struct {
	Absence             Absence `json:",omitzero"`
	Document, Operation string
	Variables           map[string]any
}

// Validate returns sorted, distinct source IDs for each active event subscription.
// Supply the complete active set, including proposed changes, in one consistent
// snapshot. IDs must have the same exact equality semantics as the event column.
// References outside this set are leaves (inactive or external producers).
func Validate(ctx context.Context, api *engine.Engine, events, column string, active map[string]Definition) (map[string][]string, error) {
	edges := make(map[string][]string, len(active))
	incoming := make(map[string]int, len(active))
	for id, def := range active {
		_, sources, err := def.prepare(ctx, api, id, events, column)
		if err != nil {
			return nil, err
		}
		edges[id] = sources
		for _, source := range sources {
			incoming[source]++
		}
	}
	// Remove subscribers with no downstream consumers. A remaining component
	// contains a cycle, even if unrelated to the definition being edited.
	var queue []string
	for id := range active {
		if incoming[id] == 0 {
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		last := len(queue) - 1
		id := queue[last]
		queue = queue[:last]
		for _, source := range edges[id] {
			incoming[source]--
			if incoming[source] == 0 {
				queue = append(queue, source)
			}
		}
		delete(incoming, id)
	}
	if len(incoming) > 0 {
		return nil, errors.New("subscription dependency cycle")
	}
	return edges, nil
}

func (my Definition) prepare(ctx context.Context, api *engine.Engine, id, events, column string) (*engine.PreparedSubscription, []string, error) {
	root, err := api.PrepareSubscription(ctx, my.Document, my.Operation, my.Variables)
	if err != nil {
		return nil, nil, err
	}
	if root.Field != events || id == "" || strings.TrimSpace(id) != id {
		return nil, nil, errors.New("invalid event subscription")
	}
	sources := map[string]struct{}{}
	if err := collect(root.Args["where"], column, false, sources); err != nil {
		return nil, nil, err
	}
	if len(sources) == 0 {
		return nil, nil, errors.New("event subscription requires a non-empty eq or in filter")
	}
	if _, self := sources[id]; self {
		return nil, nil, errors.New("event subscription cannot include itself")
	}
	return root, slices.Sorted(maps.Keys(sources)), nil
}

// ErrChanged means a saved operation now observes a different set of sources.
var ErrChanged = errors.New("subscription dependencies drifted")

// Resume verifies the previously approved entry from Validate against the
// current engine before subscribing. Missing evidence never starts a stream.
func (my Definition) Resume(ctx context.Context, api *engine.Engine, id, events, column string, approved []string) (<-chan *gql.Result, error) {
	plan, sources, err := my.prepare(ctx, api, id, events, column)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(sources, approved) {
		return nil, ErrChanged
	}
	return plan.Start(ctx)
}

func collect(value any, column string, conditional bool, ids map[string]struct{}) error {
	switch v := value.(type) {
	case []any:
		for _, child := range v {
			if err := collect(child, column, conditional, ids); err != nil {
				return err
			}
		}
	case map[string]any:
		for name, item := range v {
			switch name {
			case "and", "or", "not":
				if err := collect(item, column, conditional || name != "and", ids); err != nil {
					return err
				}
			case column:
				if conditional {
					return errors.New("event source cannot appear inside OR or NOT")
				}
				condition, _ := item.(map[string]any)
				values, _ := condition["in"].([]any)
				if eq, ok := condition["eq"]; ok {
					values = append(slices.Clip(values), eq)
				}
				for _, value := range values {
					id, _ := value.(string)
					if id == "" || strings.TrimSpace(id) != id {
						return errors.New("invalid event source ID")
					}
					ids[id] = struct{}{}
				}
			}
		}
	}
	return nil
}
