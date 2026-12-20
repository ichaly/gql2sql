# 商品示例

在内存中查询商品、切换租户，或运行带界面的示例。第一次使用可以先按[快速开始](../index.md)准备环境。

## 在终端运行

在仓库根目录运行。商品示例使用纯 Go 驱动访问内存 SQLite，无需 C 编译器。每次启动都会重建数据。

```sh
go run ./examples
go run ./examples -tenant B
go run ./examples -query 'mutation {products(update:{name:"彩色铅笔"},where:{id:{eq:"1"}}){id name}}'
```

默认查询返回租户 A 的铅笔、分类“文具”、标签“新品”和价格合计 3。切到租户 B 会返回钢笔和价格合计 15。`-query` 可执行查询、修改和自省。命令行参数模拟本地租户，宿主应用应从已认证的会话中取得租户。

## 组合文章和作者模块

[多实例示例](../docs/modules.md)在同一个 Go 进程中启动两个引擎，分别读取文章库和作者库。向 `/graphql` 发送一次请求就能读取文章和作者姓名。也可以直连两个模块，对比它们各自的自省结果。

```sh
go -C examples/modules run .
```

[查看源码](modules/main.go) · [查询和返回结果](../docs/modules.md#运行示例)

## 打开配置控制台

按[本地开发](../docs/console.md#本地开发)启动控制台。它使用与[命令行示例](main.go)相同的商品数据，可以在页面中配置分类和标签关系。

## 运行 CMS 示例

按[本机体验](../docs/cms.md#本机体验)启动独立工作台。控制台用于配置引擎，CMS 用于编辑业务内容。

## 示例源码

`console/` 是[配置控制台的本地演示](../docs/console.md#本地开发)，`cms/` 是独立的 CMS 宿主，[示例前端](cms/ui/src/App.vue)放在 `cms/ui/`。集合元数据（`cmsmeta`）、文件（`files`）、服务状态（`health`）、发件箱（`outbox`）、任务（`runs`）、文本筛选（`textfilter`）和持久观察（`watch`）均为示例包。宿主按需使用，接入方式见[扩展字段与业务动作](../docs/extensions.md)。
