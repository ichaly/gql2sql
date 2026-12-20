# 商品示例

在内存中查询商品、切换租户，或运行带界面的示例。第一次使用可以先按[快速开始](../index.md)准备环境。

## 在终端运行

在仓库根目录运行。示例使用内存 SQLite，需要启用 CGO 并安装本机 C 编译器。每次启动都会重建数据。

```sh
go run ./examples
go run ./examples -tenant B
go run ./examples -query 'mutation {products(update:{name:"彩色铅笔"},where:{id:{eq:"1"}}){id name}}'
```

默认查询返回租户 A 的铅笔、分类“文具”、标签“新品”和价格合计 3。切到租户 B 会返回钢笔和价格合计 15。`-query` 可执行查询、修改和自省。命令行参数模拟本地租户，宿主应用应从已认证的会话中取得租户。

## 打开配置控制台

按[本地开发](../docs/console.md#本地开发)启动控制台。它使用与[命令行示例](main.go)相同的商品数据，可以在页面中配置分类和标签关系。

## 运行 CMS 示例

按[本机体验](../docs/cms.md#本机体验)启动独立工作台。控制台用于配置引擎，CMS 用于编辑业务内容。

## 示例源码

`console/` 是[配置控制台的本地演示](../docs/console.md#本地开发)，`cms/` 是独立的 CMS 宿主，[示例前端](cms/ui/src/App.vue)放在 `cms/ui/`。集合元数据（`cmsmeta`）、文件（`files`）、服务状态（`health`）、发件箱（`outbox`）、任务（`runs`）、文本筛选（`textfilter`）和持久观察（`watch`）均为示例包。宿主按需使用，接入方式见[扩展字段与业务动作](../docs/extensions.md)。
