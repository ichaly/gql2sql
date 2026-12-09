# 关系配置管理接口

内置 Vue 控制台的接入见[可视化配置控制台](console.md)。本页说明独立的旧版关系文件接口。

已有管理端可以通过 HTTP 选择数据库表和列，保存本地多对一、中间表多对多，以及可选的集合写操作。物理外键和符合条件的中间表继续由引擎自动发现。此接口保存的是发现规则的补充，发布期间不会执行 DDL 或修改业务数据。

## 在 Go 服务中挂载

```go
// pool 是宿主的 *sql.DB，base 包含业务 Policy 和原有的屏蔽、扩展等配置。
// isSchemaAdmin 从已验证的 context 判断当前用户是否有管理整个模块的权限。
server, err := admin.Open(ctx, pool, postgres.Dialect{}, base, "/var/lib/app/relations.json", isSchemaAdmin)
if err != nil { return err }
mux.Handle("/graphql", authenticate(server))
mux.Handle("/admin/relations", authenticate(http.HandlerFunc(server.Settings)))
```

导入 `gitee.com/ichaly/gql2sql/admin`。配置目录由宿主准备并持久化，首次启动时可以没有文件。重启时加载已保存的 JSON，文件无效会阻止启动。Settings 要求宿主提供管理员检查，所有方法均检查权限。这个角色可以查看物理元数据并修改整个模块的 schema，应与普通租户管理员分开授予。

## 前端读写顺序

| 请求 | 结果 |
|---|---|
| `GET /admin/relations?catalog` | 按物理表名返回 columns、foreignKeys 和 uniqueKeys。列信息包括物理列名、类型、主键、是否必填和生成列；外键给出来源列、目标表和目标列。会返回未公开为 GraphQL 资源的表和列，跳过内部修订时钟表 |
| `GET /admin/relations` | 当前保存的配置，响应头 ETag 标识这个版本。已推断的关联可从业务 GraphQL 自省查看 |
| `PUT /admin/relations` | 发送完整 JSON、Content-Type: application/json 和上一次读取的 If-Match。验证并保存后返回 204 和新 ETag；提交空对象可移除全部通过此接口添加的关系 |

例如，商品表没有分类外键，标签关联由中间表保存，可以提交：

```json
{
  "joins": {
    "products": {"category": {"column": "category_id", "table": "categories"}}
  },
  "many": [{
    "table": "product_tags",
    "from": {"table": "products", "column": "product_id", "field": "tags"},
    "to": {"table": "tags", "column": "tag_id", "field": "products"},
    "set": "setProductTags"
  }]
}
```

这里的 `from.column` 和 `to.column` 都在中间表上。`set` 是可选的写操作名，只替换 from 一端的集合。省略它仍可双向查询。发布成功后，前端重新读取业务自省，即可看到新的关系字段和已启用的 mutation。

下面的请求适用于已登录的同源浏览器。使用 Bearer 身份时在宿主统一的请求客户端里携带令牌，使用 cookie 身份时复用宿主的 CSRF 保护。

```js
const endpoint = '/admin/relations'
const current = await fetch(endpoint)
if (!current.ok) throw new Error('读取关系配置失败')
const config = await current.json()
config.joins ??= {}
config.joins.products ??= {}
config.joins.products.category = { column: 'category_id', table: 'categories' }

const saved = await fetch(endpoint, {
  method: 'PUT',
  headers: { 'Content-Type': 'application/json', 'If-Match': current.headers.get('ETag') },
  body: JSON.stringify(config)
})
if (!saved.ok) throw new Error(await saved.text())
```

## 校验、冲突与部署

- 管理接口只接受本地关系声明。租户身份、业务 Policy、Casbin、动作回调以及基础配置仍由宿主控制。显式资源模式下只允许向已登记的资源添加关联。
- 未授权返回 403，缺少 If-Match 返回 428，版本冲突返回 412。遇到 412 先重新读取并合并更改。未知字段、无效表或列、冲突的关系名、不可编辑的中间表等返回 422。
- 保存时按原有引擎规则构建候选 schema，成功后原子替换本地配置文件，再切换业务 handler。构建或保存失败时继续服务原版本。已经开始的请求和订阅继续使用原引擎，新请求使用新 schema。
- 一个配置文件由一个写进程管理。多副本部署需由宿主发布已校验的配置并重载各实例；组合网关也要重新组合下游 schema。跨域部署的宿主需开放 If-Match 请求头，并向浏览器暴露 ETag 响应头。

[集合读写](many.md) · [接口端到端测试](../admin/admin_test.go) · [返回模块目录](../README.md)
