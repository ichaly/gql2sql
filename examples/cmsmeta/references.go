package cmsmeta

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Sources lists public collections with an ID field named id and scalar
// fields the host permits sharing. The caller's read policy still applies.
type Sources map[string][]string

var invalidReference = errors.New("invalid or unavailable reference")

// Input publishes the allowlist as collection-specific field enums.
func (my Sources) Input(prefix string) *gql.InputObject {
	required := gql.NewNonNull
	collections := gql.EnumValueConfigMap{}
	inputs := gql.InputObjectConfigFieldMap{"prompt": {Type: gql.String}}
	for name, fields := range my {
		collections[name] = &gql.EnumValueConfig{Value: name}
		values := gql.EnumValueConfigMap{}
		for _, f := range fields {
			values[f] = &gql.EnumValueConfig{Value: f}
		}
		typ := prefix + strcase.ToCamel(name)
		choices := gql.NewEnum(gql.EnumConfig{Name: typ + "Field", Values: values})
		inputs[name] = &gql.InputObjectFieldConfig{Type: gql.NewInputObject(gql.InputObjectConfig{Name: typ + "Reference", Fields: gql.InputObjectConfigFieldMap{
			"id": {Type: required(gql.ID)}, "fields": {Type: required(gql.NewList(required(choices)))}, "element": {Type: gql.String, Description: "可视元素的标识。"},
		}})}
	}
	page := gql.NewInputObject(gql.InputObjectConfig{Name: prefix + "Page", Fields: gql.InputObjectConfigFieldMap{
		"collection": {Type: required(gql.NewEnum(gql.EnumConfig{Name: prefix + "Collection", Values: collections}))}, "item": {Type: gql.ID},
	}})
	attachment := gql.NewInputObject(gql.InputObjectConfig{Name: prefix + "Attachment", Description: "每项只选一个集合或一条提示。", Fields: inputs})
	return gql.NewInputObject(gql.InputObjectConfig{Name: prefix + "Context", Fields: gql.InputObjectConfigFieldMap{"page": {Type: page}, "attachments": {Type: gql.NewList(required(attachment)), Description: "最多 10 项，按提交顺序提供。"}}})
}

type reference struct {
	group, id string
	metadata  map[string]any
}

// Bind plans a single GraphQL operation. Aliases batch equal projections,
// while positions preserve repeated references and the requested order.
func (my Sources) Bind(api *engine.Engine, runner engine.Runner, input map[string]any) (func(context.Context) (any, error), error) {
	type row = map[string]any
	attachments, _ := input["attachments"].([]any)
	page, _ := input["page"].(row)
	if api == nil || runner == nil || len(attachments) > 10 || len(attachments) == 0 && page == nil {
		return nil, invalidReference
	}
	var location row
	if page != nil {
		name, _ := page["collection"].(string)
		if len(my[name]) == 0 {
			return nil, invalidReference
		}
		path := "/" + name
		location = row{"collection": name, "module": "content"}
		if id, ok := page["item"].(string); ok {
			if strings.TrimSpace(id) == "" || len(id) > 256 {
				return nil, invalidReference
			}
			location["item"] = id
			path += "/" + url.PathEscape(id)
		}
		location["path"] = path
	}
	refs := make([]reference, len(attachments))
	vars := row{}
	groups := map[string]string{}
	var decl, roots []string
	for i, value := range attachments {
		item, _ := value.(row)
		if len(item) != 1 {
			return nil, invalidReference
		}
		for name, v := range item {
			if name == "prompt" {
				text, _ := v.(string)
				if strings.TrimSpace(text) == "" || len(text) > 4096 {
					return nil, invalidReference
				}
				refs[i].metadata = row{"prompt": text}
				continue
			}
			source, _ := v.(row)
			id, _ := source["id"].(string)
			fields, err := my.selectFields(name, id, source["fields"])
			if err != nil {
				return nil, err
			}
			projection := strings.Join(fields, " ")
			key := name + " " + projection
			group := groups[key]
			if group == "" {
				group = fmt.Sprint("g", len(groups))
				groups[key] = group
				decl = append(decl, "$"+group+":[ID!]!")
				roots = append(roots, group+":"+name+"(where:{id:{in:$"+group+"}},limit:10){id "+projection+"}")
			}
			ids, _ := vars[group].([]any)
			if !slices.Contains(ids, any(id)) {
				vars[group] = append(ids, id)
			}
			meta := row{"collection": name, "id": id}
			if key, ok := source["element"].(string); ok {
				if strings.TrimSpace(key) == "" || len(key) > 128 {
					return nil, invalidReference
				}
				meta["element"] = key
				meta["fields"] = fields
			}
			refs[i] = reference{group, id, meta}
		}
	}
	if location["item"] != nil {
		vars["page"] = location["item"]
		decl = append(decl, "$page:ID!")
		roots = append(roots, "page:"+location["collection"].(string)+"(id:$page){id}")
	}
	doc := "query References(" + strings.Join(decl, ",") + "){" + strings.Join(roots, " ") + "}"
	return func(ctx context.Context) (any, error) {
		var data row
		if len(roots) > 0 {
			res := api.ExecuteOn(ctx, runner, doc, "References", vars)
			if len(res.Errors) > 0 {
				return nil, invalidReference
			}
			data, _ = res.Data.(row)
		}
		out := row{}
		if location != nil {
			if location["item"] != nil {
				rows, _ := data["page"].([]any)
				if len(rows) != 1 {
					return nil, invalidReference
				}
			}
			out["page"] = maps.Clone(location)
		}
		items := make([]row, len(refs))
		for i, r := range refs {
			items[i] = maps.Clone(r.metadata)
			if r.group == "" {
				continue
			}
			rows, _ := data[r.group].([]any)
			for _, value := range rows {
				record, _ := value.(row)
				if record["id"] == r.id {
					items[i]["snapshot"] = record
					break
				}
			}
			if items[i]["snapshot"] == nil {
				return nil, invalidReference
			}
		}
		out["attachments"] = items
		return out, nil
	}, nil
}

func (my Sources) selectFields(name, id string, raw any) ([]string, error) {
	list, _ := raw.([]any)
	if strings.TrimSpace(id) == "" || len(id) > 256 || len(list) == 0 || len(list) > len(my[name]) {
		return nil, invalidReference
	}
	fields := make([]string, len(list))
	for j, f := range list {
		field, _ := f.(string)
		if !slices.Contains(my[name], field) || slices.Contains(fields[:j], field) {
			return nil, invalidReference
		}
		fields[j] = field
	}
	slices.Sort(fields)
	return fields, nil
}
