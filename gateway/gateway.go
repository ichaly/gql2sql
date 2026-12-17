// Package gateway composes local engines and trusted HTTPS GraphQL services.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/internal/querylimit"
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
// The composer merges data, not per-service result extensions.
type discovery struct{ graphql.Queryer }

func (my discovery) Query(ctx context.Context, in *graphql.QueryInput, out any) error {
	if err := my.Queryer.Query(ctx, in, out); err != nil {
		return err
	}
	schema := out.(*graphql.IntrospectionQueryResult).Schema
	if schema != nil {
		schema.Directives = slices.DeleteFunc(schema.Directives, func(d graphql.IntrospectionQueryDirective) bool { return d.Name == "deprecated" || d.Name == "columns" })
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
	if schema {
		return q, nil
	}
	return remote{q}, nil
}

type remote struct{ graphql.Queryer }

// Only a transport failure may be recovered at a nullable join. A GraphQL
// error from the target itself must retain the target's normal semantics.
type unavailable struct{ cause *graphql.Error }

func (my unavailable) Error() string { return my.cause.Message }
func (my unavailable) Unwrap() error { return graphql.ErrorList{my.cause} }
func (my unavailable) at(path []any) *graphql.Error {
	e := *my.cause
	e.Path = slices.Clone(path)
	return &e
}

func (my remote) Query(ctx context.Context, in *graphql.QueryInput, out any) error {
	err := my.Queryer.Query(ctx, in, out)
	if err == nil {
		return nil
	}
	if list, ok := errors.AsType[graphql.ErrorList](err); ok {
		return list
	}
	// HTTP and decoder errors can contain internal addresses and response details.
	if ctx.Err() != nil {
		return graphql.ErrorList{graphql.NewError("REQUEST_CANCELED", ctx.Err().Error())}
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return unavailable{graphql.NewError("SERVICE_TIMEOUT", "downstream service timed out")}
	}
	return unavailable{graphql.NewError("SERVICE_UNAVAILABLE", "downstream service unavailable")}
}

// Plans contain schema and route information only. Tokens, grants, variables
// and returned rows are evaluated separately for each request.
type plans struct {
	execution
	prepare     sync.Once
	serviceNode bool
	managed     bool
	rules       engine.MutationRules
	*lru.Cache[string, federation.QueryPlanList]
}

func (my *plans) Retrieve(ctx *federation.PlanningContext, _ *string, planner federation.QueryPlanner) (federation.QueryPlanList, error) {
	// This is Nautilus' first public hook with the merged schema, before
	// validation and introspection. Its built-in node echoes an arbitrary ID
	// without reading a service, and this transport has no incremental delivery.
	my.prepare.Do(func() {
		s := ctx.Schema
		my.schema = s
		delete(s.Directives, "defer")
		s.Query.Fields = slices.DeleteFunc(s.Query.Fields, func(f *ast.FieldDefinition) bool { return f.Name == "node" })
		if !my.serviceNode {
			delete(s.Types, "Node")
			delete(s.PossibleTypes, "Node")
		}
	})
	if len(ctx.Query) > querylimit.Bytes {
		return nil, errors.New("document too large")
	}
	if plan, ok := my.Get(ctx.Query); ok {
		return plan, nil
	}
	if my.managed || len(my.rules) > 0 {
		if err := engine.CheckMutationRoots(ctx.Query, my.managed, my.rules); err != nil {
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
	var managed map[string]bool
	var serviceNode bool
	var sources []*graphql.RemoteSchema
	services := map[string]*backend{}
	roots := map[string]string{}
	rules := make(engine.MutationRules)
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
		serviceNode = serviceNode || schema.Types["Node"] != nil
		private := managementTypes(schema)
		if schema.Subscription != nil {
			delete(schema.Types, schema.Subscription.Name)
			schema.Subscription = nil
		}
		if svc.Name == c.management {
			managed = private
		} else {
			for name, hidden := range private {
				if hidden {
					delete(schema.Types, name)
					delete(schema.PossibleTypes, name)
					delete(schema.Implements, name)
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
				if key == "Query.node" {
					return nil, fmt.Errorf("%s: Query.node conflicts with the gateway relay field", svc.Name)
				}
				if roots[key] != "" {
					return nil, fmt.Errorf("duplicate root %s", key)
				}
				if root == schema.Mutation && f.Type.Name() == engine.ExternalMutationType(f.Name) {
					rules[f.Name] = engine.ExternalMutation
				} else if root == schema.Mutation && strings.HasPrefix(f.Description, engine.ExclusivePrefix) {
					rules[f.Name] = engine.ExclusiveMutation
				}
				roots[key] = svc.Name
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
		name := strings.TrimPrefix(endpoint, "service:")
		b := services[name]
		if b == nil {
			return nil
		}
		if _, localSource := b.raw.(local); localSource && len(b.links) == 0 && b.schema.Mutation == nil {
			return b.raw
		}
		return joined{b, plan.Schema, name}
	}
	cache, _ := lru.New[string, federation.QueryPlanList](256)
	p := &plans{execution: execution{owners: roots}, serviceNode: serviceNode, managed: c.management != "", rules: rules, Cache: cache}
	g, err := federation.New(sources, federation.WithExecutor(&p.execution), federation.WithQueryerFactory(&factory), federation.WithQueryPlanCache(p))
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
	for service, b := range services {
		for n, t := range b.schema.Types {
			if strings.HasPrefix(n, "__") || service == c.management && managed[n] {
				continue
			}
			root := t == b.schema.Query || t == b.schema.Mutation
			for _, f := range t.Fields {
				if !strings.HasPrefix(f.Name, "__") && !(root && engine.ManagementField(f.Name)) {
					coordinate := n + "." + f.Name
					coords[coordinate] = true
					for _, arg := range f.Arguments {
						coords[coordinate+"("+arg.Name+":)"] = true
					}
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

// A type belongs exclusively to management only if no business field references it.
func managementTypes(s *ast.Schema) map[string]bool {
	private := map[string]bool{}
	var visit func(string, bool)
	field := func(f *ast.FieldDefinition, managed bool) {
		visit(f.Type.Name(), managed)
		for _, a := range f.Arguments {
			visit(a.Type.Name(), managed)
		}
	}
	visit = func(name string, managed bool) {
		t := s.Types[name]
		if t == nil || t == s.Query || t == s.Mutation || t == s.Subscription || strings.HasPrefix(name, "__") {
			return
		}
		// Shared types and their dependencies stay public regardless of traversal order.
		if prev, ok := private[name]; ok && (!prev || managed) {
			return
		}
		private[name] = managed
		for _, f := range t.Fields {
			field(f, managed)
		}
		for _, child := range s.PossibleTypes[name] {
			visit(child.Name, managed)
		}
		for _, iface := range t.Interfaces {
			visit(iface, managed)
		}
	}
	for _, managed := range []bool{true, false} {
		for _, root := range []*ast.Definition{s.Query, s.Mutation, s.Subscription} {
			if root == nil {
				continue
			}
			for _, f := range root.Fields {
				if engine.ManagementField(f.Name) == managed {
					field(f, managed)
				}
			}
		}
		if len(private) == 0 {
			return nil
		}
	}
	for _, d := range s.Directives {
		for _, a := range d.Arguments {
			visit(a.Type.Name(), false)
		}
	}
	return private
}
