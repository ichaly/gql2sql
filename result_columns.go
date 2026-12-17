package gql2sql

import (
	"cmp"
	"slices"
	"strings"

	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

var columnsDirective = gql.NewDirective(gql.DirectiveConfig{
	Name: "columns", Locations: []string{gql.DirectiveLocationQuery},
	Description: "在 extensions.columns 返回已授权表查询的结果列。path、root 和 name 使用响应别名，role 为 key、reference、measure、time 或 text，type 和 aggregate 仅在适用时返回。",
})

// ResultColumn describes a projected table field, independent of returned rows.
// Type is the catalog type of the source column when available.
type ResultColumn struct {
	Path      string `json:"path"`
	Root      string `json:"root"`
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Role      string `json:"role"`
	Aggregate string `json:"aggregate,omitempty"`
}

func (my *queryReport) publishColumns(result *gql.Result) {
	// The same leaf may occur in several fragments or union branches.
	slices.SortFunc(my.columns, func(a, b ResultColumn) int {
		if a.Path != b.Path {
			return strings.Compare(a.Path, b.Path)
		}
		return cmp.Or(strings.Compare(a.Role, b.Role), strings.Compare(a.Type, b.Type), strings.Compare(a.Aggregate, b.Aggregate))
	})
	if result.Extensions == nil {
		result.Extensions = map[string]any{}
	}
	result.Extensions["columns"] = slices.Compact(my.columns)
}

func (my *tableProjection) resultColumns(out []ResultColumn, path string) []ResultColumn {
	root, _, _ := strings.Cut(path, ".")
	for name, fields := range my.selected {
		col := my.resultColumn(name)
		if col.Role == "" {
			continue
		}
		col.Root = root
		for _, field := range fields {
			col.Name = responseName(field)
			col.Path = path + "." + col.Name
			out = append(out, col)
		}
	}
	return out
}

func (my *tableProjection) resultColumn(name string) ResultColumn {
	m := my.model
	if metric, ok := my.measures[name]; ok {
		return ResultColumn{Role: "measure", Aggregate: strcase.ToCamel(metric.function), Type: m.columns[metric.column].Type}
	}
	if name == "aggregate" && my.expr != nil {
		return ResultColumn{Role: "measure", Aggregate: "expression"}
	}
	if calc := my.computed[name]; calc != nil {
		if calc.Type == gql.Int || calc.Type == gql.Float || calc.Window != nil {
			return ResultColumn{Role: "measure"}
		}
		return ResultColumn{Role: "text"}
	}
	if _, key := m.reference(name); key != "" {
		return ResultColumn{Role: "reference", Type: m.columns[key].Type}
	}
	c, ok := m.columns[name]
	if !ok || my.relations[name].target != nil {
		return ResultColumn{}
	}
	col := ResultColumn{Type: c.Type, Role: "text"}
	switch {
	case slices.Contains(m.keys, name):
		col.Role = "key"
	case m.isReferenceColumn(name):
		col.Role = "reference"
	case temporalColumn(c.Type) || c.Type == "time":
		col.Role = "time"
	case numeric(c):
		col.Role = "measure"
	}
	return col
}

func (my *model) isReferenceColumn(name string) bool {
	for _, link := range my.links {
		for _, key := range link.keys {
			if key.parent == name {
				return true
			}
		}
	}
	for _, fk := range my.foreign {
		if fk.Column == name {
			return true
		}
	}
	return false
}
