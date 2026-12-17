// Package ai adapts host-configured model endpoints to finite task streams.
package ai

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/tmaxmax/go-sse"
)

var invalid = errors.New("invalid structured generation")

const maxBytes = 60 << 10

type Object struct {
	endpoint, key string
	client        http.Client
	payload       []byte
	schema        *jsonschema.Schema
}

// PrepareObject validates an OpenAI-compatible chat request before a task
// is reserved. Supply the endpoint and credentials only from host config.
func PrepareObject(endpoint, key, model, prompt, outputSchema string, tokens int, transport http.RoundTripper) (*Object, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, invalid
	}
	// Local model servers may use HTTP only on literal loopback without credentials.
	local := u.Scheme == "http" && u.Hostname() == "127.0.0.1" && key == ""
	if u.Scheme != "https" && !local || strings.TrimSpace(model) == "" || strings.TrimSpace(prompt) == "" || len(prompt) > maxBytes || len(outputSchema) > maxBytes || tokens < 256 {
		return nil, invalid
	}
	spec := parseObject(outputSchema)
	if spec["type"] != "object" {
		return nil, invalid
	}
	if draft, ok := spec["$schema"]; ok && draft != "http://json-schema.org/draft-07/schema#" && draft != "https://json-schema.org/draft-07/schema#" {
		return nil, invalid
	}
	closeObjects(spec)
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft7)
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	const uri = "urn:gql2sql:object"
	if compiler.AddResource(uri, spec) != nil {
		return nil, invalid
	}
	schema, err := compiler.Compile(uri)
	if err != nil {
		return nil, invalid
	}
	payload, err := json.Marshal(map[string]any{"model": model, "stream": true, "max_completion_tokens": tokens,
		"messages":        []map[string]string{{"role": "user", "content": prompt}},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "result", "strict": true, "schema": spec}}})
	if err != nil {
		return nil, err
	}
	return &Object{endpoint, key, http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, payload, schema}, nil
}

// Run coalesces small deltas into writes. Only the terminal result has
// passed schema validation. Refusals, partial streams and truncation fail.
func (my *Object) Run(ctx context.Context, emit func(string) error) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		return "", invalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, my.endpoint, bytes.NewReader(my.payload))
	if err != nil {
		return "", invalid
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if my.key != "" {
		req.Header.Set("Authorization", "Bearer "+my.key)
	}
	resp, err := my.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != 200 || media != "text/event-stream" {
		return "", invalid
	}
	var text strings.Builder
	last := 0
	var sent time.Time
	stopped := false
	for event, err := range sse.Read(io.LimitReader(resp.Body, 8<<20), nil) {
		if err != nil || event.Type == "error" {
			return "", invalid
		}
		if event.Data == "[DONE]" {
			raw := text.String()
			object := parseObject(raw)
			if !stopped || object == nil || my.schema.Validate(object) != nil {
				return "", invalid
			}
			if last < len(raw) {
				if err := emit(raw[last:]); err != nil {
					return "", err
				}
			}
			return raw, nil
		}
		var chunk struct {
			Choices []struct {
				Index int `json:"index"`
				Delta struct {
					Content string `json:"content"`
					Refusal string `json:"refusal"`
				} `json:"delta"`
				Finish string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(event.Data), &chunk) != nil || chunk.Choices == nil {
			return "", invalid
		}
		for _, c := range chunk.Choices {
			if c.Index != 0 || stopped || c.Delta.Refusal != "" || c.Finish != "" && c.Finish != "stop" {
				return "", invalid
			}
			stopped = c.Finish == "stop"
			text.WriteString(c.Delta.Content)
			if text.Len() > maxBytes {
				return "", invalid
			}
			if text.Len() > last && (text.Len()-last >= 1024 || time.Since(sent) >= 100*time.Millisecond) {
				if err := emit(text.String()[last:]); err != nil {
					return "", err
				}
				last, sent = text.Len(), time.Now()
			}
		}
	}
	return "", invalid
}

// Validate duplicate names and UTF-8, then preserve numbers exactly for Draft 7.
func parseObject(raw string) map[string]any {
	if !jsontext.Value(raw).IsValid() {
		return nil
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return nil
	}
	object, _ := doc.(map[string]any)
	return object
}

// Restrict object shapes in schema positions only. Example values and
// arbitrary JSON in enum and const are data, not child schemas.
func closeObjects(value any) {
	switch node := value.(type) {
	case []any:
		for _, child := range node {
			closeObjects(child)
		}
	case map[string]any:
		types, _ := node["type"].([]any)
		if node["type"] == "object" || slices.Contains(types, any("object")) {
			node["additionalProperties"] = false
		}
		for _, key := range []string{"properties", "definitions", "$defs"} {
			children, _ := node[key].(map[string]any)
			for _, child := range children {
				closeObjects(child)
			}
		}
		for _, key := range []string{"items", "anyOf", "allOf", "oneOf"} {
			closeObjects(node[key])
		}
	}
}
