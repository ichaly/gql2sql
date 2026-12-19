# 商品示例

`console/` 是[配置控制台的本地演示](../docs/console.md#本地开发)，`cms/` 是独立的 CMS 宿主，[示例前端](cms/ui/src/App.vue)放在 `cms/ui/`。集合元数据（`cmsmeta`）、文件（`files`）、服务状态（`health`）、发件箱（`outbox`）、任务（`runs`）、文本筛选（`textfilter`）和持久观察（`watch`）均为示例包。宿主按需使用，接入方式见[扩展字段与业务动作](../docs/extensions.md)。

在仓库根目录运行。示例使用内存 SQLite，需要启用 CGO 并安装本机 C 编译器。每次启动都会重建数据。

```sh
go run ./examples
go run ./examples -tenant B
go run ./examples -query 'mutation {products(update:{name:"彩色铅笔"},where:{id:{eq:"1"}}){id name}}'
```

默认查询返回租户 A 的铅笔、分类“文具”、标签“新品”和价格合计 3。切到租户 B 会返回钢笔和价格合计 15。`-query` 可执行查询、修改和自省。命令行参数模拟本地租户，宿主应用应从已认证的会话中取得租户。

运行 `pnpm --dir console dev` 可用同一份商品数据打开配置控制台，在页面中配置分类和标签关系。首次使用先运行 `pnpm --dir console install --frozen-lockfile`。[商品示例源码](main.go) · [控制台开发](../docs/console.md)
