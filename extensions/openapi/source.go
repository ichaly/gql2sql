// Package openapi exposes explicitly selected HTTP operations as typed GraphQL fields.
package openapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
	"github.com/getkin/kin-openapi/openapi3"
	gql "github.com/gql-go/graphql"
	lru "github.com/hashicorp/golang-lru/v2"
)

// Lookup runs the authorized upstream GET and returns its validated, unwrapped
// response to trusted host code. Arguments use public parameter names.
type Lookup func(context.Context, map[string]any) (any, error)

// Query names a public GraphQL field and optionally unwraps a JSON property.
type Query struct {
	Name, Envelope string
	// CursorKey is a unique non-null public field on the returned object list.
	// It requires Revision to provide a caller visibility scope.
	CursorKey string
	// Counts publishes countRows and counts of non-null scalar fields on a complete root list.
	Counts bool
	Join   *Join
	// Bind receives a lookup during schema construction. Only uncached root
	// operations are eligible. Do not return raw responses to GraphQL clients.
	Bind func(Lookup)
	// Fixed binds scalar query parameters at build time and hides them from clients.
	Fixed map[string]any
}

// Join binds the single operation parameter to a physical parent column.
type Join struct{ Table, Column, Param string }

type Source struct {
	Document   []byte
	BaseURL    string
	Queries    map[string]Query  // OpenAPI operationId -> public query
	Mutations  map[string]string // OpenAPI operationId -> public mutation
	OnComplete func(context.Context, Completion)
	Transport  http.RoundTripper
	Timeout    time.Duration
	// Authorize checks the caller and returns headers for this operation only.
	Authorize func(context.Context, string, map[string]any) (http.Header, error)
	// Revision optionally supplies the caller's visibility scope and the current
	// version for a request. Treat args as read-only, as in Authorize.
	// Empty values bypass caching. Called after authorization.
	Revision func(ctx context.Context, operation string, args map[string]any) (scope, version string)
}

// Register parses a local document once per engine build. Server addresses
// in the document never override the endpoint configured by the host.
func (my Source) Register(schema *engine.Schema) error {
	base, err := url.Parse(my.BaseURL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return errors.New("expected a fixed HTTPS base URL")
	}
	if my.Authorize == nil || len(my.Queries)+len(my.Mutations) == 0 || my.Timeout < 0 {
		return errors.New("expected authorized OpenAPI operations and a nonnegative timeout")
	}
	doc, err := openapi3.NewLoader().LoadFromData(my.Document)
	if err != nil {
		return err
	}
	if err = doc.Validate(context.Background()); err != nil {
		return err
	}
	if my.Timeout == 0 {
		my.Timeout = 10 * time.Second
	}
	client := &http.Client{Timeout: my.Timeout, Transport: my.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var cache *lru.Cache[[sha256.Size]byte, any]
	if my.Revision != nil && len(my.Queries) > 0 {
		cache, err = lru.New[[sha256.Size]byte, any](128)
		if err != nil {
			return err
		}
	}
	pending := maps.Clone(my.Queries)
	writes := maps.Clone(my.Mutations)
	var bindings []*operation
	prefix := strings.TrimRight(base.String(), "/")
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			if op.OperationID == "" {
				continue
			}
			call := operation{id: op.OperationID, endpoint: prefix + path, client: client, authorize: my.Authorize}
			switch method {
			case http.MethodGet:
				q, ok := pending[op.OperationID]
				if !ok {
					continue
				}
				if op.RequestBody != nil {
					return fmt.Errorf("%s: expected a GET without body", op.OperationID)
				}
				call.query, call.revision, call.cache = q, my.Revision, cache
				if q.Bind != nil {
					if q.Join != nil || my.Revision != nil {
						return fmt.Errorf("%s: lookup requires an uncached root operation", op.OperationID)
					}
					bindings = append(bindings, &call)
				}
				delete(pending, op.OperationID)
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
				name, ok := writes[op.OperationID]
				if !ok {
					continue
				}
				call.query.Name = name
				call.write = &mutation{method: method, complete: my.OnComplete}
				delete(writes, op.OperationID)
			default:
				continue
			}
			if strings.ContainsAny(path, "?#") {
				return fmt.Errorf("%s: invalid OpenAPI path", op.OperationID)
			}
			if err := call.register(schema, item.Parameters, op); err != nil {
				return fmt.Errorf("%s: %w", op.OperationID, err)
			}
		}
	}
	if len(writes) > 0 {
		return fmt.Errorf("unknown write operations: %v", slices.Sorted(maps.Keys(writes)))
	}
	if len(pending) > 0 {
		return fmt.Errorf("unknown GET operations: %v", slices.Sorted(maps.Keys(pending)))
	}
	for _, call := range bindings {
		call.query.Bind(call.lookup)
	}
	return nil
}

func (my *operation) lookup(ctx context.Context, args map[string]any) (any, error) {
	for name := range args {
		if my.params[name] == nil {
			return nil, fmt.Errorf("unknown upstream argument %q", name)
		}
	}
	return my.fetch(ctx, args, nil)
}

type operation struct {
	id, endpoint, media string
	write               *mutation
	client              *http.Client
	authorize           func(context.Context, string, map[string]any) (http.Header, error)
	revision            func(context.Context, string, map[string]any) (string, string)
	cache               *lru.Cache[[sha256.Size]byte, any]
	query               Query
	params              map[string]*openapi3.Parameter
	response            *openapi3.Schema
	columns             map[string]column
	counts              map[string]column
	details             []string
	cursors             engine.CursorFactory
}

func scalar(s *openapi3.Schema) *gql.Scalar {
	switch {
	case s.Type.Is("string"):
		return gql.String
	case s.Type.Is("boolean"):
		return gql.Boolean
	case s.Type.Is("integer") && s.Format != "int64":
		return gql.Int
	case s.Type.Is("number"):
		return gql.Float
	}
	return nil
}

func responseType(output gql.Output, shape *openapi3.Schema) gql.Output {
	if shape.Nullable {
		return output
	}
	return gql.NewNonNull(output)
}

// Build nested selections once. Only direct scalar properties can be used
// for local comparisons, sorting and cursor values.
func responseFields(shape *openapi3.Schema, prefix string, columns map[string]column, ancestors []*openapi3.Schema) (gql.Fields, error) {
	fields := gql.Fields{}
	if typ := scalar(shape); typ != nil {
		columns["value"] = column{"", typ}
		fields["value"] = &gql.Field{Type: responseType(typ, shape), Resolve: func(p gql.ResolveParams) (any, error) { return p.Source, nil }}
		return fields, nil
	}
	if !shape.Type.Is("object") || slices.Contains(ancestors, shape) {
		return nil, fmt.Errorf("unsupported or recursive response object %s", prefix)
	}
	ancestors = append(ancestors, shape)
	for key, ref := range shape.Properties {
		s := ref.Value
		if s.WriteOnly {
			continue
		}
		name := strcase.ToCamel(key)
		if fields[name] != nil {
			return nil, fmt.Errorf("ambiguous response field %s", key)
		}
		list := s.Type.Is("array")
		if list {
			if s.Items == nil {
				return nil, fmt.Errorf("missing items for %s", key)
			}
			s = s.Items.Value
		}
		var output gql.Output
		if typ := scalar(s); typ != nil {
			output = typ
			if !list && columns != nil {
				columns[name] = column{key, typ}
			}
		} else {
			child := prefix + strcase.ToPascal(key)
			nested, err := responseFields(s, child, nil, ancestors)
			if err != nil {
				return nil, err
			}
			output = gql.NewObject(gql.ObjectConfig{Name: child, Fields: nested})
		}
		if list {
			output = gql.NewList(responseType(output, s))
		}
		if slices.Contains(shape.Required, key) {
			output = responseType(output, ref.Value)
		}
		fields[name] = &gql.Field{Type: output, Description: ref.Value.Description, Resolve: func(p gql.ResolveParams) (any, error) {
			if row, ok := p.Source.(*cursorRow); ok {
				return row.data[key], nil
			}
			return p.Source.(map[string]any)[key], nil
		}}
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("no readable properties on %s", prefix)
	}
	return fields, nil
}

// Match the declared representation and the response header the same way.
// GraphQL strings are UTF-8. No transcoding is performed.
func responseMedia(raw string) string {
	media, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return ""
	}
	switch media {
	case "application/json":
		return media
	case "text/plain", "text/html":
		if charset, ok := params["charset"]; !ok || strings.EqualFold(charset, "utf-8") {
			return media
		}
	}
	return ""
}

func (my *operation) register(schema *engine.Schema, inherited openapi3.Parameters, op *openapi3.Operation) error {
	field := gql.Field{Description: op.Summary, Args: gql.FieldConfigArgument{}}
	my.params = map[string]*openapi3.Parameter{}
	for _, group := range []openapi3.Parameters{inherited, op.Parameters} {
		for _, ref := range group {
			p := ref.Value
			// Request headers belong exclusively to the trusted authorization callback.
			if my.write != nil && p.In == "header" && !p.Required {
				continue
			}
			name := strcase.ToCamel(p.Name)
			if old := my.params[name]; old != nil && (old.Name != p.Name || old.In != p.In) {
				return fmt.Errorf("ambiguous parameter %s", name)
			}
			if (p.In != "query" && p.In != "path") || p.Schema == nil || scalar(p.Schema.Value) == nil {
				return fmt.Errorf("unsupported parameter %s", p.Name)
			}
			my.params[name] = p
			var typ gql.Input = scalar(p.Schema.Value)
			if p.Required {
				typ = gql.NewNonNull(typ)
			}
			field.Args[name] = &gql.ArgumentConfig{Description: p.Description, Type: typ}
		}
	}
	if my.write != nil {
		return my.registerWrite(schema, field, op)
	}
	my.query.Fixed = maps.Clone(my.query.Fixed)
	for name, value := range my.query.Fixed {
		p := my.params[name]
		if p == nil || p.In != "query" || my.query.Join != nil || value == nil || p.Schema.Value.VisitJSON(value) != nil {
			return fmt.Errorf("invalid fixed query parameter %q", name)
		}
	}
	response := op.Responses.Status(http.StatusOK)
	if response == nil {
		return errors.New("missing HTTP 200 response")
	}
	// Pick one schema at registration, independent of map iteration order.
	responses := map[string]*openapi3.Schema{}
	for raw, content := range response.Value.Content {
		media := responseMedia(raw)
		if media == "" || content == nil || content.Schema == nil {
			continue
		}
		if responses[media] != nil {
			return fmt.Errorf("ambiguous response type %s", media)
		}
		responses[media] = content.Schema.Value
	}
	for _, media := range []string{"application/json", "text/plain", "text/html"} {
		if shape := responses[media]; shape != nil {
			my.media, my.response = media, shape
			break
		}
	}
	if my.response == nil {
		return errors.New("missing JSON or text response schema")
	}
	shape := my.response
	if my.media != "application/json" && (!shape.Type.Is("string") || shape.Format == "binary" || my.query.Envelope != "") {
		return errors.New("expected a text response")
	}
	if key := my.query.Envelope; key != "" {
		prop := shape.Properties[key]
		if prop == nil || prop.Value.WriteOnly {
			return fmt.Errorf("unavailable response property %s", key)
		}
		shape = prop.Value
	}
	list := shape.Type.Is("array")
	if list {
		if shape.Items == nil {
			return errors.New("missing array item schema")
		}
		shape = shape.Items.Value
	}
	name := "Api" + strcase.ToPascal(my.query.Name)
	var parent *engine.Table
	if join := my.query.Join; join != nil {
		parent = schema.Table(join.Table)
		if parent == nil {
			return fmt.Errorf("unknown parent table %q", join.Table)
		}
		name = "Api" + parent.TypeName() + strcase.ToPascal(my.query.Name)
	}
	my.columns = map[string]column{}
	fields, err := responseFields(shape, name, my.columns, nil)
	if err != nil {
		return err
	}
	if my.query.CursorKey != "" || my.query.Counts {
		for _, arg := range []string{"after", "before", "where", "orderBy", "limit", "offset", "follow"} {
			if my.params[arg] != nil {
				return fmt.Errorf("list argument conflicts with parameter %s", arg)
			}
		}
	}
	if key := my.query.CursorKey; key != "" {
		col := my.columns[key]
		if !list || parent != nil || my.revision == nil || col.key == "" || col.typ != gql.String && col.typ != gql.Int || fields["cursor"] != nil {
			return errors.New("cursor requires a scoped root list with a unique string or integer field and no cursor property")
		}
		my.cursors = schema.Cursors(my.query.Name)
		fields["cursor"] = &gql.Field{Type: gql.NewNonNull(gql.String), Resolve: func(p gql.ResolveParams) (any, error) { return p.Source.(*cursorRow).token() }}
		for _, arg := range []string{"after", "before"} {
			field.Args[arg] = &gql.ArgumentConfig{Type: gql.String, Description: "在本次远端响应中按当前排序和可见范围续读。"}
		}
	}
	if my.query.Counts {
		if !list || parent != nil {
			return errors.New("counts require a root list")
		}
		my.details = slices.Collect(maps.Keys(fields))
		my.counts = map[string]column{"countRows": {}}
		for key, col := range my.columns {
			metric := "count" + strcase.ToPascal(key)
			if _, exists := my.counts[metric]; exists {
				return fmt.Errorf("duplicate metric %s", metric)
			}
			my.counts[metric] = col
		}
		for key := range my.counts {
			if fields[key] != nil {
				return fmt.Errorf("conflicting metric %s", key)
			}
			fields[key] = &gql.Field{Type: gql.NewNonNull(gql.String), Description: "统计当前远端响应中过滤后的行数或非空值数量。"}
		}
	}
	field.Type = gql.NewObject(gql.ObjectConfig{Name: name, Fields: fields})
	if list {
		field.Type = gql.NewList(responseType(field.Type, shape))
	}
	if parent != nil {
		return my.join(parent, name, field, list)
	}
	if list {
		my.listArgs(name, field.Args, true)
	}
	for name := range my.query.Fixed {
		delete(field.Args, name)
	}
	if my.cursors != nil {
		return schema.CursorQuery(my.query.Name, field, func(p gql.ResolveParams, r engine.Runner) (engine.CursorPage, error) {
			value, err := my.resolve(p, r)
			if err != nil {
				return engine.CursorPage{}, err
			}
			page := engine.CursorPage{Rows: value.([]any)}
			if p.Args["follow"] == true && len(page.Rows) > 0 {
				page.Cursor, err = page.Rows[len(page.Rows)-1].(*cursorRow).token()
			}
			return page, err
		})
	}
	return schema.Query(my.query.Name, field, my.resolve)
}

func (my *operation) resolve(p gql.ResolveParams, _ engine.Runner) (any, error) {
	page, err := my.page(p.Args)
	if err != nil {
		return nil, err
	}
	var metrics []countMetric
	if my.counts != nil {
		selected := engine.Projection(p.Info)
		for name, col := range my.counts {
			if selected(name) {
				metrics = append(metrics, countMetric{name: name, col: col})
			}
		}
		if len(metrics) > 0 {
			if slices.ContainsFunc(my.details, selected) {
				return nil, errors.New("counts cannot include detail fields")
			}
			for _, key := range []string{"after", "before", "offset", "limit", "orderBy", "follow"} {
				if p.Args[key] != nil && p.Args[key] != false {
					return nil, errors.New("counts require an unpaged list")
				}
			}
		}
	}
	result, err := my.fetch(p.Context, p.Args, &page)
	if rows, ok := result.([]any); ok && err == nil {
		if len(metrics) > 0 {
			return page.count(rows, metrics), nil
		}
		return page.apply(rows, my.cache != nil), nil
	}
	return result, err
}

func (my *operation) fetch(ctx context.Context, args map[string]any, p *page) (any, error) {
	if len(my.query.Fixed) > 0 {
		merged := make(map[string]any, len(args)+len(my.query.Fixed))
		maps.Copy(merged, args)
		for name, value := range my.query.Fixed {
			if _, ok := args[name]; ok {
				return nil, fmt.Errorf("cannot override fixed parameter %q", name)
			}
			merged[name] = value
		}
		args = merged
	}
	query := url.Values{}
	endpoint := my.endpoint
	for name, param := range my.params {
		value := args[name]
		if value == nil && !param.Required {
			continue
		}
		if err := param.Schema.Value.VisitJSON(value); err != nil {
			return nil, fmt.Errorf("invalid parameter %s", name)
		}
		s := fmt.Sprint(value)
		if param.In == "path" {
			if s == "" || s == "." || s == ".." {
				return nil, errors.New("invalid path argument")
			}
			endpoint = strings.ReplaceAll(endpoint, "{"+param.Name+"}", url.PathEscape(s))
		} else {
			query.Set(param.Name, s)
		}
	}
	method := http.MethodGet
	var payload []byte
	var body io.Reader
	var err error
	if w := my.write; w != nil {
		method = w.method
		payload, err = w.payload(args)
		if err != nil {
			return nil, err
		}
		if payload != nil {
			body = bytes.NewReader(payload)
		}
	}
	headers, err := my.authorize(ctx, my.id, args)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = query.Encode()
	if headers != nil {
		req.Header = headers.Clone()
	}
	if my.media != "" {
		req.Header.Set("Accept", my.media)
	}
	var event Completion
	if w := my.write; w != nil {
		if payload != nil {
			req.Header.Set("Content-Type", w.media)
		}
		event = Completion{OperationID: my.id, RequestID: rand.Text(), Method: method, RequestBytes: len(payload)}
		req.Header.Set("X-Request-ID", event.RequestID)
		if w.complete != nil {
			event.RequestSHA256 = sha256.Sum256(payload)
			event.ResponseSHA256 = sha256.Sum256(nil)
			defer func() { w.complete(ctx, event) }()
		}
	}
	cacheKey, cacheable, err := my.bindRequest(req, args, p)
	if err != nil {
		return nil, err
	}
	if cacheable {
		if v, hit := my.cache.Get(cacheKey); hit {
			return v, nil
		}
	}
	resp, err := my.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	status := http.StatusOK
	if my.write != nil {
		status = my.write.status
		event.StatusCode = resp.StatusCode
	}
	if resp.StatusCode != status {
		return nil, fmt.Errorf("unexpected upstream response %d", resp.StatusCode)
	}
	if status == http.StatusNoContent {
		return event.result(nil), nil
	}
	if responseMedia(resp.Header.Get("Content-Type")) != my.media {
		return nil, fmt.Errorf("unexpected upstream response %d", resp.StatusCode)
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("upstream response too large")
	}
	if my.write != nil && my.write.complete != nil {
		event.ResponseBytes = len(data)
		event.ResponseSHA256 = sha256.Sum256(data)
	}
	var result any
	if my.media == "application/json" {
		if err := json.Unmarshal(data, &result); err != nil {
			return nil, err
		}
	} else {
		if len(data) == 0 || !utf8.Valid(data) {
			return nil, errors.New("invalid upstream text")
		}
		result = string(data)
	}
	if err := my.response.VisitJSON(result, openapi3.VisitAsResponse()); err != nil {
		return nil, errors.New("invalid upstream response")
	}
	if my.write != nil {
		return event.result(result), nil
	}
	if key := my.query.Envelope; key != "" {
		obj, _ := result.(map[string]any)
		result = obj[key]
	}
	if my.cursors != nil {
		if err := my.validateKeys(result); err != nil {
			return nil, err
		}
	}
	// Cache only small, validated results without upstream cache restrictions.
	if cacheable && len(data) <= 64<<10 && allowsReuse(resp.Header) {
		my.cache.Add(cacheKey, result)
	}
	return result, nil
}

// Cursor and cache share the authorized request identity. A data revision
// changes only the cache key, allowing a seek past a deleted boundary row.
func (my *operation) bindRequest(req *http.Request, args map[string]any, p *page) (key [sha256.Size]byte, cacheable bool, err error) {
	cacheable = my.cache != nil && allowsReuse(req.Header)
	if my.cursors == nil && !cacheable {
		return key, false, nil
	}
	scope, version := my.revision(req.Context(), my.id, args)
	if err := req.Context().Err(); err != nil {
		return key, false, err
	}
	if my.cursors != nil && scope == "" {
		return key, false, errors.New("missing cursor visibility scope")
	}
	cacheable = cacheable && scope != "" && version != ""
	if !cacheable && my.cursors == nil {
		return key, false, nil
	}
	h := sha256.New()
	fmt.Fprintf(h, "%q%q%q", my.id, scope, req.URL.String())
	if err := req.Header.Write(h); err != nil {
		return key, false, err
	}
	if my.cursors != nil {
		if err := p.bind(my, h.Sum(nil), args); err != nil {
			return key, false, err
		}
	}
	if cacheable {
		fmt.Fprintf(h, "%q", version)
		h.Sum(key[:0])
	}
	return key, cacheable, nil
}

func allowsReuse(headers http.Header) bool {
	for _, key := range []string{"Cache-Control", "Pragma", "Expires", "Vary", "Set-Cookie"} {
		if _, ok := headers[key]; ok {
			return false
		}
	}
	return true
}
