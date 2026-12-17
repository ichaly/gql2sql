package migrate

import (
	"errors"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/internal/gqlname"
	gql "github.com/gql-go/graphql"
)

// Sources exposes only registered database names through introspection.
// Each source has independent authorization, versions and locking.
type Sources map[string]Config

func (my Sources) Management() (*engine.Management, error) {
	values := gql.EnumValueConfigMap{}
	for name, cfg := range my {
		if gqlname.ReservedEnum(name) {
			return nil, errors.New("invalid schema source")
		}
		m, err := cfg.bind(name)
		if err != nil {
			return nil, err
		}
		values[name] = &gql.EnumValueConfig{Value: m}
	}
	source := gql.NewEnum(gql.EnumConfig{Name: "SchemaSource", Values: values})
	if err := source.Error(); err != nil {
		return nil, err
	}
	text := gql.NewNonNull(gql.String)
	snapshot := gql.NewObject(gql.ObjectConfig{Name: "SchemaSnapshot", Fields: gql.Fields{
		"source": {Type: text}, "vendor": {Type: text},
		"hash": {Type: text}, "document": {Type: text, Description: "当前管理范围内的 Atlas HCL。"},
	}})
	plan := gql.NewObject(gql.ObjectConfig{Name: "SchemaPlan", Fields: gql.Fields{
		"hash":          {Type: text, Description: "当前结构、目标版本及有序语句的摘要。"},
		"statements":    {Type: gql.NewNonNull(gql.NewList(text))},
		"dropsData":     {Type: gql.NewNonNull(gql.Boolean), Description: "目标结构是否删除已有表或列。类型转换等其他变更仍需单独检查。"},
		"transactional": {Type: gql.NewNonNull(gql.Boolean), Description: "是否在一个事务中执行全部语句。"},
	}})
	roots := &engine.Management{Queries: gql.Fields{}, Mutations: gql.Fields{}}
	for _, op := range []string{"schemaSnapshot", "schemaDiff", "schemaApply"} {
		dst, typ := roots.Queries, plan
		args := gql.FieldConfigArgument{"source": {Type: gql.NewNonNull(source), Description: "宿主登记的数据源。"}}
		if op == "schemaSnapshot" {
			typ = snapshot
		} else {
			args["version"] = &gql.ArgumentConfig{Type: text, Description: "宿主已审核的目标版本。"}
		}
		if op == "schemaApply" {
			dst = roots.Mutations
			args["hash"] = &gql.ArgumentConfig{Type: text, Description: "最近一次 schemaDiff 返回的摘要。"}
		}
		dst[op] = &gql.Field{Type: typ, Args: args, Resolve: func(p gql.ResolveParams) (any, error) {
			version, _ := p.Args["version"].(string)
			hash, _ := p.Args["hash"].(string)
			m := p.Args["source"].(*manager)
			v, err := m.run(p.Context, op, version, hash)
			if err == nil || errors.Is(err, errStale) || errors.Is(err, errDrop) {
				return v, err
			}
			if m.Report != nil {
				m.Report(p.Context, err)
			}
			return nil, errors.New("schema operation failed")
		}}
	}
	return roots, nil
}
