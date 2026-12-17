package gql2sql

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	gql "github.com/gql-go/graphql"
)

// Add copyable examples to standard introspection once the host has registered
// display columns. Only use exposed fields, never data or policy values.
func (my *tableSchema) describeQueries(root *gql.Field) {
	m := my.model
	if root == nil || m.PartitionKey != "" || !m.allows("list") && !m.allows("stats") && !m.allows("count") {
		return
	}
	if m.allows("list") {
		page := fmt.Sprintf("%s(limit: %d)", m.PublicName, min(10, my.maxLimit))
		var fields []string
		add := func(name string) {
			if name != "" && len(fields) < 4 && !slices.Contains(fields, name) {
				fields = append(fields, name)
			}
		}
		add(my.names[m.key])
		add(my.names[my.display])
		// Multiple paths to a target and recursive links require an explicit choice.
		paths := make(map[*tableSchema]int, len(my.relations))
		for _, rel := range my.relations {
			paths[rel.target]++
		}
		var joins map[string]string
		for name, rel := range my.relations {
			target := rel.target
			if target == my || paths[target] != 1 || len(rel.keys) != 1 || rel.walk != nil || target.model.PartitionKey != "" || !target.model.allows("list") {
				continue
			}
			label := target.names[target.display]
			source := my.names[m.key]
			if rel.list {
				source = cmp.Or(my.names[my.display], source)
				label = cmp.Or(label, target.names[target.model.key])
				if label != "" {
					label = fmt.Sprintf("(limit: %d) { %s }", min(5, target.maxLimit), label)
				}
			} else if label != "" {
				label = " { " + label + " }"
				if joins == nil {
					joins = map[string]string{}
				}
				key := rel.keys[0].parent
				if _, ok := joins[key]; ok {
					joins[key] = ""
				} else {
					joins[key] = name + label
				}
			}
			if source != "" && label != "" {
				if f := my.row.Fields()[name]; f != nil {
					f.Description += "\n\n`{ " + page + " { " + source + " " + name + label + " } }`"
				}
			}
		}
		for _, col := range m.Fields {
			if joins[col] == "" && (len(fields) < 3 || len(joins) == 0) {
				add(my.names[col])
			}
		}
		for _, col := range m.Fields {
			add(joins[col])
		}
		if len(fields) > 0 {
			root.Description += "\n\n`{ " + page + " { " + strings.Join(fields, " ") + " } }`"
		}
	}
	count, sum := "", ""
	for name, metric := range my.measures {
		switch metric.function {
		case "COUNT":
			if metric.column == m.key || metric.column == "*" && count == "" {
				count = name
			}
		case "SUM":
			if (sum == "" || name < sum) && !slices.Contains(m.keys, metric.column) && !m.isReferenceColumn(metric.column) {
				sum = name
			}
		}
	}
	metrics := strings.TrimSpace(count + " " + sum)
	if len(metrics) > 0 {
		root.Description += "\n\n`{ " + m.PublicName + " { " + metrics + " } }`"
	}
}
