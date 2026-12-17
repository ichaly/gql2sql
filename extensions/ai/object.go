// Package ai adapts host-configured model endpoints to finite task streams.
package ai

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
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

// OpenAIChat is the native endpoint that accepts OpenAI file references.
const OpenAIChat = "https://api.openai.com/v1/chat/completions"

const maxBytes = 60 << 10

type Completion struct {
	endpoint, key string
	client        http.Client
	body          map[string]any
	tools         map[string]Tool
	approve       func(context.Context, Call) (bool, error)
	fileIDs       FileReferences
	contextData   func(context.Context) (any, error)
	schema        *jsonschema.Schema
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// MaxAttachments bounds one model request.
const MaxAttachments = 10

// FileReferences reauthorizes the current turn's files before each model step.
// Return distinct provider IDs in user order, or fail the entire request.
type FileReferences func(context.Context) ([]string, error)

// Request describes one host-authorized Chat Completions call. History
// contains only server-owned completed turns. OutputSchema enables Draft 7.
type Request struct {
	// Context returns transient user data, refreshed before every provider call.
	// It is never promoted to a system message or included in stored history.
	Context func(context.Context) (any, error)
	// FileIDs renews permission to use OpenAI PDFs before each model step.
	FileIDs                                    FileReferences
	Endpoint, Key, Model, Prompt, OutputSchema string
	Tokens                                     int
	Transport                                  http.RoundTripper
	Tools                                      []Tool
	Approve                                    func(context.Context, Call) (bool, error)
}

func modelClient(transport http.RoundTripper) http.Client {
	return http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (my Request) Validate() error {
	u, err := url.Parse(my.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return invalid
	}
	// Local model servers may use HTTP only on literal loopback without credentials.
	local := u.Scheme == "http" && u.Hostname() == "127.0.0.1" && my.Key == ""
	if my.FileIDs != nil && (my.Endpoint != OpenAIChat || my.OutputSchema != "" || my.Key == "") {
		return invalid
	}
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
		spec, compiled, err := compileObject(my.OutputSchema)
		if err != nil {
			return nil, err
		}
		schema = compiled
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "result", "strict": true, "schema": spec}}
	}
	task := &Completion{endpoint: my.Endpoint, key: my.Key, client: modelClient(my.Transport), body: body, schema: schema, approve: my.Approve, contextData: my.Context, fileIDs: my.FileIDs}
	if err := task.register(my.Tools); err != nil {
		return nil, err
	}
	return task, nil
}

func compileObject(raw string) (map[string]any, *jsonschema.Schema, error) {
	spec := parseObject(raw)
	if spec["type"] != "object" {
		return nil, nil, invalid
	}
	if draft, ok := spec["$schema"]; ok && draft != "http://json-schema.org/draft-07/schema#" && draft != "https://json-schema.org/draft-07/schema#" {
		return nil, nil, invalid
	}
	closeObjects(spec)
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft7)
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	const uri = "urn:gql2sql:object"
	if compiler.AddResource(uri, spec) != nil {
		return nil, nil, invalid
	}
	schema, err := compiler.Compile(uri)
	if err != nil {
		return nil, nil, invalid
	}

	return spec, schema, nil
}

// Run uses a private transcript for each execution. Only completed steps
// can invoke a tool. An incomplete last step must never start a side effect.
func (my *Completion) Run(ctx context.Context, emit func(string) error) (string, error) {
	if _, ok := ctx.Deadline(); !ok || emit == nil {
		return "", invalid
	}
	body := my.body
	var seen map[string]bool
	var transcript []any
	var result strings.Builder
	messages, _ := body["messages"].([]Message)
	if len(messages) == 0 {
		return "", invalid
	}
	if my.fileIDs != nil || my.contextData != nil || len(my.tools) > 0 {
		body = maps.Clone(body)
		transcript = make([]any, len(messages), len(messages)+2)
		for i, msg := range messages {
			transcript[i] = msg
		}
	}
	current := len(transcript) - 1
	for step := range 10 {
		if my.contextData != nil || my.fileIDs != nil {
			message, err := my.userMessage(ctx, messages[current].Content)
			if err != nil {
				return "", err
			}
			transcript[current] = message
			body["messages"] = transcript
		}
		var calls batch
		text, err := my.stream(ctx, body, emit, &calls, maxBytes-result.Len())
		if err != nil {
			return "", err
		}
		if len(calls) == 0 && step == 0 {
			return text, nil
		}
		result.WriteString(text)
		if len(calls) == 0 {
			return result.String(), nil
		}
		if step == 9 {
			return "", invalid
		}
		if seen == nil {
			seen = make(map[string]bool)
		}
		if err := my.validate(calls, seen); err != nil {
			return "", err
		}
		transcript = append(transcript, map[string]any{"role": "assistant", "content": text, "tool_calls": calls})
		for _, call := range calls {
			output, err := my.invoke(ctx, call)
			if err != nil {
				return "", err
			}
			transcript = append(transcript, map[string]string{"role": "tool", "tool_call_id": call.ID, "content": output})
		}
		body["messages"] = transcript
	}
	return "", invalid
}

func (my *Completion) stream(ctx context.Context, body map[string]any, emit func(string) error, calls *batch, budget int) (string, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, my.endpoint, bytes.NewReader(payload))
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
	finish := ""
	for event, err := range sse.Read(io.LimitReader(resp.Body, 8<<20), nil) {
		if err != nil || event.Type == "error" {
			return "", invalid
		}
		if event.Data == "[DONE]" {
			raw := text.String()
			if finish == "" || (finish == "tool_calls") != (len(*calls) > 0) || finish == "stop" && strings.TrimSpace(raw) == "" {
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
					Content string     `json:"content"`
					Refusal string     `json:"refusal"`
					Calls   []fragment `json:"tool_calls"`
				} `json:"delta"`
				Finish string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(event.Data), &chunk) != nil || chunk.Choices == nil {
			return "", invalid
		}
		for _, c := range chunk.Choices {
			if c.Index != 0 || finish != "" || c.Delta.Refusal != "" || c.Finish != "" && c.Finish != "stop" && c.Finish != "tool_calls" {
				return "", invalid
			}
			finish = c.Finish
			for _, part := range c.Delta.Calls {
				if len(my.tools) == 0 || !calls.add(part) {
					return "", invalid
				}
			}
			text.WriteString(c.Delta.Content)
			if text.Len() > budget {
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

func (my *Completion) userMessage(ctx context.Context, prompt string) (any, error) {
	if my.contextData != nil {
		data, err := my.contextData(ctx)
		if err != nil {
			return nil, err
		}
		if data == nil {
			return nil, invalid
		}
		// Keep the request and its references together and at user privilege.
		raw, err := json.Marshal(struct {
			Prompt  string `json:"prompt"`
			Context any    `json:"context"`
		}{prompt, data})
		if err != nil || len(raw) > maxBytes {
			return nil, invalid
		}
		prompt = string(raw)
	}
	if my.fileIDs != nil {
		ids, err := my.fileIDs(ctx)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 || len(ids) > MaxAttachments {
			return nil, invalid
		}
		content := make([]any, 1, 1+len(ids))
		content[0] = map[string]string{"type": "text", "text": prompt}
		for i, id := range ids {
			if !validRef(id) || slices.Contains(ids[:i], id) {
				return nil, invalid
			}
			content = append(content, map[string]any{"type": "file", "file": map[string]string{"file_id": id}})
		}
		return map[string]any{"role": "user", "content": content}, nil
	}

	return Message{Role: "user", Content: prompt}, nil
}
