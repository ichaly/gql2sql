# 通过 GraphQL 发布关系配置

已有管理端可以直接使用 [GraphQL 配置工作区](config-storage.md)。宿主按[控制台接入步骤](console.md#挂载到已有应用)调用 `console.Open` 并设置 `Enabled: true`。使用自己的前端时，可只将返回的处理器挂到 `/graphql`。宿主的 `Identify` 从认证上下文获取有权管理整个模块的操作人，业务 `Policy` 独立授权。

## 配置一个没有物理外键的关联

假设 shop 模块中 items.label_id 指向 labels.id。先读取编辑版本、运行版本和物理目录。管理目录可能包含业务 API 不公开的表和字段。

```graphql
query {
  engineConfig(module: "shop") { revision document loadedRevision }
  engineCatalog(module: "shop", search: "items") {
    name columns { name } foreignKeys { column table target }
  }
}
```

以下示例从空配置开始。在来源表的 `resources[].joins` 声明关联。[多对多关系](many.md)使用文档顶层的 `many`。保存的是完整文档，请保留其他配置。

```json
{
  "resources": [{
    "table": "items",
    "joins": [{"name": "label", "column": "label_id", "table": "labels"}]
  }]
}
```

把下列操作作为独立请求依次提交。第一个请求的 input 传入 module、expectedRevision 和 document，初始版本为字符串 "0"。第二个请求传入相同的 module 和 document。

```graphql
mutation Save($input: EngineAdminDraftInput!) {
  saveEngineConfigDraft(input: $input) { revision kind actor }
}

query Preview($input: EngineAdminPreviewInput!) {
  previewEngineConfig(input: $input) { previewId added removed }
}

mutation Publish($input: EngineAdminPublishInput!) {
  publishEngineConfig(input: $input) { revision sourceRevision kind actor }
}
```

核对 added 中的 Items.label 和其他受影响字段。发布 input 的 expectedRevision 与 sourceRevision 均为刚保存的草稿版本，previewId 使用当前操作人的预览结果。出现 CONFIG_CONFLICT 时，失败字段为 null，按错误扩展里的 latestRevision 重新读取并合并文档。持久化失败时仍可使用原运行版本。

发布成功后重新自省并校验业务查询。示例数据中 items.id 为 1 的记录对应 labels.id 为 5，结果是单元素列表。

```graphql
query { items(id: 1) { label { id } } }
```

[标准客户端用例](../tests/client/management.mjs)覆盖目录、授权、版本冲突、发布、移除、恢复和订阅。[文件存储测试](../extensions/console/file_test.go)检查重启及持久化失败后的运行版本。
