package openapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
	"github.com/getkin/kin-openapi/openapi3"
	gql "github.com/gql-go/graphql"
)

// Completion records one attempted HTTP write, without headers, URL or contents.
type Completion struct {
	OperationID, RequestID, Method          string
	StatusCode, RequestBytes, ResponseBytes int
	RequestSHA256, ResponseSHA256           [sha256.Size]byte
	Success                                 bool
}

type mutation struct {
	method, media string
	required      bool
	status        int
	body          *openapi3.Schema
	encode        func(any) any
	complete      func(context.Context, Completion)
}

// Compile the inverse of the public field mapping once, including nested lists.
func requestType(s *openapi3.Schema, name string, parents []*openapi3.Schema) (gql.Input, func(any) any, error) {
	if typ := scalar(s); typ != nil {
		return typ, nil, nil
	}
	if slices.Contains(parents, s) {
		return nil, nil, errors.New("recursive request schema")
	}
	parents = append(parents, s)
	if s.Type.Is("array") && s.Items != nil {
		typ, encode, err := requestType(s.Items.Value, name+"Item", parents)
		if err != nil {
			return nil, nil, err
		}
		if !s.Items.Value.Nullable {
			typ = gql.NewNonNull(typ)
		}
		if encode == nil {
			return gql.NewList(typ), nil, nil
		}
		return gql.NewList(typ), func(value any) any {
			rows := slices.Clone(value.([]any))
			for i, v := range rows {
				if v != nil {
					rows[i] = encode(v)
				}
			}
			return rows
		}, nil
	}
	if !s.Type.Is("object") {
		return nil, nil, fmt.Errorf("unsupported request type %s", name)
	}
	type member struct {
		key    string
		encode func(any) any
	}
	members := map[string]member{}
	fields := gql.InputObjectConfigFieldMap{}
	for key, ref := range s.Properties {
		child := ref.Value
		if child.ReadOnly {
			continue
		}
		field := strcase.ToCamel(key)
		if field == "" || fields[field] != nil {
			return nil, nil, fmt.Errorf("ambiguous request property %q", key)
		}
		typ, encode, err := requestType(child, name+strcase.ToPascal(key), parents)
		if err != nil {
			return nil, nil, err
		}
		if !child.Nullable && slices.Contains(s.Required, key) {
			typ = gql.NewNonNull(typ)
		}
		fields[field] = &gql.InputObjectFieldConfig{Type: typ, Description: child.Description}
		members[field] = member{key, encode}
	}
	if len(fields) == 0 {
		return nil, nil, fmt.Errorf("no writable properties on %s", name)
	}
	return gql.NewInputObject(gql.InputObjectConfig{Name: name, Fields: fields}), func(value any) any {
		obj := value.(map[string]any)
		result := make(map[string]any, len(obj))
		for field, v := range obj {
			m := members[field]
			if v != nil && m.encode != nil {
				v = m.encode(v)
			}
			result[m.key] = v
		}
		return result
	}, nil
}

func (my *operation) registerWrite(schema *engine.Schema, field gql.Field, op *openapi3.Operation) error {
	w := my.write
	prefix := engine.ExternalMutationType(my.query.Name)
	if ref := op.RequestBody; ref != nil {
		w.required = ref.Value.Required
		if my.params["body"] != nil {
			return errors.New("conflicting body parameter")
		}
		for _, media := range []string{"application/json", "application/merge-patch+json"} {
			if content := ref.Value.Content[media]; content != nil && content.Schema != nil {
				w.media, w.body = media, content.Schema.Value
				break
			}
		}
		if w.body == nil {
			return errors.New("expected JSON request schema")
		}
		typ, encode, err := requestType(w.body, prefix+"Input", nil)
		if err != nil {
			return err
		}
		w.encode = encode
		if ref.Value.Required && !w.body.Nullable {
			typ = gql.NewNonNull(typ)
		}
		field.Args["body"] = &gql.ArgumentConfig{Type: typ, Description: ref.Value.Description}
	}
	fields := gql.Fields{"statusCode": {Type: gql.NewNonNull(gql.Int)}, "operationId": {Type: gql.NewNonNull(gql.String)}, "requestId": {Type: gql.NewNonNull(gql.ID)}}
	for key, res := range op.Responses.Map() {
		status, err := strconv.Atoi(key)
		if err != nil || status < 200 || status >= 300 {
			continue
		}
		if w.status != 0 {
			return errors.New("expected one success status")
		}
		w.status = status
		if status == http.StatusNoContent {
			continue
		}
		content := res.Value.Content["application/json"]
		if content == nil || content.Schema == nil {
			return errors.New("expected JSON response schema")
		}
		my.media, my.response = "application/json", content.Schema.Value
		shape := my.response
		list := shape.Type.Is("array")
		if list && shape.Items != nil {
			shape = shape.Items.Value
		}
		props, err := responseFields(shape, prefix+"Data", map[string]column{}, nil)
		if err != nil {
			return err
		}
		var out gql.Output = gql.NewObject(gql.ObjectConfig{Name: prefix + "Data", Fields: props})
		if list {
			out = gql.NewList(responseType(out, shape))
		}
		fields["data"] = &gql.Field{Type: responseType(out, my.response)}
	}
	if w.status == 0 {
		return errors.New("missing success status")
	}
	return schema.ExternalMutation(my.query.Name, field.Description, field.Args, fields, func(p gql.ResolveParams) (any, error) {
		return my.fetch(p.Context, p.Args, nil)
	})
}

func (my *mutation) payload(args map[string]any) ([]byte, error) {
	if my.body == nil {
		return nil, nil
	}
	v, ok := args["body"]
	if !ok {
		if my.required {
			return nil, errors.New("missing request body")
		}
		return nil, nil
	}
	if v != nil && my.encode != nil {
		v = my.encode(v)
	}
	if err := my.body.VisitJSON(v, openapi3.VisitAsRequest()); err != nil {
		return nil, errors.New("invalid request body")
	}
	return json.Marshal(v)
}

func (my *Completion) result(value any) map[string]any {
	my.Success = true
	return map[string]any{"data": value, "operationId": my.OperationID, "statusCode": my.StatusCode, "requestId": my.RequestID}
}
