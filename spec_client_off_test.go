//go:build !graphql_client

package gql2sql_test

import (
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Ordinary Go tests execute the same documents without a Node dependency.
func checkSpecClient(t *testing.T, e *engine.Engine, docs map[string][]string, ids ...string) {}

func checkOperationGuide(t *testing.T, e *engine.Engine, group string, args ...string) {}

func checkWatchGuide(t *testing.T, e *engine.Engine, args ...string) {}
