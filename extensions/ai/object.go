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

var invalid = errors.New("invalid model response or request")

const maxBytes = 60 << 10

type Completion struct {
	endpoint, key string
	client        http.Client
	payload       []byte
	schema        *jsonschema.Schema
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request describes one host-authorized Chat Completions call. History
// contains only server-owned completed turns. OutputSchema enables Draft 7.
type Request struct {
	Endpoint, Key, Model, Prompt, OutputSchema string
	Tokens                                     int
	Transport                                  http.RoundTripper
}

func (my Request) Validate() error {
	u, err := url.Parse(my.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return invalid
	}
	// Local model servers may use HTTP only on literal loopback without credentials.
	local := u.Scheme == "http" && u.Hostname() == "127.0.0.1" && my.Key == ""
	if u.Scheme != "https" && !local || strings.TrimSpace(my.Model) == "" || strings.TrimSpace(my.Prompt) == "" || len(my.Prompt) > maxBytes || len(my.OutputSchema) > maxBytes || my.Tokens < 256 {
		return invalid
	}
	return nil
}

func (my Request) Prepare(history []Message) (*Completion, error) {
	if err := my.Validate(); err != nil {
		return nil, err
	}
	if len(history)%2 != 0 {
		return nil, invalid
	}
	for i, m := range history {
		if m.Role != [2]string{"user", "assistant"}[i%2] || m.Content == "" || len(m.Content) > maxBytes {
			return nil, invalid
		}
	}
	body := map[string]any{"model": my.Model, "stream": true, "max_completion_tokens": my.Tokens, "messages": append(history[:len(history):len(history)], Message{"user", my.Prompt})}
	var schema *jsonschema.Schema
	if my.OutputSchema != "" {
		spec := parseObject(my.OutputSchema)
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
		var err error
		schema, err = compiler.Compile(uri)
		if err != nil {
			return nil, invalid
		}
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "result", "strict": true, "schema": spec}}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &Completion{my.Endpoint, my.Key, http.Client{Transport: my.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, payload, schema}, nil
}

// Run coalesces small deltas into writes. Only the terminal result has
// passed schema validation. Refusals, partial streams and truncation fail.
func (my *Completion) Run(ctx context.Context, emit func(string) error) (string, error) {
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
			if !stopped || strings.TrimSpace(raw) == "" {
				return "", invalid
			}
			if my.schema != nil {
				object := parseObject(raw)
				if object == nil || my.schema.Validate(object) != nil {
					return "", invalid
				}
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
