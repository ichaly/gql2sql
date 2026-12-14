package gql2sql

import (
	"errors"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

var walkDirection = gql.NewEnum(gql.EnumConfig{Name: "Walk", Values: gql.EnumValueConfigMap{"parents": {Value: "parents"}, "children": {Value: "children"}}})

func walkArguments(t *tableSchema) gql.FieldConfigArgument {
	return gql.FieldConfigArgument{
		"limit": t.args["limit"], "offset": t.args["offset"],
		"direction": inputArg(required(walkDirection), "沿单一自关联查找祖先或后代，不包含起点。"),
		"depth":     inputArg(required(gql.Int), "遍历深度，范围 1 至 16。每一层应用当前行权限。"),
	}
}

// The recursive predicate selects keys only. Nested fields, aggregation and
// authorization of the returned rows stay on the normal relation path.
func (my *tableCompiler) walk(t *tableSchema, args map[string]any, level int, g Grant) (string, error) {
	depth, _ := args["depth"].(int)
	if depth < 1 || depth > 16 {
		return "", errors.New("walk depth must be 1 to 16")
	}
	m := t.model
	table := catalog.TableSQL(my.dialect, m.Table)
	key := my.dialect.Quote(m.key)
	parent := my.dialect.Quote(t.relations["walk"].keys[1].child)
	outer := "_t" + strconv.Itoa(level-1) + "."
	child := "_t" + strconv.Itoa(level) + "."
	source, target := key, parent
	if args["direction"] == "parents" {
		source, target = parent, key
	}
	constraints := func() string {
		parts := append([]string{"_node." + key + "<>" + outer + key}, my.scope("_node", g)...)
		return strings.Join(parts, " AND ")
	}
	fields := "SELECT _node." + key + ",_node." + source + ","
	seed := fields + "1 FROM " + table + " _node WHERE _node." + target + "=" + outer + source + " AND " + constraints()
	step := fields + "_walk._depth+1 FROM " + table + " _node JOIN _walk ON _node." + target + "=_walk._next WHERE _walk._depth<" + my.bind(depth) + " AND " + constraints()
	return child + key + " IN (WITH RECURSIVE _walk(_id,_next,_depth) AS (" + seed + " UNION ALL " + step + ") SELECT _id FROM _walk)", nil
}
