package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
	lang "github.com/gql-go/graphql/language/ast"
	"github.com/nautilus/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/formatter"
)

// Subgraph publishes explicitly selected physical tables as Apollo entities.
// Authorize gates both discovery and entity resolution on every request.
type Subgraph struct {
	Keys      map[string]string // physical table -> unique column, empty uses primary key
	Version   string
	Fields    map[string]FederationField // physical table.column
	Authorize func(context.Context) error
}

type FederationField struct {
	Shareable, Inaccessible bool
	Tags                    []string
}

var federationVersion = regexp.MustCompile(`^v2\.[0-9]{1,2}$`)

var representation = gql.NewScalar(gql.ScalarConfig{
	Name: "_Any", Serialize: func(v any) any { return v },
	ParseValue: func(v any) any {
		if m, ok := v.(map[string]any); ok {
			return m
		}
		return nil
	},
	ParseLiteral: func(v lang.Value) any {
		raw, ok := engine.JSONScalar().ParseLiteral(v).(string)
		if !ok {
			return nil
		}
		var m map[string]any
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&m) != nil || m == nil {
			return nil
		}
		return m
	},
})

func (my Subgraph) Register(s *engine.Schema) error {
	if my.Authorize == nil || len(my.Keys) == 0 {
		return errors.New("subgraph requires authorization and tables")
	}
	if my.Version == "" {
		my.Version = "v2.5"
	}
	if !federationVersion.MatchString(my.Version) {
		return errors.New("invalid federation version")
	}
	readers, err := s.KeyReaders(my.Keys)
	if err != nil {
		return err
	}
	tables := map[string]*engine.KeyReader{}
	objects := make([]*gql.Object, 0, len(readers))
	for _, name := range slices.Sorted(maps.Keys(readers)) {
		t := readers[name]
		tables[t.TypeName()] = t
		objects = append(objects, t.Object())
	}
	fields := map[string]map[string]ast.DirectiveList{}
	for path, options := range my.Fields {
		i := strings.LastIndexByte(path, '.')
		if i < 1 || readers[path[:i]] == nil {
			return fmt.Errorf("unknown federation field %q", path)
		}
		t := readers[path[:i]]
		field := t.Field(path[i+1:])
		if field == "" {
			return fmt.Errorf("unknown federation field %q", path)
		}
		var dirs ast.DirectiveList
		if options.Shareable {
			dirs = append(dirs, &ast.Directive{Name: "shareable"})
		}
		if options.Inaccessible {
			dirs = append(dirs, &ast.Directive{Name: "inaccessible"})
		}
		for _, tag := range options.Tags {
			dirs = append(dirs, stringDirective("tag", "name", tag))
		}
		if fields[t.TypeName()] == nil {
			fields[t.TypeName()] = map[string]ast.DirectiveList{}
		}
		fields[t.TypeName()][field] = dirs
	}
	service := gql.NewObject(gql.ObjectConfig{Name: "_Service", Fields: gql.Fields{"sdl": {Type: gql.NewNonNull(gql.String)}}})
	var once sync.Once
	var sdl string
	var buildErr error
	if err := s.ProtocolQuery("_service", gql.Field{Type: gql.NewNonNull(service)}, func(p gql.ResolveParams, _ engine.Runner) (any, error) {
		if err := my.Authorize(p.Context); err != nil {
			return nil, err
		}
		once.Do(func() { sdl, buildErr = subgraphSDL(p.Info.Schema, my.Version, tables, fields) })
		return map[string]any{"sdl": sdl}, buildErr
	}); err != nil {
		return err
	}
	union := gql.NewUnion(gql.UnionConfig{Name: "_Entity", Types: objects, ResolveType: func(p gql.ResolveTypeParams) *gql.Object {
		return p.Value.(map[string]any)["\x00@type"].(*gql.Object)
	}})
	field := gql.Field{Type: gql.NewNonNull(gql.NewList(union)), Args: gql.FieldConfigArgument{"representations": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(representation)))}}}
	return s.ProtocolQuery("_entities", field, func(p gql.ResolveParams, r engine.Runner) (any, error) {
		if err := my.Authorize(p.Context); err != nil {
			return nil, err
		}
		reps := p.Args["representations"].([]any)
		if len(reps) > 200 {
			return nil, errors.New("too many representations")
		}
		type batch struct {
			keys      []any
			positions []int
		}
		groups := map[*engine.KeyReader]*batch{}
		for i, v := range reps {
			obj, _ := v.(map[string]any)
			name, _ := obj["__typename"].(string)
			t := tables[name]
			if t == nil {
				return nil, errors.New("unknown entity")
			}
			key := obj[t.KeyField()]
			if key == nil {
				return nil, errors.New("missing entity key")
			}
			b := groups[t]
			if b == nil {
				b = &batch{}
				groups[t] = b
			}
			b.keys = append(b.keys, key)
			b.positions = append(b.positions, i)
		}
		out := make([]any, len(reps))
		for t, b := range groups {
			rows, err := t.ReadKeys(p, r, b.keys)
			if err != nil {
				return nil, err
			}
			for i, row := range rows {
				if row != nil {
					row["\x00@type"] = t.Object()
					out[b.positions[i]] = row
				}
			}
		}
		return out, nil
	})
}

func stringDirective(name, arg, value string) *ast.Directive {
	return &ast.Directive{Name: name, Arguments: ast.ArgumentList{{Name: arg, Value: &ast.Value{Kind: ast.StringValue, Raw: value}}}}
}

// Reuse the gateway's introspection conversion. Never cache per-request data.
func subgraphSDL(schema gql.Schema, version string, tables map[string]*engine.KeyReader, fields map[string]map[string]ast.DirectiveList) (string, error) {
	source := graphql.QueryerFunc(func(in *graphql.QueryInput) (any, error) {
		result := gql.Do(gql.Params{Schema: schema, RequestString: engine.IntrospectionQuery})
		if len(result.Errors) > 0 {
			return nil, result.Errors[0]
		}
		raw, err := json.Marshal(result.Data)
		if err != nil {
			return nil, err
		}
		var data graphql.IntrospectionQueryResult
		err = json.Unmarshal(raw, &data)
		return data, err
	})
	doc, err := graphql.IntrospectAPI(discovery{source})
	if err != nil {
		return "", err
	}
	for name, t := range tables {
		def := doc.Types[name]
		def.Directives = append(def.Directives, stringDirective("key", "fields", t.KeyField()))
		for field, dirs := range fields[name] {
			f := def.Fields.ForName(field)
			if f == nil {
				return "", fmt.Errorf("missing field %s.%s", name, field)
			}
			f.Directives = append(f.Directives, dirs...)
		}
	}
	var b strings.Builder
	b.WriteString("extend schema @link(url: \"https://specs.apollo.dev/federation/" + version + "\", import: [\"@key\", \"@shareable\", \"@inaccessible\", \"@tag\"])\n")
	formatter.NewFormatter(&b).FormatSchema(doc)
	return b.String(), nil
}
