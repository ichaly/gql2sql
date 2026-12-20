package gql2sql

import (
	"errors"
	"fmt"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

const maxWalkDepth = 16

var walkDirection = gql.NewEnum(gql.EnumConfig{Name: "Walk", Values: gql.EnumValueConfigMap{"parents": {Value: "parents"}, "children": {Value: "children"}}})

func walkArguments(t *tableSchema) gql.FieldConfigArgument {
	args := gql.FieldConfigArgument{
		"where":     inputArg(t.where, "筛选已遍历到的可见结果，不截断中间路径。"),
		"direction": inputArg(required(walkDirection), "沿单一自关联查找祖先或后代，不包含起点。"),
		"depth":     inputArg(required(gql.Int), "遍历深度，范围 1 至 16。每一层应用当前行权限。"),
	}
	for _, name := range []string{"limit", "offset", "after", "before", "orderBy"} {
		if arg := t.args[name]; arg != nil {
			args[name] = arg
		}
	}
	return args
}

func walkFilter(t *tableSchema, args gql.FieldConfigArgument) *gql.InputObject {
	fields := gql.InputObjectConfigFieldMap{"where": {Type: required(t.where), Description: args["where"].Description}}
	for _, key := range []string{"direction", "depth"} {
		fields[key] = &gql.InputObjectFieldConfig{Type: args[key].Type, Description: args[key].Description}
	}
	return gql.NewInputObject(gql.InputObjectConfig{Name: t.model.typeName + "WalkWhere", Fields: fields})
}

// The recursive predicate selects keys only. Nested fields, aggregation and
// authorization of the returned rows stay on the normal relation path.
func (my *tableCompiler) walk(t *tableSchema, args map[string]any, outer, child, condition string, g Grant) (string, error) {
	depth, _ := args["depth"].(int)
	if depth < 1 || depth > maxWalkDepth {
		return "", fmt.Errorf("walk depth must be 1 to %d", maxWalkDepth)
	}
	m := t.model
	table := catalog.TableSQL(my.dialect, m.Table)
	key := my.dialect.Quote(m.key)
	parent := my.dialect.Quote(t.relations["walk"].keys[1].child)
	if err := t.requirePartition(g, nil, false); err != nil {
		return "", err
	}
	my.related = true
	direction, _ := args["direction"].(string)
	if direction != "parents" && direction != "children" {
		return "", errors.New("invalid walk direction")
	}
	// A projection starts at the current row. A filter starts at every matching
	// visible node and follows the inverse edge once for the entire result set.
	reverse := condition != ""
	source, target := key, parent
	if (direction == "parents") != reverse {
		source, target = parent, key
	}
	start, result := outer, child
	if reverse {
		start, result = child, outer
	}
	id := start + "." + key
	seed := "SELECT " + id + "," + start + "." + source + ",0," + id
	if reverse {
		where := my.appendScope([]string{condition}, start+".", g.Match)
		seed += " FROM " + table + " " + start + " WHERE " + strings.Join(where, " AND ")
	}
	constraints := my.appendScope([]string{"_walk._depth<" + my.bind(depth), "_node." + key + "<>_walk._origin"}, "_node.", g.Match)
	step := "SELECT _node." + key + ",_node." + source + ",_walk._depth+1,_walk._origin FROM " + table + " _node JOIN _walk ON _node." + target + "=_walk._next WHERE " + strings.Join(constraints, " AND ")
	return result + "." + key + " IN (WITH RECURSIVE _walk(_id,_next,_depth,_origin) AS (" + seed + " UNION ALL " + step + ") SELECT _id FROM _walk WHERE _depth>0)", nil
}
