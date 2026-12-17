//go:build graphql_client

// Package testclient runs the standard GraphQL client against an isolated HTTP server.
package testclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"
)

func Run(t *testing.T, handler http.Handler, script string, args ...string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "node", append([]string{script, srv.URL}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, output)
	}
	if len(output) > 0 {
		t.Log(string(output))
	}
}
