//go:build !graphql_client

package gateway_test

import (
	"net/http"
	"testing"
)

func checkGuide(*testing.T, http.Handler, string) bool { return false }
