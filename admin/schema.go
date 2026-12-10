package admin

import (
	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/graphql-go/graphql"
)

func input(name string, fields map[string]gql.Input) *gql.InputObject {
	f := gql.InputObjectConfigFieldMap{}
	for key, t := range fields {
		f[key] = &gql.InputObjectFieldConfig{Type: t}
	}
	return gql.NewInputObject(gql.InputObjectConfig{Name: "EngineAdmin" + name + "Input", Fields: f})
}
func output(name string, fields map[string]gql.Output) *gql.Object {
	f := gql.Fields{}
	for key, t := range fields {
		f[key] = &gql.Field{Type: t}
	}
	return gql.NewObject(gql.ObjectConfig{Name: "EngineAdmin" + name, Fields: f})
}
func (my *Workspace) roots() *engine.Management {
	list, req := gql.NewList, gql.NewNonNull
	str, id := gql.String, gql.ID
	texts := list(req(str))
	join := input("Join", map[string]gql.Input{"name": req(str), "column": req(str), "table": req(str)})
	col := input("Column", map[string]gql.Input{"name": req(str), "column": req(str)})
	end := input("End", map[string]gql.Input{"field": str, "table": req(str), "column": req(str)})
	many := input("Many", map[string]gql.Input{"table": req(str), "tenant": str, "set": str, "from": req(end), "to": req(end)})
	resource := input("Resource", map[string]gql.Input{"name": str, "table": req(str), "tenant": str, "fields": texts, "operations": texts, "writable": texts, "groups": texts, "sums": texts, "loaders": texts, "references": list(req(col)), "relations": list(req(col)), "joins": list(req(join))})
	link := input("Link", map[string]gql.Input{"from": req(str), "to": req(str)})
	gateway := input("Gateway", map[string]gql.Input{"services": texts, "relations": list(req(link))})
	document := input("Document", map[string]gql.Input{"tables": texts, "errorSink": str, "gateway": gateway, "exclude": texts, "resources": list(req(resource)), "many": list(req(many)), "refreshMs": gql.Int, "policy": str, "cache": str, "actions": texts, "documents": texts})
	vers := output("Version", map[string]gql.Output{"revision": id, "document": str, "kind": str, "actor": str, "sourceRevision": id, "createdAt": str})
	public := output("PublicResource", map[string]gql.Output{"table": str, "name": str, "tenant": str, "fields": texts, "output": texts})
	bindings := output("Bindings", map[string]gql.Output{"policies": texts, "caches": texts, "actions": texts, "services": texts, "errors": texts})
	state := output("State", map[string]gql.Output{"revision": id, "document": str, "kind": str, "publishedRevision": id, "publishedDocument": str, "resources": list(public), "locked": texts, "bindings": bindings, "loadedRevision": id})
	column := output("Column", map[string]gql.Output{"name": str, "comment": str, "type": str, "required": gql.Boolean, "default": gql.Boolean, "primary": gql.Boolean, "generated": gql.Boolean})
	fk := output("ForeignKey", map[string]gql.Output{"column": str, "table": str, "target": str})
	table := output("Table", map[string]gql.Output{"name": str, "comment": str, "columns": list(column), "locked": gql.Boolean, "lockedFields": texts, "foreignKeys": list(fk), "uniqueKeys": list(texts), "loaders": texts})
	roots := &engine.Management{Queries: gql.Fields{}, Mutations: gql.Fields{}}
	field := func(fields gql.Fields, name string, t gql.Output, args map[string]gql.Input) {
		params := gql.FieldConfigArgument{}
		for k, a := range args {
			params[k] = &gql.ArgumentConfig{Type: a}
		}
		fields[name] = &gql.Field{Type: t, Args: params, Resolve: func(p gql.ResolveParams) (any, error) { return my.resolve(name, p) }}
	}
	module := map[string]gql.Input{"module": req(str)}
	field(roots.Queries, "engineConfig", state, module)
	field(roots.Queries, "engineCatalog", list(table), module)
	field(roots.Queries, "engineConfigHistory", list(vers), map[string]gql.Input{"module": req(str), "first": gql.Int, "after": id, "revision": id})
	field(roots.Queries, "previewEngineConfig", output("Diff", map[string]gql.Output{"added": texts, "removed": texts}), map[string]gql.Input{"input": req(input("Preview", map[string]gql.Input{"module": req(str), "document": req(document)}))})
	field(roots.Mutations, "saveEngineConfigDraft", vers, map[string]gql.Input{"input": req(input("Draft", map[string]gql.Input{"module": req(str), "expectedRevision": req(id), "document": req(document)}))})
	publish := map[string]gql.Input{"input": req(input("Publish", map[string]gql.Input{"module": req(str), "expectedRevision": req(id), "sourceRevision": req(id)}))}
	field(roots.Mutations, "publishEngineConfig", vers, publish)
	field(roots.Mutations, "restoreEngineConfig", vers, publish)
	return roots
}
