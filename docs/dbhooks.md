# 写入钩子

[dbhooks](../extensions/dbhooks/table.go) 是可选扩展。每张表只配置需要的规则，GraphQL 和 GORM 可以共用同一份配置。只用一个框架时，只导入对应的适配器。

## 只填创建时间

假设 `notes` 已经是可写资源，物理表有 `created_at` 时间列。从客户端可写清单 `Writable` 中去掉这列，在创建引擎前登记规则。

```go
import (
    "gitee.com/ichaly/gql2sql/extensions/dbhooks"
    gqlhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gql2sql"
)
```

```go
notes, err := dbhooks.New("notes", dbhooks.AutoFill("created_at", dbhooks.Now))
if err != nil {
    return err
}
cfg.Writes = gqlhooks.New(notes)
```

这样就能在新增时自动填写 UTC 时间。无需提供账号、版本号或软删除列。多张表一起传给 `gqlhooks.New(notes, orders)`。应用无需实现 [write_hooks.go](../write_hooks.go) 里的接口，适配器已经完成对接。

一次新增多条记录时，若只需要自动填充，可设置 `returnRows: false`。相同列的普通新增可以批量写入，无需取回数据库生成的主键。启用审计、快照或子行写入后，引擎仍会按需取得主键，供事务内使用。

## 选择接入点

| 需求 | 登记方式 |
| --- | --- |
| 仅补齐 GraphQL 客户端省略的值，允许显式传值 | [Schema.OnWrite](transactions.md#新增默认值) 的 `InsertDefaults` |
| 仅处理 GraphQL 输入、子行完成、最终行校验 | [Schema.OnWrite](transactions.md#写入输入校验) 的 `ValidateInput`、`AfterInsert`、`ValidateRows` |
| 托管任意物理列，禁止客户端覆盖 | `dbhooks.AutoFill("列名", 取值函数, 适用动作...)` |
| 从可信上下文获取身份，身份缺失时拒绝写入 | `dbhooks.Actor(actor)` |
| 启用版本检查或软删除 | `dbhooks.Version("revision")`、`dbhooks.SoftDelete("removed_at")` |
| 写入前校验、写入后审计 | `dbhooks.Before(check)`、`dbhooks.After(audit)` |
| 按白名单读取实际写入前后的值并比较 | `dbhooks.Snapshots(read)`，配合 `dbhooks.After(audit)` |
| 更新缓存版本 | [单进程或跨进程失效](#缓存失效) |
| 提交成功后唤醒消费者 | [提交后通知](transactions.md#事务提交后通知) |

托管表需要单列主键。新增支持多行，更新支持按主键修改和 `changes` 批量修改，删除按主键执行。条件批改、upsert、手工重排和关联改绑等无法按相同规则检查的入口不会提供给受管目标。只需要普通 GraphQL 生命周期回调时，直接使用 `Schema.OnWrite` 即可保留普通表的写入能力。

## 配置一张表

下面的示例使用物理表 `hook_notes`。表中包含主键 `id`、标题 `title`、非空整数 `revision`、可空删除时间 `removed_at`，以及四个创建和修改字段。先由宿主迁移创建这些列，并将已有行的版本设为正整数。

```go
notes, err := dbhooks.New("hook_notes",
    dbhooks.Actor(actor),
    dbhooks.AutoFill("create_at", dbhooks.Now),
    dbhooks.AutoFill("create_by", dbhooks.User),
    dbhooks.AutoFill("update_at", dbhooks.Now, "create", "update", "delete", "restore"),
    dbhooks.AutoFill("update_by", dbhooks.User, "create", "update", "delete", "restore"),
    dbhooks.SoftDelete("removed_at"),
    dbhooks.Version("revision"),
    dbhooks.After(audit),
    dbhooks.Invalidate(),
)
if err != nil {
    return err
}
hooks := gqlhooks.New(notes)
cfg.Writes = hooks
cfg.Revision = hooks.Revision
cfg.NumericScalars = true
cfg.Resources = append(cfg.Resources, gql2sql.Resource{
    Table: "hook_notes", Name: "Note", PublicName: "notes",
    Fields: []string{"id", "title", "revision", "create_by", "update_by"},
    Writable: []string{"title"},
    Operations: []string{"get", "list", "count", "create", "update", "delete"},
})
```

`actor` 的签名是 `func(context.Context) string`，从认证上下文读取账号。`dbhooks.User` 使用这个身份。审计函数见[自定义钩子](#自定义钩子)。在调用 `gql2sql.New` 前配置 `cfg.Policy`，按业务规则核验权限和租户。自动发现也按物理表名匹配规则，并排除托管列的写入输入。

::: warning 多个实例共用数据
写入规则按实例生效。未启用扩展的实例仍能读到软删除的物理行，也可以绕过版本检查。请为所有对外开放这张表的实例配置相同的规则。
:::

## 用版本更新和删除

按以下顺序分别执行。新增从版本 1 开始。每次修改使用上次读取的版本。若当前实例返回数字字符串，先转为整数再传给 `expectedVersion: Int`。

```graphql
mutation Add {
  notes(insert: { id: 1, title: "草稿" }) { revision createBy }
}
```

```graphql
mutation Edit {
  notes(id: 1, expectedVersion: 1, update: { title: "定稿" }) { revision createBy }
}
```

```graphql
mutation Remove {
  notes(id: 1, expectedVersion: 2, delete: true) { revision createBy }
}
```

修改返回版本 2。删除返回删除前可读的版本 2，物理行版本变为 3。再查 `notes(id: 1)` 得到空列表。版本冲突或目标不可用时，重新读取并确认修改内容。当前版本必须在 1 到 2,147,483,646 之间，为 GraphQL Int 的下一次递增保留空间。没有配置 `Version` 的表不会出现 `expectedVersion` 参数。

### 批量修改

先创建两条记录，再用 `changes` 为每条记录指定版本和修改内容。每批 1 至 200 条。不同记录可以有不同的旧版本。引擎锁定目标时检查一次，写入时再检查一次，每行版本在更新成功后加一。重复主键、不可用记录、版本冲突或审计失败都会让整批回滚。

```graphql
mutation AddPair {
  notes(insert: [{ id: 2, title: "甲" }, { id: 3, title: "乙" }], orderBy: {id: asc}) {
    id revision
  }
}
```

```graphql
mutation EditPair {
  notes(changes: [
    { id: 2, expectedVersion: 1, patch: {title: "甲稿"} }
    { id: 3, expectedVersion: 1, patch: {title: "乙稿"} }
  ], orderBy: {id: asc}) {
    id title revision
  }
}
```

### 恢复和永久清理

只有启用软删除，并在资源的 `Operations` 中显式列出 `restore` 或 `purge`，相应操作才出现在自省里。为两个动作分别设置 `Policy`，并通过受信任的回收站查询或审计记录取得删除后的版本。普通删除权限不会自动开放这两个操作。

接着前面的示例，用单独开放维护操作的实例恢复第一条记录。恢复后的版本为 4，返回结果仍需读取权限。

```graphql
mutation RestoreNote {
  notes(id: 1, expectedVersion: 3, restore: true) { title revision }
}
```

再次软删除。这一步返回删除前的版本 4，物理行版本变为 5。

```graphql
mutation ArchiveAgain {
  notes(id: 1, expectedVersion: 4, delete: true) { revision }
}
```

仅在确定无需保留记录时执行永久清理。成功后返回空列表，物理行已删除。恢复和清理都只匹配已删除的记录。

```graphql
mutation PurgeNote {
  notes(id: 1, expectedVersion: 5, purge: true) { id }
}
```

## 自定义钩子

自动填充默认只在创建时执行，可按动作指定不同的值。每批计算一次，共享同一 UTC 时间。以下规则使用宿主的请求标识。

```go
dbhooks.AutoFill("request_id", func(ctx context.Context, e dbhooks.Event) (any, error) {
    return requestID(ctx), nil
}, "create", "update")
```

`Before` 和 `After` 可重复登记，同一阶段按登记顺序串行执行。它们接收相同的参数，返回错误时事务回滚。新增前没有数据库生成的主键，新增成功后可通过 `e.IDs` 获取整批主键。

下面的审计函数在同一事务里批量记录主键、动作、账号和版本。假设已经创建 `hook_events` 表，`dialect` 为当前引擎使用的方言。

```go
audit := func(ctx context.Context, tx dbhooks.Runner, e dbhooks.Event) error {
    args := make([]any, 0, len(e.IDs)*4)
    for i, id := range e.IDs {
        args = append(args, id, e.Action, e.Actor, e.Version(i))
    }
    query := "INSERT INTO hook_events (note_id, verb, actor, revision) VALUES " +
        catalog.BindRows(dialect, len(e.IDs), 4, 0)
    _, err := tx.ExecContext(ctx, query, args...)
    return err
}
```

`e` 包含物理表、动作、账号、时间和主键。`e.Version(i)` 返回第 i 条记录的事件版本，未启用版本时为 0。完整示例见[三库审计实现](../extensions/dbhooks/integration_test.go)。

### 按需记录字段差异

默认不额外读取整行。需要保存修改前后值时，登记 `dbhooks.Snapshots(read)`。读取函数签名为 `func(context.Context, dbhooks.Runner, []any) ([]map[string]any, error)`。

- 用传入的事务按主键批量查询，只选择允许记录的列。结果与所给主键一一对应，按输入顺序返回。缺行或读取失败应返回错误。
- `After` 中的 `e.Before[i]` 和 `e.After[i]` 是前后快照，`e.Fields(i)` 按名称排序列出变更字段。新增没有前快照，物理删除没有后快照。
- 读取软删除后的记录要能看到删除标记。不要在审计表中复制密码、令牌或无关的个人信息。

参见[自定义填充、快照和失败回滚](../extensions/dbhooks/composition_test.go)。

## GORM 混合事务

只使用 GORM 时，创建共享表规则并在初始化时注册 GORM 插件即可。两个框架混写时传入同一个 `notes` 实例。

```go
// 导入 gormhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gorm"
if err := db.Use(gormhooks.New(notes)); err != nil {
    return err
}
```

GORM 模型需要单主键。启用版本时使用有符号整数，启用软删除时使用 `gorm.DeletedAt`。使用 `Create(&row)`、`Model(&row).Updates(map[string]any{...})` 或 `Delete(&row)`。更新映射按物理列名填写。成功后再次修改前重新读取版本。恢复或清理时由宿主先核验权限、限制租户，再调用 `gormhooks.Restore(scopedDB, &row)` 或 `gormhooks.Purge(scopedDB, &row)`。这两个操作走 GORM 删除回调，扩展事件分别为 `restore` 和 `purge`。有自定义模型删除回调时，请同时检查它在恢复场景下的行为。

单次模型写入使用 GORM 默认事务。跨框架混写时，在最外层调用一次 `gormhooks.Transaction`。以下例子把一行的修改与另一个 GraphQL 操作一起提交。任何一步失败都返回错误。

```go
return gormhooks.Transaction(db.WithContext(ctx), func(tx *gorm.DB) error {
    if err := tx.Model(&row).Update("title", "已复核").Error; err != nil {
        return err
    }
    s := tx.Statement
    result := api.ExecuteOn(s.Context, s.ConnPool, document, "", variables)
    if len(result.Errors) != 0 {
        return errors.New(result.Errors[0].Message)
    }
    return nil
})
```

在 GraphQL 回调中使用 `gql2sql.AfterCommit(ctx, notify)`，在混写事务的 GORM 代码中使用 `dbhooks.AfterCommit(tx.Statement.Context, notify)`。两者进入同一个事务队列，提交成功且缓存失效后按登记顺序执行。

GORM 仍需由宿主执行权限与租户检查。请勿在这个事务中并发写入或另开保存点。原生 SQL、自定义动作直接写库、批量模型写入、Save 和 Unscoped 不属于受管写入契约。

## 缓存失效

| 谁会写表 | 连接方式 |
| --- | --- |
| 单进程，所有写入共用同一份表规则 | `dbhooks.Invalidate()` 与 `cfg.Revision = hooks.Revision` |
| 多个进程，所有写入都经过钩子 | `dbhooks.Invalidate(clock)` 与 `cfg.Revision = clock.Revision`，见[共享版本](change.md#由应用推进版本) |
| 还有直接 SQL 或未接入的应用 | [安装数据库触发器](change.md#安装和使用)，读取 `trigger.Open` 提供的版本 |

同一事务内每张表只推进一次，回滚无效。多表查询缺少任一依赖的版本时直接读库。Redis 只共享缓存内容，无法同步进程内版本。

[设计与验收](spec/dbhooks.md) · [提交后通知](transactions.md#事务提交后通知)
