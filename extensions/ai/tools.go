package ai

import (
	"context"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Tool binds a host-authorized action to a Draft 7 input object. Execute
// must recheck current access and enforce idempotency for side effects.
type Tool struct {
	Name, Description, InputSchema string
	Approval                       string // ask (default), always, disabled
	Execute                        func(context.Context, Call) (string, error)
	schema                         *jsonschema.Schema
}

// Call is the identical, validated input supplied to approval and execution.
type Call struct{ ID, Name, Arguments string }

var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (my *Completion) register(tools []Tool) error {
	if len(tools) == 0 {
		return nil
	}
	if my.schema != nil || len(tools) > 128 {
		return invalid
	}
	my.tools = make(map[string]Tool, len(tools))
	var specs []any
	for _, t := range tools {
		if !toolName.MatchString(t.Name) {
			return invalid
		}
		if _, ok := my.tools[t.Name]; ok {
			return invalid
		}
		my.tools[t.Name] = t
		switch t.Approval {
		case "disabled":
			continue
		case "", "ask":
			if my.approve == nil {
				return invalid
			}
		case "always":
		default:
			return invalid
		}
		if t.Execute == nil || strings.TrimSpace(t.Description) == "" || len(t.Description) > maxBytes || len(t.InputSchema) > maxBytes {
			return invalid
		}
		spec, schema, err := compileObject(t.InputSchema)
		if err != nil {
			return err
		}
		t.schema = schema
		my.tools[t.Name] = t
		specs = append(specs, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": spec}})
	}
	if len(specs) > 0 {
		my.body["tools"] = specs
	}
	return nil
}

type function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type invocation struct {
	fragments *strings.Builder
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Function  function `json:"function"`
}

type fragment struct {
	Index *int `json:"index"`
	invocation
}

type batch []invocation

func (my *batch) add(part fragment) bool {
	if part.Index == nil {
		return false
	}
	i := *part.Index
	if i < 0 || i > len(*my) || i >= 32 {
		return false
	}
	if i == len(*my) {
		if part.ID == "" || len(part.ID) > 256 || part.Type != "function" || !toolName.MatchString(part.Function.Name) {
			return false
		}
		*my = append(*my, part.invocation)
	} else {
		if part.ID != "" || part.Type != "" || part.Function.Name != "" {
			return false
		}
		call := &(*my)[i]
		if call.fragments == nil {
			call.fragments = new(strings.Builder)
			call.fragments.WriteString(call.Function.Arguments)
		}
		call.fragments.WriteString(part.Function.Arguments)
		call.Function.Arguments = call.fragments.String()
	}
	return len((*my)[i].Function.Arguments) <= maxBytes
}

func (my *Completion) validate(calls batch, seen map[string]bool) error {
	for _, c := range calls {
		t := my.tools[c.Function.Name]
		if t.schema == nil || seen[c.ID] {
			return invalid
		}
		seen[c.ID] = true
		args := parseObject(c.Function.Arguments)
		if args == nil || t.schema.Validate(args) != nil {
			return invalid
		}
	}
	return nil
}

func (my *Completion) invoke(ctx context.Context, c invocation) (string, error) {
	t := my.tools[c.Function.Name]
	call := Call{c.ID, c.Function.Name, c.Function.Arguments}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if t.Approval != "always" {
		ok, err := my.approve(ctx, call)
		if err != nil {
			return "", err
		}
		if !ok {
			return "Tool call denied.", nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	output, err := t.Execute(ctx, call)
	if err != nil {
		return "", err
	}
	if len(output) > maxBytes {
		return "", invalid
	}
	return output, nil
}
