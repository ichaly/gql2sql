# 扩展字段与业务动作

## 可选扩展

默认 schema 只包含宿主配置的表和操作。扩展按 `Config.Extensions` 顺序在建模完成后注册，构建失败会返回错误。每个引擎实例有独立的注册结果。下面的示例只注册集合元数据。

```go
import (
    engine "gitee.com/ichaly/gql2sql"
    "gitee.com/ichaly/gql2sql/extensions/cms"
)

func enableCollections(cfg *engine.Config) {
    collections := map[string]cms.Collection{
        "products": {Display: "name", Zh: "商品", En: "Products"},
    }
    cfg.Extensions = append(cfg.Extensions, cms.Register(collections, nil))
}
```

- `extensions/cms` 根据编译后的字段、关系和权限生成展示元数据。宿主提供标签、控件、状态和默认视图。文章发布、审核角色及后续流程在[示例宿主](../examples/cms/main.go)中定义。
- `extensions/files` 处理[按版本读取](operations.md#按版本分段读取文件)的分段协议与编码。对象存储由宿主接入，可单独使用这个扩展。
- 自定义扩展通过 `Schema.Table` 取得已编译表。静态字段信息不能证明当前用户有权读取。通过 `Readable` 检查依赖，通过 `Allowed` 检查具体操作。注册 `Schema.Query` 的宿主负责各数据源授权，使用回调传入的 Runner。调用 `Table.Lookup` 时投影必须是宿主提供的可信 SQL，声明所有读取列，用户值一律绑定参数。引擎检查字段、分区和行范围。
- `Schema.CompareAndSwap` 在一次更新中匹配主键、旧值和授权行条件。目标文本列不得开放通用写入。成功更新一行才运行事务回调。见[独立任务领取用例](../extension_test.go)。

## 字段与动作

例如，给 Product 注册以 name 为键的 label 加载器后，客户端可以选取计算字段：

```graphql
{ products(limit: 10) { name label } }
```

- `Resource.Computed` 在数据查询内投影受控标量，支持带参数的计算和单值关联列。见[只读计算字段](operations.md#只读计算字段)。
- `Resource.Loaders` 将计算字段关联到父记录的键。一次调用接收当前 Runner 和一批去重后的键；返回值按键分配，缺项为 null。默认输出 String，可声明 GraphQL 对象类型。加载器应在数据库查询或外部请求中执行相同的身份约束。
- `cms.Register` 的第二个参数 `cms.Defaults` 接收有权浏览的集合公开名，批量返回当前身份的默认视图配置。仅在选取 `cms.defaultView` 时调用，使用同一 Runner。宿主负责检查租户和角色，客户端仍需校验保存的字段及操作符。
- `Config.Authenticate` 在每次操作和每轮订阅前调用一次。使用传入的 Runner 查询身份，写入时复用当前事务。返回派生的 context。返回空 context 且无错误表示会话失效，返回错误表示身份服务失败。授权仍由 Policy 逐操作执行。
- `Resource.Presets` 声明创建时必须由 `Grant.Match` 提供的列。预设列不能被客户端赋值。宿主必须同时约束更新和删除时的行范围。
- `Resource.TextInputs` 为可写的非关联字符串列声明输入说明和解析函数。说明出现在新增和更新的输入自省中。先检查操作授权，再使用当前事务的 Runner 解析非空输入，随后计算派生列。解析函数只接收调用上下文、事务和该列的值，必须校验引用归属。解析失败中止事务，错误详情不回传。例如[分片上传](cms.md#用-graphql-续传)将当前账号的摘要解析为原图。
- 外部文本存储需在 `TextInput` 同时配置 `Key` 和 `Load`。`Resolve` 完成外部写入并返回逻辑值。派生列计算后，纯函数 `Key` 把逻辑值转换为数据库引用。等值条件使用同一函数。查询或突变返回该字段时，`Load` 接收通过授权的去重引用和当前 Runner，缺少引用即失败。外部列排除全文检索、数组、排序和分组，比较输入只公开 `eq`、`neq` 和 `isNull`。宿主负责存储隔离及失败清理。参见 [S3 原件存储](cms.md#s3-原件存储)。
- `Resource.Derived` 按物理源列名登记一组只读输出。通过 `Columns` 列出所有输出的物理列名，`Compute` 一次返回这些列的值，缺项、额外列或覆盖策略固定值会被拒绝。无默认值的非空输出会使源字段在新增时成为必填项。媒体示例将一次图片处理得到的缩略图、类型、大小和宽高与原图一起保存。写入源列时同步计算，普通更新、批量异值更新、嵌套新增和 upsert 共用规则。宿主计算函数必须纯粹，不单独执行 SQL。计算失败会中止事务。
- `Config.Queries` 登记具名只读操作。启用刷新后同一字段也能订阅，执行前经过资源授权。宿主必须确保回调只读，使用传入的租户及行范围。查询和变更的自定义操作名不能重复。
- `Config.Actions` 登记带类型、参数和所属资源的业务 mutation。回调接收本次事务和已经计算的 Grant，业务代码负责状态机、行条件及第三方副作用。需要可靠投递的外部操作应使用应用事务 outbox。

| 接口 | 挂载位置 | 适用场景 |
|---|---|---|
| `Loader{Key, Type, Load}` | `Resource.Loaders["label"]`，对象字段 | 商品展示名、根据本页 ID 批量取附加信息 |
| `Action{Resource, Type, Args, Run}` | `Config.Actions["retire"]`，Mutation 根字段 | 下架操作，需要校验状态和业务权限 |

加载器按字符串键回填，多个父对象具有相同键时共享返回值。实现需在一次回调中收集数据，逐键查询会重新引入 N+1。自定义类型使用 `github.com/gql-go/graphql` 的输出类型。只有注册的字段、参数和返回类型会进入 schema。业务动作使用回调收到的 Runner 执行 SQL，在条件里应用 Grant 的租户和行范围，并绑定参数。若状态只能通过业务动作修改，应通过 Writable 或 Operations 同步收紧普通 CRUD。

状态流转登记在 `cms.Collection.Transitions`。CMS 扩展通过条件更新注册以 `id: ID!` 为参数、返回 `Boolean!` 的突变，不能在 `Config.Actions` 重复登记。策略须按动作名授权。仅一行符合主键、原状态和行权限时才执行 `AfterTransition`。回调使用传入的 Runner 写入，失败返回错误。使用 `ExecuteOn` 时事务和回滚由调用方负责。

[加载器代码示例](../engine_test.go) · [业务动作代码示例](../transport_test.go)

[返回模块目录](../README.md)
