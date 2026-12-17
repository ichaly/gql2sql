// Package approval shares the host's write restriction across GraphQL executors.
package approval

import (
	"context"
	"errors"
)

type held struct{}

func Hold(ctx context.Context) context.Context {
	return context.WithValue(ctx, held{}, true)
}

func Check(ctx context.Context) error {
	if ctx.Value(held{}) == true {
		return errors.New("mutation requires approval")
	}
	return nil
}
