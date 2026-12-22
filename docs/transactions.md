# GORM 与事务

需要两端共用自动填充、软删除、乐观锁、审计和缓存失效时，先配置[写入钩子](dbhooks.md)，混写用 `gormhooks.Transaction`。

普通查询和写入用 `Execute`。以下普通外部事务适用于未启用写入钩子的表。需要让 GORM 的更新与 GraphQL 写入一起提交或回滚时，在 GORM 的事务回调中将当前连接传给 `ExecuteOn`。遇到 GraphQL 错误就返回错误，由 GORM 回滚。

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    result := engine.ExecuteOn(ctx, tx.Statement.ConnPool, document, "", variables)
    if len(result.Errors) > 0 {
        return errors.New(result.Errors[0].Message)
    }
    return nil
})
```

## 设置事务上下文

需要给触发器传入可信身份时，可设置 `Config.MutationScope`。引擎先执行 `Authenticate`，再用认证后的 context 和当前事务的 `Runner` 调用一次回调。回调返回可选的清理函数与错误。各根字段共用该事务，仍分别经过策略鉴权。查询、订阅和独立的配置变更不触发回调。

初始化失败时不会执行根字段。初始化成功后，即使根字段执行失败，也会调用清理函数。初始化或清理出错会阻止引擎提交。外部事务的调用者必须在任何错误时回滚。不要在回调内切换数据库连接、提交事务或设置会在回滚后留在连接池中的身份变量。参见[事务测试](../mutation_scope_test.go)与[示例活动记录](cms.md#跨集合活动记录)。

## 提交与回滚

1. 调用方用 GORM 开启事务。回调中的 GORM 写入使用 `tx`，GraphQL 使用 `ExecuteOn` 和同一个 `tx.Statement.ConnPool`。
2. 读取 GraphQL 结果中的 errors。有错误时从回调返回 error，GORM 会回滚之前的写入；成功返回 nil 时由 GORM 提交。
3. 需要多条查询共享快照时，由调用方选择事务隔离级别。事务内查询绕过结果缓存。

独立调用 `Execute` 时，引擎自管事务，同一个 mutation 的多个根字段一起提交或回滚。跨服务 mutation 由各服务分别提交。引擎直接执行 SQL，不会自动调用 GORM 的模型方法。

[完整示例与回滚断言](../gorm_test.go)

## 更新已关联记录

用 `id` 定位一条源记录，`update` 修改源记录，`related` 修改已关联的目标。以下例子使用 `entries.folder_id` 指向 `folders.id` 的两张表。两个操作可分别执行。

```graphql
mutation RenameFolder {
  entries(id: 1, update: { title: "ok" }, related: { folder: { update: { name: "done" } } }) {
    title
    folder { name }
  }
}

mutation RenameEntries {
  folders(
    id: 1
    update: { name: "work" }
    related: { entries: { where: { title: { eq: "old" } }, update: { title: "new" } } }
  ) {
    name
    entries { title }
  }
}
```

直接外键也可以指向同一张表。例如 `nodes.parent_id` 指向 `nodes.id` 时，下面的操作更新当前节点、父节点和名称等于 leaf 的直接子节点。

```graphql
mutation EditTree {
  nodes(
    id: 2
    update: { name: "M" }
    related: {
      parent: { update: { name: "R" } }
      nodes: { where: { name: { eq: "leaf" } }, update: { name: "L" } }
    }
  ) {
    name
    parent { name }
    nodes { name }
  }
}
```

沿已有外键逐层更新，不能通过 `walk` 写入。若同一根操作的源和目标或多个目标重复选中同一行，整次回滚。两端均需允许列表读取和按主键更新。同一操作不能改绑当前连接键。对反向列表应用同一份 `update` 时必须提供非空 `where`，它只限定写入范围，返回字段仍按各自的查询条件读取。每条关系必须命中 1 至 200 条可读且可写的记录，否则整次变更回滚。按 `id` 未找到可操作的源记录时返回空列表。

### 多层关联更新

每层使用目标表自身的 `related` 输入类型，支持最多八条连续的关联边。根记录和单值关系都要提供非空 `update`。反向列表按条件统一修改时使用 `where` 和 `update`，按主键分别修改时使用 [changes](#分别修改已有子项)。表单保存时，根字段用 `where` 核对主键和旧值，同时传 `expectedCount: 1`，匹配数不为一时拒绝整笔修改。下面的例子修改根节点、它的两个子节点和这两个节点下符合条件的孙节点。

```graphql
mutation EditBranches {
  nodes(
    where: { id: { eq: 1 }, name: { eq: "original" } }
    expectedCount: 1
    update: { name: "root" }
    related: {
      nodes: {
        where: { id: { in: [2, 3] } }
        expectedCount: 2
        update: { name: "middle" }
        related: {
          nodes: {
            where: { name: { eq: "old" } }
            update: { name: "leaf" }
          }
        }
      }
    }
  ) { id name nodes { id name nodes { id name } } }
}
```

反向列表可用 `expectedCount` 校验整层命中数，取值 1 至 200。上例中节点 2 和 3 必须都属于节点 1 且允许修改。为防止并发覆盖，可用 `or` 把每个主键和对应字段的旧值放进同一组条件，按去重主键数设定期望值。只核对数量无法保证命中相同记录。指定计数后不能传空值或漏传变量。计数不符时 `errors[].extensions.inputPath` 标出发生冲突的关系，如 `["related","nodes"]`，不返回不可见的主键。

每个关系字段只处理上一层已锁定的记录所关联的目标。比如节点 2 下有两条匹配，节点 3 下没有匹配，这一步仍能成功。两边合计为零或超过 200 条时失败。多个父项指向同一个目标时，同一条路径只更新一次。不同路径再次命中同一行、回到祖先、修改路径上的连接键都会导致回滚。内层不提供移入或移出。

每层分别检查读取、过滤和更新权限。先锁定父项，再按主键顺序锁定匹配的目标，写入顺序由深到浅。上例若设置 `returnRows: false`，三层共三次锁定查询和三次合并更新，省去回读。该次数不包括宿主校验器自行执行的 SQL。

### 分别修改已有子项

下面一次修改节点 1 和两个子节点。输入顺序不必与数据库的主键顺序一致。第二个子项的旧名称不匹配时，三个节点都保持原值。

```graphql
mutation RenameChildren {
  nodes(
    id: 1
    update: { name: "root" }
    related: {
      nodes: {
        changes: [
          { id: 3, patch: { name: "three" }, expected: { name: { eq: "old" } } }
          { id: 2, patch: { name: "two" }, expected: { name: { eq: "old" } } }
        ]
      }
    }
  ) { id name nodes(orderBy: { id: asc }) { id name } }
}
```

- 反向列表的 `changes` 复用目标集合的批量修改输入，接受 1 至 200 个不同主键。根级和末层的 `patch` 必须非空。只有继续通过 `related` 修改后代且提供非空 `expected` 时，中间层才允许显式传 `patch: {}`。引擎仍核对该行权限、归属和旧值，跳过该行的 UPDATE。可用 `expected` 核对旧值。和[根级批改](operations.md#写入)一样，省略或传 null 跳过旧值检查，空对象无效。需要核对数据库中的空值时用 `isNull: true`。
- 本层不能同时指定 `update`、`where` 或 `expectedCount`。可继续传 `related`。各层都在上一层已锁定记录的关联范围内查找。若要保证某个子项仍属于原来的父项，在 `expected` 里包含原外键。
- 重复主键、目标不可用、旧值冲突、试图修改连接键或任意层写入失败都会回滚。上例第二个子项的旧值冲突返回 `["related","nodes","changes",1,"expected"]`，下标从零开始，对应请求中的位置。未授权或不在关联范围内的记录不会返回数据库中的值。

### 复合外键

打开 `Discovery.CompositeReads` 后，如果两表各有独立的单列主键，`related` 可以沿已发现的复合外键更新。假设 `orders(product, sku)` 指向 `variants(product, sku)` 的联合唯一键。以下两次更新分别按订单修改规格、按规格修改符合条件的订单。

```graphql
mutation EditVariant {
  orders(id: 2, update: { note: "first" }, related: { variants: { update: { title: "new" } } }) {
    note
    variants { title }
  }
}
mutation EditOrders {
  variants(
    id: 8
    update: { title: "last" }
    related: { orders: { where: { note: { eq: "old" } }, update: { note: "done" } } }
  ) {
    title
    orders { note }
  }
}
```

两端必须有权读取全部连接列，任一分量不相等或为 null 都不匹配。源和目标补丁都不能修改本次关系的连接列。复合主键表仍只读。

## 批量参数

自定义动作在当前事务中批量写入时，可用 `catalog.BindRows(d, rows, width, offset)` 拼接占位符。参数依次为方言、行数、每行参数个数和此前已绑定的参数个数。值按行传给 `ExecContext`。用单行、多列生成 `IN` 中的括号和参数。行数或宽度为零时返回空串，调用方应先跳过空批次。

例如 PostgreSQL 的 `catalog.BindRows(d, 2, 2, 1)` 生成 `($2,$3),($4,$5)`，SQLite 和 MySQL 生成 `(?,?),(?,?)`。该函数只生成占位符。表名和列名来自受信任的模型，授权和参数数量上限由调用方检查。参见[多对多写入](../membership.go)和[示例宿主](../examples/cms/invitation.go)。

## 事务提交后通知

自定义突变需要唤醒后台任务时，先用动作收到的 `Runner` 把任务和业务修改写入同一事务，再在动作返回前同步登记通知。

```go
if err := gql2sql.AfterCommit(ctx, func() {
    select {
    case wake <- struct{}{}:
    default:
    }
}); err != nil {
    return nil, err
}
return true, nil
```

`wake` 是宿主创建的容量为 1 的通道。通知可合并，消费者应读取所有已提交的待办任务，启动时也要检查积压。进程可能在数据库提交后、通知发出前退出，持久化和重试由宿主负责。

引擎自管的业务突变可以直接登记通知。启用写入适配器后，[gormhooks.Transaction](dbhooks.md#gorm-混合事务) 管理的混写也可以登记通知。查询、普通外部事务以及没有事务上下文的调用会返回错误。禁止在动作返回后或其他协程中登记。

全部根字段与清理成功且数据库提交成功后，通知按登记顺序同步执行。请保持回调简短，不复用已完成的事务。单个回调发生 panic 时，写入已提交，后续通知继续执行。引擎自管事务会通过已配置的 `OnError` 报告固定错误。由 GORM 管理的事务不会调用引擎的 `OnError`，需要记录失败时请在通知内处理。参见[独立三库测试](../mutation_scope_test.go)及 [CMS 示例邮件队列](../examples/cms/recovery.go)。

[返回模块目录](../README.md)

## 自关联防环

在资源的 `Acyclic` 中列出需要防环的物理列名。例如 `units` 的主键是 `code`，上级列是 `trunk_ref`，租户列是 `org`。没有租户列的表可省略 `Tenant`。配置可用于 `Config.Resources` 或自动发现的覆盖项。

```go
cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{{
    Table: "units", Tenant: "org", Acyclic: []string{"trunk_ref"},
}}}
```

普通突变 `mutation { units(id: "a", update: {trunkRef: "c"}) { code trunkRef } }` 即可换上级。传 `null` 解除父子关系。需要核对旧值时使用 `changes.expected`。客户端可以从突变的自省说明中看到受约束的公开字段。

- 只接受指向本表单列主键的可写标量关联，可由数据库外键或 `Resource.Joins` 声明。字段写错、重复、只读或数组关联会在构建时失败。同表多列分别判断，普通自关联默认允许环。
- 新增会检查实际保存的上级，包括数据库默认值。更新只检查被赋值的受约束列。批量、嵌套和 upsert 沿用同一规则。全部根字段成功后，按列合并本次写入的主键，每 200 个键一次递归查询。每条链必须在本租户内到达空上级。没有全表预检，检查深度受数据库递归能力限制，独立于查询 `walk` 的 16 层上限。
- 支持行锁的数据库按主键顺序锁定祖先并复核实际连接。环、断链和跨租户路径返回 `invalid ancestor path`，直接指定不可见目标仍由原关联权限拒绝。引擎持有的事务整体回滚。`ExecuteOn` 使用外部事务时，调用方须在出错后回滚。
- 自定义动作或其他程序直接执行 SQL 由宿主负责约束。需要锁定祖先时，可信动作可调用 `engine.Tree.LockAncestors`。列名只能来自配置。动作须先授权，在同一事务传入当前租户并核对返回的主键和路径。`roots` 指定向上追溯的起点，`extra` 只锁定并读取指定行，省去读取旧路径的开销。

见[三库测试](../acyclic_test.go)和[自关联写入规格](spec/07-recursive.md#acyclic)。

## 批量更换上级

[移动示例](../examples/tree/move.go)为 CMS 的目录和角色提供专用交互。宿主允许指定动作操作当前租户整棵树，带额外 Match 条件或 MatchAny 的授权会拒绝执行。示例禁止普通更新和 upsert 的更新分支直接更换上级，创建时仍可指定上级。普通资源只需上面的 `Acyclic` 配置。

```go
cfg.Actions["moveNodes"] = tree.Move(d, "Nodes", engine.Tree{
    Table: "nodes", Key: "id", Parent: "parent_id", Tenant: "tenant_id",
})
```

```graphql
mutation Move($items: [ParentChange!]!, $parent: ID) {
  moveNodes(items: $items, parent: $parent)
}
```

显式提交 1 至 200 个节点。每项包括主键 `id` 和原上级 `previous`，顶层节点的原上级为 null。新上级由整批共享，省略或为 null 表示移至顶层。一次递归查询读取目标路径和待移动节点，支持行锁的数据库按主键顺序加锁。发现重复、旧位置不符、越界或环路时取消整批。仅对实际变化的节点执行一次 UPDATE。见[独立测试](../hierarchy_test.go)。

也可通过[按条件选择动作目标](extensions.md#按条件选择动作目标)提交同一突变，例如 `moveNodes(where:{parentId:{eq:1}},expectedCount:201,parent:3)`。选择器先锁定匹配行并读取原上级。示例动作每 200 项复核一次目的路径和旧位置，整次操作只提交一次。

## 新增默认值

`WriteHooks.InsertDefaults` 为可选标量和单列关联输入提供按请求计算的默认值。表名和返回映射的键使用数据库物理名。下面的宿主为未填写库存的新商品设置初始库存。

```go
func stockDefaults(s *gql2sql.Schema) error {
    if s.ReadOnly() {
        return nil
    }
    return s.OnWrite("products", "未填写库存时使用账号策略值。", gql2sql.WriteHooks{
        InsertDefaults: func(ctx context.Context) map[string]any {
            return map[string]any{"stock": 12}
        },
    })
}
```

用 `Schema.OnWrite` 登记，同一张表每个阶段只注册一次。回调在每批新增时调用一次，可读取认证阶段加载到上下文中的规则。引擎复制映射后按输入标量解析，不修改宿主返回的值。省略字段才会填入默认值，显式零值、空串和允许的 null 均保留。若策略冲突，可对该列返回 nil，要求调用方显式填写。

- 只允许已公开的可选标量和单列关联新增字段。关联按物理外键返回字符串或整数 ID，例如 `"category_id": int64(2)`。引擎复用 `connect` 批量核对目标可见性。不能返回嵌套操作对象，也不能配置主键、必填字段、数组和 JSON 对象。租户和不可覆盖的预设由 `Grant.Match` 等既有行策略处理。
- 补齐的字段参与新增授权、输入校验和派生列计算。批量新增在补齐后按实际列集合合并相邻行。省略字段不会被补成 null。嵌套新增按各自的表解析。upsert 仍须通过新增授权，命中旧行时只把调用方提供的字段应用到更新补丁。
- 注册说明出现在自省中该表的 `insert` 参数上。动态值随身份变化，不公开在静态 schema 中。[CMS 示例](cms.md#新增默认值)演示策略合并。

## 写入输入校验

在 `Config.Extensions` 中用 `Schema.OnWrite` 登记 `WriteHooks.ValidateInput`。例如，新增记录及提供标题的更新都不允许空白标题。

```go
func validateEntries(s *gql2sql.Schema) error {
    if s.ReadOnly() {
        return nil
    }
    return s.OnWrite("entries", "标题不能为空白。", gql2sql.WriteHooks{
        ValidateInput: func(ctx context.Context, in gql2sql.WriteInput) error {
            value, supplied := in.Value("title")
            title, _ := value.(string)
            if (in.Creating || supplied) && strings.TrimSpace(title) == "" {
                return errors.New("标题不能为空白。")
            }
            return nil
        },
    })
}
```

校验说明追加到自省中的表突变描述。回调返回的错误对客户端可见，请只提供安全的提示。回调须并发安全，不做 I/O，不保留或修改值。表名和列名使用数据库物理名。`Value` 的第二个返回值表示本次是否提供，显式传 null 时返回 `nil, true`。

回调首参是本次请求的 `context.Context`。宿主可以读取认证时已加载的规则，避免逐行查询。对于已注册的 JSON 成员，`in.Value("specs.weight_grams")` 可读取补丁中的成员。显式置空和删除都返回 `nil, true`，省略返回 `nil, false`。

授权和关联绑定完成后，标准新增、更新、批量变化、嵌套写入及 upsert 的实际写入分支共用同一路径。新增看到提供的列、已补齐的新增默认值与已绑定的关联键，更新只看到补丁。通用更新命中多条记录也只校验一次补丁。校验时尚未填入策略预设、派生列或数据库默认值，不会额外读取旧行。需要验证整行最终值的规则用数据库约束。自定义动作中的 SQL 由宿主自行校验。

校验失败会终止写入，使用外部事务时调用方仍须回滚。见[独立测试](../validation_test.go)和[示例宿主](../examples/cms/restrictions.go)。

## 事务内结果校验

跨行约束可用数据库约束直接表达时优先在库内实现。需要核对多个根字段执行后的最终状态时，在 `Config.Extensions` 中用 `s.OnWrite(table, description, gql2sql.WriteHooks{ValidateRows: check})` 为可写表注册一次检查。说明进入表突变的自省。回调签名为 `func(context.Context, gql2sql.Runner, []any) error`。

- 所有根字段成功后，按首次写入顺序为每张命中表调用一次，先于事务清理和提交。可在同一突变里互换两行的值。单个根字段的回读仍反映该步的结果。
- 主键来自标准新增与修改，包括嵌套、批改、upsert 实际写入和关闭回读。多次命中同一键会重复，后续删除的键可能已查不到。单独删除、自定义动作里的 SQL、触发器副作用不会单独登记。不要修改或保留传入切片。
- 回调必须并发安全。用认证后的上下文和当前事务的 Runner 成批查询，显式约束租户和范围。并发事务可能同时修改不同记录，宿主须根据数据库隔离级别和业务约束选择锁定范围。数据库错误不能直接返回，回调错误文本会公开。
- 校验失败丢弃整个结果。引擎自管事务回滚，使用 `ExecuteOn` 时调用方必须回滚。注册检查后即使关闭回读也需收集主键，普通更新可能增加锁定查询，部分数据库生成主键时需要拆分新增语句。

见[多根和嵌套回归](../write_relation_test.go)与[面板布局示例](../examples/cms/panels.go)。

## 新增后的事务内处理

可写实例可以在扩展里用一次 `WriteHooks.AfterInsert` 注册按批处理。说明会出现在表突变的自省里。以下示例把处理逻辑交给宿主的 `recordNewEntries`。

```go
func registerEntries(s *gql2sql.Schema) error {
    if s.ReadOnly() {
        return nil
    }
    return s.OnWrite("entries", "新增后登记条目。", gql2sql.WriteHooks{
        AfterInsert: recordNewEntries,
    })
}
```

- 函数签名为 `func(context.Context, gql2sql.Runner, []any) error`。普通新增、嵌套新增和 upsert 实际插入时，在当前批次的子记录插入完成后触发。不同输入列组合拆出的多条 INSERT 仍作为一批。每个批次独立调用，主键无顺序保证，不要保留或修改切片。
- 更新、冲突回读已有记录和宿主自行执行的 SQL 均不触发。开启 `returnRows:false` 仍然触发。需要收集生成的主键时，无法批量返回主键的数据库可能拆分语句。
- 回调只通过当前事务的 Runner 写库，显式限制租户和行范围。回调返回错误、后续根字段失败或外层冲突退回保存点，已写入的相关数据一起撤销。回调错误通过引擎错误报告处理，对外只返回操作失败。使用 ExecuteOn 时由调用方回滚。
- 这里可能尚未执行后续根字段或结果校验。需要最终状态时使用[事务内结果校验](#事务内结果校验)。需要可靠的外部通知时，在同一事务写入待投递记录，由宿主在提交后投递。

## 批量检查读取范围

`Table.VisibleKeys(ctx, runner, ids, viewers, columns...)` 以调用方提供的可信身份上下文批量检查同一组主键。每个身份得到一组无序主键，结果与 viewers 逐项对应。主键和身份各限 200 个。columns 使用实际依赖的物理列名。方法同时检查列表和可用的主键读取权限，沿用租户、字段和继承的关系范围。所有身份都被拒绝时不执行查询，否则在一条 SQL 中复用相同的范围条件。

该结果仅代表检查时的可见性。写入仍需独立授权。参见[新增批次与回滚测试](../write_relation_test.go)和[评论提及](../examples/cms/notifications.go)。
