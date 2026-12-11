# 商品示例

在仓库根目录运行。示例使用内存 SQLite，需要启用 CGO 并安装本机 C 编译器。每次启动都会重建数据。

```sh
go run ./examples
go run ./examples -tenant B
go run ./examples -query 'mutation {products(update:{name:"彩色铅笔"},where:{id:{eq:"1"}}){id name}}'
```

默认查询返回租户 A 的铅笔、分类“文具”、标签“新品”和价格合计 3。切到租户 B 会返回钢笔和价格合计 15。`-query` 可执行查询、修改和自省。命令行参数模拟本地租户，宿主应用应从已认证的会话中取得租户。

运行 `pnpm --dir console dev` 可用同一份商品数据打开配置控制台，在页面中配置分类和标签关系。首次使用先运行 `pnpm --dir console install --frozen-lockfile`。[商品示例源码](main.go) · [控制台开发](../docs/console.md)
