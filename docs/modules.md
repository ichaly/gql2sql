# 多实例与模块组合

一个 CMS 需要在文章列表里显示作者姓名。文章保存在内容库，作者保存在人员库。两个模块各自决定能读哪些数据，前端只发一次 GraphQL 请求。

**每个实例调用一次 `engine.New`。** 如果资源位于同一数据库，且权限和事务边界一致，可以放在同一个实例。需要分开发布时，分别创建实例。前端需要跨实例查询时，再用可选的 [gateway](gateway.md) 组合。

## 运行示例

在仓库根目录运行。示例使用两个独立的内存 SQLite 库，无需安装数据库、控制台或 CMS 前端。

```sh
go -C examples/modules run .
```

另开终端，向组合入口发送查询。

```sh
curl -sS http://127.0.0.1:18680/graphql \
  -H 'Content-Type: application/json' \
  -d '{"query":"{ articles { id title author { name } } }"}'
```

```json
{
  "data": {
    "articles": [
      { "id": "1", "title": "入门指南", "author": { "name": "小林" } },
      { "id": "2", "title": "旧版手册", "author": null }
    ]
  }
}
```

内容模块过滤草稿，人员模块过滤停用的作者。《旧版手册》仍可阅读，作者已停用，因此 `author` 为 `null`。用 Ctrl+C 停止服务，执行 `go -C examples/modules run . -tenant B` 后再发相同请求，只会看到小周的《产品目录》。

## 对比三个入口

将下列路径接在 `http://127.0.0.1:18680` 后，用支持自省的 GraphQL 客户端连接。示例中的三个入口都只读。

| 入口 | 可查询的内容 | 订阅 |
|---|---|---|
| `/content/graphql` | 文章、作者引用键、CMS 集合元数据 | 文章 |
| `/people/graphql` | 启用的作者 | 关闭 |
| `/graphql` | 两个模块的查询和跨库作者关系 | 直连内容模块 |

在 `/graphql` 读取文章和作者。

```graphql
query Feed {
  articles { id title author { name } }
}
```

在 `/content/graphql` 查看文章保存的作者编号和集合中文名。这里可以读取 `authorKey`，跨库的 `author` 字段由网关生成。

```graphql
query Content {
  articles { id title authorKey }
  cms { name zh }
}
```

在 `/people/graphql` 查看当前租户可见的作者。

```graphql
query People {
  authors { id name }
}
```

`cms` 来自内容实例注册的 [cmsmeta 示例包](../examples/cmsmeta/cms.go)。人员实例没有注册它，自省里也找不到这个字段。

## 在 Go 中组合

网关是独立的 Go 模块。仓库中的示例已配置好本地依赖。如果你已按[接入 Go 项目](guide/connect.md#准备本地项目)创建了 `catalog`，在 `catalog` 目录将网关加入工作区。

```sh
go work use ../gql2sql/extensions/gateway
```

在宿主中导入 `gitee.com/ichaly/gql2sql/extensions/gateway`。打开[完整示例](../examples/modules/main.go)，跟着 `routes` 看三个步骤。

1. **创建实例。** 分别给 `engine.New` 传入连接池、方言和 `Config`。每个实例通过 `Resources` 限定表、字段和操作，通过 `Policy` 限定租户和行范围。内容实例还用 `Config.Extensions` 注册集合元数据，用 `Refresh` 开启订阅。
2. **声明引用键。** 在文章资源上设置 `References: map[string]string{"author": "author_id"}`，生成可授权的 `authorKey`。原始列 `author_id` 保持私有。即使作者详情不可见，获准读取键的用户仍能看到编号。
3. **组合并挂载。** 把两个实例传给 `gateway.Compose`，通过 `Relations` 连接两端。应用启动时完成构建，后续请求复用同一组实例。

```go
combined, err := gateway.Compose(ctx, gateway.Config{
    Services: []gateway.Service{
        {Name: "content", Local: content},
        {Name: "people", Local: people},
    },
    Relations: map[string]string{"content.Articles.author": "people.Authors.id"},
})
if err != nil {
    return nil, err
}
mux := http.NewServeMux()
mux.Handle("/content/graphql", content)
mux.Handle("/people/graphql", people)
mux.Handle("/graphql", combined)
return mux, nil
```

`content.Articles.author` 表示在 `content` 服务的 GraphQL 类型 `Articles` 上新增 `author` 字段。`people.Authors.id` 指定目标服务、类型和主键。类型名以各实例自省为准。服务名不会给根字段加前缀，组合时同名根字段会报错，可通过 `Resource.PublicName` 区分。

## 接入实际项目

- **选择模块**。只提供文章查询就直接挂载 `content`。需要跨库作者关系时，组合两个实例并挂载 `combined`。生产环境按需开放入口，无需同时公开三个地址。
- **身份与权限**。本机示例用启动参数模拟租户。实际项目在整个 `mux` 外层认证，从可信会话写入请求上下文。两个本地实例收到同一身份，各自执行授权。
- **连接与缓存**。同进程的实例可共用同一数据库的连接池。跨库时各用自己的连接池和方言。共享外部缓存时，按数据库和权限配置隔离 [CacheNamespace](cache.md#外接存储)。直连同一实例且只需区分文档白名单时，可以使用 [WithDocuments](operations.md#按名称执行已登记操作)。
- **查询与事务**。示例中的一次请求会读取两个数据库，网关按作者键批量查询。跨服务写入分别提交，不能整体回滚。需要同一事务的操作放在同一实例。订阅直连对应实例。跨进程组合、凭据和批量读取限制见[网关说明](gateway.md#服务发现与批量读取)。
