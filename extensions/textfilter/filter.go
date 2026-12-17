// Package textfilter compiles an introspectable text condition for local values.
package textfilter

import (
	"encoding/json/v2"
	"errors"
	"regexp"
	"strings"

	gql "github.com/gql-go/graphql"
)

// Match is immutable and safe for concurrent use.
type Match func(string) bool

var invalid = errors.New("invalid text filter")

var operators = map[string]struct {
	description string
	test        func(string, string) bool
}{
	"eq":          {"等于。", func(s, v string) bool { return s == v }},
	"contains":    {"包含指定文本。", strings.Contains},
	"startsWith":  {"以指定文本开头。", strings.HasPrefix},
	"endsWith":    {"以指定文本结尾。", strings.HasSuffix},
	"iContains":   {"包含指定文本，忽略大小写。", strings.Contains},
	"iStartsWith": {"以指定文本开头，忽略大小写。", strings.HasPrefix},
	"iEndsWith":   {"以指定文本结尾，忽略大小写。", strings.HasSuffix},
	"regex":       {"完整匹配 Go 正则表达式。", nil},
}

// Input constructs one recursive GraphQL input per schema.
func Input() *gql.InputObject {
	var rule *gql.InputObject
	rule = gql.NewInputObject(gql.InputObjectConfig{Name: "TextFilter", Description: "每个节点选择一个条件。根对象为空时不限。最多 8 层、64 个节点，序列化后最多 4096 字节。", Fields: gql.InputObjectConfigFieldMapThunk(func() gql.InputObjectConfigFieldMap {
		list := gql.NewList(gql.NewNonNull(rule))
		fields := gql.InputObjectConfigFieldMap{
			"and": {Type: list, Description: "满足全部条件。"},
			"or":  {Type: list, Description: "满足任一条件。"},
			"not": {Type: rule, Description: "排除匹配项。"},
			"in":  {Type: gql.NewList(gql.NewNonNull(gql.String)), Description: "等于列表中的任一非空字符串。"},
		}
		for name, op := range operators {
			fields[name] = &gql.InputObjectFieldConfig{Type: gql.String, Description: op.description}
		}
		return fields
	})})
	return rule
}

// Compile checks every branch before accepting a rule. Reuse the result across values.
func Compile(raw string) (Match, error) {
	var root map[string]any
	if len(raw) > 4096 || json.Unmarshal([]byte(raw), &root) != nil || root == nil {
		return nil, invalid
	}
	if len(root) == 0 {
		return func(string) bool { return true }, nil
	}
	left := 64
	var build func(any, int) (Match, error)
	build = func(node any, depth int) (Match, error) {
		left--
		obj, _ := node.(map[string]any)
		if left < 0 || depth > 8 || len(obj) != 1 {
			return nil, invalid
		}
		for name, value := range obj {
			switch name {
			case "and", "or":
				items, _ := value.([]any)
				if len(items) == 0 || len(items) > left {
					return nil, invalid
				}
				children := make([]Match, 0, len(items))
				for _, item := range items {
					child, err := build(item, depth+1)
					if err != nil {
						return nil, err
					}
					children = append(children, child)
				}
				anyOf := name == "or"
				return func(s string) bool {
					for _, child := range children {
						if child(s) == anyOf {
							return anyOf
						}
					}
					return !anyOf
				}, nil
			case "in":
				values, _ := value.([]any)
				if len(values) == 0 {
					return nil, invalid
				}
				set := make(map[string]bool, len(values))
				for _, item := range values {
					v, ok := item.(string)
					if !ok || v == "" {
						return nil, invalid
					}
					set[v] = true
				}
				return func(s string) bool { return set[s] }, nil
			case "not":
				child, err := build(value, depth+1)
				if err != nil {
					return nil, err
				}
				return func(s string) bool { return !child(s) }, nil
			default:
				v, ok := value.(string)
				op, exists := operators[name]
				if !exists || !ok || v == "" {
					return nil, invalid
				}
				if name == "regex" {
					if len(v) > 512 {
						return nil, invalid
					}
					re, err := regexp.Compile(v)
					if err != nil {
						return nil, err
					}
					re.Longest()
					return func(s string) bool {
						// FindString returns "" for both a miss and an empty match.
						if s == "" {
							return re.MatchString(s)
						}
						return len(re.FindString(s)) == len(s)
					}, nil
				}
				switch name {
				case "iStartsWith", "iEndsWith", "iContains":
					v = strings.ToLower(v)
					return func(s string) bool { return op.test(strings.ToLower(s), v) }, nil
				}
				return func(s string) bool { return op.test(s, v) }, nil
			}
		}
		return nil, invalid
	}
	return build(root, 1)
}
