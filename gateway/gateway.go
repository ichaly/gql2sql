// Package gateway composes trusted HTTP services exposing disjoint root fields.
// Keep it outside the engine module so standalone consumers avoid its dependencies.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	federation "github.com/nautilus/gateway"
	"github.com/nautilus/graphql"
	"github.com/vektah/gqlparser/v2/ast"
)

// New introspects the configured services at startup. Supply a Transport to
// attach service credentials derived from the authenticated request context.
// A remote server cannot redirect the request to another destination.
func New(ctx context.Context, urls []string, transport http.RoundTripper) (http.Handler, error) {
	if len(urls) == 0 {
		return nil, errors.New("at least one service required")
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var sources []*graphql.RemoteSchema
	roots := map[string]bool{}
	for _, endpoint := range urls {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, errors.New("expected configured HTTPS service URL")
		}
		source, err := graphql.IntrospectRemoteSchema(endpoint, graphql.IntrospectWithContext(ctx), graphql.IntrospectWithHTTPClient(client))
		if err != nil {
			return nil, err
		}
		// The gateway owns schema-definition directives; remote servers may
		// implement different spec editions for @deprecated locations.
		delete(source.Schema.Directives, "deprecated")
		if source.Schema.Subscription != nil {
			delete(source.Schema.Types, source.Schema.Subscription.Name)
			source.Schema.Subscription = nil
		}
		for _, root := range []*ast.Definition{source.Schema.Query, source.Schema.Mutation} {
			if root == nil {
				continue
			}
			for _, field := range root.Fields {
				key := root.Name + "." + field.Name
				if field.Name == "__schema" || field.Name == "__type" {
					continue
				}
				if roots[key] {
					return nil, fmt.Errorf("duplicate root %s", key)
				}
				roots[key] = true
			}
		}
		sources = append(sources, source)
	}
	var queryer federation.QueryerFactory = func(_ *federation.PlanningContext, endpoint string) graphql.Queryer {
		return graphql.NewSingleRequestQueryer(endpoint).WithHTTPClient(client)
	}
	g, err := federation.New(sources, federation.WithQueryerFactory(&queryer))
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST required", 405)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		g.GraphQLHandler(w, r)
	}), nil
}
