// Package gateway composes local engines and trusted HTTPS GraphQL services.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	lru "github.com/hashicorp/golang-lru/v2"
	federation "github.com/nautilus/gateway"
	"github.com/nautilus/graphql"
	"github.com/vektah/gqlparser/v2/ast"
)

type Service struct {
	Name, URL string
	Local     *engine.Engine
}

type Config struct {
	management string
	Services   []Service
	Relations  map[string]string
	Transport  http.RoundTripper
	// Token obtains an audience-specific bearer token from the host. Schema is
	// true only for startup introspection. Errors abort before a request is sent.
	Token func(ctx context.Context, service string, schema bool) (string, error)
}

func New(ctx context.Context, urls []string, transport http.RoundTripper) (http.Handler, error) {
	c := Config{Transport: transport}
	for i, url := range urls {
		c.Services = append(c.Services, Service{Name: strconv.Itoa(i), URL: url})
	}
	return Compose(ctx, c)
}

type local struct{ engine *engine.Engine }

func (my local) Query(ctx context.Context, input *graphql.QueryInput, out any) error {
	result := my.engine.Execute(ctx, input.Query, input.OperationName, input.Variables)
	if len(result.Errors) > 0 {
		errs := make(graphql.ErrorList, 0, len(result.Errors))
		for _, e := range result.Errors {
			errs = append(errs, &graphql.Error{Message: e.Message, Path: e.Path, Extensions: e.Extensions})
		}
		return errs
	}
	if data, ok := out.(*map[string]any); ok {
		*data, _ = result.Data.(map[string]any)
		return nil
	}
	// Only introspection needs to decode a typed response.
	b, err := json.Marshal(result.Data)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// The gateway supplies its own @deprecated definition. Drop the upstream
// copy before Nautilus decodes directive locations from newer spec editions.
type discovery struct{ graphql.Queryer }

func (my discovery) Query(ctx context.Context, in *graphql.QueryInput, out any) error {
	if err := my.Queryer.Query(ctx, in, out); err != nil {
		return err
	}
	schema := out.(*graphql.IntrospectionQueryResult).Schema
	if schema != nil {
		schema.Directives = slices.DeleteFunc(schema.Directives, func(d graphql.IntrospectionQueryDirective) bool { return d.Name == "deprecated" })
	}
	return nil
}
func (my Service) queryer(c Config, client *http.Client, schema bool) (graphql.Queryer, error) {
	if my.Local != nil && my.URL == "" {
		return local{my.Local}, nil
	}
	u, err := url.Parse(my.URL)
	if my.Local != nil || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, errors.New("expected one local engine or a configured HTTPS URL")
	}
	q := graphql.NewSingleRequestQueryer(my.URL)
	q.WithHTTPClient(client)
	if c.Token != nil {
		q.WithMiddlewares([]graphql.NetworkMiddleware{func(r *http.Request) error {
			token, err := c.Token(r.Context(), my.Name, schema)
			if err != nil || token == "" {
				return errors.New("downstream credential unavailable")
			}
			r.Header.Set("Authorization", "Bearer "+token)
			return nil
		}})
	}
	return q, nil
}

// Plans contain schema and route information only. Tokens, grants, variables
// and returned rows are evaluated separately for each request.
type plans struct {
	managed bool
	*lru.Cache[string, federation.QueryPlanList]
}

func (my plans) Retrieve(ctx *federation.PlanningContext, _ *string, planner federation.QueryPlanner) (federation.QueryPlanList, error) {
	if len(ctx.Query) > 32768 {
		return nil, errors.New("document too large")
	}
	if plan, ok := my.Get(ctx.Query); ok {
		return plan, nil
	}
	if my.managed {
		if err := engine.CheckManagementMutations(ctx.Query); err != nil {
			return nil, err
		}
	}
	plan, err := planner.Plan(ctx)
	if err == nil {
		my.Add(ctx.Query, plan)
	}
	return plan, err
}
func Compose(ctx context.Context, c Config) (http.Handler, error) {
	if len(c.Services) == 0 {
		return nil, errors.New("at least one service required")
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: c.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var sources []*graphql.RemoteSchema
	services := map[string]*backend{}
	roots := map[string]bool{}
	for _, svc := range c.Services {
		if svc.Name == "" || services[svc.Name] != nil {
			return nil, fmt.Errorf("invalid or duplicate service %q", svc.Name)
		}
		discover, err := svc.queryer(c, client, true)
		if err != nil {
			return nil, err
		}
		schema, err := graphql.IntrospectAPI(discovery{discover}, graphql.IntrospectWithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", svc.Name, err)
		}
		if schema.Subscription != nil {
			delete(schema.Types, schema.Subscription.Name)
			schema.Subscription = nil
		}
		if svc.Name != c.management {
			for name := range schema.Types {
				if strings.HasPrefix(name, "EngineAdmin") {
					delete(schema.Types, name)
				}
			}
		}
		for _, root := range []*ast.Definition{schema.Query, schema.Mutation} {
			if root == nil {
				continue
			}
			if svc.Name != c.management {
				root.Fields = slices.DeleteFunc(root.Fields, func(f *ast.FieldDefinition) bool { return engine.ManagementField(f.Name) })
			}
			for _, f := range root.Fields {
				key := root.Name + "." + f.Name
				if f.Name == "__schema" || f.Name == "__type" {
					continue
				}
				if roots[key] {
					return nil, fmt.Errorf("duplicate root %s", key)
				}
				roots[key] = true
			}
		}
		q, _ := svc.queryer(c, client, false)
		services[svc.Name] = &backend{schema: schema, raw: q, links: map[string]edge{}}
		sources = append(sources, &graphql.RemoteSchema{URL: "service:" + svc.Name, Schema: schema})
	}
	if err := connect(services, c.Relations); err != nil {
		return nil, err
	}
	var factory federation.QueryerFactory = func(plan *federation.PlanningContext, endpoint string) graphql.Queryer {
		b := services[strings.TrimPrefix(endpoint, "service:")]
		if b == nil {
			return nil
		}
		if len(b.links) == 0 {
			return b.raw
		}
		return joined{b, plan.Schema}
	}
	cache, _ := lru.New[string, federation.QueryPlanList](256)
	g, err := federation.New(sources, federation.WithQueryerFactory(&factory), federation.WithQueryPlanCache(plans{managed: c.management != "", Cache: cache}))
	if err != nil {
		return nil, err
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST required", 405)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		g.GraphQLHandler(w, r)
	})
	if c.management == "" {
		return handler, nil
	}
	coords := map[string]bool{}
	for _, b := range services {
		for n, t := range b.schema.Types {
			if strings.HasPrefix(n, "__") || strings.HasPrefix(n, "EngineAdmin") {
				continue
			}
			for _, f := range t.Fields {
				if !engine.ManagementField(f.Name) && !strings.HasPrefix(f.Name, "__") {
					coords[n+"."+f.Name] = true
				}
			}
		}
	}
	return &composed{handler, slices.Sorted(maps.Keys(coords))}, nil
}

type composed struct {
	http.Handler
	coords []string
}

func (my *composed) Fields() []string { return slices.Clone(my.coords) }
