# 订阅

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

普通订阅使用 `Subscribe`。需要预读根字段和参数时使用 `PrepareSubscription`，检查后从同一计划启动。WebSocket 分派复用已选操作，每次刷新仍重新授权。[操作分派回归](22-compatibility.md#engine-size)覆盖缓存被逐出后的执行。

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## L01 按键快照 {#l01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
subscription Watch($id: ID!) { products(id: $id) { id price } }
```

- 变量 `{"id":"1"}`
- 预期结果　首帧价格 10，改为 11 后推送 11，删除后推送 []。每帧都是列表。
- 执行检查　每轮一条查询，无变化不发消息，取消后停止。[执行中取消](../../cursor_test.go)在认证期间取消上下文，丢弃被打断的快照，关闭通道，不发送取消错误帧。复用 get 权限。开始订阅时保存本次操作声明的 JSON 变量，包含筛选中的嵌套对象和列表。调用方之后再修改原始参数，首帧和后续帧都沿用订阅时的条件。每轮重新鉴权。
- 原文与断言　[Example_subscription](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L40)

[TestReplay/phone_snapshots](../../internal/graphjintest/replay_test.go) 用上游原订阅和变量，自省后补齐变量声明。三库各取 10 帧，首帧 phone 为空，随后按上游顺序在数据库直接修改 9 次，每次独立读取用户编号、邮箱和电话与整个列表响应对照。最后取消并确认通道关闭，清理种子数据。原断言要求单个对象，这项独立验证未计入原断言通过数。

## L02 游标续读 {#l02}

[关联筛选与续读](22-compatibility.md#关联筛选与续读)覆盖快照和追加订阅。快照按当前授权重新执行，关联目标变更可使整个列表变空或恢复。`follow` 已交付一页后，若筛选路径上的授权发生变化，原位置失效，流返回一帧错误后关闭。客户端需按新范围重新订阅。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
subscription Tail($last: ID!) { products(follow: true, after: $last, limit: 1) { id cursor } }
```

- 变量 `{"last":"2"}`
- 预期结果　新增可见 4 后交付 4。断线用收到的 cursor 续读，不重复该行。
- 执行检查　每轮重新授权，按排序从上次末行继续，每轮至多一页。首帧可为空，之后无新行不推送。连续两页字段值相同也逐页交付。要求正页长，不支持非零偏移和分组。适用于按稳定键追加的记录，已越过位置的修改、迟提交的较小键以及轮询前已删除的行可能遗漏。省略 follow 时仍为快照。明细窗口按本轮完整可见范围计算，累计量跨页延续。已交付的相邻值或名次发生变化时，追加模式不回发旧行。
- [三库共享计划专项](../../spec_test.go)　准备后修改调用方变量，A、B 从原位置独立启动。A 初帧为空，B 取到 3。事务插入 B 的 5 后回滚，A 取到 4 后撤权，只允许一帧 access denied 且无数据，随后关闭。A 用完整游标在有效身份下重新订阅，首帧为空。B 的下一帧只能是 6，取消后关闭。每个非空页都对照同身份和位置的直接查询，精确断言一条记录及非空游标。
- 原文与断言　[Example_subscriptionWithCursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L95)

### 有限事件流

[上游线程](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/threads_test.go#L119-L140)在一次 POST 中启动任务并检查 run、action、result、complete 四种 SSE 事件。项目将启动留在突变，订阅只读取事件。复用 GraphQL SSE 的 next 和 complete，避免刷新和断线重连重复执行写操作。

[独立事件源](../../finite_cursor_test.go)逐字节核对四个列表帧 run、action、action、result 和一次 complete。未选择游标也交付两个相同动作。每页读取一次，末页后关闭。末尾重连先返回空列表再关闭。第二页撤权只发通用错误后关闭，首轮原样返回请求游标时报错。此例只验证读取协议。另有[持久化回放与取消](22-compatibility.md#持久任务与跨实例取消)、[待审与决定事件](22-compatibility.md#任务审批和有序恢复)及[示例宿主](23-directus.md#ai-操作与有限事件流)。

### 持久化订阅位置

[恢复专项](../../cursor_test.go)对照 GraphJin 的[检查点与事件分页](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L655-L815)。上游从单独的游标根字段取得位置，服务保存变量和事件。这里从已处理列表的末行读取 `cursor`，宿主将筛选变量和位置一起保存。恢复时复用相同的游标密钥、查询范围和排序，重新鉴权。首次传入 `pos: null`。

```graphql
subscription Watch($watch: String!, $pos: ID) {
  watchEvents(follow: true, limit: 1, after: $pos,
    where: {watchId: {eq: $watch}}, orderBy: {createdAt: asc}) {
    id watchId createdAt cursor
  }
}
```

测试每帧后重建引擎。租户 A 的目标事件按时间和主键依次为 1、4、5，前两条时间相同。逐帧与独立 SQL 核对，排除另一订阅和租户 B 的记录。测试宿主用事件主键拒绝重复写入，最后只有三条交付记录。业务副作用和位置保存的一致性由宿主保证，不能由游标推断恰好一次交付。

### 事件与位置同事务提交

[事件存储](../extensions.md#持久化订阅事件)把每次成功交付的完整数据摘要、恢复游标和待投递事件一起保存。相邻重复帧不增加版本，A → B → A 产生三次事件。不同写者从同一位置出发只能提交一次。插入失败后从原游标重试。宿主通过租户字段发布事件列表、未读计数与已读突变，只授权修改已读字段。

### 审核与恢复

[流程预览](../extensions.md#订阅流程预览与审核)与动作分别绑定有效定义。两者都要求批准时，只有两项批准都有效才启动观察。撤回后旧 fence 不能再推进位置，已领取的旧事件不能写入成功回执。只改动作保留流程证据，改流程同步更新动作摘要。临时查询错误结束当次订阅，不写事件。已取得成功帧而流程运行失败时写入未读的 flow_failed 事件，主动忽略时写入已读的 suppressed 事件。两者均无摘要和投递排期。见[补货订阅](../cms.md#补货提醒)。

[历史保留](../extensions.md#事件保留与清理)按归属与规则生效。读取投影不自动清理。宿主确认裁剪时重新计算候选资格，不删除待投递任务。

[无事件提醒](../extensions.md#无事件提醒)以连续观察期间最后一次真实变化为起点。提醒推进事件修订号，保留真实数据摘要和追加游标，禁止将提醒作为流程预览样本。

[调度测试](../../examples/watch/supervise_test.go)使用 testing/synctest 模拟退出、重复任务、列表暂不可用、撤销、重新加入与上下文取消。观察函数退出后在下一轮重建，列表暂不可用时不丢弃已有订阅。检查间隔由宿主设置。订阅异常按[规则重试](../extensions.md#订阅失败与重启)记录等待期限，重建收件箱实例仍遵守相同期限。

### 切换实例

宿主自管实例时，成功换入新实例后调用旧实例的 `Retire()`。该方法可重复调用，对同一实例派生的 `WithDocuments` 视图一起生效。调用后拒绝新操作，结束业务订阅并通知执行中的快照取消。现有管理订阅仍按实时工作区和宿主授权推送。已开始的普通查询和突变不被强制取消。工作区和本地关系配置服务自动执行这一步。

[发布专项](../../extensions/console/schema_stream_test.go)在读副本上按名称订阅，业务根使用管理字段作为别名。普通刷新后从空列表读到主键 731 的单元素列表。替换已登记文档后旧流关闭，原连接不能再发起操作，新实例拒绝旧文档。管理订阅通过根片段和别名观察重载、发布及权限撤回。[WebSocket](../../websocket_test.go)核对 complete、原连接的三种操作被拒以及独立 SQL 值未变。[取消专项](../../cursor_test.go)验证认证中断与旧文档视图的释放。

## 系统订阅与身份隔离

2026-12-17，[三库竞态专项](../../internal/graphjintest/system_subs_test.go)对照 [system_subs_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/system_subs_test.go) 的六个源码位置。包含角色过滤片段和同一份文档的两次调用，不按六项功能计数。

| 上游 | 项目契约与证据 |
|---|---|
| 同一查询按 user_ref 区分两个客户端 | 从调用上下文取得身份。独立 SQL 按 owner_ref 过滤并按 id 排序。两名用户首帧分别为 a、b，追加后快照为 a/c、b/d，逐项核对标题。SQL 表只替代数据源，不证明 NanoDB 兼容 |
| 每次轮询自动推进根游标 | 明确指定 follow，游标随行返回。每位用户增量只返回 c 或 d。用首帧游标重新订阅、查询下一页和连续订阅三者一致。另一身份使用该游标在 SQL 前被拒绝 |
| 单份订阅携带两个命名根及两个游标 | 项目按标准 GraphQL 只允许一个根，两个别名在订阅建立时即被拒绝。独立订阅各自维护位置。宿主通过 [PrepareSubscription](../extensions.md#事件订阅依赖) 读取真实根字段和筛选参数 |
| 受管来源按 rank 轮询 | [外部来源专项](../../internal/graphjintest/remote_test.go)在三库以回环 HTTPS 将 a 扩充为 a、b。按 rank 升序分别交付一行，与独立 SQL、查询游标一致。可见范围变化后收到一帧错误并关闭 |

### 积压消息、变量与关闭

[repro_sub_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/repro_sub_test.go) 要求连续四帧有游标、未传请求配置时可建立角色订阅、整组 where 变量被拒绝、取消后 Done 关闭。[三库专项](../../internal/graphjintest/role_lookup_test.go)按项目约定显式声明变量、使用 follow 和行游标。先读五条存量，再逐次插入四条，每帧严格比对独立 SQL，九个游标均非空且不重复。角色订阅验证首帧和取消后的结果通道关闭。

项目自省已公开 UsersWhere，整组筛选变量合法。订阅建立后将传入对象的 id 从 1 改为 20，仍须返回最初的 1 号完整记录。上游只接受内联对象的限制不引入项目。取消用上下文和结果通道完成，不引入第二套生命周期接口。

## L03 多客户端隔离 {#l03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
subscription Pair($ids: [ID!]!) { products(where: {id: {in: $ids}}) { id } }
```

- 变量 `{"ids":["1","3"]}`
- 预期结果　租户 A 仅得 1，B 仅得 3。一个客户端退出不影响另一个。
- 执行检查　禁止多根订阅，独立维护上下文和取消，不能跨身份共享结果。删除上游重复键和对象指令。
- 原文与断言　[TestSubscription](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L229)

[TestReplay/user_pairs](../../internal/graphjintest/replay_test.go) 在上游三库种子上同时保留 99 个订阅，连接池最多使用 8 条连接。直接读取上游 `TestSubscription`，显式回放将重复条件展开为 `or` 列表，按 `@object` 限制一行，仍返回列表。交替交换两个变量的位置，每个订阅使用一个不存在的编号 101–199 和一个存在的编号 1–99。用固定的一一配对取代随机抽样，让每个客户端都应得到不同的邮箱。复用同一份变量映射，按自省生成声明，逐个对照独立 SQL 的行数、编号与邮箱。用一条 UPDATE 同时修改 99 个邮箱，逐个对照后续帧并关闭前 98 个客户端。单独还原最后一个用户的邮箱，核对第三帧，取消并恢复其余数据。这里验证变量与生命周期隔离，跨租户授权另由 L03 主场景验证。上游原文仍含重复输入字段和 `@object`，不计作原断言通过。
