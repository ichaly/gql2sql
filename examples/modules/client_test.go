//go:build graphql_client

package main

import (
	"testing"

	"gitee.com/ichaly/gql2sql/tests/client"
)

func TestModulesClient(t *testing.T) {
	client.Run(t, demo(testAPI(t), "A"), "modules")
}
