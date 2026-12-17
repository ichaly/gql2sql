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
- `cms.fields.searchKind` 是可空枚举，按字段类型和当前调用者的读取、筛选权限生成。扩展从 `FieldInfo.StorageType` 读取目录类型，区分同为 ID 或 String 的不同存储类型。文件内容、缩略图、文件版本、密码控件、外部存储和数组不参与快速搜索。`cms.Label{NoSearch: true}` 仅关闭快速搜索提示，显式筛选仍由引擎授权。见[独立测试](../cms_test.go)。
- `cms.Collection{Singleton: true}` 用于租户单例。表需要独立可读主键，配置租户列并为租户列单独建立唯一约束。资源需要 `list`，按需开放 `get`、`create` 和 `update`。允许首次保存时，主键须能自动生成。构建时 `Schema.RequireTenantKeys` 批量核对唯一键，普通复合唯一键不足以保证单例。禁止标准删除和自定义删除动作。无法读取主键的身份看不到单例入口。空列表且有新增权限时才打开空白表单。单例提示随 `cms { name singleton }` 提供，读写仍执行当前身份策略。见[单例验证](spec/21-cms.md#租户单例)。
- `cms.Collection.Actions` 显式列出该集合的业务突变。选取 `cms.actions` 时使用各动作声明的参数名检查当前身份，只返回允许的名称。执行时会按实际输入再次授权。
- 未开放标准删除的集合可以用 `cms.Collection.DeleteAction` 指定宿主批量动作。构建时 `Schema.ActionSignature` 核对资源归属和签名 `(ids: [ID!]!): Boolean!`。只有允许读取且通过动作授权时，`cms` 才返回动作名和 `canDelete: true`。只读实例忽略该配置。执行时仍要授权并在宿主事务内验证每个主键。见[独立测试](../cms_test.go)与[示例](../examples/cms/policies.go)。
- `extensions/files` 处理[按版本读取](operations.md#按版本分段读取文件)的分段协议与编码。对象存储由宿主接入，可单独使用这个扩展。
- 自定义扩展通过 `Schema.Table` 取得已编译表。静态字段信息不能证明当前用户有权读取。通过 `Readable` 检查依赖，通过 `Allowed` 检查具体操作。注册 `Schema.Query` 的宿主负责各数据源授权，使用回调传入的 Runner。调用 `Table.Lookup` 时投影必须是宿主提供的可信 SQL，声明所有读取列，用户值一律绑定参数。引擎检查字段、分区和行范围。
- `Schema.CompareAndSwap` 在一次更新中匹配主键、旧值、主键与状态列的读取范围和动作授权条件。目标文本列不得开放通用写入。成功更新一行才运行事务回调。见[独立任务领取用例](../extension_test.go)。

## 有限任务与事件回放

[extensions/runs](../extensions/runs/store.go) 用数据库唯一约束保证同一账号、同一任务组只保留一个活跃任务。适用于需要顺序回放的有限任务。普通追加表仍用表订阅。宿主负责账号与租户校验，任务表和事件表不向业务用户开放 CRUD。表定义见[示例](../examples/cms/ai.go)。账号和任务组使用规范化的稳定标识，不能用客户端提交的账号替代当前身份。

1. 构建时调用 `store := runs.New(db, dialect, runsTable, eventsTable)`，追加 `store.Events("taskEvents", owner)` 到 Config.Extensions。owner 在每轮读取时重新鉴权。跨实例续读需配置相同的专用 CursorKey。
2. 在已授权的独立操作中调用 `store.Start(ctx, ownerID, group, publicLabel, ttl)`。任务编号由服务器生成，首个 run 事件只保存公开标签。宿主在租约到期前调用 `store.Work(ctx, id, ttl, work)`，执行上下文应有截止时间。工作函数响应取消，用 emit 依次提交 action 事件，结束前停止发送。
3. `store.Cancel(ctx, ownerID, id)` 直接取消排队任务，执行中的任务进入停止中。工作实例每隔租期的三分之一续约，间隔最长一秒。工作函数退出后提交终态并释放任务组。回收器定期调用 `store.Sweep(ctx)`，每次最多处理 200 个到期任务。普通失联任务记为失败，已请求停止的记为取消。仅[审批后的无副作用生成](#批准后的对话)允许一次失联恢复。外部系统自己的写入仍需独立保证幂等。
4. 查询和订阅的事件行均不可空，默认示例的返回类型为 `[TaskEventsItem!]`。根字段可空，便于单独报告读取错误。事件按修订号递增。result 携带最终结果，failed 和 cancelled 不保存错误正文。action 可含部分输出，宿主需决定哪些内容允许保留。单页一次查询同时获得任务状态与事件。已结束的末页交付后自动关闭，末尾重连先返回空列表再关闭。

[Store.Threads](../extensions/runs/threads.go) 给任务增加按所有者隔离的有序轮次。注册服务时构建一次并复用，避免每次生成都重建查询。宿主指定表和每人上限。对话表在 (owner_ref, slot) 上建立名为 `<表名>_slot` 的唯一约束。任务表为 (thread_id, turn_no) 建立唯一约束，删除从对话级联到任务和事件。Start 在同一事务占位或递增轮次、预约任务、写首条事件。Delete 先锁定同一行，忙碌时回滚。Messages 先取最近的若干轮，再按任务和版本读取首尾事件。limit 为 1 至 200，before 为 0 时从最新开始，正数为排他上界。completed 为真时只取成功问答。

[extensions/ai](../extensions/ai/object.go) 是可选的独立 Go 模块。设置 OutputSchema 时，`Request.Prepare(nil)` 在预约任务之前编译 Draft 7 对象结构，禁止从文件或网络加载外部引用。根对象与 properties、items、组合分支和定义中的对象统一设置 `additionalProperties: false`，覆盖显式 true。模型请求和最终校验使用相同结构。Run 通过 OpenAI 兼容的 Chat Completions 读取 SSE，用 go-sse 解析，首个非空增量立即提交，后续按 1 KiB 或收到新片段时已过 100 ms 合并。单个提示、结构和输出各限 60 KiB，响应流最多读取 8 MiB。结构化输出仅在正常结束且通过 jsonschema 校验后才成为 result。普通对话不设 OutputSchema，调用 `Request.Prepare(history)` 传入服务端已完成的问答对，两种任务共用流解析与终态检查。配置和调用见[工作台生成示例](cms.md#ai-填写)。

### 单轮上下文

[ai.Request.Context](../extensions/ai/object.go) 在每次调用提供商之前执行，包括工具返回后的续问。返回值和 prompt 一起编码为当前用户消息，合计最多 60 KiB。回调失败则停止生成。宿主负责重验权限并决定历史中保留哪些内容。

[叠加记录引用](../extensions/cms/references.go)时，用 `cms.Sources{"products": {"name", "stock"}}` 指定可共享的集合与标量字段。集合需有名为 id 的 ID 主键，保留 prompt 作为提示附件名。用同一份 sources 的 `Input("Ai")` 生成参数类型，`Bind(api, runner, input)` 将已校验参数编译为读取回调。把当前授权上下文传给回调，复用 ExecuteOn 的行和字段策略。按集合与字段组合批量查询，重复引用保留原顺序。任一记录不可读则整体失败。详见[示例](cms.md#附上上下文)。

### 批量核对主键和版本

[Table.Lookup](../extension.go) 在扩展注册时绑定表、需要授权的列、匹配列和可信 SQL 投影。投影中的参数排在最前。运行时传入当前上下文、Runner 和 1 至 200 个非空 `LookupKey{ID, Value}`。每个主键只匹配自己对应的值。与普通筛选器共用组合键谓词，同一版本合并为一次等值过滤和主键集合。单个键沿用两个等值条件。

每次调用重新核对 get、分区、字段、租户及行条件，只返回当前可见行。结果不保证顺序，重复键不会产生重复行。要求全部可见的宿主应先拒绝重复键，再按主键核对版本和结果数量，最后使用原顺序。示例见[文件版本复核](../examples/cms/ai_file.go)和[分段读取](../extensions/files/chunks.go)。

### 有序任务审批

[Store.Ask](../extensions/runs/approval.go) 在 Work 回调中使用工作上下文。它提交一条 asking 事件并等待决定。期间继续续租，等待时不持有数据库连接。首次等待 100 ms，之后逐次翻倍，最长间隔 1 秒。宿主通过 `store.Review("reviewAiTool", "aiPendingTools", "aiEvents", owner)` 将决定绑定到同一事件源和授权函数。第二个参数注册待办查询。按 runId 升序列出本人尚未过期的当前问题，用上一页最后一个 runId 作为 after。每页重新读取，空页为 []。提交决定只接受该账号和任务当前待审事件的游标。批准或拒绝各提交一条 approved 或 denied 事件，订阅继续至 result、failed 或 cancelled。

工作实例确认租约有效且决定没有被取消后恢复运行。授权和外部操作的幂等性仍由宿主保证。失联后不会重试已批准的外部动作。决定和参数会进入事件表，请先限定允许持久化的内容。

在共享 Store 前可设置 `OnReview(ctx, tx, runID)`。在线 Ask 和固定 Propose 每次写入 asking 事件后，在提交前调用一次。处理器可以通过 tx 查询新问题或写入业务记录，返回错误会撤销本次问题和处理器写入。不要在回调内提交、等待决定或请求外部服务。一个任务可以先后提问多次，业务去重应包含事件修订号。[独立事务测试](../runs_test.go)验证两条路径的回滚。

### 委派工作流的写入审批

宿主将 `engine.WithWritesHeld(ctx)` 传给需要审批的工具或工作流。子任务必须沿用该上下文。Execute、ExecuteOn 及[组合网关](gateway.md#跨服务突变)只检查本次选中的操作，因此同一文档中的查询仍按原权限执行。选择突变时返回 `mutation requires approval`，不进入事务或解析器。该标记不修改自省和文档缓存，也不创建待审任务。

需要送审时由宿主记录固定操作。在批准后的独立请求中核对操作者、目标与参数，沿用授权策略，在决定事务内执行。此限制覆盖引擎和网关上的 GraphQL 突变，包括触发外部调用的突变。直接 SQL、查询解析器里的副作用和宿主自行发起的外部调用仍由宿主管理。

### 可恢复的事务审批

一次批准只执行一个预先指定的本库事务时，使用 [Store.Propose](../extensions/runs/approval.go)。任务与两条事件同时提交，等待期间不占用连接，无需存活的工作进程。普通模型对话中途的 Ask 仍由当前工作进程继续处理。

1. 宿主调用 `store.Propose(ctx, owner, slot, label, preview, ttl, bind)`。label 和 preview 对任务所有者可见，不能包含凭证。使用稳定的操作版本和参数，明确校验批准后要执行的内容。ttl 从提交申请时开始，需覆盖等待和执行。
2. 继续通过同一个 Review 注册的查询、决定突变和 Events 查看结果。拒绝后仍需由后台收尾，事件为 denied 和空正文的 result，不会调用业务回调。
3. 受信工作进程调用 `store.Ready(ctx, after, limit)` 获取所有租户已决定且未过期的任务编号。limit 为 1 到 200。按编号升序扫描，下一页从上一页末项之后开始。每轮扫描重新从空字符串开始，避免遗漏稍后决定的较小编号。高频轮询时按实际数据分布评估任务表 (state, id) 索引。
4. 对每项调用 `store.Apply(ctx, id, check, apply)`。回调接收 context、事务和 Proposal。宿主用可信身份重新授权，检查 Owner、Label 和 Preview，然后用 ExecuteOn 在传入事务内执行固定操作，核对返回值和预期影响行数。禁止自行提交事务、调用不可回滚的外部服务或把审批正文当作可执行文档。
5. 业务变更与终态事件一起提交。竞争失败、取消或超期返回 ErrInactive。回调或事务失败会回滚，宿主可在原截止时间内退避重试。长期无法完成的任务由 Cancel 或 Sweep 结束。重试可能多次进入回调，原子性只覆盖同一数据库事务。

表结构沿用现有定义。自行限制 state 的宿主需要允许 held、ready 和 refused。参见[独立用例](../run_mutation_test.go)与[文章送审验证](../examples/cms/approval_test.go)。

### 按变更行数送审

[Store.Submit](../extensions/runs/rule.go) 供宿主绑定单个可回滚的固定操作。Rule 由服务端指定资源、操作、行数上限、Write 和可选 Notify。禁止把模型或客户端传来的文档、行数或表名直接交给规则。Write 通过 ExecuteOn 在给定事务重新授权，返回每个受影响目标的一条公开记录，应包含主键和校验变更所需的值。只适用于能完整返回全部目标的单表操作。隐藏行、嵌套写入、外部副作用和截断结果不能用返回列表长度计量。

- 正上限内提交写入、任务和两条审计事件。Notify 只在此路径调用，使用同一事务写站内通知或发件箱。Change 包含 Action、Resource、Rows 和 DecidedBy，展示层据此生成文案。通知失败时全部回滚。
- 超限或上限为零时回滚试写，以同一份预览调用 Propose。零行、负上限和执行错误都不送审。后续批准时由宿主核对所有者、操作版本和完整预览，结果漂移必须返回错误并回滚。参考[三库测试](../rule_test.go)与[库存示例](../examples/cms/stock_rule_test.go)。

### 批准后的对话

需要回到原对话的操作用 [threads.Propose(ctx, owner, threadID, label, preview, ttl, bind)](../extensions/runs/follow.go) 送审。送审时检查所有者并占用空闲对话。待审列表可选取 `threadId`，独立任务该字段为空。审批期间不能删除或开始另一轮对话。审批本身不计入聊天轮次。

执行时调用 `threads.Continue(ctx, runID, ttl, check, apply)`，只传决定的任务编号，无需另存对话映射。来源检查和业务回调与 Apply 相同。批准后在同一事务提交业务写入、释放审批占用，并把非空摘要作为原对话下一轮的首条消息。任一步失败都可回滚。处理拒绝、取消或回收到期申请时释放占用，不生成新回合。独立审批仍由 Store.Apply 处理。两类任务混用执行入口会在业务回调前失败。

1. 后台用 Followups 按任务编号分页领取前的候选项，页长 1 到 200。每轮扫描结束后从空边界重查。恢复时从数据库读取，不依赖上个进程内存。任务编号是原编号加 `follow-` 前缀，表字段须至少容纳 33 个字符。
2. 用 Follow 竞争领取。生成回调收到原申请、所有者、对话编号、已执行摘要和可选观察来源。每次调用重新授权。生成期间不持有事务，不提供直接写工具。模型请求失败沿用任务失败和过期清理语义。
3. 回答与站内通知在同一事务提交。取消不会投递。提交失败时仍在租约内且处于运行状态的任务可重新排队，生成回调可能重复执行。业务写入不会重做。外部邮件应由事务发件箱处理。模型请求可能重复，生成回调不能执行写入、发邮件或调用有副作用的工具。
4. 首次领取后进程失联，Sweep 在租约到期后把同一回合重新排队，追加正文为空的 `retry` 事件。宿主在一分钟内通过 Followups 扫描并用 Follow 领取，领取后按传入的 ttl 续租。工作实例每次都要重新授权。旧实例不能再续租、发布结果或重置新实例的任务。无人接手或再次失联时回收为 failed。已请求停止的任务只会取消。普通模型错误沿用原来的失败处理。

### 审批来源

普通申请的 bind 和 check 均传 nil。由订阅事件发起时，使用下列两步。两个扩展必须使用同一数据库及相同的所有者标识。示例中的 item 来自 Inbox.Take，resolve 由宿主重新计算已审核动作摘要。

```go
id, err := store.Propose(ctx, item.Owner, slot, label, preview, ttl, item.BindOrigin)
// 经 Review 决定后，由受信进程从 Ready 取回 id。
err = store.Apply(ctx, id, box.CheckOrigin(resolve), apply)
```

[BindOrigin](../extensions/watch/origin.go) 使用传入事务，一起记录申请、来源和事件投递回执。delivered 表示事件已移交给审批队列。业务是否写入由任务终态表示。回执只保存任务编号和观察版本摘要。待办可选取 `origin { kind id eventId revision }`。普通申请此字段为空，观察任务的 kind 为 watch，id 是规则编号，revision 是事件修订号。

批准后必须在同一事务中复核来源。CheckOrigin 锁定规则及事件，核对任务编号、所有者、动作和流程批准、版本、有效期及最新动作摘要。来源丢失、已暂停或版本变化时阻止写入。清理历史前请考虑审批期限。永久失效的申请可由宿主取消。业务回调还要检查当前写权限和预计影响范围。

### 模型附件

[ai.Files](../extensions/ai/files.go) 对已获准传出的字节执行上传。宿主在调用前核实类型、文件读取权限和外发范围。提供商为 openai、anthropic 或 google，密钥由服务端配置。原件限 50 MiB，上传含初始化共用两分钟期限，取消随调用上下文传播。前两者使用 multipart，Google 使用同源分步上传。禁止重定向。返回的 FileRef 只在提供商账号内有效，宿主应隔离账号、资源与模型，避免直接接纳客户端提供的远端 ID。

```go
files := ai.Files{Provider: "openai", Key: key}
ref, err := files.Upload(ctx, "attachment.pdf", "application/pdf", pdf)
```

原生 OpenAI Chat Completions 对话可设置 Request.FileIDs。每次模型请求前调用，包括工具返回后。回调核对整组当前权限和版本，按用户选择顺序返回 1 至 10 个互不重复的 ref.ID。任一无效都会阻止这次请求。正文与文件引用只附在本轮用户消息，历史沿用纯文本。结构化生成和其他地址不接受这个参数。完整的授权与自省示例见[媒体库 PDF](cms.md#媒体库-pdf)。

### 模型工具

[ai.Tool](../extensions/ai/tools.go) 由宿主提供名称、说明、Draft 7 输入对象和 Execute 回调。把允许使用的工具传给 Request.Tools。Approval 省略或为 ask 时必须提供 Request.Approve，always 跳过确认，disabled 不下发声明。审批和执行收到同一份不可变的 Call，包含 ID、Name 和原始 Arguments。按需将审批交给 Store.Ask。用户拒绝时返回固定拒绝消息，回调报错或上下文取消则停止本次生成。

仅普通对话接受工具。每次请求最多声明 128 个，每个步骤最多接收 32 个调用。流正常结束后，先检查整批编号、名称和参数，再按声明的调用序号逐一处理。单个参数或返回文本最多 60 KiB。已执行的操作不会因为后续调用失败而回滚。每轮最多 10 次模型请求，最后一步必须给出最终文本。示例见[库存查询审批](cms.md#库存查询审批)。

## 事件订阅依赖

宿主在启用订阅或载入持久化配置前，可通过 [watch.Validate](../extensions/watch/watch.go) 检查同一作用域内完整的启用列表。下例约定 `watchEvents.watchId` 表示事件的来源，来源编号按字符串精确比较。

```go
const doc = `subscription Listen($source: String!) {
  watchEvents(where: {watchId: {eq: $source}}) { id }
}`
active := map[string]watch.Definition{
    "summary": {Document: doc, Variables: map[string]any{"source": "orders"}},
}
sources, err := watch.Validate(ctx, api, "watchEvents", "watchId", active)
```

成功时 `sources["summary"]` 为 `["orders"]`。每个订阅都必须以配置的集合为根，用非空 `eq` 或 `in` 限定来源，允许嵌套 `and`。其他字段仍可组合 `or`、`not`，来源条件不能放在这两种分支内。同一来源去重后排序。禁止自引用和间接环。未启用或外部产生的来源可作为末端节点。

`Engine.PrepareSubscription` 复用订阅的文档白名单、变量捕获、默认值和 GraphQL 输入转换，返回真实根字段名和参数。它只检查文档，不读业务数据，也不代替执行时授权。命名文档可以只填写 `Operation`。保存成功时，应将返回的有序来源列表与对应定义一同持久化。恢复时调用 `Definition.Resume`。它用同一份输入快照核对当前文档的来源并启动订阅。原始参数只捕获一次。缺少已批准来源或来源发生变化，返回 `watch.ErrChanged`。定义不符合规则时返回具体的校验错误。宿主应停止交付并记录状态，重新检查后再启用。

```go
stream, err := active["summary"].Resume(ctx, api, "summary", "watchEvents", "watchId", savedSources)
```

普通订阅直接调用 `Engine.Subscribe`。需要额外核对根参数的宿主使用 `PrepareSubscription` 返回的只读 `Field` 和 `Args`，检查后调用同一对象的 `Start(ctx)`。准备与启动之间如实例已停用，启动会失败。

[事务示例](../watch_test.go)通过 `Schema.ValidateRows` 一次读取当前租户的全部启用配置，校验最终状态，失败时整个突变回滚。并发写入时宿主还需对同一作用域串行化变更。宿主应确保来源编号和数据库比较规则一致，不能用区分大小写的编号图检查忽略大小写的匹配。

## 持久化订阅事件

先限定要跟踪的事件来源，避免订阅所有事件。下面使用[检查点测试](../cursor_test.go)中的事件表和字符串时间列。首次传入 watch 为 target、pos 为空值。每次持久化成功后，用最后一行的 cursor 更新 pos，保留 watch 和排序条件。

```graphql
subscription Watch($watch: String!, $pos: ID) {
  watchEvents(follow: true, limit: 1, after: $pos, where: {watchId: {eq: $watch}}, orderBy: {createdAt: asc}) {
    id watchId createdAt cursor
  }
}
```

可选包 `extensions/watch` 的 `NewInbox(db, dialect, rules, events, limit)` 使用宿主管理的两张物理表。按[三库建表样例](../watch_inbox_test.go)迁移。标识符按字节精确比较，MySQL 使用区分大小写的二进制排序规则。投递排期 retry_at 使用 Unix 秒，其余时间使用 Unix 毫秒。规则 ID 不复用，变更定义、重新启用或转移执行权时必须换用全新的 `fence`，更新 `updated_at`。事件内容不可变，投递状态和已读状态另行更新。建议为规则建立 `(owner_ref,state,id)` 和事件建立 `(owner_ref,id)` 索引，保留事件的 `(owner_ref,watch_id,revision,is_digest)` 唯一约束。

宿主先校验身份和当前租约。用 `box.Load(ctx, owner, id, fence)` 取得位置，把 `pos.Cursor()` 用于恢复。收到成功帧后调用 `next, inserted, err := pos.Record(ctx, frame, watch.Frame{Cursor: cursor})`。追加订阅传末行游标，普通快照传空字符串。只在成功后替换位置。连续相同的摘要和游标不访问数据库，也不证明租约仍然有效。新帧用一次条件更新和一次插入提交，遇到 `ErrStale` 停止旧任务。存储上限为 64 至 65535 字节，超出后保存带有 `truncated` 和 UTF-8 文本 `prefix` 的 JSON，摘要始终覆盖完整数据。

### 事件保留与清理

宿主调用 `box.Preview(ctx, owner, policy)` 取得清理预览，保存五分钟以内。只向当前身份提供 `preview.Candidates()` 中的编号，确认后以同一身份调用 `preview.Apply(ctx, owner, selection)`。每组至多 200 条。处理完一批后重新预览，不能按原偏移量翻页。各组同一事务提交，任何选中行消失、版本不符或条件不再成立都会整批回滚。

| watch.CleanupPolicy | 候选及保留规则 |
| --- | --- |
| 始终检查 | Expire 标记已到期的活动规则 |
| InactiveBefore | DeleteEvents 删除早于该时间的孤立事件，DeletePaused 只允许显式选中的长期暂停规则 |
| HistoryBefore | TrimHistory 裁剪早于该时间且仍有关联规则的终态事件，恰好等于界限的保留 |
| MaxEventsPerWatch | TrimHistory 按规则保留最新 N 条终态事件，按创建时间、修订号和摘要标记降序排列 |

时间和数量零值分别关闭对应条件，负数和未来时间会被拒绝。同时开启两项历史条件时，过期或超出数量的事件均可选。待投递、等待批准、摘要排队或仍有排期的事件不进入 TrimHistory，也不占历史额度。宿主必须独立授权清理操作，禁止直接把客户端传入的策略用于删除。

只查看每条规则最新一条时无需清理。为 watchEvents 登记可分组列 watch_id，复用 distinct，按下列条件筛选已投递或已忽略的事件。示例时间戳类型是十进制毫秒字符串。

```graphql
query LatestWatchEvents($since: String!) {
  watchEvents(
    where: {createdAt: {gte: $since}, deliveryStatus: {in: ["delivered", "suppressed"]}}
    distinct: [watchId]
    orderBy: [{createdAt: desc}, {revision: desc}]
  ) { id watchId }
}
```

### 窗口摘要

宿主处理成功帧时设置 `watch.Frame{Window: time.Minute, Severity: "warn", Summary: "有新订单"}`，追加订阅同时填写 Cursor。窗口以整毫秒指定，范围为一分钟到七天。默认零值直接投递。将窗口与生成摘要的流程一起纳入动作审核。未批准的动作直接进入待审核状态。入组事件已读，无投递排期，窗口从最早成员开始。

可信任务循环调用 `id, err := box.FlushDigest(ctx)`，每次处理一个到期组。遇到 `sql.ErrNoRows` 等待下次调度，遇到 `watch.ErrStale` 重新选组。按归属、规则、动作摘要和窗口隔离，包含选取成员时已经入组的全部事件。按创建时间和修订排序，正文含前 50 项、全组计数、最高严重级别和按字典序排列的全部编号。超出存储限制沿用快照截断规则。成员回执中的 digestEventId 指向同一个未读摘要，宿主可按归属和回执追溯成员。摘要使用成员最大修订号，不推进订阅游标。发出前再次核对动作和批准状态，使用现有 Take 和 Complete 处理重试与回执。

迁移事件表时增加可空的 digest_at、window_ms（BIGINT）、severity（VARCHAR(8)）、summary（TEXT）和非空默认假的 is_digest（BOOLEAN），替换原有三列唯一约束。按[建表样例](../watch_inbox_test.go)建立 digest_due 和 digest_members 索引。正常合并一次选组、一次读取成员、事务内一次更新和一次插入。工作进程按组持有编号，内存随组大小增长。宿主应按流量设置窗口和调度频率。

### 工作流批准与变更

规则表增加 `action_hash VARCHAR(64) NOT NULL DEFAULT ''` 和 `approved_hash VARCHAR(64)`，事件表增加相同的 action_hash。普通收件箱使用空摘要。外部动作按以下顺序执行。

1. 宿主先解析登记的查询正文，将固定的变量、操作名与原文保存在 `watch.Definition` 中。调用 `def.ActionHash(script, settings)` 计算摘要，settings 包括目标和影响执行的所有选项。游标检查点与凭据不写入配置。保存配置时采用新 fence。
2. 审核动作由下方 GraphQL 突变处理。只有审核通过时才将对应摘要写入 approved_hash。未获批准的事件仍写入收件箱，状态为 approval_required，排期为空。批准新配置不会自动投递旧事件。
3. 领取时由 `resolve(ctx, runner, owner, watchID)` 读取实时配置，返回本次实际将执行的工作流摘要。必须执行同一份已核对的脚本快照。收件箱没有动作时传 nil。事件、当前配置、已批准摘要或实际脚本不一致时只记录 approval_required，不返回载荷。读取配置的临时错误保留重试机会。
4. 成功回执再次复核规则表。用户在执行期间撤回批准时，本地动作必须把 Complete 的错误原样交给引擎回滚。已发出的外部请求无法通过本地事务撤销。

宿主负责审核权限和配置版本管理。摘要仅用于比较配置，不能代替执行者身份或权限。完整示例见[工作流测试](../internal/graphjintest/workflow_test.go)。

### 订阅动作审核

规则表增加可空的 rejected_hash VARCHAR(64)。在同一个收件箱的规则资源上登记 `cfg.Actions["reviewWatchAction"] = box.ReviewAction("WatchRule", resolve)`。规则资源使用 owner_ref 作为归属列，主键为 id。允许读取 action_hash、approved_hash、rejected_hash，禁止直接写入这三列。请为自定义动作单独授权。resolve 使用传入的 runner 读取配置，审核时与规则锁定共用事务，领取时使用队列数据库。重新计算的值必须与当前定义和客户端预期同时一致。

```graphql
mutation Review($id: ID!, $hash: String!, $decision: WatchActionDecision!) {
  reviewWatchAction(keys: [$id], expectedActionHash: $hash, decision: $decision) {
    id actionHash approvedHash rejectedHash
  }
}
```

keys 只能有一个本人可见的规则编号。批准用 approve，拒绝用 reject。两种操作都会清空相反决定，并按标准资源列表返回最新状态。只有 approvedHash 或 rejectedHash 与 actionHash 一致时相应决定有效。定义变更时宿主应更换 fence 并清除历史决定。动作审核不处理流程预览或流程批准。

### 订阅流程预览与审核

所有 Inbox 规则表都需要 `flow_hash VARCHAR(64) NOT NULL DEFAULT ''` 和可空的 `approved_flow_hash VARCHAR(64)`。启用审核时另加可空的 `rejected_flow_hash VARCHAR(64)` 和 `flow_preview TEXT`，四列均只读。对历史采样建立索引 `(owner_ref,watch_id,is_digest,is_absence,data_truncated,created_at,revision)`。

用 `box.ReviewFlow("WatchRule", flow)` 注册 reviewFlow。[完整示例](../watch_flow_review_test.go)中的 FlowPreview 由宿主提供。Sample 定义可自省的样本输入，Resolve 在审核事务内检查归属和历史读取权限并重算流程摘要，Run 在同一事务期间只评估指定版本，不发消息。历史样本是原始结果对象，数字为 json.Number。宿主负责校验和归一化两种来源，限制运行时间。仅允许 notify、digest、discard 三种结果。

```graphql
mutation ReviewFlow($id: ID!, $decision: WatchFlowDecision!, $hash: String!, $samples: [TemperatureSample!], $limit: Int) {
  reviewFlow(keys: [$id], decision: $decision, expectedFlowHash: $hash, samples: $samples, eventLimit: $limit) {
    id approvedFlowHash rejectedFlowHash approvedHash flowPreview
  }
}
```

preview 只更新预览。approve 未指定样本或数量时优先复用同版本的成功预览，否则重新评估。可显式传入 1 至 20 条样本，或通过 eventLimit 选取最近 1 至 20 条完整原始事件，默认 20 条。无样本时报错。预览只保存版本、时间、状态与各类数量，运行失败时本次批准无效。reject 不能带样本或数量。撤回批准时会轮换 fence，调度端须重新领取。

空 flow_hash 沿用普通收件箱语义。有流程时，仅当流程和所有必要动作都获批才允许加载与推进。手动暂停和过期条件始终独立。宿主更新流程时须将新流程摘要纳入 ActionHash 的 settings，同事务更新两个摘要、清除相关审核记录并轮换 fence。只改投递配置时保留流程批准。

在已授权并锁定规则的事务中，从旧行取得 watch.ReviewVersion，调用 `box.Revise(ctx, tx, owner, id, old, actionHash, flowHash)`。一次条件更新核对归属、旧 fence 与两个旧摘要并返回新 fence。流程变化却沿用原非空动作摘要时拒绝更新。只在事务提交后向工作进程发布新 fence。

### 结构化流程判定

[可选判定器](../extensions/watch/triage.go)使用兼容聊天补全的 HTTPS 接口。提供商地址、指令、模型和服务等级只能来自可信配置。认证交给宿主传输层，同一提供商的预览和实际执行复用同一个限流器。默认 CMS 补货规则不调用模型。

```go
// providerLimit 是宿主共享的 *rate.Limiter。transport 为已配置的 http.RoundTripper。
flow, err := watch.NewTriage(watch.TriageConfig{
    Endpoint: endpoint, Model: model, Instruction: instruction, Window: time.Hour,
}, transport, providerLimit.Wait)
if err != nil {
    return err
}
```

保存 flow.Hash() 并将它纳入动作审核摘要。流程重建后重新核对版本。预览与观察都用已审核配置对应的摘要执行，不能在执行前用新摘要替换旧值。预览时由 Resolve 验证当前版本和数据权限。下面的 sample 只能包含允许交给该提供商的字段。

```go
call, cancel := context.WithTimeout(ctx, 5*time.Second)
defer cancel()
frame, err := flow.Run(call, expectedHash, sample)
```

预览回调返回 frame.Verdict() 和 err。实际订阅成功判定后把 frame 交给 Position.Record，追加订阅要先填入 Cursor。失败返回 FlowFailed，不产生可投递帧。取消或版本失效时停止旧任务。限流等待与请求共用截止时间，审核期间避免长时间占用事务。

每次判定最多发起一次请求，禁止跟随重定向。响应上限 64 KiB，只接受单一完整结果，正文是恰好包含 verdict、severity 和 summary 的 JSON 对象。级别与摘要按[投递约定](#投递租约与回执)校验。notify 即时通知，digest 使用审核过的窗口，discard 不投递。见[三库宿主测试](../examples/cms/stock_triage_test.go)。

### 暂缓未读提醒

[可运行示例](../watch_snooze_test.go)只使用标准表字段、输入校验和行条件。事件表增加可空的 snoozed_until BIGINT，允许收件人在本人范围内修改。普通 BIGINT 以 GraphQL String 传递十进制 Unix 毫秒，清除时显式传 null。写入时通过 ValidateInput 拒绝过去的时间。未读徽标的 count 操作通过 Grant.MatchAny 允许时间为空或不晚于当前时间的两组记录。每次订阅刷新重新计算截止时间，因此到期不依赖清理任务或额外写入。只把这个条件用于未读计数，列表仍能找到暂缓记录。

```graphql
mutation Snooze($id: ID!, $until: String) {
  watchEvents(id: $id, update: {snoozedUntil: $until}) {
    id seen snoozedUntil
  }
}
subscription Badge {
  watchEvents(where: {seen: {eq: false}}) { countRows }
}
```

示例只开放未读徽标所需的计数策略。宿主应保留租户与行条件，另有其他统计口径时不要给全部聚合套用相同条件。示例按订阅刷新周期访问数据库，未启用依赖外部版本通知的跳过策略。

### 订阅任务恢复与流程结果

`Inbox.Active(ctx, actionHash, flowHash)` 按宿主已解析的两个摘要按主键升序列出有效、未过期且批准齐全的 Assignment，不受公开列表页长限制。每个任务含归属、编号和当前 fence，仅供调度使用。`watch.Supervise` 轮询宿主提供的任务列表，去重后启动观察函数。相同任务沿用原订阅，列表读取失败时保留当前订阅，观察函数退出后在下轮重试。任务移除或 fence 变化会取消旧观察，父上下文取消时等待观察函数退出。观察函数须响应取消，错误回调可被多个任务并发调用。

[补货提醒](../examples/cms/stock_watch.go)复用一份 PrepareSubscription 计划，每条规则使用归属账号独立启动。观察函数在成功帧到达后调用 Position.Record。按以下方式选择 Frame 的 Outcome，不要把订阅查询错误传作成功帧。

| 流程结果 | 存储和投递 |
|---|---|
| 默认 Deliver | 直接排期或使用 Window 进入摘要队列 |
| Suppressed | 推进检查点并写入已读的 suppressed 事件，不排期 |
| FlowFailed | 推进检查点并写入未读的 flow_failed 事件，无投递回执及排期 |

后两种结果禁止设置摘要窗口。预览和执行使用同一决策函数。入队前检查批准，实际发送前仍需用当前账号权限检查数据。

### 订阅失败与重启

规则表增加 `failure_count INT4 NOT NULL DEFAULT 0`、`retry_at BIGINT`。规则的 retry_at 表示 Unix 毫秒，事件队列的同名列仍按 Unix 秒处理。两个时间分别控制订阅重试和投递租约。

在未取消且位置有效的订阅失败时调用 `terminal, err := pos.Fail(ctx, 0)`。每次失败用一次条件更新换发 fence，按 1、2、4、8 秒依次延长等待时间，默认第五次连续失败停止，状态为 error。第二个参数可指定正整数上限，最长等待五分钟。只持久化固定错误标识，原始错误交由宿主处理。等待期间 Active 和 Load 均拒绝启动，实际启动时间还取决于调度周期。成功帧会清除失败状态，数据与游标相同时不增加事件。已取消、被替换或被撤销的观察任务不能写入新的失败状态。

用 `cfg.Actions["restartWatch"] = box.Restart("WatchRule")` 注册重启动作。规则必须以 owner_ref 作为归属键，允许读取 state、failure_count、retry_at，禁止直接修改这些字段。只允许单个本人可见、未过期且处于 error 的规则，重置失败次数和排期。保留审批、事件与检查点，审批不齐时不会启动观察。

用 `box.Pause("WatchRule")` 和 `box.Resume("WatchRule")` 分别注册暂停与恢复动作。两者只接受单个本人可见的有效规则，变更时轮换观察版本，保留审批、游标、失败次数及重试时间。暂停期间领取的事件记为 suppressed，正在投递的事件不能在暂停状态下提交成功回执。外部已发出的消息无法撤回。

### 无事件提醒

在规则表增加 last_data_at、absence_at、absence_count 三列，均为 BIGINT NOT NULL DEFAULT 0。事件表增加 is_absence BOOLEAN NOT NULL DEFAULT FALSE。即使关闭提醒也要迁移。历史预览排除提醒和摘要。

在 Definition.Absence 设置 `watch.Absence{Window: 24*time.Hour}`，并用相同设置计算 ActionHash 和调度。零值关闭，负值报错，正值限制到一分钟至三十天，按毫秒保存。改变窗口或 Repeat 后用 Revise 更新定义，重新批准动作。

每次成功启动观察记下 start。用 `pos.NextAbsence(start, cfg)` 安排定时器，零时间表示无需调度。到期后调用 `next, sent, err := pos.CheckAbsence(ctx, start, time.Now(), cfg)`，成功后替换位置并重新计算时间。最近一次数据变更和本次启动取较晚时间，停机期间不累计。默认只提醒一次，数据或游标改变后重新计时。Repeat 开启时从上一次提醒再等完整窗口。重复快照不会重置计时，提醒不会改变数据摘要和游标。

### 后台投递调度

宿主在服务启动时调用 `box.Run(ctx, worker)`，在退出时取消 ctx 并等待返回。该方法阻塞到取消，不自动启动全局任务。示例参数如下。

```go
worker := watch.Worker{
    Sweep: 30 * time.Second,
    Lease: time.Minute,
    Wake: committed,
    Resolve: resolveAction,
    Handle: deliver,
    Report: reportError,
}
err := box.Run(ctx, worker)
```

Wake 是可选的提交后信号通道。使用容量为一的通道可以合并重复提示。进程启动立即扫描。空闲时等到队列下次重试、收到提示或周期扫描，三者以先到为准。错过通知或通道关闭后仍按 Sweep 恢复。周期扫描同时处理到期摘要。每轮最多合并 32 组摘要并处理 32 条投递，满批后立即继续。任务按租约截止时间限定 Resolve 和 Handle 的上下文，宿主应响应取消。不得从未受信的事件内容决定执行身份。

Handle 必须按所有者身份重新授权。成功或永久失败时调用 Complete，临时错误直接返回，租约到期后再次投递。Report 同步收到处理错误，应快速返回。单条动作解析失败保留该条租约，继续处理其余事件。数据库不可用时等下一次扫描或唤醒。到期规则清理沿用独立的预览和确认流程，调度器不会删除记录。

### 事务内按接收人去重

[后台示例](../examples/cms/notifications.go)先在当前事务核对所有接收人，再调用 [outbox.Claim](../extensions/outbox/receipts.go)。传入可信表名、包含权限范围的事件标识、内容摘要和 1 到 200 个不重复的规范接收人编号。表需有非空文本列 event_id、target_id、payload_hash、batch_id，最后一列至少 26 个字符。只设一个联合主键 (event_id, target_id)。列的长度和比较规则必须匹配调用方的标识。

调用方只给返回的接收人写入业务记录或发件箱，使用同一事务并在出错时整体回滚。相同事件和接收人的摘要冲突会报错。保留回执期间重复调用返回空列表，不保证外部服务只执行一次。PostgreSQL 和 SQLite 全部新增时只写一批回执。存在冲突或使用 MySQL 时再批量读取一次，通过批次标识区分本次写入与历史记录。MySQL 的受影响行数可能包含未变化的记录。

### 投递租约与回执

即时通知可携带流程结果，例如 `watch.Frame{Severity: "critical", Summary: "库存已用尽"}`。不附流程结果时两项均留空。附带结果时必须同时提供级别和有效的 UTF-8 摘要，最多 280 个 Unicode 码点，不接受全空白。级别为 info、warn 或 critical。摘要窗口内沿用既有级别归一化。忽略和流程失败不附带通知内容。

领取后的 Delivery.Verdict 为 notify 或 digest。即时通知的 Severity、Summary 独立于可能截断的 Data，租约到期后再次领取保留原值。合并摘要的 Severity 为组内最高级别，成员摘要在 Data 中。

[投递队列](../extensions/outbox/outbox.go)供可信后台任务领取工作。数据库使用不复用的单列主键和 `(retry_at, 主键)` 索引。未到期和空队列只读一次。到期后按主键和原时间条件更新，竞争失败重新读取。主键与领取时返回的截止秒组成此次凭据。不要将已发放的截止时间改回早期值或重复使用旧主键。

`item, retry, err := box.Take(ctx, 30*time.Second, resolve)` 在所有归属范围中领取一条。遇到 `sql.ErrNoRows` 等待新事件，retry 非零时等到该秒或由新事件唤醒。成功领取后用 `item.Owner` 复核当前权限，用 `item.ID` 标识同一事件，外部操作应在 `item.Deadline()` 前结束。快照被截断时不能把它当作完整请求重放。

`item.Complete(ctx, runner, true, 1, receipt)` 保存成功状态、所报尝试次数、回执和完成时间，清空排期。本地流程在 GraphQL 动作中传入同库的动作执行器，保证业务写入和回执一起提交。独立外部投递完成时传入队列所在数据库。永久失败传 false。可重试的错误不调用 Complete，到期后自动可取。回执只写允许保留的元数据。旧租约被替换或事件已经完成时返回 `ErrStale`。发送成功与写回回执之间发生中断仍可能重投，接收端应按事件编号去重。投递完成不改变收件人的已读状态。

事件表需含 `retry_at BIGINT DEFAULT 0`、`delivery_status VARCHAR(20) NOT NULL DEFAULT 'pending'`、`delivery_attempts INT4 NOT NULL DEFAULT 0`、`receipt_json TEXT` 和 `completed_at BIGINT`。已有终态记录迁移时把 retry_at 置空，避免重新投递。规则删除时需要同步删除事件的宿主应为事件表登记同归属的级联外键，并在启用结果缓存时登记[规则表依赖](change.md#依赖其他表的修订)。已存在的孤立记录应先清理。

## 服务状态

在宿主中导入 `gitee.com/ichaly/gql2sql/extensions/health`，将检查注册到查询根。未提供 Details 时只公开总体状态。每个检查接收请求执行器，须响应上下文取消，不返回底层错误文本给客户端。

```go
source := health.Source{
    Timeout: 3 * time.Second,
    Checks: []health.Check{
        {Name: "database", Component: "datastore", WarnAfter: time.Second, Run: health.Database},
    },
}
cfg.Extensions = append(cfg.Extensions, source.Register)
```

```graphql
query {
  ping
  serverInfo { version readOnly queryLimit { default max } }
  serverHealth { status checks { name status responseTimeMs thresholdMs } }
}
```

ping 和 serverInfo 都不触发依赖检查。Info 按请求控制实例信息，默认返回 null。Schema.PageLimits() 提供实际默认值和上限。分析模式下省略 limit 不限条数，GraphQL 的 default 返回 null。显式 limit 接受 0 到 200，按实例 max 截断。Details 单独控制依赖诊断。未授权时 checks、serviceId、releaseId 均为 null。授权示例见 [CMS 宿主](../examples/cms/health.go)。

## 字段与动作

例如，给 Product 注册以 name 为键的 label 加载器后，客户端可以选取计算字段：

```graphql
{ products(limit: 10) { name label } }
```

- `Resource.Computed` 在数据查询内投影受控标量，支持带参数的计算和单值关联列。见[只读计算字段](operations.md#只读计算字段)。
- `Resource.Loaders` 将计算字段关联到父记录的键。一次调用接收当前 Runner 和一批去重后的键；返回值按键分配，缺项为 null。默认输出 String，可声明 GraphQL 对象类型。加载器应在数据库查询或外部请求中执行相同的身份约束。键可指向未公开的物理列，禁止使用租户列。引擎只在选择加载字段时读取键，策略的 `Access.Reads` 同时包含加载字段和键。私有键不会成为可直接选择、过滤或写入的 GraphQL 字段。宿主回调能读取原值，必须按当前身份筛选返回内容。见[独立测试](../loader_test.go)和[活动详情](cms.md#跨集合活动记录)。
- `cms.Register` 的第二个参数 `cms.Defaults` 接收有权浏览的集合公开名，批量返回当前身份的默认视图配置。仅在选取 `cms.defaultView` 时调用，使用同一 Runner。宿主负责检查租户和角色，客户端仍需校验保存的字段及操作符。
- `Config.Authenticate` 在每次操作和每轮订阅前调用一次。使用传入的 Runner 查询身份，写入时复用当前事务。返回派生的 context。返回空 context 且无错误表示会话失效，返回错误表示身份服务失败。授权仍由 Policy 逐操作执行。
- `Resource.Presets` 声明创建时必须由 `Grant.Match` 提供的列。预设列不能被客户端赋值。宿主必须同时约束更新和删除时的行范围。
- `Resource.TextInputs` 为可写的非关联字符串列声明输入说明和解析函数。说明出现在新增和更新的输入自省中。先检查操作授权，再使用当前事务的 Runner 解析非空输入，随后计算派生列。解析函数只接收调用上下文、事务和该列的值，必须校验引用归属。解析失败中止事务，错误详情不回传。例如[分片上传](cms.md#用-graphql-续传)将当前账号的摘要解析为原图。
- 有限选项可将 `TextInput.Type` 设成 `*gql.Enum`，每个枚举值必须映射到字符串。客户端使用自省公布的枚举名，数据库保存对应的字符串。普通枚举不需要 `Resolve`，配置外部存储时仍需提供。参见[注册角色](cms.md#自助注册)和[独立三库测试](../text_input_test.go)。
- 对需要结构校验的文本列，设置 `TextInput.Type` 指定可自省的 GraphQL 输入对象。新增、更新及批量写入共用该类型。通过类型校验和授权后，`Resolve` 接收对象序列化的 JSON 文本并执行语义校验。读取和等值条件仍使用字符串，可直接用上次读出的值进行并发检查。
- 外部文本存储需在 `TextInput` 同时配置 `Key` 和 `Load`。`Resolve` 完成外部写入并返回逻辑值。派生列计算后，纯函数 `Key` 把逻辑值转换为数据库引用。等值条件使用同一函数。查询或突变返回该字段时，`Load` 接收通过授权的去重引用和当前 Runner，缺少引用即失败。外部列排除全文检索、数组、排序和分组，比较输入只公开 `eq`、`neq` 和 `isNull`。宿主负责存储隔离及失败清理。参见 [S3 原件存储](cms.md#s3-原件存储)。
- `Resource.Derived` 按物理源列名登记一组只读输出。通过 `Columns` 列出所有输出的物理列名，`Compute` 一次返回这些列的值，缺项、额外列或覆盖策略固定值会被拒绝。无默认值的非空输出会使源字段在新增时成为必填项。媒体示例将一次图片处理得到的缩略图、类型、大小和宽高与原图一起保存。写入源列时同步计算，普通更新、批量异值更新、嵌套新增和 upsert 共用规则。宿主计算函数必须纯粹，不单独执行 SQL。计算失败会中止事务。
- 自定义操作的动态结构可使用 `gql2sql.JSONScalar()`，与数据列共享同一个 JSON 类型。客户端传原生 JSON，回调收到并返回编码后的 JSON 字符串。具体字段由宿主校验，见[独立用例](../json_scalar_test.go)。
- `Config.Queries` 登记具名只读操作。启用刷新后同一字段也能订阅，执行前经过资源授权。宿主必须确保回调只读，使用传入的租户及行范围。查询和变更的自定义操作名不能重复。
- `Config.Actions` 登记带类型、参数和所属资源的业务 mutation。回调接收本次事务和已经计算的 Grant，业务代码负责状态机、行条件及第三方副作用。需要可靠投递的外部操作应使用应用事务 outbox。

| 接口 | 挂载位置 | 适用场景 |
|---|---|---|
| `Loader{Key, Type, Load}` | `Resource.Loaders["label"]`，对象字段 | 商品展示名、根据本页 ID 批量取附加信息 |
| `Action{Resource, Args, Rows}` | `Config.Actions["revise"]`，Mutation 根字段 | 业务操作后由引擎回读记录及关联 |
| `Action{Resource, Type, Args, Run}` | `Config.Actions["retire"]`，Mutation 根字段 | 下架操作，需要校验状态和业务权限 |

加载器按字符串键回填，多个父对象具有相同键时共享返回值。实现需在一次回调中收集数据，逐键查询会重新引入 N+1。自定义类型使用 `github.com/gql-go/graphql` 的输出类型。只有注册的字段、参数和返回类型会进入 schema。业务动作使用回调收到的 Runner 执行 SQL，在条件里应用 Grant 的租户和行范围，并绑定参数。若状态只能通过业务动作修改，应通过 Writable 或 Operations 同步收紧普通 CRUD。

### 绑定批量更新值

[目录包](../catalog/catalog.go)提供 `catalog.BindAssignment(d, key, column, n, &args, pair)`。用于宿主已确定完整目标集合的批量更新。传入受信任的物理主键和列名，`pair(i)` 返回第 i 行的键和值。回调应可重复调用。该列所有值相同时只绑定一次，不同值按键生成 CASE。占位符从已有参数之后开始，返回的赋值表达式用于 SET。

调用方必须把 WHERE 严格限制到这 n 个不同的键，并核对租户、授权范围、版本和影响行数。若只给部分行赋值，使用 `catalog.CaseAssignment` 保留未命中行的原值。参见[视图](../examples/cms/bookmarks.go)和[访问规则](../examples/cms/access_rules.go)两个独立调用方。

### 独立执行业务动作

审批等动作可以设置 `Action.Exclusive: true`。同一个 mutation 只能调用该字段，允许多个别名按原有顺序在同一事务执行。任何一个失败，整笔回滚。其他字段即使放在片段或带有 `@skip` 也会被拒绝。查询动作不能设置此选项。

引擎在开启事务前检查，网关在拆分请求前检查。网关从标准自省的字段说明读取 `ExclusivePrefix`，组合服务需要完整保留该前缀并在变更后重建网关。该选项只约束单次操作。使用 `ExecuteOn` 时宿主仍控制外层事务。需要等待用户再次确认时，宿主给委派上下文设置 `WithWritesHeld`，从新的已授权请求发起确认，同时核对当前版本和所有者。对外发送请求仍使用 `Schema.ExternalMutation`，这种操作只允许一个根选集，不能参与 SQL 事务。

### 按主键检查动作目标

业务突变需要核对所有目标的读取权限时，声明 `Action.ReadKeys`。例如 `ReadKeys: []string{"body", "date"}` 表示动作读取正文和日期。只检查主键时用空切片。引擎在自省和动作元数据中生成必填参数 `keys: [ID!]!`，宿主无需重复注册。仅适用于允许列表读取的单主键物理表，不能与 `ByQuery` 混用。

调用时先检查动作、列表和单条读取的权限、分区与行范围，用一条查询按主键顺序锁定所选记录（后端支持行锁时）。默认 1 至 200 个主键须互异且全部匹配，回调仍按调用方输入顺序取得主键。不要靠数据库隐式类型转换传入带前导零的数字键。行不可见和主键不存在均拒绝整批。仅配置了 `ReadKeys` 的动作可显式设置 `AllowEmptyKeys`。此时 `keys: []` 仍需通过动作、读取、字段和分区检查，跳过目标行查询，表示没有选中任何记录。回调需按业务规则决定是否允许空选择，不得扩大为全部记录。写入授权、状态检查和业务副作用仍由动作负责。示例见[手动执行流程](cms.md#手动执行流程)。

### 按条件选择动作目标

批量突变注册时设置 `Action.ByQuery: true`。资源须允许列表读取并公开单列主键。引擎从列表生成选择参数，支持 `where`、排序、分页和可选的 `expectedCount: Int`。已开启[跨字段搜索](operations.md#跨字段搜索)或全文索引检索的资源还可使用 `search`，可单独传入或与 `where` 取交集。按主键与按条件互斥。宿主只需要处理一种输入，动作权限和 `Schema.ActionSignature` 使用原回调参数。

| 宿主注册的批次参数 | 查询选择时的参数 | 回调收到的数据 |
|---|---|---|
| `ids: [ID!]!`，Run 返回 `Boolean!` | `where` 或 `search` | 按选择顺序排列的字符串 ID |
| `changes: [Change!]!`，使用 Rows | 选择条件和 `patch` | 按选择顺序排列的 `{id, patch}` 列表 |
| `items: [Item!]!`，Run 返回 `Boolean!`，设置 TargetFields | 选择条件和宿主声明的其他参数 | 一次交付完整的主键与原值列表，保留额外参数 |

第三种适合不能拆开处理的目标，例如同时删除父子节点。登记 `Action.TargetFields: map[string]string{"previous": "parent_id"}`，键是输入字段，值是公开列的物理名。输入必须有 `id: ID!`，其余字段须与映射一一对应，支持 ID 和 String 及其非空形式。只能映射实体表的直接列。额外动作参数如 `parent` 由宿主声明，不得与选择参数重名。引擎在构建时检查映射，执行时把原值列加入列表读取授权，在同一条选键 SQL 中读取并锁定。没有匹配项时不调用处理器。

对第三种动作，宿主可设置 `Action.UpdateTargets = true`。引擎复用资源的更新输入类型，在该动作的自省中增加可选 `patch`。使用它时必须提供查询条件和正数 `expectedCount`，不能使用显式 `items`。先选定目标并保存原值，再按主键每 200 行核对普通更新权限和行数并写入。即使修改了筛选列，也只更新最初选定的目标。最后调用一次动作，仍传入原值。任何一批不可写或动作拒绝都会让引擎托管的事务回滚。示例见[目录移动](cms.md#按条件管理文件夹)。

第二种输入对象须包含 `id: ID!` 和非空的修改对象 `patch`。其余字段只能是可选项。引擎从输入对象取得 patch 类型，宿主无需重复登记。客户端以实际自省为准，示例见[访问规则](cms.md#访问策略)。

未指定排序时按主键升序。可用 `orderBy` 指定本表列或单值关联列。隐藏关联按空值排序，父记录保留。仅全文索引模式传入非空 `search` 才能用 `orderBy: {searchRank: desc}` 按相关度排序。分组指标不参与选键。未指定主键时自动追加主键作为同值时的次序。排序列和筛选列一起授权。指定 `limit` 后只处理这一页，页长为正整数，`offset` 必须非负且同时指定页长。预期数量针对选出的这一页。普通列表的默认页长不会截断写入目标。

每次按条件调用先检查动作权限，再检查列表读取、筛选字段、关系和分区。引擎取列表与动作行范围的交集，在当前事务内执行一次主键查询。指定 `expectedCount` 时必须为正整数。预期数量不符或选集内视图键重复时，不调用回调。没有 `limit` 和 `expectedCount` 时最多匹配 200 行，超过时整批拒绝。未要求数量且匹配为空时，Rows 返回空列表，布尔动作返回 true。显式主键或逐条更改仍限 1 至 200 项。

前两种按批执行。例如 `expectedCount: 401` 且未指定页长时，选键至多取 402 行。恰好匹配 401 行才按原顺序调用三次回调，分别传入 200、200、1 项。引擎不会在修改后重新套用原筛选条件。布尔回调每批必须返回 true。Rows 回调全部成功后才分批回读，全局按回调交回的主键顺序排列。跨批重复键、回调失败或回读失败都会让引擎托管的整个事务回滚。

引擎在内存中保存全部目标键。前两种每次只构造当前批的修改参数，第三种还会保存所有目标的原值。处理器应按数据库绑定参数限制分批写入。待返回的键和数据也会占用内存。不需要数据时用 `returnRows: false`。只处理部分结果时指定 `limit` 和稳定排序。

普通表在方言支持时锁定目标行。联合视图按选择时的匹配结果确定主键，宿主必须锁定并校验物理记录，继续应用租户和动作范围。数量相同的成员替换无法通过数量检查发现。依赖精确成员及原值的操作应提交逐行 `changes` 和 `expected`。见[通用测试](../action_rows_test.go)和[跨表宿主](../examples/cms/access_rules.go)。

### 业务动作返回资源记录

动作应返回所属资源的记录时，使用 `Action.Rows`。回调签名为 `func(context.Context, Runner, Grant, map[string]any) ([]any, error)`。回调在当前事务执行写入，检查租户和动作的行条件，每次按结果顺序交回最多 200 个互不重复的主键。整数键使用整数或规范十进制文本，文本键使用数据库中的原值。空切片返回空列表。

资源必须公开单列主键和列表读取。视图还须登记唯一键。构建时引擎生成与资源相同的非空列表类型和 `returnRows: Boolean = true`，不能再配置 `Type`、`Run` 或同名参数。只读查询不能注册 Rows。扩展的 `ActionSignature` 返回业务参数及编译后的输出类型。引擎控制的 `returnRows` 不进入业务回调或动作权限的输入字段。

回读在同一事务内按选集执行，叠加动作行范围和正常读取权限。字段、关系或键过滤被拒绝，或结果与主键不能一一对应时，引擎托管的事务回滚。`ExecuteOn` 的外部事务由调用者处理错误和回滚。只需写入时指定 `returnRows: false`，仍需合法选集，成功返回空列表。参见[独立测试](../action_rows_test.go)与[访问规则示例](cms.md#访问策略)。

扩展解析器用 `projects := gql2sql.Projection(p.Info)` 一次展开片段和指令，再按 `projects("transitions")` 等字段名决定是否计算对应权限。

状态流转登记在 `cms.Collection.Transitions`。CMS 扩展通过条件更新注册以 `id: ID!` 为参数、返回 `Boolean!` 的突变，不能在 `Config.Actions` 重复登记。策略须按动作名授权。仅一行符合主键、原状态和行权限时才执行 `AfterTransition`。回调使用传入的 Runner 写入，失败返回错误。使用 `ExecuteOn` 时事务和回滚由调用方负责。

[加载器代码示例](../engine_test.go) · [业务动作代码示例](../transport_test.go)

[返回模块目录](../README.md)

## 文本组合条件

`extensions/textfilter` 适合校验尚未入库的字符串。每个 schema 创建一次 `textfilter.Input()` 作为 `TextInput.Type`。保存时用 `textfilter.Compile(raw)` 检查全部分支。匹配函数可并发复用，宿主可按规则原文缓存。参见[注册设置](cms.md#自助注册)。

```go
match, err := textfilter.Compile(`{"and":[{"startsWith":"article/"},{"not":{"contains":"draft"}}]}`)
if err != nil {
    return err
}
published := match("article/42")
```

根对象 `{}` 表示不限。每个非空节点只选一个操作。叶节点支持 `eq`、`contains`、`startsWith`、`endsWith` 和 `regex`，参数必须为非空字符串。默认区分大小写，正则按 Go 语法匹配完整字符串。`iContains`、`iStartsWith`、`iEndsWith` 将两端转为小写后比较。`in` 接受非空字符串列表，按原文精确匹配任一值。列表在编译时生成哈希表，排除列表用 `{"not":{"in":["draft","hidden"]}}`。分组用非空数组 `and` 或 `or`，取反用 `not`。最多 8 层、64 个节点、4096 字节 JSON，每条正则最多 512 字节。空组、重复 JSON 键和任何非法分支都会被拒绝。

## 按唯一键批量读取

宿主扩展在构建时调用 `Schema.KeyReaders`，按物理表名配置匹配列，空串选择单列主键。显式指定的其他列必须是公开的字符串或 ID 列，并由目录证实有独立唯一约束。全部候选表共用一次唯一键发现。使用 `KeyField()` 和 `Object()` 获取公开匹配字段与输出类型。

执行时调用 `ReadKeys(p, runner, ids)`，按当前 GraphQL 选集编译，同一表的一批键只查一次。列表权限和已启用的详情权限同时生效。缺失或被过滤的行保留空位，重复键保留重复位置，标签和额外参数不会替代数据库内容。适合[子图实体](gateway.md#apollo-子图)等需要按引用位置合并的协议。普通表查询仍使用列表返回。

## OpenAPI 查询

可选模块 `gitee.com/ichaly/gql2sql/extensions/openapi` 将宿主选定的 GET 操作注册为可自省的 GraphQL 根字段。构建时读取并校验本地 OpenAPI 文档。下面假设 `document` 是文档字节，`authorize` 是宿主提供的授权函数。

```go
source := openapi.Source{
    Document: document,
    BaseURL: "https://audit.example.com/v1",
    Queries: map[string]openapi.Query{
        "listAuditLogs": {Name: "auditLogs", Envelope: "data"},
    },
    Authorize: authorize,
}
cfg.Extensions = append(cfg.Extensions, source.Register)
```

`listAuditLogs` 是文档中的 operationId，`data` 指定要取出的 JSON 属性。若响应直接返回列表，省略 Envelope。客户端可用别名多次选择同一字段。

```graphql
query {
  auditLogs(actorId: "u-7") { entry: id id what: action }
}
```

返回数组时，自省还会列出 where、orderBy、offset 和 limit。例如下列查询选出严重告警，按警告次数倒序，跳过第一条后取一条。

```graphql
query FilterAlerts($severity: String!, $minimum: Int!) {
  alerts(
    where: {severity: {eq: $severity}, warningCount: {gt: $minimum}}
    orderBy: {warningCount: desc}
    offset: 1
    limit: 1
  ) { id severity warningCount }
}
```

- 本地参数只处理本次收到的数组，不自动翻页。若 OpenAPI 已声明同名参数，该参数只传给下游。授权函数收到全部参数，宿主应在下游访问前检查权限。
- 对完整返回的对象数组，宿主可在根查询配置 `CursorKey: "id"`，使用公开的非空唯一 String 或 Int 字段，并由 `Source.Revision` 返回可信、非空的可见范围。此时自省公开 `cursor` 和 `after`、`before`。排序未含该键时追加升序唯一键。两个方向互斥，不能与 offset 混用。缺键、重复键会拒绝整次响应。参数或字段冲突会使构建失败。
- 游标只定位本次 GET 结果中的位置。数据版本更新会刷新缓存，同一可见范围仍能从原边界继续。切换操作、调用者范围、请求头、远端参数、筛选或排序后须重新开始。
- 条件同时生效。支持 eq、neq、isNull，字符串和数值还支持 gt、gte、lt、lte。缺失字段按空值处理。
- orderBy 每项指定一个字段和 asc 或 desc，多项按列表顺序生效。空值排最后，未配置游标时同值保留下游顺序。offset 和 limit 必须非负，省略 limit 时保留剩余全部记录。

宿主必须实现 `func(context.Context, string, map[string]any) (http.Header, error)`，按调用者、operationId 和参数授权并返回下游请求头。请求使用固定 HTTPS 地址，忽略文档中的服务器地址，禁止重定向。默认超时 10 秒，响应上限 4 MiB。若下游先超时，失败根字段返回 null，错误携带字段路径与 `operation timed out`，其他成功字段仍可读取。

宿主可用 `Query.Fixed` 固定根查询的标量 query 参数。例如 `Fixed: map[string]any{"sandbox": true}`。键使用转换后的参数名。构建时按 OpenAPI 定义校验并复制配置，未知参数、空值、错误类型、路径参数或 Join 均拒绝。固定参数从自省中移除，授权函数收到合并后的值，宿主查询也不能覆盖。

宿主动作需要复用同一 GET 时，可通过 `Query.Bind` 在注册成功后接收 `openapi.Lookup`。仅限未配置 Revision 的根查询，不支持 Join。调用时传入当前请求上下文和公开参数名。查询复用参数校验、Authorize 和响应校验，返回解包后的原始数据，保留上游键名。此结果没有经过 GraphQL 字段投影，只供可信宿主内部使用，不能直接暴露给客户端。

HTTP 200 的 JSON 响应支持标量、对象及对应数组。嵌套对象和列表按声明的层级选择，字段逐层转为小驼峰，跳过 writeOnly。响应仍按完整 OpenAPI 文档校验。自省将 required 中未声明 nullable 的属性标为非空。数组元素单独按 items 的 nullable 判断。例如可选字符串数组默认是 `[String!]`。标量包装字段 value 和有响应体的突变字段 data 使用各自响应类型的可空性。查询根和关联本身保留可空，允许远端失败或对象未通过筛选。嵌套投影不增加 HTTP 请求。只把直接标量列用于本地筛选、排序和游标，纯嵌套的列表不发布空的 where 与 orderBy。示例见[扩展市场](cms.md#扩展管理)。

路径和查询参数限标量。GET 不支持请求体、递归对象、多维数组和 int64 整数。可在 extensions/openapi 目录运行 `go test -race ./...` 验证。

同一 HTTP 200 声明有多种响应时，依次优先选择 application/json、text/plain、text/html 中带 schema 的一种。重复声明同一规范化媒体类型会导致构建失败。请求的 Accept 和响应的 Content-Type 必须对应。文本只接受非 binary 的 string 声明，不设置 Envelope。可以省略字符集，显式声明时仅接受 UTF-8。通过 `value` 字段读取正文，保留空格、换行和 HTML 标记。缺失媒体类型、正文为零字节或 UTF-8 无效时，该字段返回 null，错误路径使用请求别名，失败结果不会缓存。见[文本投影测试](../extensions/openapi/projection_test.go)。

### 外部列表计数

宿主确认来源返回完整数组时，可在 openapi.Query 设置 Counts 为 true。普通字段、行数和非空列计数都在同一个根字段下公开。确认上游已经按当前身份限定可见行后再启用。示例假设根名称为 gjManagedItem，元素有 id、rank 和可空的 title。

```graphql
query Totals {
  gjManagedItem(where: { title: { isNull: false } }) {
    countRows
    countId
    countTitle
  }
}
```

只对这次响应计数。先过滤，空字符串计入非空值，空集返回一行零值，计数是十进制字符串。支持别名、片段和条件指令。计数不能和明细字段、局部排序、分页或 follow 同时使用。开启后，远端参数不得占用本地列表保留名。上游已经截断的数据无法由本地计数恢复。

### 外部列表订阅

宿主设置正的 Config.Refresh 后，配置了 CursorKey 的 OpenAPI 根列表会同时出现在 Subscription 上。普通查询没有 follow 参数。订阅默认发送最新快照，变更时再次发送。按稳定顺序追加的数据可使用以下方式续读。

```graphql
subscription Tail($last: String) {
  gjManagedItem(limit: 1, orderBy: { rank: asc }, after: $last, follow: true) {
    id
    rank
    cursor
  }
}
```

示例以返回 id、rank 的完整数组为数据源。要求正页长，不能同时指定 before 或 offset。未选择 cursor 仍会推进，断线续读需保留最后一行的 cursor。排序或可见范围变化后旧位置失效。每轮重新授权，缓存未命中时获取整个响应后再分页。轮询间隔应考虑来源容量与数组大小，不适合无界列表。

其他扩展用 Schema.CursorQuery 注册有序列表。解析器每页重新校验可见范围，按 after 和 limit 返回 `CursorPage`。Rows 是本页列表。开启 follow 时，非空页的 Cursor 必须指向末行且与请求位置不同。仅当来源确定已永久结束时才设置 Done，包括从末行之后重连。暂时无数据时返回空列表且保持 Done 为 false。普通查询和快照订阅只使用 Rows。引擎统一负责单根校验、轮询、取消和位置推进。[三库对照](spec/16-subscription.md#系统订阅与身份隔离)覆盖外部来源和 SQL。

### 将 GET 操作挂到父记录

在同一份 `Source.Queries` 中给操作指定 `Join`，字段只出现在父记录上。下例将 users 表的 id 绑定到 getProject 的 id 参数。假设该 GET 返回包含 id 和 warningCount 的对象。

```go
source.Queries["getProject"] = openapi.Query{
    Name: "live",
    Join: &openapi.Join{Table: "users", Column: "id", Param: "id"},
}
```

```graphql
query {
  users(limit: 1, orderBy: {id: asc}) {
    id
    live(where: {warningCount: {gt: 999}}) { id warningCount }
  }
}
```

- Table 按 `Schema.Table` 查找，Column 使用物理列名，Param 使用转换为小驼峰的参数名。操作须只有一个字符串或 Int 参数。父键不允许客户端传入，授权回调按当前身份、操作和实际绑定值判断访问权限。
- 引擎策略同时检查关联字段与键列。每次加载只访问去重后的非空父键。单键接口每个键发出一次 HTTPS 请求，每批最多并发 4 个请求，共享超时期限。任一请求失败会取消同批剩余请求。
- 单个对象不满足 where 时返回 null，保留父记录。数组还支持 orderBy、offset、limit。相同父键和不同别名共享原始响应，各自筛选和排序。
- 通用扩展使用 `Table.Loader` 登记批量字段。`Loader.Args` 描述可自省参数，`Loader.Project` 按别名读取已加载的值，不能原地修改共享数据。见[关联测试](../extensions/openapi/source_test.go)。

### 远端结果缓存

默认每次查询都读取远端。仅在宿主能可靠提供版本时配置 `Source.Revision(ctx, operation, args)`。只读参数与 Authorize 相同，包含关联查询绑定的键。需要按记录失效时，按操作和记录键查询当前版本，更新时仅推进受影响记录的版本。返回值依次为可见范围和远端数据版本，任一为空就跳过缓存。范围应区分租户与调用方的可见数据，权限变化时同步更新。远端数据变化后必须换版本，避免复用旧值。每次读取仍先调用 Authorize。

同一来源最多缓存 128 项。操作、范围、版本、完整 URL 与请求头共同计算键。仅缓存已校验且响应体不超过 64 KiB 的成功结果。请求或响应带 Cache-Control、Pragma、Expires、Vary 或 Set-Cookie 时跳过。别名分别执行筛选与排序。此机制只复用远端响应，数据库和文件仍按本次请求读取。

## OpenAPI 写入

宿主按 operationId 选择要发布的操作，值为 GraphQL 突变名。以下示例使用 GraphJin 的 generic_mutations.yaml。

```go
source := openapi.Source{
    Document: document, BaseURL: "https://api.example.org", Authorize: authorize,
    Mutations: map[string]string{
        "createWidget": "createWidget", "replaceWidget": "replaceWidget",
        "patchWidget": "patchWidget", "deleteWidget": "deleteWidget",
    },
}
```

将 `source.Register` 加入 `Config.Extensions`。四个操作分别执行，每次只允许一个写入根字段。

```graphql
mutation CreateWidget($body: ExternalMutationCreateWidgetInput!) {
  createWidget(body: $body, dryRun: false) {
    requestId operationId statusCode data { id name enabled }
  }
}
mutation ReplaceWidget {
  replaceWidget(id: "w-1", body: {name: "新名称"}) { statusCode data { id name } }
}
mutation PatchWidget {
  patchWidget(id: "w-1", body: {name: "新名称", enabled: false}) { statusCode data { id enabled } }
}
mutation DeleteWidget {
  deleteWidget(id: "w-1") { requestId statusCode }
}
```

- 路径和查询参数直接使用小驼峰参数名。body 支持 application/json 和 application/merge-patch+json。只读属性不接受输入，只写属性不可选。省略与显式 null 含义不同，仍须符合来源约束。
- 操作须声明唯一的具体 2xx 成功状态。JSON 结果按 data 的类型选择，204 没有 data。写入不读写 GET 缓存。宿主负责在来源变化时推进读取版本。
- 只读引擎不发布写入。不同角色需要不同自省时，宿主应按可见操作集合分别构建引擎，撤销时替换实例。共享实例上的 Authorize 仅控制执行。[按实例发布](spec/20-introspection.md#按实例发布)时，重载回调应读取当前不可变配置快照，避免捕获旧配置或并发修改注册表。请求头由宿主控制。
- 可选 OnComplete 接收请求标识、操作、方法、状态、成功标记及已读取内容的长度和 SHA-256。未读取的错误响应体按空内容记录。超时或响应校验失败时远端可能已经写入，先核实结果再决定是否重试。

### 外部突变的事务边界

自定义扩展通过 `Schema.ExternalMutation` 注册，必须自行授权。引擎继续执行身份验证和文档限制。外部操作不占用 SQL 事务，不调用事务内的 MutationScope，也不接受 ExecuteOn。网关借助自省中的 `ExternalMutation` 加字段大驼峰名识别这类返回类型。引擎和网关在执行前拒绝与其他写入混用，包括跨服务、别名与片段里的第二个根字段。

## 按键读取文件

`extensions/files.Source` 为小文件注册独立的只读查询。根字段说明提供带 `$key: String!` 的读取示例。配置索引后才提供按前缀列出元数据的示例，页长取 10 和配置上限的较小值。宿主传入唯一公开名、正的字节上限和打开函数，在打开前按请求身份及文件键授权。示例中的 `root` 是宿主持有的 `*os.Root`，存放专门对外提供的文档。宿主负责关闭根目录，扩展负责关闭每次查询打开的文件。

```go
source := files.Source{
    Name: "policies", MaxBytes: 256 << 10,
    Open: func(ctx context.Context, key string) (fs.File, string, error) {
        if !canReadPolicy(ctx, key) {
            return nil, "", fs.ErrPermission
        }
        f, err := root.Open(key)
        return f, "", err
    },
}
cfg.Extensions = append(cfg.Extensions, source.Register)
```

```graphql
query {
  policies(key: "support/sla-policy.md") {
    key size contentType modifiedAt url etag body: text data
  }
}
```

文件键须为相对路径。命中返回单元素列表，缺失返回空列表，拒绝、超限或非普通文件返回错误。一个文件只打开一次。仅查询元数据时不读正文。选择 text、data 或 etag 时共用同一份有长度上限的内容，分别返回 UTF-8 文本、标准 Base64 或 SHA-256 十六进制摘要。无效 UTF-8 的 text 为 null。类型按扩展名推断，未知时为 application/octet-stream。未提供公开地址时 url 为 null。数据库和文件根可在同一请求中读取，两者没有跨来源事务快照保证。大文件使用版本固定的分段读取。

### 文件列表和续读

需要列表时，在登记同一 `Source` 前提供 `Index`。宿主按请求身份选择一份只包含可见普通文件的索引。用 `files.NewIndex(scope, entries)` 构造不可变快照，条目包含 `Key`、`Size` 和 `ModifiedAt`。索引构造时复制和排序，拒绝重复键、非法路径与负大小。建议在文件变化后重建并替换快照，避免在每次请求中扫描目录。

```go
source.MaxLimit = 100
source.Index = func(ctx context.Context) (*files.Index, error) {
    return visiblePolicyIndex(ctx)
}
```

`scope` 为非空字符串，须区分来源、租户和权限范围。权限变化时同步更换范围标识和可见条目。只改变数据时可保留相同范围，删除上一页最后一个文件后仍可从原位置继续。索引本身会公开文件名和元数据，不能放入不可见文件。按键访问和读取正文时 `Open` 仍须独立授权。

```graphql
query PolicyPage($prefix: String!, $after: String) {
  policies(prefix: $prefix, orderBy: {key: asc}, limit: 20, after: $after) {
    key size modifiedAt cursor
  }
}
```

传入 `prefix` 值 `support/`，首请求省略 `after`，后续传入末行的 `cursor`。前缀按字面字符匹配，百分号不是通配符。只支持键排序，默认升序。向前读取时用首行游标作为 `before`，保持当前排序。两个游标不能同时使用。每页上限默认 200，可设为 1 至 200，默认页长取 50 和上限中的较小值。零条返回空列表。

列表只读元数据时不打开文件。请求 url 时调用宿主生成地址，选择正文、Base64 或摘要时整页原始内容共用 `MaxBytes` 限额。索引中的文件消失导致正文读取失败时整页报错，避免悄悄漏项。精确 `key` 不与列表参数组合，行游标为空。缺失变量或显式 null 不能把指定键或前缀的请求扩大为全量列表。未登记 `Index` 时，`key` 必填，列表参数和行游标不进入自省。

## 租户单例转换

通过[结构迁移](#结构迁移)增删单列唯一索引，CMS 扩展只负责检查和展示。转换期间暂停该集合写入，避免旧配置接收新请求。先为目标版本生成预览，核对语句和授权再应用。应用后重建宿主的集合配置和 schema，核对自省、租户隔离和行数后恢复写入。

- 普通集合转单例前，用 `SELECT tenant_id, COUNT(*) FROM preferences GROUP BY tenant_id HAVING COUNT(*) > 1` 检查重复。出现结果时由数据所有者裁定如何合并，迁移不挑选或删除记录。成功建立租户唯一索引后启用 Singleton，移除删除动作。
- 单例转普通集合前，先检查行策略、默认视图和调用方是否依赖每租户最多一行。移除专用唯一索引后关闭 Singleton。不要移除外键依赖的约束。

[三库专项](../extensions/migrate/migrate_test.go)使用独立唯一索引。表内声明的唯一约束可能需要另外的迁移语句，需以实际预览为准。

## 结构迁移

`extensions/migrate` 是独立 Go 模块，使用 Atlas v1.4.0 检查 PostgreSQL、MySQL 和 SQLite 的实际表结构。根引擎不会自动安装迁移依赖或注册接口。建议单独构建运维入口，由宿主配置管理连接、物理表白名单、审核后的完整目标版本与逐操作授权。只读配置隐藏 schemaApply。数据源名直接成为 `SchemaSource` 枚举值，须为合法 GraphQL 名称，不能以 `__` 开头或使用小写 `true`、`false`、`null`。

```go
import "gitee.com/ichaly/gql2sql/extensions/migrate"

// approved 是宿主审核的 Atlas HCL，覆盖 Tables 中要保留的全部表。
ops, err := (migrate.Sources{
    "store": {
        DB: db, Dialect: "postgres", Schema: "public",
        Tables: []string{"authors", "books"},
        Versions: map[string]migrate.Version{"v2": {Document: approved}},
        Authorize: authorizeSchema, // func(context.Context, string, string) error
    },
}).Management()
if err != nil {
    return err
}
cfg.Management = ops
```

`Authorize` 收到请求上下文、操作名和版本。读取快照时版本为空。必须分别检查读取、预览和执行权限。管理操作不使用业务行权限。可用 Report 在服务端记录错误，避免将数据库错误发送到浏览器。SQLite 使用 sqlite 与 main，MySQL 使用 mysql 与当前库名。每个数据源单独登记其范围、版本与授权。所有公开源名由 SchemaSource 枚举列出。只登记可公开的名称，避免使用连接串。

```graphql
query Snapshot {
  schemaSnapshot(source: store) { source vendor document hash }
}
query Preview {
  schemaDiff(source: store, version: "v2") { hash statements transactional dropsData }
}
mutation Apply($hash: String!) {
  schemaApply(source: store, version: "v2", hash: $hash) { hash statements transactional dropsData }
}
```

1. 用快照导出当前管理范围的表结构。快照摘要用于对照，不能作为执行凭据。目标版本由宿主审核并登记，客户端不能上传 SQL。默认拒绝删表或删列。只有在目标版本设置 `AllowDrop: true` 后，才允许按完整版本移除未列出的受管表或列。预览的 dropsData 只标识这两类删除，不覆盖类型转换等其他风险。
2. 预览会检查当前数据库模式的全部表，返回仅针对白名单的有序语句和摘要。即使只改动其他表，先前的执行摘要也会失效。审核语句并备份数据，再将预览的 hash 传入独立突变。源名称、版本名称、管理范围、结构或语句改变后重新预览。多个来源可用查询别名同时预览。每次只对一个来源执行，不提供跨库事务。
3. 执行时重新授权、检查和规划。PostgreSQL 和 MySQL 使用数据库锁串行化协作迁移。SQLite 在单个管理实例内串行，部署时使用单一迁移写入者。其他工具执行的并发 DDL 不受这些约束。PostgreSQL 和 SQLite 的事务计划失败会回滚。MySQL 的 transactional 为 false，中途出错时可能已有部分变更生效，需重新检查实际结构。
4. 再次预览，确认 statements 为空。重建使用该结构的业务引擎及目录快照并刷新客户端自省。该模块不自动替换运行中的业务 schema。目录快照只用于加速建模，无法还原迁移所需的默认表达式与全部索引。

当前范围是同一方言的物理表，未覆盖 Directus 的系统字段、界面元数据、跨库同步、视图和触发器迁移。对涉及触发器、跨范围引用或特殊索引的表应单独审查重建行为。详见[验收记录](spec/22-compatibility.md#物理结构迁移)。
