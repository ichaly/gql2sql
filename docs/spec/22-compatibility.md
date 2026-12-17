# P2 能力差异与验证记录

[计划](README.md) · [202 个函数的逐项结果](../graphjin-cases.md) · [来源范围](../graphjin-operations.md)

## 比较口径

兼容性只衡量业务语义。旧 API 和 GraphJin 原文不要求继续执行。保留历史数据用于定位能力，不能当作新规格通过率。例如原来断言单个对象的测试改成验证列表基数和行内容，同时保留旧预期与变化理由。

上游 v3.28.38 的 332 个集成测试声明中，202 个 SQL 范围测试各关联一个主要 Case，其余 130 个保留在 [baseline.tsv](../../internal/graphjintest/baseline.tsv)。2,111 个源码位置包含重复、负例、辅助函数与编译器片段。P2 应先复核 qcode、psql 和 graph 下的独立语义，再按其他后端、服务和 SDK 分组处理。动态文档通过源函数和实际调用恢复。未归类的语料不能计入已支持。

## 摘要投递与个人外观阶段回归

2026-12-17，三库完整脚本与严格对照通过。固定 SQL 项目契约 PostgreSQL 202/202、MySQL 和 SQLite 各 162/162。与前次逐表核对，526 个项目结果、59 个差异、215 条追溯、332 项范围、2,111 个来源位置和 44 项 AdventureWorks 对照未变。原文 27/526、显式改写 339/526，项目契约新增 0、回退 0，未新增编译器位置。新增的是服务层的摘要、恢复调度、动作审核和暂缓提醒。

完整脚本开始后追加调度、审核与暂缓提醒的三库竞态专项。根模块、网关及 CMS 宿主常规测试、竞态、vet 与构建通过。最终独立 GraphJin 模块竞态回放的三库结果和契约映射与严格对照一致。离线目录生成单独运行，HTML 和 JSONL 均与上次一致。使用真实自省结果和 GraphQL.js 对审核、暂缓、徽标和工作台偏好的七项操作进行校验。CMS 浏览器六组 1,218/1,218，见[个人配色](23-directus.md#个人工作台外观)。

同一台 Apple M1 Max 并行回归时，200 条规则变更耗时 1.142 毫秒，100 条订单别名查询 2.399 毫秒，MySQL 分组窗口深页 3.409 毫秒。分别为 4 条、2 条和 1 条 SQL，别名查询仍为 1 次 HTTP。浏览器退出后前两项独跑各五次，耗时中位数为 0.797 和 1.323 毫秒，前次独跑为 0.798 和 1.432 毫秒。不同负载的结果分开记录。

## 动作审核突变

2026-12-17，核对 GraphJin [过期和混合修改](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_review_test.go#L169-L214)、[动作拒绝](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_review_test.go#L260-L335)和[精确归属](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_review_test.go#L338-L377)。上游将审核 JSON 混在普通 update 中，项目通过[独立审核突变](../extensions.md#订阅动作审核)的必填摘要和决策枚举表示，拒绝附带定义修改。ReadKeys 锁定唯一可见主键，Rows 按当前权限回读列表。过期版本由宿主 OnError 接收 ErrStale，GraphQL 对外保持统一的操作失败错误。

[三库验证](../../watch_review_test.go)覆盖缺少摘要、跨归属、多个目标、脚本漂移、重复批准、拒绝后阻断队列以及后一根失败时撤销前一决定。含调度、摘要、投递与批准专项 15/15，增加一个服务层组合场景。流程单独审核、预览执行和管理界面未计入通过。

## 暂缓提醒与摘要索引

2026-12-17，按 [GraphJin 暂缓未读提醒](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_first_wave_test.go#L410-L477)复核原始时间字符串设置、清除和过去时间拒绝。项目沿用事件表 Unix 毫秒和 BIGINT 标量契约，普通 update 的返回值为列表。[三库验收](../../watch_snooze_test.go)使用现有 ValidateInput、Grant.MatchAny 和 ReadComparison，核对未读订阅依次返回 1、0、1、0、1。独立 SQL 核对已读标记、暂缓时间、投递状态和其他归属的记录。到期恢复没有修改数据库。与原未读专项一起 6/6，新增一个服务层来源，无编译器和固定集成新增。未接入示例界面。

三库分别用 10 万行事件测试，首轮 1,000 个待合并、500 个到期，按 digest_due 取第一条再按主键查规则。第二轮 10,000 个待合并，每组 100 条，原成员索引仍需按创建时间和修订排序。将 created_at 加在 digest_members 的 revision 之前，SQLite 计划不再出现临时排序树，PostgreSQL 18 和 MySQL 8.4.2 的 EXPLAIN ANALYZE 均直接读取组内 100 行，未见独立排序节点。代价是复合索引增加一列。

## 订阅投递恢复调度

2026-12-17，对照 [GraphJin 遗漏修订通知后的投递恢复](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/revision_signal_test.go#L363-L404)。上游按修订信号和定时扫描投递，项目由宿主显式启动[可选工作进程](../extensions.md#后台投递调度)，支持合并提示、无提示定时扫描和按最近一次租约到期时间唤醒。队列及回执均复用已有路径。动作解析和处理各有租约截止时间。清理仍需宿主选择并确认。

[三库竞态专项](../../watch_inbox_test.go)含投递、审核、摘要和调度 12/12，新增一项服务层行为。强制动作解析返回 sql.ErrNoRows，验证不会误判为空队列。后续一条投递临时失败，另一条收到提交提示后先于重试完成。两条失败任务到期恢复，独立 SQL 核对共五条终态记录，包含没有信号的外部写入和关闭通道后生成的摘要。未覆盖外部协调器、无人值守清理和实际宿主部署。编译器位置、固定 SQL 集成和 Directus 操作计数未增加。

## 摘要分组与重复调度

2026-12-17，复核 GraphJin [合并与幂等](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_first_wave_test.go#L343-L405)及[跨页成员](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L433)。原实现按订阅合并，项目为隔离不同所有者和已批准的动作，额外按归属、动作摘要、窗口分组。原文的窗口文本和下划线字段按项目约定改为整数毫秒和小驼峰。上游的 notify 由项目未读摘要和待投递状态体现，未复刻独立的 enrichment_json 接口。

[三库专项](../../watch_inbox_test.go)新增一个服务层组合场景，含相关竞态回归 21/21，无已测回退。53 条成员由独立 SQL 构造预期，逐字节核对正文，第 53 条决定最高级别。验证重复调度、四个并发任务仅一个成功、合成事件插入失败回滚、审核变化和跨归属隔离。通过 GraphQL 订阅核对未读摘要由 1 变 2。未新增编译器位置、固定集成函数或 Directus 官方操作。宿主定时调度、外部消息发送与审核界面仍待验收。

## 订阅投递与主题阶段回归

2026-12-17，三库全量脚本通过。随后补充依赖修订、动作审核和脚本执行的三库竞态专项 21/21。独立 GraphJin 模块的竞态回放与严格对照逐库比较，结果表及契约映射完全一致。原文 27/526，显式改写 339/526，项目契约 526/526，较上轮新增 0、回退 0。按[逐例登记](../../internal/graphjintest/contracts.tsv)追溯原预期、项目预期与依据。主键命中严格核对单元素列表，未命中为空列表，多条用独立 SQL 校验完整内容和顺序。后续发现的约定冲突继续按此规则登记，缺少等价语义或证据的项目保持未验收。

CMS 的 SQLite、PostgreSQL、MySQL 各跑内联与 S3 两组，每组 202/202，合计 1,212/1,212。用例名称和顺序与上轮一致，主题专项不重复计数。后续依赖修订和审核由后端专项覆盖。未新增编译器位置和 Directus 官方操作。仍须验证跨实例外部投递、摘要及审核交互。

同一台 10 核 Mac 在浏览器并行负载下，200 条规则变更每次仍为 4 条 SQL、2,581 次分配，耗时由 0.947 增至 1.071 毫秒。100 条订单的别名查询仍为 1 次 HTTP、2 条 SQL，分配由 9,483 增至 9,484 次，耗时由 1.698 增至 1.919 毫秒。MySQL 分组窗口深页仍为 1 条 SQL、1,450 次分配，耗时由 3.699 降至 3.530 毫秒。浏览器结束后在同一台 Apple M1 Max 上逐项独跑五次，规则变更中位数 0.798 毫秒、2,582 次分配，别名查询中位数 1.432 毫秒、9,504 次分配。请求次数不变，分配略增。两轮负载不同，不能据此认定提速。

## 事件通知和动作重新审核

2026-12-17，[三库测试](../../watch_inbox_test.go)对照 [GraphJin 未读通知范围](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L2220-L2235)。上游检查发布给协调器的归属范围，项目由宿主把账号和用户映射到唯一归属键，按规则筛选 GraphQL 未读计数。四路订阅分别核对 0、1、2，第一路标记已读后为 0，独立 SQL 核对另六条仍未读。第二实例的事件计数在级联删除时依次为 4、2、1、0。三库连续两轮 12/12，未验证 Redis 协调器或跨区域推送。

[上游动作审核](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_review_test.go#L489-L552)要求查询、变量、流程、投递目标及脚本变更使原有批准失效。[项目契约](../extensions.md#工作流批准与变更)对有效定义计算摘要，事件保存当时的摘要。测试核对首次尚未批准、脚本已变、领取后撤回和新动作已批准但事件仍属于旧配置。所有拒绝均无成功回执、零尝试且不释放载荷。PostgreSQL 在 CASE 中将未指定类型的排期参数推断成文本，统一显式转换为整数精度的十进制数后重跑。六项根模块场景及上游工作流三库竞态 21/21，新增实时未读和审核两个服务场景，零已测回退。未覆盖审核界面和摘要投递。

## 订阅工作流与队列读取

2026-12-17，[工作流专项](../../internal/graphjintest/workflow_test.go)从固定版本[所有者上下文用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L1437-L1489)读取原始 notify.js。在 QuickJS 中执行原函数，核对存储的 user、role 和 event。宿主通过登记的 GraphQL 动作复核当前角色与事件所有权，载荷内的身份字段不参与授权。换人或撤权时脚本调用次数为零。后续根字段失败时，业务日志和投递回执一起回滚，重试成功后仅一行日志。动作使用当前事务传给 Complete，避免额外连接。三库工作流及投递竞态 6/6，新增一个服务场景，已测无回退。身份和批准配置使用测试宿主，尚未覆盖完整流程管理及外部通知。

在临时表模拟 10 万个事件，前 9.9 万个排期为空。用 (retry_at, id) 索引按排期、主键取首条待投递事件。SQLite 命中覆盖索引，Fullscan Steps 和 Sort Operations 都为 0。PostgreSQL 18 的 Index Only Scan 返回一行，Heap Fetches 为 0。MySQL 8.4.2 的覆盖索引范围扫描实际一行。三库领取更新均通过索引定位目标。记录单次执行计划，未据此推断并发吞吐提升。

## 订阅级联与投递状态

对照 [GraphJin 删除订阅](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L906-L1069)。[三库专项](../../watch_inbox_test.go)用受限文档在同一突变中删除指定规则和最后一条引用失效的自动登记文档。订阅 ID 和文档 ID 必须共同命中，事件交给外键级联。共享文档在第一次删除时返回空列表，最后一次返回被删文档的单元素列表，用户自己的文档始终保留。逐步核对三张表全部剩余 ID，错配、跨租户和第二根失败均保持原状。级联与原失联清理三库竞态 6/6。上游另检查内部修订号。项目按[修订契约](../change.md#依赖其他表的修订)验证提交后事件版本改变、回滚及另一归属版本不变。第二个实例在删除前读取事件列表，每步核对有序剩余 ID，最后严格返回空列表。不同数据库对级联触发次数的定义不同，不将时钟值当作业务写入次数。三库竞态复测覆盖两个场景、三库基础方言，另跑 SQLite 缓存命中、迁移与恢复，共 11/11。

对照[投递领取与回执](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watch_delivery.go#L659-L752)。上游把临时标记写入状态字符串，项目用独立的截止时间条件领取，让可自省的状态区分 pending、delivered、failed 和 approval_required。投递器为可信后台工作者，业务端通过 GraphQL 按归属查询状态与尝试次数。普通已读突变不能改投递状态。数据库按排期、事件 ID 领取，ID 的毫秒前缀用于同秒排序，同毫秒内不承诺发送顺序。回执由下游适配器提供，未据此认定上游 webhook、工作流、摘要或代理投递已完成。

2026-12-17，投递、位置、清理与重启的三库竞态专项 12/12。两个执行者只取得一次租约，旧租约和重复完成均不能覆盖回执。独立 SQL 验证一次成功、三次尝试后失败、回执、完成时间、未读状态和排期清空。SQLite 的 INTEGER 按引擎契约映射为大整数，示例将投递次数声明为 INT4，三库都严格比较 GraphQL 数字和有序行，其他归属得到空列表。CMS 通知复用同一个[投递队列](../extensions.md#投递租约与回执)，重启后两个宿主并发处理两封延期邮件及两封新邮件，各自只收到一份。六组浏览器邮件专项 18/18，已包含在[站点与邮件组合回归](23-directus.md#公开站点设置)的 54 条内。新增级联和投递两个服务场景，无已测回退。未增加编译器、固定集成或 Directus 官方操作计分。

## 订阅投递与清理

2026-12-17，按固定版本 [事件与游标](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L542-L766)、[截断与移除](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L1224-L1304)及[清理范围](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L1857-L1922)核对。

| 上游预期 | 项目契约与调整理由 |
| --- | --- |
| 服务保存事件、游标与完整结果摘要 | 可选包按 GraphQL Data 的完整 JSON 计算摘要，位置取列表末行，避免依赖传输封装和额外游标根 |
| 删除或租约失效后跳过新事件 | 同样零写入，额外返回 ErrStale 让宿主停止旧任务 |
| 预览令牌约束清理范围，长期暂停按 ID 显式删除 | 宿主持有短期预览并按身份和分组传入 ID，复查条件后提交，避免接受客户端构造的预览 |

[专项](../../watch_inbox_test.go)三库竞态 6/6，新增两个服务场景，已测无回退。独立 SQL 对照游标、版本、摘要、快照、状态、保留的规则与事件。覆盖写入竞争、重复、插入冲突回滚、重新关联、跨身份隔离和已读突变。保留固定 SQL 集成 526/526 的既有结果，编译器和 Directus 官方计数不变。代理通知、外部投递仍需单独验证。

追加[空首帧](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L848-L904)和[失联文档](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L1070-L1138)三库竞态 6/6。上游的空列表和空游标根按项目约定收敛为单根空列表。首次写入一行，重载后摘要一致不重复写，携带错误的帧不得保存。上游按登记标志清理孤立订阅，项目用宿主表的 managed 标志、文档种类和反向关联不存在共同筛选。只允许可信宿主调用该清理文档。删除复查全部条件、预览 ID 和 expectedCount，重新关联时返回 change target unavailable。独立 SQL 核对保留的五行，包括另一租户同名文档、用户订阅、有效订阅与两种普通查询。这里验证引擎组合语义，未实现上游的文档管理服务。

## 订阅恢复与宿主职责

2026-12-17，固定清单中 `serv/watches_test.go` 有 20 个来源位置，含动态文档与辅助函数。按原函数归组，事件初始化与更新及错误编号 3，循环检查 6，角色默认策略 1，游标与事件分页 3，清理 3，已保存定义与依赖变更 4。位置数量只用于排查。

[持久化订阅位置](16-subscription.md#持久化订阅位置)覆盖游标变量落库、同值续读及筛选分页。沿用项目的单根列表、行游标和显式 follow。三库竞态专项覆盖恢复、连续追加和跨实例游标，9/9 通过。新增 1 个服务层组合场景，已测无回退。测试宿主的去重不计作持久化订阅管理服务完成。未增加编译器、固定 SQL 集成或 Directus 官方通过数。定义变更和循环检测见下节。

## 订阅定义与事件依赖

2026-12-17，沿用[上游原文](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L2698-L2975)和原始清单。项目根字段使用公开的 camelCase 名称，单根订阅按真实选集识别。订阅分析属于引擎，事件依赖检查属于[可选扩展](../extensions.md#事件订阅依赖)。宿主拥有持久化、审批和交付。

| 来源与原预期 | 项目契约与证据 |
|---|---|
| 2713 至 2731 行，缺少条件、或分支、自引用失败，跨订阅来源成功 | `watchId` 使用 `eq` 或 `in`，严格检查错误和返回的去重排序来源。整组变量、片段和别名经同一 GraphQL 输入转换 |
| [343 行](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L323-L370)及 2784 行，跨页环和已存环都阻止操作 | 测试宿主在事务结束前一次读取租户完整启用集合，按入度消去无环部分。默认页长 2，8 与 9 互相依赖时拒绝。独立 SQL 确认前一根的更新也回滚，修复循环后只更新一行，另一租户不变 |
| 2858、2866、2908 和 2940 行，放宽条件或同名已保存文档改读另一来源后停用 | 从已登记名称准备当前订阅，条件改为 OR 或从 target-a 改为 target-b 必须在启动前拒绝。测试宿主经 GraphQL 将状态写为 paused 并记录原因，SQL 对照本租户和其他租户。样例以单个状态字段表达启用与停用，未提供完整常驻调度服务 |

上述 10 个位置归入服务层证据，不增加编译器或 Directus 官方操作数。[事务与恢复](../../watch_test.go)和[变量检查](../../inspect_test.go)覆盖受限文档、取消、变量缺失和默认值。[切换实例](16-subscription.md#切换实例)修复已撤回订阅持续读取旧实例的问题。改动前 SQLite 专项复现旧流未关闭，改动后三库与文件存储分别验证旧流结束和管理订阅保留。

切换实例后，三库完整脚本和严格对照均成功。原文 27/526，显式改写 339/526，项目契约 526/526。逐条比较 526 个项目结果、332 个声明、59 组差异、215 条契约、2,111 个来源、44 条 AdventureWorks 及 1,008 条普通断言状态，无已测回退。随后新增的依赖检查另跑专项，未重复计分。同期 `BenchmarkSubscriptionVariables` 的游标和筛选分别保持 2 次与 39 次分配，工作区读取保持 213 次分配。基准同时运行了浏览器任务，不能据此判断延迟变化。

### 订阅所有者与回归

[所有者专项](../../watch_test.go)补充 [500 行的默认角色投影](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L494-L542)和 [2987 行的标记已读](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/watches_test.go#L2977-L3011)。上游检查默认角色中的筛选与列清单，两种无效编号返回 not found。项目用资源白名单和 `Tenant: "owner_ref"` 隐藏所有者标识与角色。任一表缺少所有者授权值必须返回 access denied。按项目 [expectedCount](14-mutation.md) 契约，错误编号与他人的记录均返回 change target unavailable，数据为空且独立 SQL 确认两行都未修改。所有者操作返回单元素列表，SQL 核对只有自己的事件已读。仍未实现上游特定配置文件的静态检查。

三个数据库逐一验证依赖、恢复和所有者，共 9 项。另用 SQLite 检查订阅准备。恢复时只捕获一次变量，先检查来源再启动同一份计划。完整引擎和网关已在三库重跑竞态、vet 和构建。GraphJin 独立模块三库竞态回放成功，每库 2,111 条原文和显式回放记录以及三份契约结果文件与本批严格对照逐字节一致。离线目录需要显式输出路径，单独生成并核对 2,111 个位置和 77 个额外函数。新增证据限于服务层，未折算为编译器通过或完整工作流服务。

## 预览编号与目录修订

2026-12-17，对照 [GraphJin 预览和应用](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/catalog_control_plane_test.go#L245-L325)。上游在突变中传预览编号、期望目录修订与配置。项目用查询返回预览编号、UTC 到期时间和候选目录摘要。发布和恢复仅提交来源版本号、期望编辑版本、模块和预览编号。编号在工作区内绑定操作者、加载序号和候选摘要，避免再次传入正文。继续按本项目版本存储规则检查并发。修订摘要边界及多副本部署见[控制台](../console.md#发布预览与目录修订)。

[发布测试](../../admin/workspace_test.go)在三库和文件存储下验证过期、换人、跨工作区、内容错配、重载和版本冲突，成功后核对生效摘要。保留原有事件断言，并核对新增预览事件。三库[动态发布](../../internal/graphjintest/dynamic_test.go)在预览后真实增列、改名，旧编号必须失败且不能改变对外查询。重新预览发布后，读副本刷新并按独立 SQL 对照。网关组合配置也使用同一输入。

Chromium 双浏览器验证草稿冲突、发布与事件。独立临时实例在自动保存后提交另一配置的真实预览编号，服务端拒绝，版本停留在草稿 1。重新预览后发布版本 2，核对摘要与目标一致，未重复保存草稿。客户端基于真实自省校验文档。本次增强已有编译器与服务层用例，未新增 SQL 集成位置或 Directus 操作。

## 工作流目录发现

2026-12-17，上游 [TestCatalogGraphQLWorkflowMutationIntegration](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/catalog_control_plane_test.go#L87-L243)对工作流目录搜索、源码读取、执行及生命周期分别断言。项目把示例业务流程保留在 CMS，管理员用引擎现有跨字段搜索查询名称、说明、事件和状态。说明使用独立字段，操作配置不进入手动菜单。手动触发沿用已授权集合动作，执行时重新核对记录和流程状态。

[场景](21-cms.md#登录页与流程目录)沿用上游名称和检索词，按编号升序严格比较列表、空值与权限。只计入服务层的流程发现和可见性证据。通用工作流源码登记、哈希、目录修订、相关度及原脚本执行尚未覆盖，不折算为完整上游用例通过。

同一来源第 95、198 行先写入 `["integration", "catalog"]`，再改为 `["integration", "updated"]`。项目按表集合突变和手动菜单的列表契约验证上述值，保留原顺序。用独立 SQL 核对两次存储，另验空数组、NULL、交集、包含、授权和暂停。三库双存储专项 48/48，增强服务层证据，未新增编译器位置、固定 SQL 用例或 Directus 官方操作。

## 跨来源目录关系

2026-12-17，上游 [TestMetadataGraphLiveLinksCodeSQLRefs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/codesql_live_test.go#L68)从 users.email 定位代码引用。项目[专项](../../internal/graphjintest/code_test.go)保留该方向的完整列表断言，并通过网关显式登记逆向单值关系 columnInfo。独立 SQL 读取应用库实际列类型，与代码索引反查的 TEXT 核对。按允许、限制、允许三次运行同一查询，受限请求仍可读代码引用本身，但关联列为 null，直接查该列返回 []，允许的 display 列仍可见。实际重命名后旧引用的目标为 null，新列的引用列表为 []。

真实 CodeSQL 索引与独立 SQLite 应用库连续两轮竞态专项通过，未增加生产依赖。增强已有服务层证据，未新增编译器或 SQL 集成位置。沿用上次严格对照结果，本轮未重跑全量上游。自动建立任意外部索引与目录之间的关系仍未验收。

## 目录搜索与工作流变量

2026-12-17，保留固定提交中的上游原文，新增服务层验证独立于 SQL 集成与编译器统计。

| 上游原预期 | 项目契约与核验理由 |
| --- | --- |
| [目录](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/catalog_control_plane_test.go)按类型搜索 users，检查正分及详情引用 | 表目录属于控制台。通过 [engineCatalog](../../admin/workspace_test.go) 按模块授权，子字段按需读取详情，三库对照实际表。按完全匹配、前缀、包含分组，分页后读取列与键。工作流目录及能力说明仍待核对。 |
| [工作流](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/workflows_test.go)经 REST POST、GET 传入 2、3，脚本返回嵌套商品对象 | [对照模块](../../internal/graphjintest/workflow_test.go)运行原脚本，将已知查询绑定到具名文档，变量按 ID 传递。统一 GraphQL POST，GET 必须返回 405。每库独立 SQL 核对 2、3、999 及受限身份的 2、3，命中为单元素列表，缺失或不可见为 []。脚本桥仅用于测试。 |

QuickJS 虚拟机绑定操作系统线程并启用线程检查后，三库各连续通过三轮。严格对照还发现本地测试和上游同名导致额外调度，已改名并增加名称冲突检查，原用例全部保留。

三库工作流竞态专项通过。严格对照完成后逐项比较原文与显式通道的 1008 条状态，另核对 AdventureWorks 的 44 条结果，以及 332 个声明、59 组差异和 215 条契约追踪，均与上次一致。SQL 集成原文 27/526，显式 339/526，项目契约 PostgreSQL 202/202、MySQL 162/162、SQLite 162/162，新增 0、回退 0。编译器未新增位置。未完成的其他来源和服务层能力继续单列。

[目录搜索基准](../../admin/catalog_test.go)在 Apple M1 Max 上用单连接 SQLite 内存库，100 张表搜 sample 取前 5 条。每组 500 毫秒运行三次，按分数分组后排序与初版映射排序相比，中位数从 127436 降到 110013 ns/op，从 16326 降到 13808 B/op，从 336 降到 331 allocs/op。并行回归期间的本地观测，仅用于比较实现。

## 代码索引和来源更新

2026-12-17，以下专项独立于编译器和固定 SQL 集成。三库完整回归、竞态与严格对照通过。SQL 集成原文 27/526，显式文档 339/526，项目契约 526/526。与上批逐项比较无新增、无回退，215 条契约追踪不变。之后新增的两个测试只在独立对照模块引入固定版本 CodeSQL。

| 上游原预期 | 项目契约、证据与边界 |
| --- | --- |
| [代码索引](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/codesql_live_test.go)由服务启动索引、监听源文件，通过元数据图追踪列引用 | [只读资源](../../internal/graphjintest/code_test.go)复用宿主提供的索引与显式关系，按命名约定公开 gjCode。真实 Go 符号及 SQL 列引用关联核对底表，TypeScript 文件新增、删除依次返回空列表、单元素列表、空列表。拒绝读取绝对路径和写入。另用独立应用库的 pragma_table_info 视图提供 gjCatalog，网关按列标识而非表标识关联 gjCode。真实 email 列返回一条 SQL 引用，display 列返回空引用列表，缺失列返回空根列表。索引生命周期和目录视图由宿主负责。 |
| [混合查询](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/cache_invalidation_sources_test.go#L108-L184)更新用户、文件、代码，按远程引用手动失效 | [三库专项](../../internal/graphjintest/combined_test.go)沿用原文查询和突变，将 gj_code、stripe_id 统一为小驼峰。网关组合本地服务，按项目约定仅缓存远程结果，使用宿主版本切换。重复读取和 8 路并发后逐次验证完整数据、文件摘要、源码及哈希，并用独立 SQL 核对用户和索引。切换版本前远程累计 1 次，之后 2 次。[两个不同键](../../extensions/openapi/cache_test.go)共享操作、身份和请求头，切换第一个键的版本后只多发一次请求，第二个键仍命中原结果。 |
| [控制面校验](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/control_plane_graphql_test.go#L2323-L2367)无效预览产生结构化统计 | [配置事件](../console.md#最近配置操作)只在管理员工作区提供计数与提交版本。[订阅测试](../../admin/events_test.go)覆盖上限、失败和权限撤回，双浏览器核对七次操作。相同位置的静态与动态记录只算一处。 |

MySQL 四写者竞争时，原 MAX 条件插入在三批压力测试中出现 6 次死锁。改为按[连续前驱版本](../config-storage.md)精确插入。十轮各十版、每版四写者，共 400 次竞争调用通过，另核对未来版本不能写入。三库及文件存储均通过。成功路径保持一条追加语句，读取事件不查询数据库。

## 草稿竞争与过期预览

2026-12-17，延续[控制面应用保护](#契约差异分组与预览)。原文件存储只对单个工作区加锁，两个工作区从同一版本并发保存，连续 3 次两个请求均成功但只留一份正文。现在用 gofrs/flock 对稳定的旁路锁文件加锁，覆盖读取、版本检查和替换。文件专项修复后连续 4 次通过，数据库写入仍复用原条件插入。

[发布保护测试](../../admin/workspace_test.go)覆盖 SQLite、PostgreSQL、MySQL 与文件存储，竞态检查通过。版本 0 竞争只接受一份草稿，另一请求返回 CONFIG_CONFLICT 和版本 1，正文匹配获胜者。预览后第二工作区保存版本 2，拒绝过期版本 1、错配来源和不存在的版本 3，发布头仍为 0。合法发布后从三库独立查询版本 3 的正文和来源 2。两个独立 Chromium 会话验证过期提示、已加载版本和摘要，发布后只执行新操作，旧全文被拒绝。浏览器测试使用同一个本地服务，未验证跨进程和网络文件系统。

工作区与目录重载的两个既有编译器专项在三库通过竞态检查，网关、OpenAPI 扩展与独立对照模块通过普通测试、竞态、vet 和构建。此项新增文件存储并发保护，不增加编译器来源、项目集成或 Directus 操作计数。严格 526/526 取自文件锁改动前的一轮。

## 契约差异分组与预览

2026-12-17，严格三库对照退出码 0。原文 27/526，显式改写 339/526，项目验收 526/526，新增 0、回退 0。与前批逐字节比较项目结果、332 条范围、59 条差异、215 条契约追踪和 44 条 AdventureWorks 记录，无变化。另按数据库、轨道、函数和状态比较普通断言 1,008 条，无变化。编译器未新增位置。

显式改写未通过的 187 项按[逐例契约](../../internal/graphjintest/contracts.tsv)的主因归组。每项只归入一组。另 28 项显式已通过，仍需项目增强断言。不得改写上游原文轨道或同时接受单对象与列表。

| 主因 | 库别用例数 | 项目验收 |
|---|---:|---|
| 根集合 66、扩展根 3、自省 3 | 72 | 按主键命中为单元素列表，无匹配为空列表。多行核对数量、顺序和字段。自省与实际一致 |
| 页长与分析模式 27、行游标 7 | 34 | 授权分区、每层页长、续页与作用域分别校验 |
| JSON 成员与更新 | 18 | 只公开登记成员，核对局部合并和实际写入 |
| 拒绝信息与读取错误 | 15 | 拒绝必须报错，核对公开错误、数据及 SQL 次数 |
| 标准指令 | 12 | 按标准 GraphQL 的指令与变量规则执行 |
| 服务端约束和冲突处理 | 12 | 只处理目标键冲突，核对数据库副作用 |
| 表函数 | 11 | 只读函数、参数、逐行 SQL 对照 |
| 聚合和分组 | 6 | 显式投影与分组规则 |
| 全文登记、地理点、数组外键、表达式 | 7 | 分别为 3、2、1、1 项，按登记全文、扩展类型和方言对照 |

服务层下一组按功能核对。控制面文件 92 条清单记录中，配置校验修复和预览发布保护合计 21 条，含同一行重复提取。上游[配置预览](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/control_plane_graphql_test.go#L1800-L1949)返回影响且不得改变生效版本，[应用保护](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/control_plane_graphql_test.go#L2256-L2323)检查预览编号、载荷和修订。项目预览为只读查询，发布指定已保存的草稿修订，不接收替换正文。本阶段已补充[预览编号约束](#预览编号与目录修订)。不能按 21 条全部通过计数。

[控制台](../console.md#已加载的注册文档)新增文档变更预览。仅选取文档差异时读取两个目录，按 SHA-256 建索引并保留目录顺序。三库与文件存储竞态专项核对无变化、同名替换、预览不改变生效实例。Chromium 重建自省 schema 校验请求，核对文档名称、变量、片段、完整摘要和发布后的按名主键查询结果。

## 文档配额与目录切换

2026-12-17，[服务层专项](../../internal/graphjintest/documents_test.go)核对 6 个来源位置，三库竞态与独立 SQL 通过。编译器位置与集成声明均未增加。

| 上游原预期 | 项目预期与差异 |
|---|---|
| [128、131、141、148 行](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L122-L155) 每位所有者的查询、片段、工作流共用两项额度，达到额度允许更新、停止自动学习 | 通用引擎按宿主选择的完整文档集计算操作和片段数。类型改为 Users，片段嵌入查询，重复全文去重。新增操作返回带上限的错误且无可用实例，拒绝执行未登记正文时零 SQL。替换前后分别只返回编号或编号和姓名的单元素列表。未实现自动学习或工作流共享配额 |
| [739、753 行](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L737-L768) 同输入复用目录，保存后新目录限本人 | 独立文档集分别核对公共、个人查询及跨集拒绝。[工作区专项](../../admin/schema_stream_test.go)在三库和文件存储验证未变更时复用目录，超额草稿发布被拒，版本 2 保持有效。后续版本 5 替换目录、摘要和可执行全文，旧全文被拒。目录按发布快照缓存，调用者归属由宿主选择 |

恢复测试首次读取失效配置的目录触发空指针。恢复实例改用回退引擎的空目录，修复发布仍可用。

## 外部发布与文档目录摘要

2026-12-17，对照 [GraphJin 服务层目录](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L576-L675) 第 593、619、633 行。上游按可配置的 64 字节限制返回截断内容并标记截断，外部写入和版本递增后通过轮询读取名称及摘要。项目的 loadedDocuments 只给管理端返回操作签名、片段和完整原文的 SHA-256，省略全部正文。未实现 NanoDB 的截断展示，保留为差异。

[外部发布专项](../../admin/schema_stream_test.go)在 PostgreSQL、MySQL、SQLite 数据库和文件版本存储通过竞态测试。另一个工作区保存带长中文注释的查询，副本目录在草稿期保持空列表。发布后副本自动刷新，原订阅收到版本 2、唯一操作名和精确摘要，完整原文可执行且返回空列表，缩短注释的文档被拒绝。按项目约定由工作区发布版本，并未通过任意数据库写入自动开放文档。仅增强服务层测试，未增加集成或编译器通过数。

## 文档集隔离与跨库重启

2026-12-17，本批新增核对 10 个服务层位置，编译器位置计数不变。

| 来源 | 上游预期 | 项目验收与理由 |
|---|---|---|
| [个人保存查询](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L171-L195) 第 173、176 行 | 同名查询在所有者身份下覆盖全局版，分别含 Bob 或 Alice | 宿主先选[文档集](../operations.md#按名称执行已登记操作)，避免由请求指定所有者。三库直接执行两份原文，分别两次按独立 SQL 严格比较仅含编号 2 和 Bob 或编号 1 和 Alice 的列表，每次一条 SQL。提交对方正文时返回 unregistered document、空数据和零 SQL。未实现用户自动保存和配额 |
| [保存片段](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L274-L299) 第 276、279、292 行 | 从保存的片段补全查询，拒绝越界导入 | 项目只登记完整文档，类型按命名规则使用 Users。片段缺失时构建失败，宿主合并已选片段后精确返回 Bob 一行。导入注释没有文件读取能力，未登记的 bad_import 在两个文档集均被拒绝且零 SQL。未实现文件导入语法 |
| [调用者目录](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L326-L377) 第 328、331、334 行 | 个人目录可见自己的保存查询和片段，其他用户只见公共项 | 三库检查 RegisteredDocuments 中的操作名和片段集合，分开执行公共、个人文档，按 SQL 逐行核对两条记录及字段。未授权实例不得执行个人正文。第 350 行的工作流与完整目录查询未计入 |
| [目录页长](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/artifact_overlay_test.go#L457-L499) 第 475 行 | 默认页长 2，五个保存查询均能查到 | 用原文模板生成五个操作。三库逐一比对目录名称和源文档摘要，执行五次命名查询，各自严格等于独立 SQL 从三条记录取出的前两条。第 491 行 NanoDB 投影接口不计入 |
| [重开连接](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/cross_database_lock_test.go#L33-L97) 第 66 行 | 两库写入后关闭再打开工单库，15 秒内允许后续写入 | [网关专项](../../gateway/mutation_test.go)保持文档次序和列表返回，独立 SQL 比对两个库的提交值，连接池占用均为零。重开两个共享缓存文件，各自写入后回读。项目 sqlite3 及上游 modernc.org/sqlite v1.44.3 分别通过竞态测试，后者在临时模块副本与 Go overlay 中验证，未加入生产依赖。没有跨服务原子提交保证 |

三库竞态专项每库四组，包括个人保存查询、文档版本、长片段和目录。构建实例和派生文档集共用一套登记逻辑。受限实例拒绝空列表和额外文档。共享解析缓存，APQ 摘要仍须在各自实例登记。

Apple M1 Max 上的 [BenchmarkDocumentBinding](../../named_test.go) 使用 SQLite 单表和同一份查询。三轮重新建模耗时中位数 207748 ns，108675 B、1895 次分配。共享模型且解析缓存预热后为 498.3 ns，1168 B、9 次分配。仅比较文档集发布成本，未测查询执行提速。

三库严格对照 `--require-all` 退出码 0，项目契约 PostgreSQL 202/202、MySQL 和 SQLite 各 162/162。526 项结果、332 条范围、59 条差异、215 条契约追踪与 44 条 AdventureWorks 记录均与上批逐字节相同。1,008 条普通断言按数据库、轨道、函数和状态比较无变化，原文合计 27/526，显式改写 339/526。后续片段与目录页长的补测单独运行三库竞态，未重复计分。

根模块、网关与独立对照模块普通测试、竞态、vet 和构建通过。三库脚本首次把临时驱动对照文件当作 out 包源码而失败。将临时文件移出 Go 扫描范围后，复用已通过的控制台构建和其余根包结果，从 out 包继续跑完脚本其余测试、基准、构建和检查。临时替换未写入生产模块。

## 多跳聚合权限与字符原文

2026-12-17，三库竞态专项通过。以下增强编译器证据，不重复计入集成通过数。独立对照模块的普通测试、竞态、vet 和构建通过。引擎执行路径未变，沿用上批项目契约 526/526，新增 0、回退 0。

- [聚合路径](../../internal/graphjintest/compiler_test.go)在上游 TestExprRelCol 和 TestExprRelColMultiHop 基础上，每库补 4 个行范围和 3 个列拒绝组合。商品 4 可见、父级 3 隐藏、祖先 2 可见时，越过父级的计算必须为空。另分别限定顾客、用户和直接关联的商品。独立 SQL 把限制放在每一跳 LEFT JOIN 的 ON 内，核对四条采购记录的顺序、数值、空值和一条业务 SQL。拒绝商品价格或用户编号时要求 ErrFieldDenied、空数据和零 SQL。
- [字符文档](../../internal/graphjintest/literals_test.go)直接读取 graph/bom_test.go 的 6、15 行，psql/bom_dialects_test.go 的 9、10 行及 psql/string_escape_dialects_test.go 的 10、11、15 行。上游要求文档标记不影响编译，字符串内标记保留，等价转义生成相同 SQL。项目固定单行列表，单字符数据改用商品描述列，避免商品名最小长度约束改变上游字面量。每库 7 对文档同时比较独立 SQL 的完整结果、实际 SQL 文本和绑定参数。既有手写等价测试保留。

## 关联条件与窗口权限

2026-12-17，在[关系过滤与窗口分组](#关系过滤与窗口分组)的六份原始条件上增加行范围和列拒绝两组验证。三库 [TestReplay/windows](../../internal/graphjintest/window_test.go) 竞态专项通过。

- 子表仅允许编号 1 至 10。独立 SQL 在商品子查询中加上编号上限，原来的 17、17、18 条货主分别剩下 7、7、8 条。分组也分别剩下 7、7、8 组。每库 12 个受限组合各校验完整列表和双向续页，严格比较顺序、值、空值和每次一条 SQL。
- 子表禁止价格筛选。策略要求物理列 price 同时出现在 Filters 和 Fields。每库 12 个拒绝组合逐个核对 ErrFieldDenied、空数据和零数据 SQL，独立 OR 分支也不能绕过检查。

增强既有编译器位置，未增加集成声明。独立对照模块普通测试、竞态、vet 和构建通过，复用此前 526/526 严格集成证据。

## 关系过滤与窗口分组

2026-12-17，增强[上游关系条件](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/multi_operator_filter_test.go#L17-L24)第 17、18、21–24 行。上游比较紧凑条件与显式 AND 的 SQL 文本。[窗口专项](../../internal/graphjintest/window_test.go)直接提取六份原文的条件，在 users 上分别执行明细累计与按 phone 分组后的累计，独立 SQL 用子查询筛选货主，再计算有序窗口。

| 条件 | 预期明细 | 反例 |
|---|---:|---|
| 商品价格在闭区间 10 到 20 之间 | 17 行 | 货主 2 的两件商品分别为 9 和 21，不能合成一次命中 |
| 同一商品价格至少 10 且编号大于 1 | 17 行 | 货主 1 的商品分别只有一个条件成立，不能命中 |
| 上一条件或货主编号为 1 | 18 行 | 独立 OR 分支恢复货主 1，仍须排除没有命中的其他货主 |

货主 3 有多件商品命中。每组保留 10 个分组，逐行比较编号、累计值、组总和和顺序。每库新增 12 个组合，每个组合校验完整列表及双向续页，每次一条数据 SQL。PostgreSQL、MySQL、SQLite 的窗口专项均通过竞态检查，无回退。增强既有编译器位置，未新增集成声明或修改引擎，严格集成沿用上批 526/526 证据。

## 窗口计算前的多条件过滤

2026-12-17，增强[多条件过滤](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/multi_operator_filter_test.go#L9-L16)第 9、10、15、16 行。上游比较紧凑范围和显式 AND 的 SQL 文本。项目按自省声明窗口字段，[组合回放](../../internal/graphjintest/window_test.go)复用原始条件 AST，将同一条件应用到明细窗口与分组后的累计窗口。未更改上游文档。

100 条商品中，包含上下界得到 44 条，排除端点并与独立主键条件取并集得到 43 条。两种过滤各产生 8 个货主与时间分组。每库新增 8 个组合，各核对完整有序列表、向前和向后续页，每次一条数据 SQL。原生 SQL 在分组和窗口前筛选，再逐行核对主键、数值、空值和顺序。首次 MySQL 对照中 FLOAT(7,1) 的 AVG 经文本协议读取为 13.33333，影响循环小数。沿用累计平均值对照的 DECIMAL(24,12) 输入精度，保留原有 1e-6 误差上限，未调整引擎计算。三库窗口竞态专项通过。

上述组合增强已有编译器位置，无新增集成声明。复用上批严格对照 526/526。[提及显示](23-directus.md#评论提及)新增 2 个浏览器场景，专项 60/60，无回退。未重跑完整浏览器矩阵，未增加 Directus 官方操作计数。

## 窗口边界和通知来源

2026-12-17，[上游窗口边界](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/window_frame_test.go#L8-L102)测试内部文本解析。项目按 [A 类窗口定义](08-aggregate.md#明细窗口)用 WindowFrame 指定端点，省略表示该端无界，零表示当前行，正负数表示后续与先前。未引入 SQL 文本入口。上游单端 12 FOLLOWING 的文本可解析，隐含结束位置为当前行时起点晚于终点，项目按非法范围拒绝。空白、大小写、等价简写和错误文本属于解析器差异，未计为独立执行能力。

[窗口测试](../../window_test.go)首次配置未登记求和列，构建按预期拒绝。补齐 Sums 后，TestWindowFrameBounds 和 TestWindowFields 在 PostgreSQL、MySQL、SQLite 通过竞态检查。各库新增一条 GraphQL 查询，单条数据 SQL 比较 9 个逐行窗口和 3 个按值窗口。同一租户 9 条记录，另一个租户的值 999 不参与计算。原生 SQL 逐行核对主键、空值、并列顺序和累计值。没有新增集成声明，保留上批 526/526 证据。

[通知来源](23-directus.md#通知收件箱)使用已有 GraphQL 关系投影，复用多态关系的链接生成逻辑。六组 Chromium 专项各 6 项，36/36。增强归档用例，独立 SQL 获取文章标题，点击列表链接，核对地址、文章、返回后的未读与已读状态及英文详情链接。手动发送、评论提及、实时撤权、批量账号策略、自省示例均通过。宿主普通测试、竞态、vet、构建和 CMS 前端构建通过。本批无专项回退，未重跑全量浏览器矩阵，Directus 官方操作计数不变。

### SQLite 单账号策略复测

M1 Max，示例宿主 BenchmarkAccountPolicies，文件 SQLite，账号和角色重复绑定同一批策略。每组 5 轮，每轮 200 ms，取中位数。对照仅用于测量，以相同的扫描逻辑移除账号分组。当前实现始终按租户和账号合并。示例使用 go-sqlite3 v1.14.53 的 `_stmt_cache_size=16`，上限按连接计算，未缓存身份或授权结果。EXPLAIN QUERY PLAN 在当前 SQL 启用和关闭缓存时相同。

| 场景 | 对照关闭 → 开启 ns/op | 当前关闭 → 开启 ns/op | 当前 allocs/op |
|---|---:|---:|---:|
| 无策略 | 598567 → 322938 | 631153 → 338147 | 61 → 58 |
| 32 条 | 642048 → 386860 | 711900 → 431979 | 77 → 74 |
| 32 个独立范围 | 724809 → 455890 | 789983 → 505734 | 650 → 647 |

重复执行的当前耗时降低约 36%–46%。同开缓存时，多账号分组仍比单账号对照慢约 5%–12%。保留隔离条件。该测量不代表冷启动、其他数据库或完整请求耗时。

## 聚合排序和文档目录

2026-12-17，集成项目契约 PostgreSQL 202/202、MySQL 与 SQLite 各 162/162，合计 526/526。对照上批逐条比较，无新增通过或回退。原文 27/526、显式改写 339/526，AdventureWorks 原文 1/22、显式 22/22。首次全量发现独立文档用例与集成表重名，改用带物理前缀的隔离表，公开名保持一致。专项和严格全量均已复验。其后管理端目录及文件说明单独跑三库竞态专项。

编译器分两批新增 6 和 7 个来源位置，均在三库通过。按语义分组，不计入集成或 Directus 操作通过数。

| 上游位置与原预期 | 项目契约、理由及验证 |
|---|---|
| [聚合排序](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/orderby_agg_test.go#L35-L111) 第 35、86、111 行，显式或隐式指标排序保持分组，普通列排序保持明细 | [编译器专项](../../internal/graphjintest/compiler_test.go)按名称分组，核对首名和总价，未选中指标时只返回四个名称。普通价格排序独立查前三条。用不同租户、重复值和空值验证各库 SQL 的顺序和投影。 |
| [列参数](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/column_agg_test.go#L89-L106) 第 89、94、106 行，lower 不属于聚合，未知列和禁用聚合应报错 | 公开字段由自省决定。逐项检查原文及对应的 lower、maxNope、只读列表未发布的 maxPrice 校验错误和零数据查询。 |
| [片段](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/catalog/build_test.go#L343-L383) 第 343、378、383 行和[保存查询](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/catalog/build_test.go#L683-L701) 第 683、701 行，按命名空间和名称列出定义，区分规范化查询与文件版本 | [文档目录专项](../../internal/graphjintest/documents_test.go)按宿主模块发布完整文档。上游保存名 users_by_id 映射为操作名 UsersById，数字参数声明为 `$id: ID!`。只使用 `users(id: $id)`，命中严格核对 `[记录]`，未命中核对 `[]`。片段类型为 Users，计数用 countId。独立 SQL 比较字段和总数，校验重复去除及包含空白和片段的原始文档摘要，供核对实际发布内容。 |
| [文件源](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/catalog/build_test.go#L982-L983) 两条例子分别列目录和用 inline_data 读正文 | [文件目录专项](../../internal/graphjintest/files_test.go)从自省取出小驼峰示例，键用 String! 变量，按选中字段读取正文。无索引只给按键示例。文件系统夹具逐项核对元数据、文本、Base64、打开次数和零业务 SQL。 |

[管理端](../../admin/schema_stream_test.go)核对 HTTP 和 SSE 的文档投影、重载、刷新和身份撤销。控制台 Chromium 联调使用 GraphQL.js 校验操作，保存草稿后生效清单不变，发布后核对签名、片段和 SHA-256，按名称执行并核对一条记录的列表。

[事务专项](../../write_relation_test.go)覆盖不同列组合、嵌套、冲突回读、实际插入、回调和后续根字段失败回滚。三库引擎和宿主回归通过。[评论提及](23-directus.md#评论提及)复用批量权限检查，所有身份拒绝时不查业务表。CMS 在 PostgreSQL、MySQL、SQLite 的内联和本地 S3 上各通过 186 项 Chromium 测试，共 1116 次。逐名比对保留每组原有 183 项，新增通知归档、手动发送、评论提及各六次，共增加 18 次，无回退。

性能自检采用 M1 Max 上 SQLite 短跑中位数。未注册回调时插入 50 个子项，耗时从 453109 到 469634 ns，带孙项从 643304 到 661401 ns，分配次数分别保持 3616 和 5067。各测 5 次，每次 150 ms。CMS 单账号策略 SQL 以同一扫描逻辑、去掉账号分区的版本作对照，基线 5 次、最终版 3 次，每次约 150–160 ms。

| 策略场景 | 基线 → 当前 ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| 无策略 | 603287 → 622465 | 5395 → 5867 | 61 |
| 32 条 | 646513 → 703259 | 5836 → 6287 | 77 |
| 分离范围 | 740093 → 797865 | 24763 → 25222 | 650 |

单账号耗时增加约 3%–9%。尝试 UNION ALL 时重复行导致 32 条场景分配次数升至 512，未采用。下一批复测单账号开销，保留租户条件和重复规则合并，继续按分析查询语义核对未覆盖位置。

## 注册文档版本

2026-12-17，[文档版本专项](../../internal/graphjintest/documents_test.go)在三个临时库通过竞态检查。新增 7 个编译器来源位置，无回退。仅增加对照测试，复用上一批引擎、集成和 CMS 结果。未增加 Directus 官方操作计数。

| 上游原预期 | 项目契约与理由 |
|---|---|
| [allow_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/allow/allow_test.go#L68-L144) 第 70–72 行按名读取默认查询、店铺查询和片段，第 115、130 行同名替换后清缓存 | [H04](19-permission.md#h04) 由宿主选择命名空间，按自省使用 Users 类型，片段随操作一起注册。重建不可变实例后同名查询从商品变为用户，旧实例仍返回原商品。新实例拒绝旧正文、其他空间和带变量版本，逐次断言错误、空数据和零 SQL |
| [variables_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/allow/variables_test.go) 第 16、58 行替换时清理变量元数据、无元数据时不生成旁文件 | 变量声明随文档版本发布，宿主不另存 JSON。逐版检查两个命名空间只有两份 gql 文件。带必填 ID 的版本分别核对单元素列表、空列表，替换后无参可读。每次读取一条 SQL，期望取自独立 SQL。未复刻上游文件缓存及 ActionJSON 格式 |

### 长片段和跨版本引用

[上游第 44、53 行](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/allow/long_lines_test.go#L42-L57)要求文件加载器把导入的 70 KiB 单行片段原样拼接到查询之前。项目由宿主在发布时提供完整标准文档，沿用 [32 KiB 上限](../../internal/querylimit/limits.go)，不引入请求期文件加载。

[三库竞态专项](../../internal/graphjintest/documents_test.go)新增 2 个编译器来源位置。固定原文查询和换行，片段改用公开 Products 类型和主键别名，用空格将完整文档补至 32,768 字节。两个版本分别按名和全文执行，每次一条 SQL，对照独立 SQL 验证单元素列表和别名。换版后旧实例仍返回旧别名。32,769 字节和 70 KiB 两种完整文档均须构建失败，核对错误全文。首次测试遗漏原预期的前导换行，已按源文件补齐。没有复刻上游文件读取或非标准字段参数。仅修改测试，集成契约复用 526/526，新增 0、回退 0。

## 多角色授权与自省示例

2026-12-17，三库完整回归、竞态、静态检查和构建通过。固定上游严格脚本退出码 0。PostgreSQL 202/202、MySQL 和 SQLite 各 162/162，项目契约 526/526，新增 0、回退 0。逐字节比较项目结果、332 条范围、59 条差异、215 条契约跟踪及 44 条 AdventureWorks 结果，均与上批一致。原文 27/526，显式 339/526，两个通道共 1,052 项状态不变，仍按[契约原因](#订阅与外部计数回归)分组。

CMS 三库内联与本地 S3 的 Chromium 矩阵各 183/183，共 1,098 次。逐项比对六组名称，保留上批每组 182 项，新增自省示例校验各一次，无回退。PostgreSQL 与 MySQL 两种存储的四次宿主竞态检查通过。随后新增的[通知收件箱](23-directus.md#通知收件箱)另跑 30 次专项，未计入本轮全量矩阵。

编译器新增 16 个来源位置，其中 3 个角色条件随本批变更验证，另 13 个在全量脚本启动后通过独立三库竞态专项。下表不增加 SQL 集成分母。既有五个目录位置新增[从自省发现可执行示例](20-introspection.md#查询示例)的检查，只算增强。

| 上游原预期 | 项目契约、原因与证据 |
|---|---|
| [role_union_internal](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/role_union_internal_test.go#L14-L16) 三个过滤片段，同条件合并列，不同条件限制列 | [H01](19-permission.md#h01) 由宿主确定适用范围，引擎按公开名检查投影、排序、筛选和指标。空范围返回空列表，拒绝不执行 SQL。片段不等于完整角色语法 |
| [psql/mutate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/mutate_test.go) 两个带条件的 upsert、单根删除和两个别名删除 | [四处对照](../../internal/graphjintest/psql_write_test.go)按 M05 显式传主键，两种 where 均校验错误全文和零 SQL。去掉主键筛选后分别新增、更新并查库。删除核对每个根返回的列表和未涉及的行 |
| [psql/conflict_get](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/conflict_get_test.go) 两处文档按版本断言指定 SQL 片段，MySQL 上游拒绝 | [冲突回读](../../internal/graphjintest/qcode_conflict_test.go)使用 onConflict 和自省输入列表，三库都必须返回已有行，不能覆盖原值。独立 SQL 核对邮箱、名称、行数和子表。未声称实现 PostgreSQL 19 专用语法 |
| [queryshape/root](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/queryshape/root_test.go) 三个位置静态提取根字段、变量、排序、别名和嵌套 | [实际执行](../../internal/graphjintest/queryshape_test.go)用 @columns 检查结果路径。分组排序和双根文档各一条 SQL。主键变量按自省使用 ID，原 Int 声明拒绝且零 SQL。突变只改一行，无列扩展，残缺文档在 SQL 前失败。未提供独立的原文分析 API |
| [source_access](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/source_access_test.go) 四处位置要求账号过滤与预设、区分可见资源、身份覆盖变量，结果含 account_id | [账号对照](../../internal/graphjintest/source_access_test.go)租户列不对外公开，显式选取被拒。独立 SQL 核对可信身份下返回和写入的物理账号。匿名公共读取、仅管理员审计、缺少范围列的资源和受限表分别检查。公开错误不暴露库表名，自省中订单可写但不可删除 |

## 结果列与目录重载

2026-12-17，三库引擎回归、竞态、静态检查和构建通过。项目契约 526/526，新增 0、回退 0。PostgreSQL 202，MySQL 和 SQLite 各 162。与上批逐项比较，项目结果、332 条范围、59 条差异、215 条契约跟踪及 44 条 AdventureWorks 结果一致。原文 27/526，显式改写 339/526，两通道的 1,052 条断言状态不变。显式未通过的 187 项沿用[契约原因分组](#订阅与外部计数回归)。保留原文期望，项目表根的零行、单行和多行一律核对列表基数、内容和约定顺序。

CMS 三库内联与本地 S3 的 Chromium 回归各 182/182，共 1,092 项。逐项核对名称，无增减或回退。该矩阵覆盖仪表盘结果列，后续[流程位置调整](23-directus.md#文章手动触发)另计 18 项专项，未重复计入全量矩阵。Directus 官方操作通过数不变。

另以三库竞态专项核对 8 个来源位置，不计入 SQL 集成分母。后续追加的快照重载、空值和报表对照单独验证。

| 上游原预期 | 项目契约与验证 |
|---|---|
| [结果列](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/result_columns_test.go)三份文档从结果对象取投影信息 | 客户端通过自省发现 [@columns](20-introspection.md#查询结果列)。以授权后的真实响应路径描述结果，普通查询和突变不附加列说明。CMS 仪表盘一条查询取得指标及聚合名称 |
| [运行时快照](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/runtime_schema_snapshot_test.go#L182)重载后使用新的物理列名 | [目录恢复](20-introspection.md#物理目录恢复)保持公开名稳定，实例与目录同时切换，重载失败沿用上个实例。不计为 Snowflake 支持 |
| [空值写入](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/null_literal_dialects_test.go#L31-L32)断言生成 SQL 不得引用字符串 null | [写入对照](../../internal/graphjintest/psql_write_test.go)将 full_name 改为 fullName，更新和新增分别严格返回单元素列表，再直接查库断言 IS NULL、记录总数、邮箱及旁行。只计项目三库 |
| [数仓读取](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/warehouse_read_test.go#L38-L68)核对 Redshift、Databricks 的 SQL 片段、参数和只读行为 | [报表对照](../../internal/graphjintest/qcode_reporting_test.go)按金额列自省将 Float 改为 DatabaseNumber。选择 accountId 即按账户分组，按 sumAmount 排序并保留 revenue 响应别名。独立 SQL 核对金额下界、父级限制、并列名次和前三行。每项读取一条 SQL，只读拒绝核对错误且零 SQL。未验证上游两种数仓方言 |

## 集合动作与关联查询

2026-12-17，三库引擎回归与竞态通过。严格对照退出码 0，SQL 项目契约 PostgreSQL 202/202、MySQL 和 SQLite 各 162/162，合计 526/526，新增 0、回退 0。项目结果、332 条范围、59 条差异和 215 条契约跟踪表与上批逐字节一致。原文 27/526、显式改写 339/526，含 AdventureWorks 的 1,052 条断言状态未变。原文和显式轨道保留各自失败，按[项目契约](#项目契约验收)验收。

严格对照启动后追加三组专项。三库竞态通过，合计核对 13 个编译器位置和 1 个其他接口位置，不计入 SQL 集成分母。

| 上游预期 | 项目预期与依据 |
|---|---|
| [目录关联](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/catalog/table_links_test.go#L96-L155)的 5 份文档展示父名称、子列表和计数金额 | [查询对照](../../internal/graphjintest/table_links_test.go)仅按命名规则改为 mrrCents、countId 和 sumMrrCents。根结果均为列表，父关系为对象。独立 SQL 验证每个父项各自的前五条、单条、空列表，全部七项的计数与总额。每份文档只发一条数据 SQL。自动生成表卡片、自关联及歧义关系的展示取舍仍未验收。 |
| [完整过滤值](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/role_filter_complete_dialects_test.go)要求角色加载拒绝缺右括号或连续两个值，接受完整条件和查询 | [作用域对照](../../internal/graphjintest/qcode_scope_test.go)保留第 11 行两个独立片段。项目策略接收类型化 Grant，不引入字符串角色配置。原片段放入完整 where 文档，语法错误时无数据、零 SQL。合法 where 和无条件查询加 Grant.Match 分别与主键等于 1 的 SQL 列表逐项比较。 |
| [多步突变](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/linear_test.go)按方言断言生成键捕获、显式键、删除与更新别名的 SQL 文本 | [写入对照](../../internal/graphjintest/psql_write_test.go)复用事务，验证两次嵌套新增后的父子键、字段与空值，显式键 2001 的金额和描述，以及两个删除和两个更新别名各自完整的单元素列表。删除后立即用 SQL 核对零行，再允许后续序列分配。变量使用自省类型。第 266 行归 other-surface，其余 4 处为 compiler。只验证三库业务结果，未验证 MSSQL 或 MariaDB。 |

首次写入专项中 PostgreSQL 在删除后重新分配了相同编号，已把零行检查移至删除和新增之间。MySQL 首次专项未沿用严格脚本的 `parseTime=true`，日期回读格式不符。按严格脚本配置复测，保留原 UTC 时间断言。三库既有严格写入与新多步写入均通过。

[动作主键](../extensions.md#按主键检查动作目标)默认拒绝空选择，显式开放后仍验证权限，空选择不查目标表，200 个主键一次查完。三库专项见 [TestActionReadKeys](../../action_rows_test.go)。[手动流程](23-directus.md#文章手动触发)验证八个集合的自省、跨集合拒绝、空选择和纯确认。Directus 官方操作通过数不变。

本组多集合配置的 Chromium 矩阵在 SQLite、PostgreSQL、MySQL 的内联和本地 S3 六种环境各通过 182 项，合计 1,092/1,092。按名称和出现次数同上批对照，新增 0、缺失 0、回退 0。PostgreSQL 首次启动因 JSON 列不能登记为原生数组而失败，改用 TEXT[] 并在流程查询中转为 JSON，修复后两种存储均通过。后续纯确认和选择模式大小写校验单独验证，未将前一版全量矩阵计入新功能专项。纯确认专项使用独立构建目录，最终构建产物逐文件一致。

MySQL 内联浏览器后的 Go 测试初次有两项失败。TestRegistryOperation 依赖共享商品 1、2，无法读取所选商品，提前退出时遗留扩展，TestRegistryPackages 随后检测到安装数 1。改为自行插入两条本租户和一条其他租户的商品，登记失败清理，保留主键顺序、跨租户拒绝和安装数断言。MySQL、PostgreSQL 的 TestRegistryOperation、TestRegistryPackages 和 TestFlowPath 在独立库通过竞态复测。SQLite 示例宿主全包竞态通过。原汇总脚本保留 MySQL 内联后端失败并返回非零。修复后 PostgreSQL 内联、PostgreSQL 与 MySQL 的 S3 浏览器结束后，同一组后端竞态全部通过。未重跑 MySQL 内联全套。

## 订阅与外部计数回归

CMS 浏览器矩阵 **1,092/1,092**。SQLite、PostgreSQL、MySQL 各跑内联存储与本地 S3，每组 182 个不同名称的 Chromium 用例。逐组按测试名称及出现次数与上一批比较，新增 0、缺失 0、回退 0。[手动流程](23-directus.md#文章手动触发)在原两项测试中补强交互断言，12 次专项不再叠加。此矩阵使用订阅改动后的引擎及新版 CMS 组件。后续外部计数仅在可选 OpenAPI 包中启用，示例未登记此能力。

2026-12-17，订阅公共路径合并后，三库回归、竞态、静态检查及构建通过。固定基线严格对照退出码 0。project.tsv 526/526，新增 0、回退 0。coverage.tsv、differences.tsv 与 contract-trace.tsv 均同上一批，1,052 条原文和显式断言状态未变。按 187 条显式未通过结果的契约原因分组，统一根列表 66，分区与分析 27，登记 JSON 成员 15，标准指令 12，公开拒绝信息 9，只读表函数 8，其余 50。每项都有项目证据，没有以跳过替代通过。

| 编译器来源 | 位置数 | 验证结论 |
|---|---:|---|
| [federation_dispatch 与 federation](#apollo-子图与批量实体) | 12 | 子图发现、分派和按类型批量读取 |
| [system_subs](16-subscription.md#系统订阅与身份隔离) | 6 | 含重复文档和角色过滤片段，SQL 与外部列表均已验证续读 |
| [role_query_graphql](19-permission.md#角色查询与身份有效性) | 7 | 6 处对照，字符串匹配配置的初始化错误单列 |
| [repro_sub](16-subscription.md#积压消息、变量与关闭) | 4 | 游标、整组变量、角色与取消 |
| [managed_query_aggregate](08-aggregate.md#外部响应计数) | 3 | 原始三行、过滤、空值和计数 |

表内 32 处是本阶段核对的来源位置，不是独立功能数。后续角色、积压消息、外部计数按增量做三库专项，未把前一版的全量结果记在新专项名下。由真实自省用 GraphQL.js 重建客户端，外部计数和订阅文档校验通过，普通查询带 follow 校验失败。未完成范围包括[外围来源](#外围用例分组)、多列实体键、非 SQL 后端和全部页面交互。Directus 本批新增可选表单交互，官方操作通过数不变。

## 子图和自省回归

2026-12-17，三库回归和竞态、构建、静态检查通过。严格脚本返回 0，项目契约 526/526，PostgreSQL 202、MySQL 162、SQLite 162，新增 0、回退 0。两次 project.tsv、coverage.tsv、differences.tsv 一致。上游原文 27、显式 339，两通道合计 1,052 条状态未变。编译器和示例验证见下节。浏览器沿用前一批结果，本批没有新增 Directus 官方操作通过数。

## Apollo 子图与批量实体

2026-12-17，来源为固定版本 [federation_dispatch_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/federation_dispatch_test.go) 和 [federation_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/federation_test.go)。[编译器专项](../../internal/graphjintest/federation_test.go)读取两份文件中 7 + 5 个文档位置，三库竞态 3/3。包含相同查询、片段和故意无效的文档，不能算作十二项独立功能。

| 上游预期 | 项目契约和验证 |
|---|---|
| _service 包装 SDL，缓存结果，默认 v2.5，支持修改版本和键、标记字段 | [子图扩展](../gateway.md#apollo-子图)由宿主显式注册。按实例缓存真实自省生成的定义，仍逐次授权。验证默认键、v2.3、自定义唯一键、shareable、inaccessible 与多个 tag。未发布列、非唯一键、缺少授权或版本格式错误均在构建时拒绝 |
| _entities 明确返回未实现，无结果 | 项目通过真实查询读取。按类型批量执行，复用表选集和行列授权。五个引用只发两条 SQL，独立 SQL 核对值。重复引用保持位置，跨租户与缺失项分别返回 null。普通表根按主键无匹配仍严格返回空列表 |
| 字节扫描识别完整标记，其他查询交还普通编译器 | 使用 GraphQL 标准字段分派。普通名称按公开规则变为 serviceEntries、myService。含相似字样的别名正常执行。未声明的动作和不完整的片段仍按无效文档拒绝，无 SQL，无协议回调。上游仅做字节匹配的片段不作为可执行正例 |

[网关测试](../../gateway/subgraph_test.go)覆盖详情与列表范围交集、字段拒绝、别名、重复引用、内联输入和变量。以 GraphQL.js 从真实自省重建 schema 并校验文档。通过本地 Apollo Gateway 2.14.5 和第二个子图经 HTTP 联调，四个引用产生一次请求。原始 _entities 对第二个跨租户位置返回 null。Apollo 合并后保留另一个服务已给出的 ID，姓名为空。各服务必须独立校验能否提供该 ID。

三库临时 Go 测试覆盖文件给示例宿主注册文章、商品两个实体。验证管理员读取、编辑者拒绝、重复位置与不同租户，对照两表独立 SQL。Apollo 组合库将 CMS 真实 SDL 与评价子图组合成功。首次 PostgreSQL 运行用错库名，示例在初始化前拒绝，换用隔离的 cms_e2e 库后通过。临时测试没有改变示例宿主的运行时依赖。三库 scripts/test.sh 通过，基准仅作单次冒烟。

范围限单列主键和已公开的单列唯一字符串或 ID 键。复合实体键、跨图依赖字段和完整路由器兼容性尚未验收。此批未新增 Directus 官方操作计数。

## 外部写入和错误提示回归

2026-12-17，固定版本三库严格脚本 `sh scripts/test-graphjin.sh --require-all` 返回 0。项目契约 PostgreSQL 202/202、MySQL 162/162、SQLite 162/162，合计 526/526，新增 0，回退 0。project、coverage、differences、AdventureWorks 四份报告与上一批逐字节一致。三份普通报告的 1,008 条断言状态一致，另有 AdventureWorks 44 条。原文 27/526，显式转换 339/526。七处错误提示文档已进入这次编译器执行，七处缓存文档属于后续专项，均不改变 SQL 集成分母。

同批 CMS Chromium 使用包含外部写入与错误提示变化的同一二进制。内联和本地 S3 分别运行 SQLite、PostgreSQL、MySQL，每组 182 条，共 1,092/1,092。逐组核对用例序号、名称和顺序与上一批相同，无回退。随后扩展既有[手动确认用例](23-directus.md#文章手动触发)，使用单独的前端和宿主构建跑六组专项，6/6，不算新增六个场景。日期改动未重新跑整套页面。

## 缓存版本和过期结果

[上游 swr_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/swr_test.go) 使用模拟缓存。2026-12-17，[TestSourceCacheRevision](../../internal/graphjintest/cache_scope_test.go)读取七处原文，三库竞态专项 3/3。真实写入前核对空列表，写入后用独立 SQL 读取主键并核对单元素列表，删除文件记录后核对空列表。SQLite 额外通过驱动回调区分业务读表与缓存命中。TestSourceCacheScope 同步通过，覆盖分区、拒绝、文档与变量。

| 上游原预期 | 项目预期与依据 |
|---|---|
| 84、115、170 行区分过期和有效结果，过期先返回旧数据并提交刷新 | SQL 缓存按引擎 Config.Revision 约定，写入提交后切换版本，首次读取即见新行，相同版本后续读取命中。不能以过期结果替代已提交变更 |
| 135 行匿名操作绕过缓存，157 行缺少后台刷新接口时不调度 | 缓存键根据实际 SQL、参数、授权和版本确定，无名文档与等价具名读取复用同一结果。版本空时连续两次都直接读取 |
| 202、234 行对文件片段附加前缀引用和硬过期时间 | 核对相同字段的 SQL 文件表读写及失效。没有验证文件系统监听、过期调度与上游后台刷新接口，保留为外围缺口 |

## 错误提示与公开范围

2026-12-17，[编译器专项](../../internal/graphjintest/hints_test.go)新增读取 [core/error_repair_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/error_repair_test.go) 六个函数中的七处文档。SQLite、PostgreSQL、MySQL 的 TestCompilerFieldHints 竞态检查 3/3。TestHiddenSourceTables 继续验证未发布表与不存在的表给出相同错误。没有扩大 SQL 集成分母或 Directus 计数。

| 上游原预期 | 项目预期与理由 |
|---|---|
| 缺表时保留错误并附 graphjin_repair，区分单个、多个和无候选 | 标准 GraphQL 错误保留位置、拼写建议，复用 availableFields 和 remaining。policies 提示 slaPolicies，ticket 必须同时列出 supportTickets 与 ticketEvents，warehouses 和 orders_aggregate 返回公开字段清单。拒绝时无数据、零 SQL |
| 限定名 app.accounts 提供修订后的文档 | 按公开名称约定拒绝点分根名，不自动改写执行。单独读取上游修订文档 accounts，按独立 SQL 的字符串主键严格核对单元素列表和一条 SQL |
| 为嵌套的 max 表达式建议先查最大值再过滤 | 上游原查询本身有效，诊断通过单独构造错误触发。先将原查询与独立 SQL 比较，再提交有问题的 createdAt 条件，断言完整两步提示、零 SQL 和无数据 |

首次执行发现 ticket 只有一个拼写建议。补充多个候选后，嵌套列 resolution 也匹配了派生计数列。现限定为查询根，原有嵌套列断言保持不变。上游的自动生成修订文档及独立诊断对象未实现。

[外部写入](#外部写入与自省)合并后，三库 scripts/test.sh 通过，包含引擎、管理、网关、示例宿主和扩展的竞态测试。基准仅运行一次作冒烟。后续错误提示变更单独执行上述专项。

[子图专项](#apollo-子图与批量实体)已核对 Apollo 子图发现、实体解析与普通查询分派。现有网关使用 Nautilus 组合，不能用跨服务查询成功替代子图协议验收。swr 的 SQL 读取行为见[缓存版本和过期结果](#缓存版本和过期结果)，现有 Revision 要求已提交变更切换版本，权限撤销后不能继续提供旧数据。

## 外部写入与自省

2026-12-17，以固定版本 [core/openapi_mutation_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/openapi_mutation_test.go) 的七个测试为来源，直接读取同版本 generic_mutations.yaml。[写入专项](../../extensions/openapi/mutation_test.go)通过本地 HTTPS 核对四种方法、路径、查询参数、请求体、关联标识和完整选集。扩展测试使用 SQLite，核心与网关另跑三库。以下差异只适用于[外部动作](../extensions.md#openapi-写入)，不改变表根的列表契约。

| 上游原预期 | 项目严格断言与依据 |
|---|---|
| RoundTripAndAuthorization 以 call JSON 输入，返回 ok、平铺字段和 response_json | 用可自省的路径参数、查询参数和 body。逐项核对 requestId、operationId、statusCode、data。避免同时暴露未选字段。保留未授权、输入错误均零请求。204 不公开 data |
| ReadOnlySource、ExposureIsRemovedOnReload、IntrospectionIsRoleScoped 按来源、重载和当前角色决定可见性 | 对照完整、只读、撤销一个操作的三份真实自省，撤销后验证无请求和无事件。角色专属实例由宿主构建。按[权限契约](19-permission.md)共享实例不随角色改写 schema。[HTTP 测试](../../extensions/openapi/mutation_test.go)验证只读与写入实例、无效重载保留旧操作、成功撤销后自省和调用同时失效，其他操作仍可见 |
| AliasAndRootIsolation 允许一个别名，拒绝重复或混写 | 引擎和网关执行前拒绝混写，直接查库核对原行，独占唯一连接时单独调用仍成功。禁止在外部 SQL 事务中调用 |
| CompletionEventIsSingleAndRedacted 记录来源、角色、状态、摘要等 | 每次请求核对一次完成回调，包含请求标识、状态、长度与摘要。覆盖 503、响应不符合约束及超过 4 MiB 的有效 JSON。相同写入重复提交时核对不同请求标识及实际次数。来源、角色、授权阶段和重试统计未按上游事件结构验收 |
| JSONNullSurvivesCompilerValueConversion 保留 null | 通过嵌套列表实际请求体区分 null、0 和未传字段，使用单独扩展规范 |

GraphQL.js 从真实自省重建客户端 schema，四个示例通过，选择未公开响应、写入只读字段、读取 204 的 data 均被拒绝。根模块与 admin 并行使用同一临时库时，MySQL 目录快照出现额外 labels 表。隔离重跑 admin 通过，分组回归沿用脚本的串行设置。

## 目录与流程分组回归

2026-12-17，固定 GraphJin v3.28.38 的严格对照返回 0，项目契约 526/526，新增 0，回退 0。project、coverage、differences 和 AdventureWorks 四份报告与上一批逐字节相同，普通断言 1,008 个状态也相同。原文 27/526，显式 339/526。后续补测的[窗口](#窗口指令与同名列)、[聚合选择](#聚合选择与实际权限)按编译器专项计，不追记为本轮严格脚本内的覆盖。

三库 scripts/test.sh 包含根模块、网关、示例宿主、独立扩展的竞态及构建检查，基准只运行一次作冒烟。根模块、网关、示例宿主和对照模块普通测试通过。后续新增已加载来源名单，另跑三库工作区竞态、网关测试及竞态、控制台构建、真实自省和 Chromium 设置页，均通过。

CMS 浏览器矩阵使用同一份示例二进制与前端构建。SQLite、PostgreSQL、MySQL 分别组合内联和本地 S3，共 6 组，每组 182 条，逐组比较用例名与顺序完全一致，1,092/1,092。相对上次每组新增手动流程确认表单 1 条，无回退。矩阵按执行次数计，不能折算为 1,092 个 Directus 功能。其余缺口仍按[官方操作和界面](23-directus.md)独立验收。

## 项目契约验收

[报告生成器](../../internal/graphjintest/coverage.py)在报告目录生成 contract-trace.tsv，按上游文件、函数、数据库列出原文、显式、项目三种结果，附原预期、项目预期、依据和实际执行的测试路径。固定基线登记 79 个函数，三库展开 215 行。显式通道中 116 次失败、55 次跳过、10 次仅负例、6 次拒绝和 28 次已通过均须有对应的项目专项。其余 311 次直接采用显式结果。复用完整报告，在临时副本删除 MySQL 的 Example_queryByID 证据后严格检查降为 161/162 并失败。换成其他测试路径时拒绝生成通过结论。

2026-12-16，固定 GraphJin v3.28.38 干净检出，执行 `sh scripts/test-graphjin.sh --require-all` 返回 0。项目契约 **526/526**，与 515 次通过时相比新增 11 次，原有 515 次均保留，适用范围没有变化。202 个函数中 79 个有[项目契约登记](../../internal/graphjintest/contracts.tsv)，对应 215 次三库专项检查，其余 311 次直接采用显式通道。两者互斥，不累加重复断言。含 AdventureWorks。

原文和显式仍有差异。比较 1,008 次普通断言和 44 次 AdventureWorks 断言，SQLite 原文 Example_queryWithAddAndRemoveDirective1 有一次从失败变为超时，复用同一测试二进制和新种子副本独立重跑，仍因 order_by 未按项目使用 orderBy 而失败。原超时记录保留，显式通道和项目结果均通过。

| 数据库 | 原文 | 显式 | 项目 | 失败 | 跳过 | 仅错误 | 未接受 |
|---|---:|---:|---:|---:|---:|---:|---:|
| PostgreSQL | 15/202 | 144/202 | 202/202 | 0 | 0 | 0 | 0 |
| MySQL | 6/162 | 99/162 | 162/162 | 0 | 0 | 0 | 0 |
| SQLite | 6/162 | 96/162 | 162/162 | 0 | 0 | 0 | 0 |

| 自首批 441 次以来 | 新增 | 独立验证 |
|---|---:|---|
| 分析模式 | 27 | 宿主选项、分区过滤、分组和每个父行的独立窗口 |
| PostgreSQL 函数 | 11 | 八个表函数场景和三个标量场景，保留原易变性拒绝断言 |
| JSON | 18 | 类型化对照列、排序分页、聚合与写后原文 |
| 其余读写 | 14 | 比率、歧义分组、双层游标、跨表游标拒绝、400 行轮询和输入校验 |
| [冲突写入](14-mutation.md#m06) | 9 | 三库竞态核对非目标约束失败、触发器、原行、六路竞争与持锁提交 |
| [空间查询](13-geo.md#g01) | 2 | SQLite 扩展实际执行矩形和半径条件，与 PostGIS 及上游输出一致 |
| [JSON 函数参数](09-function.md#x03) | 3 | PostgreSQL 只读副本与两个宿主适配的数据库函数，逐库核对参数与数字过滤 |
| 数组关联 | 1 | SQLite 核对持久化标签、分类键和五条子记录的顺序 |

三库引擎回归、四模块测试、竞态、vet、构建通过。基准仅单次冒烟。真实客户端重建 MySQL 自省并验证 CMS 布尔字段编辑、聚合及唯一键重试。目录快照升至格式 2。冲突写入阶段的浏览器矩阵六组各 160 项通过。

合入空间查询与表函数改动后，浏览器六组首轮通过 954/960 项。MySQL 两种存储的邀请测试和 PostgreSQL 内联存储的默认视图测试超时，残留的卡片视图又影响 3 项。默认视图测试现用 `finally` 清理自建视图。保留原超时与断言，用正式 CMS 目录构建，按存储模式降低并行度，三库内联与本地 S3 共 30/30 项专项通过，覆盖原 6 项及新增仪表盘批量操作。PostgreSQL 和 MySQL 四组宿主竞态测试通过。当时新增界面只做了专项验证。

随后合入 Unicode 转义修复，按存储分两批跑三库浏览器回归，数据库内联和本地 S3 六组各 161 项全过，共 966/966，包含仪表盘批量操作及商品名转义后跨会话刷新。随后新增的[仪表盘撤权](../cms.md#仪表盘共享)在六种配置分别做专项，6/6 通过。编辑者授权、撤权、重新授权，读者刷新时拦住已返回的指标，再次撤权后放行响应，面板和标题保持清空。正式构建 39 个文件与撤权专项的隔离输出逐字节一致。此项补测不计入前述整轮次数。

此结论只适用于固定的 SQL 集成范围。编译器独立语义、130 个其余测试声明、Directus 247 个操作与界面交互独立验收。不可从集成通过数推算这些范围的覆盖率。独立对照见[编译器文档与字面量](#编译器文档与字面量)。

### 首批登记

2026-12-16，按[对照规则](../graphjin-compatibility.md)统计。原文与显式通道保留上游预期，项目通道以已确认的设计为准。以下是 202 个函数在适用数据库上的 526 次验收。AdventureWorks 已计入 PostgreSQL。

| 数据库 | 原文 | 显式 | 项目 | 失败 | 跳过 | 仅错误 | 无输出断言 |
|---|---:|---:|---:|---:|---:|---:|---:|
| PostgreSQL | 15/202 | 144/202 | 178/202 | 14 | 3 | 5 | 2 |
| MySQL | 6/162 | 99/162 | 133/162 | 0 | 25 | 2 | 2 |
| SQLite | 6/162 | 96/162 | 130/162 | 0 | 27 | 3 | 2 |

[专项断言](../../internal/graphjintest/replay_test.go)复用相同版本的上游种子和独立 SQL。三批分别增加 60、24、18 次项目通过，无回退。共 441/526，通过数中 102 次来自已确认的契约调整。未修改上游源码和原断言。复用本轮严格对照，逐字节比较 `coverage.tsv` 和 `groups.tsv` 均一致。项目严格验收仍返回 1。只修改了测试和报告，沿用上轮引擎及 CMS 结果，未增加编译器或 Directus 覆盖。

1. 列表、聚合、类型名、指令、目录恢复和多别名写入共 20 项。按主键和复合键核对完整字段，未命中返回空列表，乱序传入 3、1、2 按主键升序返回。对照同时覆盖指令条件真假、空对象和事务内恢复。对象代替列表、重复行、顺序变化及 null 代替空列表均判错。
2. 嵌套更新、递归新增、当前账号和订阅共 8 项。逐行核对写入、外键和关联结果。订阅按帧验证，覆盖 99 个并存客户端和每次电话变化。
3. [登记文档](../../internal/graphjintest/documents_test.go)及[权限](../../internal/graphjintest/roles_test.go)共 6 项。同名异文与未知文档均在 SQL 前拒绝。聚合策略保留可读列正例，拒绝路径要求明确错误、无数据且零 SQL。停用账号只允许一次身份查询。删除一项证据后该项变成未运行，替换为其他测试路径时报错。

剩余 85 次中，55 次跳过优先核对分析模式和 JSON。14 次失败集中在 PostgreSQL，包括 8 次表函数声明、3 次标量函数、JSON 排序错误、JSON 合并和并发等待各一次。另有 10 次仅验证错误和 6 次无上游输出断言，需补正反例与数据库对照。不能将这些差异都归为引擎缺失。

## 编译器文档与字面量

2026-12-16，固定版本的 `core/internal/{graph,qcode,psql}` 顶层测试函数分别为 24、209、78，排除 `TestMain`。这些函数包含多个断言、其他数据库和内部实现检查，不能按函数数直接换算完成率。[专项](../../internal/graphjintest/literals_test.go)按根因分七组，三库竞态执行共 21/21 组通过。成功读取均断言完整列表及顺序和一条业务 SQL，拒绝用例断言错误、无数据和零 SQL。用例保留在固定上游目录，测试只在副本中绑定数据或调整公开拼写。

| 来源 | 上游预期 | 项目契约与依据 |
|---|---|---|
| graph/string_escape、psql/string_escape_dialects | 转义解码符合 JSON，等价字符生成相同 SQL | 原样检查反斜线、表情、音乐符号。上游商品名要求长度大于 1，入库对照统一加 X，比较 SQL、绑定值和独立读取的商品。单独代理项报错 |
| graph/exponent、psql/exponent_dialects | 保留三种指数写法的 SQL 文本，拒绝残缺数字 | 采用参数化 SQL，比较独立 SQL 的有序编号。含相等阈值和小数边界 |
| graph/fragment_forward、psql/fragment_forward_dialects、bom | 前向、后向与内联等价，未知和循环引用失败，标记不改变文档 | 使用 Products 类型，验证 SQL 与绑定参数相同。字符串内的 U+FEFF 仍是数据。上游 100 层链按[项目深度与展开预算](18-variable.md#片段与字面量)拒绝 |
| qcode/TestFragmentsCompile1–3 | 三种片段位置均能编译 | 数据库表 users 的类型为 Users，字段 fullName 和 createdAt。逐列核对实际记录、时间和空电话 |
| qcode/duplicate_selection | 重复表选择一律拒绝，别名和重复标量合法 | 按 V02 合并同参数选择，不同参数要求冲突错误并提示别名。原六份文档均核对，根级两别名和同一用户下两别名分别只查一次 |
| psql/variable_default_dialects、variable_default_storage | 单个浮点默认值和两个不共用存储的默认值 | 按 V01 和实时自省显式声明 ID 与数值类型。交替省略、覆盖、再次省略，严格核对空列表和非空列表 |
| graph/contextual_names、variable_default、complete_argument、psql/contextual_names_dialects | 关键字可作列名，上游还接受大写布尔、无类型变量及点分词法 | 真实 switches 表列 on、true、false 与 fragment 逐列比对，SQL 引用标识符。标准文档拒绝大写布尔、无类型变量、点分列名和未闭合或多余参数。片段名 true、false 合法，on 保留 |

本轮修复 gql-go 对成对 UTF-16 代理项逐个写入替换字符的问题。复用现有令牌扫描，对含 Unicode 转义且解码出现替换字符的普通字符串使用 Go 标准库 `jsontext`，缓存和登记仍按原文。CMS 编辑商品时发送转义字符，独立 SQL 和读者实时页面均核对真实字符。三库 `scripts/test.sh` 通过，基准仅单次冒烟。严格集成对照 526/526，新增 0、回退 0，项目报告与上一轮逐字节相同。原文 27/526，显式 339/526。SQLite 原文指令样例由超时变为明确拒绝旧参数，两个通道通过数均未改变。

词法检查小样本对照使用 Apple M1 Max、Go 1.27.4，在浏览器回归期间以相同短文档运行 200 毫秒 × 5，取中位数。无字符串的主键查询由 412 增至 458 ns，保持 128 B、10 次分配。含中文字符串的过滤由 509 增至 544 ns，保持 232 B、11 次分配。含代理对的过滤由 533 增至 798 ns，248 B、11 次分配增至 440 B、15 次分配，旧实现的解码结果错误。这里仅测令牌检查，缓存命中不经过该函数，不能据此推算端到端耗时。后续在空闲环境复核普通文档的冷解析开销。

后续对照见[文档登记、默认值与列权限](#文档登记、默认值与列权限)。尚未验证的内部存储、编译期诊断和其他方言不计通过。Directus 独立验收。

## 文档登记、默认值与列权限

2026-12-16，沿用上游 v3.28.38。[文档专项](../../internal/graphjintest/literals_test.go)新增三组，三库竞态检查共 9/9 组通过。[列权限专项](../../internal/graphjintest/column_policy_test.go)首批 16 份编译器文档，三库共 48/48 次通过，另验本表外键被拒绝。这些数字不并入 526 次项目集成验收。

| 上游原预期 | 项目预期和调整依据 |
|---|---|
| graph/TestOperationQueryText 只保存操作切片，保留前置注释，排除前后片段 | 按 V02 登记完整文档，保留片段以便按名称独立执行。五种布局都查首条用户，匿名操作用完整正文。删除前置注释或改变空白不再匹配 |
| graph/TestTypedVariableDefaults 可解析未用变量和整数列表默认值 | 按 V01 绑定真实 ID 列，未使用变量的原文在 SQL 前拒绝。列表和嵌套输入的省略、覆盖和恢复分别对照 SQL |
| graph/TestLexStringValueUnescapes、Test_lex_JSON、TestParseAllowsReservedWordsInStringValues 解码嵌套字符串和保留字 | 用商品描述保存完整文本，对照独立读取和 GraphQL 筛选返回值。双反斜线后跟 q 表示普通数据，单反斜线后跟 q 拒绝 |
| qcode/analytics_auth 按角色或受限列拒绝窗口分区及排序，允许使用 id 和 name | 上游商城种子库中 user_id 对应 owner_id。窗口指令映射为已登记的可自省字段，检查策略收到物理列 |
| qcode/orderby_auth 的普通、聚合及关联排序和 distinct 列白名单，column_agg 和 expr 的受限价格 | 依 H01、O02 把 users 映射为 owner，分组投影使用分组键或聚合值。聚合显式按编号分组。策略内部核对列名，客户端统一拒绝。允许的排序与分组对照三条乱序数据，禁止的查询不发 SQL |

[关联表达式](08-aggregate.md#多层数值引用)单独执行三库竞态专项。对照采购、商品、客户和用户四张表，独立 SQL 逐行检查一至三层结果，包含缺少外键和缺少上级时的 null。四层路径即使能在自省类型中逐层构造，仍受项目表达式深度限制。一对多关系允许在子集合上聚合，禁止直接作为标量参与父表公式。

排序配置新增 2 份上游样本，三库共 6/6 次通过。TestOrderByConfigVariantExemptFromAllowlist 允许开发者指定的排序绕过角色列白名单，TestOrderByConfigVariantBlockedColumn 仍禁止全局封锁列。按 O01 与 H01，项目使用[已登记文档的类型化排序变量](04-order.md#登记排序与权限)，禁止绕过任一层授权。选择种子库真实存在的未公开描述列验证全局限制，价格列验证角色限制。上游命名排序配置本身未引入。

### 文本数组关联

2026-12-16，psql/TestArrayColumnRelationshipPerDialect 原文在 PostgreSQL、MySQL、SQLite 和 MariaDB 断言数组展开 SQL 的片段。按 [B03](11-array.md#文本主键关联)，针对项目支持的三库比对实际行与独立 SQL，使用目标 slug 为主键，保留独立数值编号和名称。原文使用的 tags 与数组列重名，按命名约定拒绝构建，再用显式命名和查询别名保留响应键。首轮 PostgreSQL 和 MySQL 通过，SQLite 对 VARCHAR(32) 的类型匹配失败。复用统一列类型分类后 3/3 通过，新增 1、回退 0。额外运行三库数组竞态专项，验证写入、去重和跨租户替换失败后原值不变。未验证 MariaDB 或非主键目标。

## 外围用例分组

2026-12-17，严格对照退出码 0。三库 project.tsv 与上批相同，526/526，新增 0、回退 0。原文 27/526，显式 339/526，共 1,052 条历史断言状态无变化。[主键对照](../../internal/graphjintest/replay_test.go)单独验证单元素、空列表和三条记录的顺序及完整字段。702 个编译器位置仍按源码位置追踪，本批未增加编译器通过数。

按[清单](../../internal/graphjintest/baseline.tsv)中 inventory 的来源和函数划分 130 个外围声明。表中数量用于安排工作，部分专项通过不能计作整组通过。相同函数名按来源分别保留。

| 数量 | 根因或验证范围 | 进度与缺口 |
|---:|---|---|
| 68 | 其他数据库、模拟器与适配器 | BigQuery、ClickHouse、Databricks、Redshift、Snowflake、MSSQL 及 hostedemu。三库结果无法验证这些方言 |
| 18 | schema_diff | 优先覆盖共用规划器、物理约束、索引和多源隔离，见下文 |
| 11 | multidb | 已对照 SQL 单源、并发、变量、池和映射。MongoDB、上游配置格式未验收 |
| 11 | OpenAPI 及 RemoteAPI | 含 query_test.go 两个远端关联，见[远程 API 来源核对](#远程-api-来源核对)。列和关联通过 GraphQL 自省公开，上游独立元数据格式未验收 |
| 3 | fstable | 按键读取、混合查询与字段校验见[文件来源混合查询](#文件来源混合查询) |
| 3 | 代码索引、跨来源失效 | [代码索引和来源更新](#代码索引和来源更新)覆盖真实监听、引用和混合查询。按单个远程键失效和跨来源列引用已验证。宿主显式提供目录视图和索引 |
| 8 | 目录、发现、工作流 | AdventureWorks 准备与发现、catalog_control_plane、discovery、workflows。保留 GraphQL 业务入口，核对流程副作用 |
| 8 | 工具与宿主环境 | container_retry、core_test、dbint 和 mock，分别核对配置、角色、容器与测试入口 |

[多库对照](../../gateway/multidb_test.go)新增 PostgreSQL 的 full_name、email 和 SQLite 的 action、entity_type，按命名规范输出 fullName 和 entityType。两端逐列与独立 SQL 比较。三库竞态下同时持有每个上限为 1 的连接池的连接，逐个 Ping 成功。上游 events 位于 MongoDB，当前以 MySQL 验证三 SQL 源并发与隔离，保留原始后端缺口。

## 聚合选择与实际权限

2026-12-17，对照 [GraphJin queryshape 的 10 个文档](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/queryshape/aggregate_test.go#L8-L38)及额外的残缺文档。[三库专项](../../internal/graphjintest/queryshape_test.go)用当前租户两条、另一租户一条数据，独立 SQL 验证列表和聚合。每库 9 个成功输入各一条 SQL，7 次度量授权拒绝及 2 次文档校验失败均为零 SQL。

| 上游预期 | 项目契约与理由 |
|---|---|
| 行 13–19 对单字段、嵌套聚合、列参数和片段提取聚合操作，表达式只确定 sum，保留 sum_price 物理列前缀 | 按 [A01](08-aggregate.md) 使用单一平铺指标，复合运算用 aggregate(expr:)。校验 stats 收到实际度量列，包括乘二表达式引用的 mrr_cents 和具有前缀的 sum_price。保留结果别名与总行数 |
| 行 20 和 22 的操作名、别名、字符串与注释不会将普通读取变为聚合 | 仅触发 list，读取 mrr_cents，Measures 为空。核对按名称筛选的单元素列表和两行有序列表 |
| 行 21 的非聚合根嵌套 aggregate 不作为聚合证据，残缺文本解析失败 | 未声明的嵌套聚合形状按自省校验拒绝，两项均无授权回调及数据 |

## 窗口指令与同名列

2026-12-17，[上游 qcode 窗口用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/window_test.go)中的 15 个静态文档和 4 个动态测试函数分别核对。[三库对照](../../internal/graphjintest/window_test.go)复用已登记窗口字段、实际自省和独立 SQL。下表按测试输入计数，未增加 SQL 集成或 Directus 通过数。

| 上游原预期 | 按项目契约验证 |
|---|---|
| running、moving 和混合分组 3 份文档检查编译结构 | 沿用已有 3 例，按[明细窗口和分组窗口](08-aggregate.md#明细窗口)核对实际结果 |
| 三个循环动态构建无分区 sum、avg、count、min、max 和 previous、next、first、last、rank、denseRank、rowNumber | 新增 12 个展开输入，每项逐行比较 100 条记录，每次查询一条 SQL。取第 4 至 6 条分别验证正反游标。分区中的 user_id 对应上游商品种子的 owner_id，并列排名只用价格，行号和取值用主键打破并列 |
| 旧指令、SQL 形式参数、错误列名、聚合或帧参数等 11 份静态负例 | 客户端没有声明分析指令的入口，按公开字段命名后逐项核对未知指令或字段错误、无数据、零 SQL。字段和窗口定义的校验归[构建阶段](../../window_test.go)，未按上游的指令参数诊断文本计分 |
| 7 个内部函数名不能直接查询；有同名列时仍应解析为列 | 对未登记名称逐个核对拒绝及零 SQL。另建同名物理列，明确按小驼峰查询 2 条记录的全部 8 列，与独立 SQL 一致 |

MySQL 的独立查询首次返回 4.62712，GraphQL 为 4.627118644067797。对照 SQL 在求运行均值前将价格转为 DECIMAL(24,12)，保留原始误差阈值 0.000001。三库竞态专项通过，未修改引擎取值或引入旧指令。

## 目录行数和按需加载

对照 GraphJin TestDiscovery 的 TableIndex 和 RowCountsForSeededTables。[控制台](../console.md#表行数估计)通过已有 engineCatalog 根字段显示可空的行数估计。三库临时表各插入 100 行并执行 ANALYZE，核对返回值、字段别名、片段及独立 SQL 的 count(*)。SQLite 无统计时返回 null，增加仅包含 1 行的部分索引不影响整表估计。Chromium 实测 3 行和未知值两张表，GraphQL.js 通过自省校验目录查询。受权样本和重载通知见[目录样本与加载通知](#目录样本与加载通知)。

2026-12-17，新增 [NamespaceRollup](../../admin/workspace_test.go) 对照。GraphJin v3.28.38 tests/discovery_test.go 要求枚举非空数据库标识与命名空间，汇总表数大于零。项目以单个授权工作区的模块名标识目录，不公开物理连接。通过 [engineNamespace 和 engineCatalog](../console.md#目录汇总和分页) 严格核对两个目录项、分两页依序返回 console_next 与 console_probes、末页为空、分析后单表有估计。越权、错误模块、负偏移和零页长均拒绝。SQLite、PostgreSQL、MySQL 独立查询各自系统目录并通过竞态专项。100 张表取 2 项时列和外键各调用 2 次，唯一键批量读取 1 次。仍需取完整名称列表，行数与注释按库批量读取。Chromium 验证控制台和真实自省的分页文档。属于外围发现专项，SQL 集成与编译器分母不变。

[投影测试](../../admin/catalog_test.go)使用 100 张 SQLite 表。仅选名称或行数估计时，列、外键、唯一键的读取调用从 100、100、1 降至 0、0、0。行数统计独立按库读取。Apple M1 Max，GOMAXPROCS=2，三轮各 600 ms 中位数，原完整元数据读取与仅取名称分别为 5.410 ms、0.122 ms，386,648、33,361 B/op，8,183、336 次分配。此处只测表目录读取，不含估计、HTTP 或页面渲染。控制台资源配置仍需要完整列详情。

## 目录样本与加载通知

2026-12-17，对照 [GraphJin TestDiscovery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/discovery_test.go#L176-L299)。本批属于外围发现专项，不计入 202 个 SQL 集成函数或编译器计数。

| 上游预期 | 项目预期和调整依据 |
|---|---|
| EnrichmentForSeededTable 在多行表上得到数值统计及非空样本 | 按 P0 配置与业务权限分离。[三库种子专项](../../internal/graphjintest/analytics_test.go)仅允许商品 2、7、15，按编号升序取前两项。与独立 SQL 逐项核对编号、名称、价格及三条可见价格的计数、最小值、最大值与平均值。列表和聚合各一条 SQL，拒绝各零条。管理目录不返回行数据 |
| SchemaChange 在重载后收到非空摘要，Subscription 收到非空表列表 | 按 L01 与 I01 通过[已加载配置订阅](../console.md#订阅已加载配置)获取快照，禁用刷新时无订阅类型。摘要覆盖字段和参数坐标，另选 generation 识别相同坐标的重载。按工作区模块隔离 |
| Payload 与 JSONShapeRoundTrip 中表名非空且数据库标识保持一致 | 项目用模块名代替物理数据库名。目录查询按模块核对分页后的表名，已加载资源按版本验证。管理目录与业务样本不合并为单个全量载荷 |

[三库 HTTP SSE 竞态专项](../../admin/schema_stream_test.go)核对首帧、同版本重建摘要稳定、发布后副本刷新去除 secret 字段、撤权返回错误并关闭。另验 SQLite 文件版本存储、文档白名单拒绝未登记业务订阅。GraphQL.js 用真实自省验证订阅文档。组合网关的订阅传输和上游 Insights 另验。

[缓存专项](../../admin/workspace_test.go)对照 TestDiscovery/Caching 的重复读取结果一致。使用版本绑定的物理快照，占用池内唯一连接，连续两次获取已加载资源、目录摘要和分页列与注释。与实时目录逐字段比较，按静态快照契约严格要求 estimatedRows 为 null、estimatedTables 为 0。撤销权限后三个根字段逐一拒绝，整个过程连接池新增等待 0。SQLite 两种存储、PostgreSQL、MySQL 竞态均通过。

[网关工作区](../../gateway/workspace_test.go)对照 TestDiscovery/DatabaseNames 要求包含默认库。项目只展示宿主配置的逻辑来源，loadedSources 首项是本地模块，后续按发布时选择顺序排列。两份独立 SQLite 数据库验证，注册 crm 和 unused 后，仅 orders 已加载，草稿不生效，发布后严格返回 orders、crm。三库订阅另验本地来源列表。Chromium 打开控制台引擎设置确认名单，GraphQL.js 对真实自省校验查询和订阅。

## 关联授权与已发布表

[上游对照](../../internal/graphjintest/source_access_test.go)读取固定版本 core/source_access_related_test.go 的原 SQLite 数据和查询。核对 23 个查询位置，另用普通角色重放其中 5 个。固定承接 Inherit 的表与账户、邮箱条件，交叉检查两个父表取交集，同一父表开单人与经办人取并集。独立 SQL 验证可见发票 3 张、总金额 800。每次成功操作一条 SQL，授权拒绝时零条。下表只计编译器清单中的查询位置，辅助函数和规则字符串不计为已通过的操作。

| 上游预期 | 项目验收与理由 |
|---|---|
| 企业团队见账户 1、3，发票 1、3、4，付款 1、4。附加 or 不能扩大范围 | 保留原始行与顺序。按命名规范改写 orderBy 和 accountId，SQLite 整数比较值及返回的编号和聚合值按自省使用字符串 |
| 发票关闭继承后，所有发票可见，受限账户关联为 null | 仅发票关闭 Inherit。核对 6 张合计 2100、付款与订阅的独立范围，以及第 2 张发票的空关联 |
| 屏蔽发票时仍可读全部付款，屏蔽账户时仍可读全部发票 | H01 启用继承后父表拒绝必须中止子表查询。直接查询、计数及两条下游查询均要求 access denied、无数据、无业务 SQL |
| 隐藏表查询与物理缺表的错误、提示相同 | 按宿主发布范围构建普通和管理 schema。排除表与物理缺表的 GraphQL 错误逐字比较，同时验证可见表拼写提示、管理端客户读取、匿名访问拒绝和自省字段。未实现上游独立错误修复服务 |

core/source_access_hidden_test.go 的 12 个静态位置曾在 gql-go v0.16.0 下出现同一无效字段的提示顺序和候选集合不同。依赖排序时未同步移动距离，且并列项从 map 读取。六个模块统一使用 v0.17.0，按距离再按名字排序，两个专项各连续三轮竞态通过。保留完整错误消息相等断言。

## 角色过滤与冲突回读回归

2026-12-17，角色过滤及预设唯一键合并后，六模块普通、竞态、vet、构建和三库引擎脚本通过。GraphJin 严格对照的项目结果表与上轮逐字节相同，PostgreSQL 202/202、MySQL 162/162、SQLite 162/162，新增 0，回退 0。原文 27/526，显式改写 339/526，1,008 条状态未变。AdventureWorks 原文 1/22、显式改写 22/22，44 条状态未变。Chromium 在三库内联和本机 S3 兼容存储各通过 168 项，合计 1,008/1,008，新增 0，回退 0。

此后新增的多边形配置未在 CMS 宿主启用。另跑六模块、三库引擎和 PostGIS G01，SQLite 预处理优化再跑 SQLite 竞态专项。GraphQL.js 验证实际自省、两份文档查询和变量。空间能力按下节独立验证，不将先前浏览器和集成结果记为多边形功能验收。

本轮编译器对照新增 65 个位置，其中空间 25、冲突回读 15、表达式与角色过滤 25。保留各节列出的项目差异，不能据此推导所有编译器用例或 Directus 247 个操作已完整对齐。

## 动作原值与跨页文件夹

2026-12-17。[TestActionTargetFields](../../action_rows_test.go) 在 PostgreSQL 18、MySQL 8.4.2、SQLite 验证主键降序、空原值、业务选项、租户隔离和选择冲突。禁止读取原值列时不发 SQL，合法选择只发一次查询。构建时拒绝未公开列、字段类型不一致和不完整映射。原有主键、补丁、层级专项在三库通过竞态检查。

[宿主](../../examples/cms/folders_test.go)在同一棵树上验证显式提交 201 项被拒绝、条件移动 201 项、先命中父节点的 202 项递归删除、201 项非递归删除后仅剩一个顶级节点。直接选择 1 项和 200 项移动仍为一次读取、一次更新。文件夹按层从叶到根处理，已删除的子项不会因保留内容产生额外移动事件。条件操作的锁定查询和动作的层级复核分开计数。

[浏览器](../../cms/tests/content.spec.ts)从真实自省重建客户端 schema，搜索 12 个文件夹，在每页 10 项时全部移动并删除，核对保留子项的新上级和其他租户的同名匹配项。数量不符、只读账号、其他租户的目的地和第二个根动作失败时独立 SQL 核对原记录。文档的 MoveMatching 与 DeleteMatching 另由 GraphQL.js 对真实示例自省验证。

[层级跨批回滚](../../hierarchy_test.go)另在三库开启竞态检查，选择前 201 个节点，指定第 201 个为目标上级。记录处理器确实发出一次更新，第二批因自指失败，GraphQL 返回单个错误且无数据。独立 SQL 确认全部 202 个节点仍在顶级。改用第 202 个作为上级后恰好执行两次更新，前 201 个均归属该节点。

CMS 构建和类型检查通过。SQLite、PostgreSQL、MySQL 分别使用内联和本机 S3 兼容存储，六组 Chromium 测试各通过 169 项，共 1,014 次。比对六份日志的用例名称与顺序一致。相对上一轮每组新增一项，未观察到回退。PostgreSQL 和 MySQL 两种存储模式的宿主竞态专项也全部通过。Directus 本批增加文件夹按条件移动与删除的验收证据，未对整个 Folders 分组或全部操作判定通过。

**选择开销**　Apple M1 Max，GOMAXPROCS=2，SQLite WAL，401 行，按主键上界查询。用临时 Go overlay 基准在同一事务预热后测三轮各 500 ms，处理器只计数。浏览器测试同时运行。下表为中位数，两个输入读取的数据量不同，仅衡量增加原值的成本。

| 行数 | 只读主键 | 主键和一个原值 | 数据查询次数 | 处理器调用次数 |
|---|---|---|---|---|
| 200 | 126 µs，32,536 B | 184 µs，111,675 B | 各一次 | 各一次 |
| 401 | 206 µs，58,035 B | 327 µs，217,503 B | 各一次 | 主键三次，原值一次 |

原值输入按行分配对象，内存随目标数增长。只有需要同时核对原值的动作才登记映射。后续优化先核对完整集合的峰值内存、递归重叠子树的读取量与目录层数对写入次数的影响。

六个 Go 模块的普通测试、竞态、vet 和构建通过。引擎三库回归 `GOFLAGS=-benchtime=1x sh scripts/test.sh` 通过。单次基准只用于检查可执行性。严格对照 `sh scripts/test-graphjin.sh --require-all` 通过，项目契约仍为 526/526，项目表逐字节一致。原文与显式通道合计 1,008 项状态未变，AdventureWorks 两通道 44 项状态未变。下面两项编译器专项单独执行，不增加集成计数。

## 字段候选与翻译批改

2026-12-17，游标与翻译批改批次通过六个 Go 模块的普通与竞态测试、vet、构建和三库引擎回归。集成项目契约 526/526，新增 0、回退 0。原文 27/526，显式 339/526，1,052 条状态不变。复用原始证据生成[差异分组](../graphjin-compatibility.md)，显式未通过的 187 项中统一根列表占 66 项，页长与分析模式 27 项，JSON 登记成员 15 项。187 项均有项目专项证据。报告副本删除一条 SQLite 主键查询证据后，严格检查返回非零并记录 not-run，恢复后项目表逐字节一致。

[远端游标](05-pagination.md#远端列表续页)补齐第 142 行。Apple M1 Max、SQLite、GOMAXPROCS=2，BenchmarkCursorPage 每轮 400 ms、三轮中位数。50 行均一条 SQL，抽取公共编解码前为 163222 ns、135782 B、1864 次分配。初版增加至 1964 次，复用位置值的字符串缓冲后为 159974 ns、133894 B、1715 次分配。该结果只描述本地基准。

[系统翻译](../cms.md#系统翻译)作为 CMS 示例复用 changes 和原值条件。三库 Chromium 专项选择三行只修改两行，外部写入第二行后，独立 SQL 核对第一行未变、第二行保留外部值、第三行未写入，页面仍显示两份草稿。刷新后重试核对一份两项补丁、导航译名和三条数据库记录。三库配合内联与 S3 兼容存储的六组 Chromium 各通过 170 项，合计 1,020/1,020，新增 6 次、回退 0。Directus 仍按 8 个翻译操作逐项验收，不增加操作数。

后续[编译器专项](../../internal/graphjintest/hints_test.go)新增 10 个源码位置。SQLite 改动前 4 个满足项目断言、6 个缺少提示。改动后三库均通过 10 个位置，另补齐远端第 132 行。远端 7 个位置及已隐藏表专项通过。校验失败不执行数据 SQL，合法列按独立 SQL 核对完整列表。此批只运行相关专项，未计入上面的集成或浏览器批次。

| 上游原预期 | 项目预期与理由 |
|---|---|
| [table_suggestion](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/table_suggestion_test.go) 推荐 sla_policies 或 support_tickets，聚合使用独立后缀根字段 | 保留校验错误和位置，候选只使用自省名 slaPolicies 和 supportTickets。聚合是表投影，不生成后缀入口。40 个根按名称取前 24 个并明确剩余 16 个 |
| [selected_column_hint](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/selected_column_hint_test.go) 建议 resolution_note，否则提示可用列 | 返回 resolutionNote。无唯一建议时按[公开字段](../operations.md)给出结构化列表，含已公开的计数和游标，未登记的 private_note 不出现 |

提示仅补充普通业务引擎首条未知字段错误，依赖当前 gql-go 标准错误文案。控制台不额外列举候选。关联目标附加条件见 [U172](#编译器关联写入与严格输入)。聚合比较见下文。复合主键按项目约定只读。

## 跨页条件写入与目录改名

2026-12-17，六个 Go 模块的普通测试、竞态、vet、构建和三库引擎脚本通过，基准只跑一次冒烟。严格对照项目表与上批逐字节一致，PostgreSQL 202/202、MySQL 和 SQLite 各 162/162，新增 0、回退 0。上游原文 27/526、显式改写 339/526，1,052 条历史状态不变。显式差异按[项目约定](../graphjin-compatibility.md)核对，保留上游原始预期。

[条件写入](14-mutation.md#更新和删除的行数检查)三库专项核对 201 条更新与删除，各一次目标查询和两次分批写入。计数不符或第二批违反约束时整笔撤销。CMS 用跨页改名验证。六组 Chromium 各通过 171 项，名称和顺序一致，共 1,026 次，比上批增加 6 次，无回退。PostgreSQL、MySQL 两种存储下的宿主竞态也通过。

随后增加的专项单独统计。

- [编译器比较](../../internal/graphjintest/qcode_access_test.go)复用 where_contract 第 44 行，新增来源 0。三库竞态验证六个比较符、五种聚合、无提示负例、原错误与零 SQL，成功查询与独立 MAX 结果一致。提示只处理无效的 where 字面量。
- [文件夹](21-cms.md#文件夹按条件操作)新增 CSV 父子批量创建、逐项改名、统一改名并移动三项。三库各用内联与 S3 存储验证这三项及四项关联回归。首次组合测试取错变量名，改为严格检查 expectedCount 等于 2 后重跑通过。独立 SQL 核对跨租户拒绝、旧位置冲突、目标成环及成功后的名称和父子关系。尚未对 174 项执行完整矩阵。
- [多表迁移](#物理结构迁移)后续单独验证。按条件同时移动和改名需要固定同一批目标，不能在改名后重新求值原筛选。上述证据均不代表 Directus 整组或全部编译器位置已通过。

## 文件列表与来源授权

2026-12-17，固定版本 v3.28.38。新增三库编译器专项，未改变上游原文和 SQL 集成分母。上批 526/526 与六组 CMS 浏览器结果仍是上一阶段的证据。本批不重复执行相同全量矩阵。

| 来源 | 上游预期 | 项目契约与验证 |
|---|---|---|
| [文件根 294、316、338、363](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/fstable_bridge_test.go#L294-L380) | key like a/% 倒序，id 返回对象，first 与独立根游标翻页 | [文件扩展](../extensions.md#文件列表和续读)使用字面 prefix 和键排序。key 命中只接受单元素列表，严格匹配 a/1.txt 和 b25l。limit 配合行 cursor，独立 SQL 对照 3、2 的倒序和字节数，以及 1、2 后续读 3。业务 SQL 零条，元数据打开零个文件，单文件打开一次 |
| [来源角色 362、365、373、376](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/source_access_grants_test.go#L360-L379) | 财务读取本账号 EMEA 金额，销售不可读金额，未命中角色保留账号范围，合并角色只能在全部可见行上读取共同字段 | [宿主策略对照](../../internal/graphjintest/source_access_test.go)使用 Tenant、Match 和字段授权。复用同一实例切换两个账号，交换角色顺序。成功各一条查询，金额投影、别名、过滤和排序未授权时均拒绝且零 SQL。上游错误包含字段名，按项目约定只返回 access denied，不泄露权限细节 |

文件和来源授权均在 SQLite、PostgreSQL、MySQL 临时库跑过竞态专项。四个文件查询和四个授权查询为新增对照位置，动态助手、重复方言及扩展边界不重复计数。用 graphql-js 根据真实自省分别重建单键与索引 schema，校验两段示例。单键源只允许 key，索引源可见分页、排序、前缀和行游标。另验跨权限、跨前缀和跨排序游标拒绝，删除边界文件后的定位，正反页、读取限额和缺失变量。未发现专项回退。

[BenchmarkFilePage](../../extensions/files/index_test.go) 在 Apple M1 Max 上查询已构建索引，固定前缀降序取 20 行，返回 key、size、cursor。每种规模三轮各 200 次，1,000 条的耗时中位数为 54.31 µs，100,000 条为 53.93 µs，均为 641 次分配、约 53.5 KB。未包含宿主构建索引和存储访问，不推算远端延迟。列表仍需宿主维护授权快照，未实现目录监听、远端写入或所有上游访问模式配置。

## 主键授权与跨服务突变

2026-12-17，GraphJin 固定版本的 SQL 集成项目契约 526/526，PostgreSQL 202、MySQL 和 SQLite 各 162。严格对照退出 0，项目表逐字节相同，新增 0、回退 0。原文 27、显式 339，含 AdventureWorks 两个通道共 1,052 条上游状态均无变化。以下编译器来源与 CMS 路径单独计数。

| 固定版本来源 | 上游预期 | 项目对照和三库实测 |
|---|---|---|
| [fstable_bridge](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/fstable_bridge_test.go#L600-L650) | where.key.eq 读取文件，文本和 Base64 同源，二进制 text 为 null | [文件根专项](../../internal/graphjintest/files_test.go)保留三份选集，按已登记的 key 参数读取。旧 where 文档校验失败，每份有效请求只打开一次，文件字节与独立读取严格比对。超限文件夹具独立创建目录，不再依赖其他子用例 |
| [null_literal](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/null_literal_test.go#L38-L55) | 插入和更新 null 保存 SQL NULL，字符串 null 保持文本 | [三份原始突变](../../internal/graphjintest/dynamic_test.go)逐次核对单元素列表、总行数和每列的 SQL 空值，动态循环不另计 |
| [watcher](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/watcher_test.go#L49-L71) | 改列后自动重新编译，结构不变时不再通知 | [两个字段查询](../../internal/graphjintest/dynamic_test.go)按配置版本显式发布，旧实例 Refresh 后才可见，重复刷新版本不变。full_name 只公开 fullName。未实现 DDL 自动监听，不计监听器通过 |
| [managed_query_cursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/managed_query_cursor_test.go#L80-L217) | 宿主返回乱序列表，引擎分页，隐藏排序字段缺失时报错，拒绝 last 和 before | [远端根专项](../../internal/graphjintest/remote_test.go)以 OpenAPI 声明 id 和 rank 必填。每次一条回环 HTTPS 请求，业务 SQL 为零。独立 SQL 核对两页、空尾页、过滤与偏移。沿用行 cursor 和 limit，拒绝 last，before 按项目契约成功回读上一页 |
| [nanodb_search](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/nanodb_search_test.go#L70-L189) | 搜索返回五行，hi 首位，变量分页不重复，偏移后为 lo、mid1 | [SQL 对照](../../internal/graphjintest/nano_test.go)使用全文索引和独立排名 SQL，文本标识按 code 排序，以 id 别名返回，内部整数键供 SQLite FTS5 使用。三页、末尾空列表、反向页和非法 last 均核对 |
| [nanodb_exec](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/nanodb_exec_test.go#L10-L61) | 未提供可信身份仅可见 global，有身份可见 global 和 mine | [四个读请求](../../internal/graphjintest/nano_test.go)分别验证相等和集合条件，授权只取上下文，独立 SQL 核对标题与顺序，每次一条查询。未运行 NanoDB 后端 |
| [cross_database_mutation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/cross_database_mutation_test.go#L78-L244) | 两库各自提交，编译失败不写，部分提交时说明结果，配置操作单独执行 | [网关专项](../../gateway/mutation_test.go)用 SQLite 备注库分别组合三种工单库。上游按服务次序先提交工单，项目按 GraphQL 根字段顺序，分别核对两种顺序、只读源、只读表、无效变量、非法输入、片段、别名、跳过和八路缓存复用。[控制台混写](../../gateway/workspace_test.go)拒绝后直接查业务行和发布版本 |

注册 [ReadKeys](../extensions.md#按主键检查动作目标) 的动作在引擎中一次查询锁定全部目标。三库竞态覆盖动作、列表、单键、联合行范围、字段和租户拒绝以及重复、非规范和不存在的键。200 个不同可见键逆序输入时一条查询，按输入顺序调用一次。201 个不同可见键不查询、不执行。[手动执行](../cms.md#手动执行流程)的三库专项逐库通过四条流程场景，独立 SQL 验证条件失败后无通知和记录，单条、批量成功后两份日志、收件人、选择顺序和草稿状态完全匹配。宿主操作模块还核对了手动触发上下文和同步返回的 JSON。未改变 Directus 247 项分母。

本批发现网关并行调度导致第一个插入失败时后续工单更新依然提交。改为[按顺序执行](../gateway.md#跨服务突变)，在调度前验证变量和服务分组，首个失败停止。没有分布式事务。三库完整脚本和严格集成通过，新增编译器用例在独立临时库与上游种子库分批验证。Apple M1 Max 单轮基准下，网关集合别名与单值别名均保持每操作一次 HTTP、两次 SQL。单轮仅验证调用次数，不推断耗时变化。

2026-12-17，六组 Chromium 回归全部通过。内联与 S3 两种模式分别连接 SQLite、PostgreSQL、MySQL，每组 181 个场景，合计 1,086 次。相比上批每组新增手动执行一条，回退 0。两种模式下 PostgreSQL 和 MySQL 宿主竞态均通过。CMS 构建和类型检查通过。用真实自省重建客户端 schema，验证八段文档中的 16 个操作。流程示例仍限手动选择文章。后续按文件列表与续读、来源访问授权、流程集合配置与确认表单分组处理。

## 流程输出键与物理名称

2026-12-17，前一阶段三库严格集成仍为 526/526，本批不改集成预期，不把上批完整矩阵算为本版本执行。新增 [GraphJin identifier_mapping](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/identifier_mapping_test.go#L37-L76) 四个编译器来源位置的[项目对照](../../internal/graphjintest/identifiers_test.go)。上游通过指令选择 schema，分别以 crm 和 customer 引用同一实体，要求物理标识不能串表。项目由宿主绑定物理表，公开单一名称。三库竞态核对 da.id、CRM.Id 的外键，互换 id 与 name 响应别名，聚合重命名，以及逐次新增、更新、删除后直接查询物理表和未修改行。初次测试把主键写入 Writable 被拒绝，按主键独立输入契约修正。PostgreSQL 另用 WithSchemas 在一条查询内同时读取 public.da 和 Archive.DA，公开名分别为 da 与 archivedDa。未运行上游仓库型数据库方言，不计入其方言通过数。

[CMS 专项](../../cms/tests/content.spec.ts)在三库各通过三条流程用例，再分别验证同名键时禁用保存和第五步数字引用。直接突变重名失败后 SQL 仍为原键。步骤 1 的命名使数字 1 不再可用，未命名的步骤 4 仍返回 39。另一条流程使用相同的 subtotal，首步引用其他流程输出只能得到 undefined。逐项比对触发动作、记录编号、目标状态及账号投影。清除键后查询历史仍保留原键。三库宿主竞态验证拒绝保留名及格式错误，201 步纯内置流程仍一次读图、一次写记录。流程注册与运行均留在样例宿主。

## 流程与只读授权阶段回归

2026-12-17，三库严格对照 `sh scripts/test-graphjin.sh --require-all` 返回 0。项目表逐字节不变，PostgreSQL 202/202，MySQL 和 SQLite 各 162/162，总计 526/526，新增 0、回退 0。另核对原文和显式两条通道共 1,052 条历史状态，仅 PostgreSQL 原文 Example_insertInlineBulk 由超时变为输入校验失败，显式与项目预期均通过。下节 12 处编译器来源独立记录，不计入这 526 项。

CMS 流程版本在临时 SQLite、PostgreSQL 18、MySQL 8.4.2，内联与 S3 六组分别通过 180/180，合计 1,080 项。相对 179 项版每组新增沙箱操作一项，原有场景无回退。浏览器使用接入流程和沙箱后的构建产物，之后添加的 ReadComparison 通过独立引擎与宿主测试验证。GraphQL.js 根据真实自省重建 schema，验证 6 段示例中的 13 个操作。CMS 构建、类型检查和 3 项搜索测试通过。

`GOFLAGS=-benchtime=1x sh scripts/test.sh` 退出码 0，包含三库竞态、控制台构建、可选模块和网关回归。一次基准只检查可执行性。根包、网关和 CMS 普通测试、对照模块 vet 和构建通过。宿主链接器报告重复的 `-lm`，构建成功。沙箱边界专项覆盖无结果的 Promise、过大输出、循环对象、未启用沙箱及非空权限请求。清空缓存后连续加载同一包三次，统计一次读取、零写入。没有把自写模块的结果记作公开市场任意扩展或 Directus 全部功能通过。

## 分页变量、复合路径与角色合并

2026-12-17，固定 GraphJin v3.28.38 新增 12 个编译器源码位置的项目对照。位置按来源文件和行号去重，动态模板只计一处。保留固定版本源码，不改变集成分母。所有结果只覆盖 SQLite、PostgreSQL 和 MySQL，不外推到 MariaDB。

| 上游来源和原预期 | 项目约定和原因 | 三库专项 |
|---|---|---|
| [qcode/limit_set](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/limit_set_test.go#L23-L25) 区分默认页长 20、显式 1、first 3 | [P01](05-pagination.md#p01) 由宿主配置默认页长。没有游标的取前 N 行只用 limit，按价格及主键稳定排序 | [compiler_pages](../../internal/graphjintest/analytics_test.go) 对照独立 SQL 的完整编号和顺序，每次查询一条 SQL |
| [qcode 分页变量](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/limit_variable_mysql_test.go#L27-L37) 在 MySQL 拒绝两种订阅变量，[psql](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/limit_variable_mysql_test.go#L14) 要求限制页长、不截断偏移 | 按实际自省声明变量，查询和订阅快照统一分页规则。验证 limit 50 被上限 20 裁剪，offset 27 不变 | 三库分别核对两条查询、两条订阅首帧与取消，连同上行 21/21 通过 |
| [psql/through_column](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/through_column_test.go#L40) 同组任一列都能指向同一复合关联 | 每条外键只公开一个自省字段。无需客户端指定物理列，不增加指令别名 | [shipment_paths](../../internal/graphjintest/compiler_test.go) 逐组用两列 LEFT JOIN 对照三条正向和反向路径，包含共享键分量、部分空键、反向空列表及多条排序。每组双根共一条 SQL |
| [qcode/role_union](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/role_union_test.go#L16-L35) 行范围并集，列权限交集 | 宿主选择身份与列权限，引擎用 [ReadComparison](../policy.md#只读比较) 和 MatchAny 组合价格大于 50 或名称匹配 a% | [TestCompilerUnionRole](../../internal/graphjintest/qcode_access_test.go) 三库核对边界、交集去重、空值和单角色价格。合并角色读取价格返回 access denied 且零 SQL |

[引擎回归](../../policy_set_test.go)三库检查租户和公共条件、父级继承、列表与计数共用一条 SQL、字面百分号、错误类型、拒绝写入与切换运算符后游标失效。CMS 的 [TestPolicies/stock](../../examples/cms/accounts_test.go) 对照已有低库存视图。后续单列跨 schema 的物理命名与其他方言，不按关键词命中推定覆盖。

## 流程分支与执行路径

2026-12-17，新增[流程分支浏览器专项](../../cms/tests/content.spec.ts)。三库用实际表单将入口 20 的拒绝目标设为 10，成功目标为 30。逐条比对收件人、执行记录的原始 JSON、按位置排序的 GraphQL 对象列表和按状态统计的 countRows。初次断言误把计数写成数字，按项目大整数契约改为严格比对字符串。编辑账号读取被拒绝。走到重复步骤或缺失目标后，独立 SQL 核对草稿未变、通知和运行记录均为零。切换为通知时清除条件分支。原线性回滚用例显式连接第一、二步，保留原来的副作用断言。

[长路径专项](../../examples/cms/flows_test.go)从 201 逆序执行到 1，核对实际位置、编号、操作和状态，统计流程回调内查询一次、写入一次。将末步连回入口再次执行，拒绝循环且不增加写入。未新增 GraphJin 编译器来源，本批对照集成结果沿用 526/526。首轮三库内联存储各 178/179。新增读者后，原断言漏了应收到通知的账号。改用提交前独立 SQL 读取全部在用收件人，保留两个种子账号断言，逐一检查实际收件人和重复数量。三库各复测 2/2，S3 三库各 179/179。此轮原始退出码为 1，单独复测未改写原始结果。

## 沙箱操作与输出映射

2026-12-17，[宿主专项](../../examples/cms/operation_test.go)以本地 HTTPS 注册表安装自写异步模块，清空编译缓存后从包表冷加载。独立 SQL 验证结果 14、停用后回滚、恢复后再次成功、卸载后回滚。未知操作写入被拒绝。每次调用隔离模块变量，缓存仅保留宿主自行编译的 16 个模块。执行流程的图查询同时取启用状态和包摘要，缓存命中不查询包体。

[浏览器专项](../../cms/tests/content.spec.ts)在隔离库预置自写包，经 GraphQL 编辑参数。三库各验证 19、引用上一步和步骤 1 得到 38、拒绝、引用步骤 2 得到 39，按顺序核对原始 JSON 和界面。macOS tar 额外填充影响压缩流，改用 Node gzip 压缩普通 tar。MySQL 命令行会转义引号，改为读取十六进制再解码。未降低包或 JSON 校验要求。三库均通过专项，未执行公开市场代码。运行时差异见[流程操作](23-directus.md#流程操作)。

## 扩展包存储与重装竞争

2026-12-17，新增 [S3 文件副本](../../examples/cms/objects.go)和[并发重装测试](../../examples/cms/packages_test.go)。原包仍由数据库事务保存。按文件流式上传时只在启用 S3 副本后再遍历一次压缩包。回收器每个租户共用一次列举和一次事务，仅存在对应候选时读取一列媒体引用或包摘要，查询数与包内文件数无关。

- 三库分别用本机隔离 S3 和真实公开市场跑 1 项 Chromium 联调。独立 curl 下载并用 tar 读取清单，与 S3 上的 package.json 逐字节核对。安装、禁用、重装、卸载和 SQL 摘要均通过。外部市场样本可能随时间变化。
- 三库回环 HTTPS 覆盖 S3 写入失败、后续动作失败留下的无引用文件、保留有效包、重装修复缺失文件、卸载回滚和成功后回收。SQLite 的媒体生命周期和采集竞争、PostgreSQL 和 MySQL 的采集竞争也通过。常规三库脚本已纳入 Registry 专项。
- PostgreSQL 和 MySQL 先无锁读取安装信息，下载后再上锁复核版本、扩展和摘要。两库内联及 S3 的竞态测试均验证暂停下载时另一连接可卸载，恢复后旧重装报错，数据库和存储均无残留。SQLite 使用即时写事务，网络等待仍占用写锁。内联两库浏览器各通过 4 项扩展专项。
- 本批仅变更 CMS 示例、回归脚本和文档。未改动 GraphJin 编译器或集成路径，沿用上一批项目 526/526 的结果。未重跑完整矩阵，专项无回退。下一步核对扩展运行时与流程操作接口，继续分开验收包安装与执行。

## 市场详情与包管理

2026-12-17，三库各通过 4 项扩展浏览器专项，新增 1 项验证版本切换、维护者、发布者与保留筛选。浏览器固定市场响应，文档通过真实自省校验。[宿主测试](../../examples/cms/packages_test.go)使用回环 HTTPS 和三库独立 SQL 核对原始字节、摘要、子项、拒绝路径、重装修复、卸载和事务回滚。[通用查询测试](../../extensions/openapi/source_test.go)核对未完成注册时不交付查询、参数、授权和响应校验。

六个 Go 模块普通、竞态、vet、构建与三库引擎脚本通过，基准为单次冒烟。严格对照项目结果表逐字节一致，526/526，新增 0、回退 0。上游原文 27/526，显式 339/526。1,052 条原始及显式断言中 PostgreSQL 原文 Example_insertInlineBulk 首次超时，独立副本复测仍因 full_name 不符合公开输入而失败，与前批一致，首次超时原因未证实。上游原文保留。三库显式回放该例均通过。无新增编译器来源。

随后新增 [OpenAPI 固定参数](../extensions.md#openapi-查询)，专项验证配置变更隔离、拒绝覆盖、授权所见值与实际 HTTP 参数。三库测试核对安装和重装数量边界、私有包表、管理员限制与回滚。版本提示按 11.17.4 切换。Markdown 独立按需加载，浏览器验证标题、链接、原始 HTML 展示与图片不自动加载。

扩展详情与包管理合并后，三库各测内联和本机 S3，Chromium 首轮 1,068/1,068。逐组核对 178 个名称与顺序完全相同，较 174 项矩阵每组新增 4 项，共增加 24 次通过，无回退。此轮没有启用公开市场联网用例。

在隔离副本检查后续增量。OpenAPI 和示例宿主普通、竞态、vet、构建与 CMS 类型检查通过。沙箱模式三库内联各 4 项，允许全部来源时三库 S3 各 4 项，均通过。数量上限另在三库各验证 1 项详情切换与宿主竞态。接入自定义注册表后，用回环 HTTPS 核对三库搜索、版本与下载路径前缀，错误信任模式、负数或超出 Int 范围的上限在启动时拒绝。SQLite 追加验证重复清单，即使第一份内容是 null 也拒绝。新增功能的专项结果与上面的完整回归分开统计。

临时 SQLite 联调公开市场，详情核对 3 个版本和 30 天下载数。三库分别运行 `CMS_TEST_REGISTRY=1` 启用的「真实市场安装」用例。Chromium 搜索 directus-extension-magnolia-dependency-checker，取消后包表为空，安装 1.0.2 和重装后分别核对独立下载的 SHA-256，重装保留禁用状态，卸载后包表和市场记录为空。该次联网验证不计入固定矩阵，未执行第三方代码。

## 固定动作目标与扩展管理

2026-12-17，[按条件更新后执行动作](14-mutation.md#按条件选择动作目标)复用普通表的写入策略。三库独立 labels 模型验证未启用时不接受 patch、缺数量和空补丁拒绝、更新权限单独拒绝、动作失败整批撤销，并核对仅一次回调所见的原值。201 行更新先读一次完整目标，再分两批各检查可写主键和更新，共 3 次查询、2 次写入。仅最后一行不可写时前 200 行也保持原值。文件夹先按名称匹配 201 项，组合改名后原条件不再成立，独立 SQL 核对 201 项名称和位置以及另一租户的原值。

此批六个 Go 模块普通、竞态、vet 和构建通过。三库引擎脚本通过，基准仅单次冒烟。GraphJin 严格对照项目表与前批逐字节一致，526/526，新增 0、回退 0。原文 27/526、显式 339/526，原始三库和 AdventureWorks 共 1,052 条断言状态不变。没有新增编译器来源。

Chromium 每组 174 项，三库各测内联与本机 S3。首轮 1,041/1,044，矩阵脚本退出码 1。内联 SQLite 权限概览在创建页面时超时，PostgreSQL 网址导入和 MySQL 恢复标签在请求阶段超时。三项各在原组合单独复测通过，未延长超时。逐组比对名称，补测后每组均覆盖同样的 174 项，较上批增加 18 次，未发现可复现的功能回退。PostgreSQL、MySQL 两种存储模式的宿主竞态均通过。首次超时的共同原因未证实。

随后接入[扩展管理](23-directus.md#扩展管理)，以下专项与 174 项矩阵分开记录。

- [OpenAPI](../../extensions/openapi/projection_test.go)三库竞态验证嵌套对象、数组、别名、字段省略与空值。独立 SQL 选出用户并按该主键访问 HTTPS 回环服务。三次不同条件查询及同一响应的多个别名总计两次 HTTP 请求（项目及版本各一次）。嵌套 writeOnly 和不可筛选对象在发出请求前拒绝。拒绝递归对象及无公开属性的对象。
- CMS 新增三项浏览器测试，内联每库四项、S3 每库六项，均含原有流程回归。核对可拆分与锁定的包、缺失配置清理、跨租户隔离、停用后送审回滚、恢复、市场翻页。PostgreSQL 首次子项更新失败，独立 PREPARE 复现两个参数的 CASE 被推断为文本，改用直接赋值并按子项状态选择更新范围。三库复测通过。示例宿主普通、竞态、vet、构建及 CMS 类型检查通过。177 项完整矩阵尚未执行。
- [市场查询](../../examples/cms/registry_test.go)经过本地 HTTPS 检查参数编码、权限、嵌套数据和错误路径，浏览器固定响应核对筛选与分页。另在 SQLite 宿主联调真实公开市场，显式 offset=0 返回 HTTP 500，参照上游首屏省略偏移后，在浏览器逐条比对当前 12 个名称与发布者并切换到下一页。此处只证明当次联调结果。注册表安装、重装、卸载和第三方运行时仍待实现。
- 通过真实自省和 GraphQL.js 校验已安装扩展、切换状态、市场搜索及四个目录操作示例，另核对 72 个规格 Case 和 202 个 SQL 来源。下一批核对市场版本、扩展详情、发布者和包生命周期。

## 操作头与远端根字段

[操作头专项](../../internal/graphjintest/catalog_test.go)对照固定上游 [graph/utils_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/graph/utils_test.go) 的 17 个文档位置，按原文检查操作类型、名称和唯一性。包含注释、关键字字段、无空格、下划线、前置与后置片段。命名查询替换为可执行投影后保留原操作名与片段位置，检查实际列表和一条 SQL。另两条纯注释样本不在文档清单中。上游要求识别失败，项目解析器得到空文档，由引擎选择操作时拒绝，返回准确错误且没有 SQL。

[远端专项](../../internal/graphjintest/remote_test.go)对照 [qcode/remote_toplevel_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/remote_toplevel_test.go)。三库真实 HTTPS 回环请求验证，按 7 个位置记录。第 132 行按[项目错误结构](#字段候选与翻译批改)验证候选列表。

| 上游行号 | 上游断言 | 项目验收 |
|---|---|---|
| 49、157 | 标记为远端，保留额外参数 | 按 OpenAPI 声明生成 actorId、page、verbose 并核对自省类型。检查实际参数、完整列表、一次 HTTP、零数据 SQL |
| 79 | 普通表不接受 actorId | 精确拒绝未知参数，零 SQL、零 HTTP |
| 95 | 默认允许透传未知远端字段 | 项目只公开可自省字段，精确拒绝 madeUpField。禁止隐式透传 |
| 146 | 允许合法字段别名 | 核对 file、url 的完整返回值和请求次数 |
| 132 | 未知字段报错并指出可用字段 | 拒绝 severity，保留公开类型和错误字段，扩展精确列出 cursor、key、url，未列出数量为 0。零 SQL、零 HTTP |
| 142 | 接受 __typename 和 policies_cursor | 原拼写拒绝。按[列表续页](05-pagination.md#远端列表续页)使用可自省的 cursor，检查 ApiPolicies 类型、正反页与空列表，每次一次 HTTP、零数据 SQL |

## 编译器关联写入与严格输入

2026-12-17，[TestCompilerProductWrites](../../internal/graphjintest/psql_write_test.go) 使用固定上游 [insert_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/insert_test.go)、[update_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/update_test.go) 和 [mutate_strict_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/mutate_strict_test.go)。下表 I、U、S 后为这三个文件的起始行号。前两个文件检查编译，不提供运行结果。项目根据原始数据、固定时钟和自省类型补充结果及独立 SQL 断言。测试使用独立表和显式策略，不推断上游角色的全部权限。

| 来源 | 上游输入或断言 | 项目契约与原因 |
|---|---|---|
| I9、23、42、57，U9、268 | 未声明变量，新增带未赋值 id，更新同时写 id 和 where，多根别名 | 声明类型并使用公开字段名。新增不传选择器，更新仅保留有效条件，原冲突组合零 SQL 拒绝。单条、双行和两个别名分别严格核对列表 |
| I72，U24 | 用户角色预设 | 由服务端固定归属，更新范围外返回空列表，另查两行确认未越界 |
| I86、127、159，U39、114 | 内嵌对象直接新增或修改，时间取 now | 按外键方向使用 insert、反向子列表或 related。固定 UTC 时间，核对采购、客户、商品和用户关联。采购例实际是两条外键，不能据此认定任意多对多写入完成 |
| I190、219、251、302，U143、242 | 从两端 connect，递归方向用 find | 正向单键 connect，反向 attach，子列表按稳定顺序核对。独立 SQL 检查实际归属 |
| I274 | 单值外键传两个目标 | 按外键基数拒绝数组，核对具体类型错误、零 SQL 和原表行数 |
| U172 | 同时给出目标 id 和邮箱 | 按 N01 拆为 connect 主键与 expected 邮箱等值条件。服务端约束与原值条件都通过才允许改绑。目标不匹配整批回滚，禁止筛选邮箱时严格返回 access denied |
| U198、219 | 两处实际都按单个 id 解绑 | 用旧外键和主键共同筛选后清空关联，旧值变化时严格返回空列表。不能计为数组解绑 |
| S39、45、52、78 | 未知标量、变量输入和对象键必须报错 | 用具体输入类型替代 json。校验失败须包含字段名和未知字段原因，只有一个错误，无数据且零 SQL |
| S58、68、73 | 普通新增、递归子记录和关联连接能编译 | 按 [N03](15-nested-mutation.md#n03) 展开父子编号，回读两行。独立核对全部记录、父键和连接对象 |

本次加强既有 U172，不重复计算源码位置。三库 [TestInsertInputPath](../../write_relation_test.go) 验证两个来源连接同一目标时一条锁定查询和一次批量写入，SQL 核对两行。两次期望冲突或新建关联后其他连接失败，原表行数不变。[CMS 分类访问规则](../../examples/cms/accounts_test.go)验证已改名目标与其他租户目标均不可用，SQL 逐次确认分类仍为 2，符合原值后改为 3。三库浏览器分类范围与订阅专项通过。引擎 10 组关联专项在三库竞态下通过，ProductWrites 30 个编译器位置无回退。本次为专项增量，完整回归仍以游标与翻译批改批次为准。Apple M1 Max、SQLite、GOMAXPROCS=2，BenchmarkChildInsert 每批 50 个父项，各含一个子项，三轮 300 ms 中位数 507204 ns、3615 次分配。每个子项再带一行时 719678 ns、5066 次分配。该基准未启用 expected，不据此推断条件连接性能。

三库竞态专项先覆盖 13 个位置，再增 7、3、7 个，最终 30 个位置均通过，已覆盖位置无回退。SQLite、PostgreSQL 18、MySQL 8.4.2 使用相同时间断言。临时 MySQL 脚本漏配 parseTime 时返回数据库原始时间文本，恢复与仓库严格脚本一致的 `parseTime=true` 后通过。未给断言添加备选格式。集成 526/526 沿用上轮结果，Directus 本批未新增验收项。

## 空间操作对照

2026-12-17，固定版 [qcode/geo_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/geo_test.go) 13 个、[psql/geo_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/geo_test.go) 12 个位置均已按项目契约执行。三库竞态专项按点和多边形分组，6/6 通过。原文主要检查编译和 SQL 生成，项目另核对有序完整列表与每次查询一条业务 SQL。新增 25 个编译器位置，集成与 Directus 数量不变。

| 上游原预期 | 项目映射与独立 SQL |
| --- | --- |
| [点与距离](../../internal/graphjintest/point_test.go)包含 st_dwithin、near、显式 SRID、英里和 JSON 变量 | 自省只公开经度、纬度和米数，支持 WGS84。1000、5000 米和 5 英里分别得到 1、2、4 行。复用同一文档修改半径，验证重新绑定。显式 4326 使用同一坐标系，不支持的单位或 SRID 不转换。 |
| 矩形 st_within 和距离结合名称前缀 | 矩形严格包含 4 行，边界点排除。名称以 San 开头且在 10 公里内共 3 行。独立 PostGIS 用 ST_Within、ST_Distance 和 LIKE。 |
| [区域与点](../../internal/graphjintest/polygon_test.go)的 st_contains、st_touches 和 st_covers | 取同一坐标，严格包含 2 行、仅接触 1 行、含边界 3 行。 |
| 区域与区域的 GeoJSON st_intersects、st_overlaps 和 st_coveredby | 直接转换源文档坐标，分别匹配 4、1、2 行，含完全重合、局部重叠、仅接壤、相离和完全在内。以五个原始 WKT 的 PostGIS 谓词核对。 |

上游 geom、boundary 为未限定形状的 geometry。项目分别使用显式点列和多边形列。两组测试按操作配置列类型，不承诺同一列可混存多种形状。没有用矩形近似任意区域。SQLite 另用[带孔区域](../../polygon_test.go)验证孔的内外和边界、无效存储、租户、过滤列拒绝及无效输入零条 SQL。GraphQL.js 从实际自省重建 schema，六个条件组合校验通过，缺纬度变量被拒绝。去掉 Polygon 配置后全部六个字段消失。

SQLite 扩展使用 simplefeatures v0.59.0 校验几何。对固定参数预处理时，Contains、Covers、CoveredBy、Touches 的 100 个网格样本分配次数下降，Intersects 和 Overlaps 保留直接计算路径。连接缓存只存预处理后的输入，记录仍逐行读取。[BenchmarkPolygon](../../polygon_test.go)在 Apple M1 Max、Go 1.27.4、GOMAXPROCS=2 下使用 100 个不同 GeoJSON 方格，按 coversPoint 连续查询编号 33。直接与优化版本交替各六次，每次 300 ms，中位数由 1.007 降到 0.790 ms，分配内存约从 445 KB 降至 337 KB，约从 10,781 降至 7,879 次分配，均为 1 SQL。同期存在其他回归负载，结果仅代表此数据和查询。

## 按宿主预设判断唯一键冲突

[固定上游用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/conflict_get_test.go)的 15 个位置已在三库运行[项目对照](../../internal/graphjintest/qcode_conflict_test.go)，按 M06 断言，不增加集成数量。复合主键写入仍有产品差异。

| 上游原预期 | 项目预期与理由 |
| --- | --- |
| 两种参数名都可用，声明邮箱预设后可自动判断唯一键 | 仅公开 onConflict，旧参数在校验阶段拒绝。已声明且可见的预设列由服务端提供。缺少预设时拒绝，冲突时用实际写入值定位，返回编号 1000 的原记录。 |
| 缺键或主键和邮箱同时出现都拒绝 | 缺键拒绝。显式主键优先，指定 1 时冲突返回原记录。省略主键时仍要求唯一候选。 |
| memberships 复合主键完整时允许新增，不完整时拒绝 | 依[复合主键只读约定](../transactions.md#复合外键)，启用 CompositeReads 后两种突变都在校验阶段拒绝。不能把可写的复合唯一键算作复合主键写入。 |
| 单项数组和嵌套输入均拒绝 | 标准 GraphQL 将单项和单元素列表归一，两项必须拒绝。主键冲突时不执行子记录新增，独立 SQL 确认子表仍为空。非新增操作、未知枚举和查询参数都必须拒绝。 |
| 返回受查询列和行策略限制 | 禁止读取名称时拒绝，允许字段但无可见行时返回空列表。最后用独立 SQL 核对总数、邮箱和原名。 |

[复合唯一键专项](../../conflict_test.go)在 PostgreSQL、MySQL 和 SQLite 各使用两个地区的相同编号。自省标记服务端提供的地区，插入和重试都只执行一次写入和一次授权回读。第三个地区撤销对唯一键列的过滤权限后拒绝，SQL 核对没有遗留第三行。

## 表达式与角色过滤

2026-12-17，三库竞态专项新增 25 个源码位置，覆盖 [expr_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/expr_test.go) 的 10 个 compiler 位置、1 个动态生成表达式的 review-fixture 位置及 [role_filter_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/role_filter_test.go) 的 14 个 compiler 位置。表达式的 211、263、326、389、471 已由列权限、关系聚合和条件聚合覆盖。本次同时复核共享 SQL 对照的筛选权限组，三个测试在三库共 9/9。未改上游和集成计分规则。

| 上游场景与预期 | 项目断言与理由 |
| --- | --- |
| [算术](../../internal/graphjintest/qcode_expression_test.go)允许简写和对象表达式，原生 sum_price 继续可用 | 用自省改写为显式表达式或 sumPrice。以 SUM(price*2) 和 SUM(price) 分别核对主键分组、按表达式别名降序、按用户分组。非数值列和未知排序别名必须点名具体字段，零条数据 SQL。 |
| 30 层乘法应报告深度或节点限制 | 保留原始生成次数。项目先报 document nesting exceeds 64，另测 13 层由表达式校验拒绝。两种错误都在 SQL 前返回。 |
| 开启缓存跟踪时全局聚合不得因主键而分组 | 关闭缓存和启用 Revision 时均只返回一行，核对完整列表。测试先固定修订号模拟缓存命中，插入第四行后保持 3 和 35，再更新修订号，对照 SQL 得到 4 和 42。生产环境每次可见写入都必须改变修订号。 |
| [角色配置](../../internal/graphjintest/qcode_scope_test.go)在 AddRole 拒绝不存在的表、列、未知操作及空分支 | 项目由宿主按请求返回类型化 Grant，不解析上游角色文本。未知字段、错放到标量位置的对象或集合、MatchAny 中的空分支在授权阶段拒绝。查询、更新、upsert 和删除均核对错误与零条 SQL，写入后复查原记录。 |
| 空 or、空 in 上游拒绝，可信变量和价格或名称条件允许 | 按既定权限契约，显式空 MatchAny 和空 IDSet 限定零行，严格断言空列表，不能退化为不限制。编号 2 仅见一行，价格大于 10 或名称为 x 命中 1、3。每次成功读取一条 SQL，对照独立查询。 |

[引擎回归](../../policy_set_test.go)另验证嵌套集合及自定义 SQL 标量。修复前，未知操作、空对象在 SQLite 都会尝试一条 SQL 后才失败。修复后在授权阶段报告 invalid access scope。CMS 在 Chromium 的三库内联存储各通过 8 项角色、策略、仪表盘和访问规则测试，24/24，回退 0。未增加 Directus 操作。

性能复核使用 Apple M1 Max、Go 1.27.4、GOMAXPROCS=2、SQLite，200 个团队与 10,000 条任务。BenchmarkInheritedItemAccess 首轮分开运行各五次，继承条件中位数从 21.81 升至 31.89 µs。改用预编译测试程序按旧、新、新、旧交替四轮，每次 400 ms，固定条件中位数从 17.58 变为 17.70 µs，继承条件从 26.48 变为 27.26 µs。每次分配分别保持 113 和 165 次。同期还有其他测试负载，无法据此断定稳定的耗时变化。

[关联公式](../../internal/graphjintest/compiler_test.go)另外还原动态拼接的 TestExprTerseDotNotation，带引号和不带引号的 products.price 都只在测试适配器内转换成 related。采购数量乘相关单价与独立左连接逐项相同，含空关联。三库竞态专项通过，动态拼接不重复计入静态位置。

## 关联排序与输入校验回归

2026-12-17，六模块普通测试、竞态、vet、构建和三库引擎脚本通过。基准单次运行仅用于检查。随后补强 ID 结果与订阅错误断言，根模块重跑对应竞态专项。对照模块在测试更新后再次完成普通测试、竞态、vet 和构建，另用独立临时库复核编译器写入、输入、外键、报表和列权限。

Chromium 在 PostgreSQL 18、MySQL 8.4.2 和 SQLite 各用内联和本机 S3 兼容存储执行 168 项，合计 1,008/1,008。比上轮增加一个关联列排序场景，共新增 6 次、回退 0。Directus 操作清单未新增通过项。严格对照和编译器统计分别见下两节。

## 筛选和排序的列权限

[三库专项](../../internal/graphjintest/qcode_access_test.go)新增 34 个源码位置。[where_auth](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/where_auth_test.go) 16 个，[orderby_auth](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/orderby_auth_test.go) 10 个，[where_contract](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/where_contract_test.go) 8 个。排序的 27、40、86、152、165、215、254、278、291 已在[列权限](../../internal/graphjintest/column_policy_test.go)验证，不重复计数。按项目契约验收，下表保留诊断差异。

| 上游预期 | 项目预期与理由 |
| --- | --- |
| 查询和更新响应中，投影、筛选、排序受相同列权限约束 | 按实际依赖检查价格列，包含条件投影、比较右值和嵌套商品。拒绝读取时零条 SQL。拒绝更新时逐行确认数据库未变，授权后核对用户和关联商品的完整有序列表，确认第二个用户未变。 |
| 宿主过滤可读隐藏的 user_id，客户端不可按此列过滤 | 用 Grant.Match 限定用户 1，可见商品 1 和 3。客户端显式筛选 userId 仍拒绝。禁读关联表或目标列时不能通过条件获知结果。 |
| 禁用函数或聚合时不能按结果排序，允许已授权的表达式别名 | 未登记的 sumPrice、关联 sumId 在自省类型校验阶段拒绝。登记后按两倍价格的聚合别名降序得到 2、3、1，撤销 price 后拒绝。仅按名称取首页不必授权显式读取主键。 |
| null 可直接写在列下，或使用正反相等和多种别名 | 六个位置只对照 isNull，含空值和非空值各一行，按独立 SQL 逐项检查。普通编号下界 10 的结果必须是空列表。 |
| 比较值嵌套 max 时，上游要求报错并建议先查询最大值再传回 | 项目严格断言 GraphQL 的 ID 类型及错误位置，零条 SQL。先降序取最大编号，再把实际结果传给 gte，对照 MAX 子查询。普通引擎在 extensions.hint 提供两步修复建议，保留原错误。 |

2026-12-17，集成严格对照 PostgreSQL 202/202、MySQL 162/162、SQLite 162/162。与上轮相比项目结果表逐字节一致，新增 0，回退 0。上游原文 27、显式改写 339 项通过，两个通道的 1,008 条断言状态均未变。AdventureWorks 原文 1/22、显式改写 22/22，44 条状态未变。后增编译器用例另跑三库竞态，不计入集成或 Directus。

## 外键路径与条件变量

固定版 [qcode_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/qcode_test.go) 有 47 个文档位置。370、398、425 已由[片段测试](../../internal/graphjintest/literals_test.go)覆盖。本组新增 44 个位置，其中 compiler 34 个，另有 7 个其他方言样本和 3 个待复核样本按项目语义验证。三库竞态专项 TestCompilerQCode 的 9 个子组全部通过。位置数不累加到集成用例或 Directus 操作数。

| 上游场景与预期 | 项目验收与理由 |
| --- | --- |
| [外键](../../internal/graphjintest/qcode_test.go)按目标表名查关联，也能直接过滤引用列 | 外键标量与关系分别公开。customerId 命中 1、3，productId 命中 2、3。关系内 userId 只访问当前表的列，跨层取 email 才访问用户表。检查独立 SQL、实际访问和撤权。 |
| 非 id 后缀键和两条边都指向同一张表 | orgKey 是标量，organization 是关系。srcNode、dstNode 与各自 Ref 关系分开，显式登记反向边。逐端点核对有序列表和空列表，禁止按名称猜测。 |
| 上游拒绝整组 where 变量 | 自省提供 UsersWhere。查询和订阅共用输入校验，未知字段和布尔 ID 拒绝。用户 6、空列表、用户 7 逐帧核对，调用方再改变量不影响已建立的订阅。 |
| [输入和写入](../../internal/graphjintest/qcode_input_test.go)用单数根名和隐式变量，部分插入允许返回禁读列 | 使用 products 与显式类型。插入返回值同样受读权限约束，拒绝时核对表未变化。授权后用独立 SQL 检查生成键、原值、空值和类型名。 |
| [报表](../../internal/graphjintest/qcode_reporting_test.go)使用隐式聚簇排序、隐藏排序列、去重和游标 | 21 行分成 20、1、0 条。价格相同按主键稳定排序，逐页检查投影、顺序和游标。仅验证三库对应语义，未验证 Snowflake 执行。 |
| 部分分区场景只警告或自动补时间范围 | 要求下界时缺失即拒绝，零 SQL。只有宿主明确授权才允许 unrestricted。无分区列的资源不公开此参数。SQLite 文本时间按字典序比较，两个日期下界用完整午夜时间，分别核对 gt 和 gte。日期短串与完整时间不保证等价。 |

[ID 回归](../../id_input_test.go)复现了布尔变量误命中文本主键的情况。统一校验后，错误值在执行前拒绝。Apple M1 Max、Go 1.27.4、GOMAXPROCS=2 下对 18 位 ID 单独测量，五次各 350 ms 的中位数，字符串由 4.87 变为 5.65 ns，json.Number 由 5.75 变为 29.58 ns，均为 0 B、0 次分配。额外成本来自检查整数格式。同期另有回归负载，此处只记录标量开销。

## 关联路径与查询文档

2026-12-17，[上游 psql/query_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/query_test.go) 的 47 个静态位置含一个基准文档。[关系专项](../../internal/graphjintest/query_relations_test.go)新增 43 个位置，直接关系及普通查询 34、集合与多态 7、作用域 2。其余 4 个去重分组位置沿用[上批对照](#依赖回归与编译器进度)。上游源码保持原样，只在测试侧转换公开名称、类型和输入。下表说明项目验收范围，不能据此推断所有上游 SQL 方言、告警和内部计划均已覆盖。

| 上游行为 | 项目预期及依据 |
|---|---|
| 按表名推断 user、users 和评论作者，按客户的账号筛选，按客户 vip 排序 | R01 只使用声明的 user、customer 和 commenter。独立 JOIN 核对结果为商品 3、4、1，负责人分别为空、2、2。重复作者评论只命中 1、3 各一次，无匹配返回空列表。客户或作者被拒时要求 access denied、无数据和零 SQL |
| 同一表对分别测试直接关系和多对多 | 分两份 schema 声明路径，避免复用直接外键冒充中间表。核对双向多对多、空集合、数组内重复键、JSON 行的缺失标签及多态目标缺行。PostgreSQL 用原生整数数组，MySQL 和 SQLite 测试文本内的 JSON 数组 |
| find 选择父或子，未显式规定深度 | 复用 walk，最多 16 层，排除起点。子节点 1、3 和孙节点 2 按项目默认主键 1、2、3 返回 |
| 匿名请求受限关联为空，me 使用受信身份 | 行授权限定匿名用户结果为空，即使传 user_id 也只能见到父行与空关联。me 独立只读，匿名请求被拒，两个已登录身份分别只得到自己的单元素列表 |
| 同时传 id 和 where，或以隐含条件限制时间分区 | 主键快捷入口与其他参数互斥，查询在 SQL 前拒绝。另外单独验证无权读取用户。时间分区不隐式注入滚动窗口，缺少边界时报错，显式提供 createdAt 下界后只返回 1 |
| first 和兄弟游标字段，按价格降序，给出裸游标 | P03 只公开行内 cursor，当前排序拒绝裸值。独立 SQL 按数据库默认空值顺序取四行，逐行用真实游标继续到空页。查询与订阅按主键各验证命中和未命中 |
| 搜索、重复布尔键、片段、条件指令与排序列投影 | 使用宿主声明的跨字段搜索，只核对字面子串及无命中。重复键在对照侧保留成布尔列表。核对四种片段位置及指令两分支。排序只返回选中的编号和名称，未验证 Snowflake 内部 SELECT 列表 |
| 包级基准和复杂参数包含范围、降序、去重 | 增加 19、20、21、27、28 五个边界样本。按价格取首行得 27、20，未去重得 27、20、21，核对嵌套用户和空头像。此处不计基准耗时 |

新增三组在 PostgreSQL、MySQL、SQLite 竞态专项 9/9 通过。多根、同表别名和嵌套查询核对完整结果及每份文档一条业务 SQL。另跑对照模块普通、竞态、vet、构建和两个受影响的授权专项。SQL 集成未增加用例，随后已完成[整组回归](#关联排序与输入校验回归)。

[CMS 关联列排序](../cms.md#筛选与排序)复用现有工作台自省响应与字段授权，不增加元数据请求。三库分别用内联和 S3 兼容存储，在 Chromium 上各运行 6 项，共 36/36，新增关联排序 6 次，回退 0。另在三库内联环境各运行 4 项关联条件、分类、授权及视图复核，共 12/12。新用例核对发出的嵌套 orderBy、独立 SQL 左连接的四行顺序、空关联位置、同分类价格降序、保存设置及刷新恢复。专项与[完整浏览器矩阵](#关联排序与输入校验回归)分开统计。

## 依赖回归与编译器进度

2026-12-17，gql-go v0.17.0 的六模块常规测试、竞态、vet、构建和三库引擎脚本通过。基准只跑一次作运行检查，不据此报告提速。Chromium 三库乘以内联和本机 S3 兼容存储，六组各 167 项，共 1,002/1,002，新增 0、回退 0。另有 PostgreSQL 和 MySQL 四组示例宿主竞态专项，涉及面板、账号、邀请、角色、策略、活动和文件夹。按 scripts/test-cms.sh 的当前选择另补跑四组遗漏的宿主竞态测试。每组均通过存储配额、文件替换、批量限制、活动变更与成员活动五项。对象清理仅在两个 S3 环境执行，内联环境跳过，共计 22 次通过。控制台另验统计值与未知值。浏览器次数只表示当前 CMS 样例回归，未新增 Directus 操作覆盖。

严格对照通过。项目契约 PostgreSQL 202、MySQL 162、SQLite 162，合计 526/526，与上批逐字节相同。原文 27/526、显式 339/526，普通 1,008 条和 AdventureWorks 44 条断言状态均无变化。后续仅改测试和文档，复用上述结果，单独运行新增专项和对照模块检查。

本组逐项核对 88 个编译器静态位置。关联授权 23、发布范围 12、缓存 18 使用上游 SQLite 场景。写入 15、聚合包装 16、重复值分组 4 在三库通过。分组来自 psql/query_test.go 的 distinctWithAggCount、distinctWithAggMultiple、distinctWithAggAndWhere、aggWithoutDistinct。上游检查生成 SQL 不按主键拆组，项目用带空价的 6 行独立分组对照，核对 4 组及过滤后的 2 组、顺序、列计数和最大值，每个文档一条业务 SQL。下一批按关系选路和嵌套筛选核对同文件其余来源，区分测试辅助片段、已有集成对照和新能力。尚无 702 个位置全部通过的结论。

## 查询缓存作用域

[SQLite 竞态专项](../../internal/graphjintest/cache_scope_test.go)取固定版本 core/cache_key_test.go 的 18 个文档位置。上游比较内部缓存键，项目按[缓存范围](../cache.md#缓存范围与容量)核对完整行、实际读取和拒绝结果。测试用 SQLite 驱动回调观察读表，不给生产路径增加计数器。user 和 users 保留各自公开名，显式区分内部资源名。变量按自省声明类型。

| 上游预期 | 项目验收与理由 |
|---|---|
| 同一请求稳定、投影或变量变化时隔离 | 同一授权、SQL 和绑定值下，空白差异、空变量与未传变量复用结果。改变投影或主键重新读表，切回原主键命中原结果 |
| 角色、身份、实例隔离 | 核对包含斜线、冒号和空格的三个分区，宿主将同值数字和字符串身份规范化。撤权返回 access denied 且无读表。两套数据库分别得到 1 和 9 |
| 持久化请求重复访问 | 经 HTTP 登记和仅摘要重放，核对数据与实际读表次数。保留 GraphQL 文档注册和查询结果缓存各自的职责 |

## 编译器写入与聚合约定

固定版本 [hasura_mutation_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/hasura_mutation_test.go) 有 15 个静态位置，另有两种运行时拼接的插入参数。[三库写入专项](../../internal/graphjintest/mutation_contract_test.go)逐字校验错误、空数据和零 SQL。每次写入或拒绝后独立执行按主键排序的全表读取，核对目标行与旁行。

| 上游预期 | 项目验收与理由 |
|---|---|
| insert_products 同时接受 object 和 objects，返回 returning | M01 仅公开 products 的 insert，批次返回列表。两个上游拼写都按未知根字段拒绝 |
| update_products_by_pk 返回单对象，条件更新和删除带 returning、affected_rows | M03、M04、M08 统一根字段。命中一行返回单元素列表，未命中返回空列表，降序更新逐项核对 3、1 和名称。仅需数量时选择 id 并核对完整列表长度。未提供单独的受影响行数响应字段 |
| 原生 update 不改写，十种错误输入拒绝并指出原因 | 原生文档直接执行。分别核对错误枚举、未知参数、主键与 where 冲突、错误字段、缺失或重复动作、表名拼错及插入带条件等。上游别名先在根字段被拒绝，再用项目字段逐项检查内部参数 |

固定版本 [hasura_aggregate_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/hasura_aggregate_test.go) 的 16 个位置在[聚合专项](../../internal/graphjintest/compiler_test.go)核对。三库均使用租户 A 的 6 行，隔离租户 B 的 999。上游包装与浅层聚合只在测试侧按自省展开。

| 上游预期 | 项目验收与理由 |
|---|---|
| stats 展开四个指标，浅层 count 和 min 展开两个 | A01 采用平铺指标和列表。价格至少 10 的 3 行合计 54、最大 25、最晚 1 月 3 日；全范围计数 6、最小 3、最晚 2 月 4 日。独立 SQL 含空价和边界值，成功查询各一条业务 SQL |
| 无主键时以非空列计数，仅有空列时报错。同名实体优先 | 两种缺主键表均拒绝注册。非空不足以保证唯一性。实体 events_aggregate 按命名规则公开为 eventsAggregate，实际返回编号 7 |
| 拒绝限定名、未知根、错误包装及八种不支持的形式 | 原文检查错误及零 SQL。按项目自省单独核对字段拼写提示、别名、去重计数、日期最大值和订阅首帧。原包装不增加入口，不提供 medianPrice，未复刻上游专用诊断文案 |

2026-12-17，上述写入和聚合专项各在三库竞态下通过。15 和 16 是编译器源码位置，动态拼接、补充边界、重复方言和拒绝路径均不增加 SQL 集成测试数。

## 远端响应与混合查询

[三库专项](../../extensions/openapi/projection_test.go)对照 TestOpenAPIRowJoinWhereNullsNonMatchingObject 和 Example_queryWithOpenAPITextResponse。上游非匹配对象返回 null，项目保留父列表及同一关联的未过滤别名。独立 SQL 确定首条主键。warningCount 为 2，阈值依次为 999、1、2，严格核对空值、完整对象、空值。上游文本字段按项目命名配置为 magentoVersion，保留 value 原文。三个请求合计两次 HTTPS。

[TestRemoteRevision](../../extensions/openapi/cache_test.go)覆盖 TestCombinedCacheInvalidationSources 的数据库、文件和远端部分。SQLite 行与文件分别修改后复用同一远端响应，远端换版本后重取。验证撤权、范围和语言隔离、无版本、过期响应、错误及并发别名。后续[代码索引和来源更新](#代码索引和来源更新)已补足监听和混合查询。见[远端结果缓存](../extensions.md#远端结果缓存)。

Apple M1 Max，GOMAXPROCS=2，SQLite 四行、两个不同远端键，本机 TLS，三轮各一秒中位数。单字段关闭缓存与预热后分别为 232 和 76 微秒，51,435 和 35,997 B/op，615 和 438 次分配。多别名分别为 283 和 107 微秒，76,561 和 61,103 B/op，852 和 675 次分配。两种查询均由 2 次 HTTP 降至 0 次。同期运行浏览器矩阵，延迟有波动，数据仅描述本地负载。

## 物理结构迁移

2026-12-17，参照 GraphJin v3.28.38 的 [schema_diff_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/schema_diff_test.go) 与 Directus 11.17.4 的 Schema 三项操作。现有 catalog.Version 快照保存列类型、是否有默认值、外键和无条件唯一索引，无法区分默认值 9 和 11。独立 [migrate 模块](../../extensions/migrate/migrate.go)使用 Atlas v1.4.0 的 Apache-2.0 Go 库，不在核心引入 HCL 依赖。操作入口和限制见[结构迁移](../extensions.md#结构迁移)。

| 对照 | 项目契约及证据 |
|---|---|
| schemaSnapshot | 返回物理表 HCL 和范围摘要。独立 SQL 建立目标表和约束，快照只含登记的 authors、books，不出现 untouched |
| schemaDiff | 以宿主登记版本代替直接提交迁移文本。扫描一次完整表目录，在内存中限定差异范围。管理范围内外分别增加列，旧计划均失效，范围外改动不改变局部快照 |
| schemaApply | 单独执行一个管理突变，核对计划摘要。三库验证新增、非空默认列、唯一索引和外键、已有数据保留、空计划重复执行、删除表与列后原始快照摘要复原 |
| 权限和失败 | 读写分别授权，拒绝范围外目标和多根应用。只读时自省无迁移突变。SQLite 和 PostgreSQL 构造重复键导致建索引失败，原快照不变。MySQL 预览标明非事务，不宣称可回滚 |

[三库测试](../../extensions/migrate/migrate_test.go)运行于 SQLite、PostgreSQL 18、MySQL 8.4.2 临时库。SQLite 改默认值触发表重建，外键检查切换须在事务外对同一连接执行，否则可能触发级联删除。验证父表已有行、子表引用和外键开关。回退测试还发现 SQLite 生成 DDL 丢失 VARCHAR(40) 的宽度，现规划前保留声明长度，再比对完整目标与回退快照。GraphQL.js 16.15.0 从 SQLite 真实自省重建 schema，三份操作文档校验 3/3。三库完整脚本及五模块测试、竞态、vet 和构建通过，基准为一次冒烟。

| 上游原预期 | 项目契约与验证理由 |
|---|---|
| TestSchemaDiff_NotNullColumn 要求非空列，MySQL 未断言实际拒绝 | [三库专项](../../extensions/migrate/migrate_test.go)在迁移后向必填标题插入 NULL，将既有评分更新为 NULL，均须失败。事务内删除父行后子表为空，回滚后恰好保留一本 Rainforest，关联的评分仍为 9 |
| TestSchemaDiff_Blocklist 上游跳过动态表过滤 | 项目按明确表清单管理。untouched 不得出现在快照，越界目标拒绝预览，独立查询验证该表原记录仍在。未将跳过计为上游成功 |
| TestSchemaDiff_MultipleTypes 同批创建带外键的两张表 | 用独立 SQL 创建 volumes 和 chapters，读取快照后删除两表，计划恰好包含两次建表。应用后摘要一致。核对实际关联、可空外键及空数值，拒绝孤立记录，写入后再次预览无变更 |
| TestSchemaDiff_DialectSpecific 核对引号、自增和 MySQL 存储引擎 | PostgreSQL 检查双引号与 BIGSERIAL，MySQL 检查反引号与 AUTO_INCREMENT，并从 information_schema 核对两表均为 InnoDB。SQLite 保留 Atlas 的反引号，上游用双引号。两表均检查 AUTOINCREMENT 和实际生成的编号，避免为 SQL 排版增加第二套生成器 |
| TestSchemaDiff_Destructive 关闭破坏性操作时跳过删除 | 版本未经宿主 AllowDrop 批准时拒绝整份计划。SQLite 复合修改可能重建表，跳过单条删除无法保证保留数据。获批后检查 dropsData 与实际删除结果 |
| TestSchemaDiff_SearchIndex 按方言创建搜索索引 | PostgreSQL GIN 与 MySQL FULLTEXT 建立后分别以独立 SQL 搜索 Rainforest，核对单条命中。未将 SQLite 算作同等实现 |
| 多库用例用数据库指令分派类型 | [来源枚举](../../extensions/migrate/sources_test.go)在自省中列出宿主登记的来源，避免客户端指定连接。两个 SQLite 和 PostgreSQL 同名表独立变更，结构相同也不能跨源复用计划摘要 |

2026-12-17，新增上述两处外围来源的项目专项，迁移模块普通、三库竞态、vet 和构建通过，无回退。编译器和集成分母不变。此组未直接回放全部 18 个声明，不计入 526 项 SQL 集成。尚缺完整类型矩阵、非 SQL 后端及 Directus 的 JSON/YAML 快照导入、跨方言强制比较、系统字段与界面交互。迁移应用不会自动重建业务引擎。

## 角色共享

示例宿主复用 MemberOf，两个租户隔离的成员关系分别匹配账号和直接分配的角色。沿用认证时的角色层级查询取出直接角色编号，不为每个仪表盘单独查角色。前端并发读取两份候选及当前名单，保存时把原值条件与两组 expectedIds 放在一个 GraphQL 突变。三库专项已验证读写、撤权、跨租户拒绝和并发冲突回滚。本阶段 Chromium 三库搭配内联和本机 S3 兼容存储，六组各通过 166 项，996/996，较上批新增 12 次。PostgreSQL 与 MySQL 两种存储的四组宿主竞态专项均通过。后续批量编辑按下一节单独验收。

## 批量成员替换

原先每个来源各生成一组三个变量及一个字段。选择 201 个仪表盘并同时保存读者和角色，402 个字段超过 32 KiB 文档上限。现在 [Many.Set](../many.md#保存一组标签) 只接受 changes，每组最多 200 个来源，组内不可重复。两份名单合计 4 个字段，连同 2 个范围更新字段一次提交。保留请求体、文档、授权及单集合数量限制。GraphQL.js 16.15.0 从实际 SQLite 自省重建 schema，两份公开示例与 CMS 变量写法校验 3/3。

[三库竞态专项](../../backend_test.go)每个来源 1 个目标，200 个来源共 3 次读，全部新增 1 次写，全部换目标 2 次写。独立 SQL 验证 200 对键和值。末条原集合不匹配时 3 次读、0 次写。空组、重复来源、201 个来源在发出数据 SQL 前失败。越权来源和目标均无写入。目标并集按 400 项分段加锁，增删按 200 对分段执行，存在回调时还须计算宿主写入。

Apple M1 Max，SQLite，GOMAXPROCS=2，事务内重复提交原值，每个来源一个相同目标，Go overlay 对照相同批量文档下逐条执行和合并执行。三轮各 600 ms 中位数，200 个来源从 600 次读取降到 3 次，9.54 ms 降到 1.27 ms，1,373,077 降到 493,741 B/op，32,239 降到 8,157 次分配。单来源读取仍为 3 次，59.5 到 63.8 微秒，11,133 到 10,606 B/op，202 到 203 次分配。同期运行回归，单条耗时有波动，未观察到稳定改善。

本组 2026-12-17 核验完成。PostgreSQL 18、MySQL 8.4.2、SQLite 的内联与 S3 兼容存储六组 Chromium 各 167 项，合计 1,002/1,002，新增 6 次、回退 0。四组宿主竞态专项通过。新增半选、统一授权、撤销与角色原值冲突回滚。另在条件预览场景对 201 个仪表盘统一分配角色，独立 SQL 核对关联数量、范围与级联删除。三库引擎脚本、五模块常规和竞态测试、vet、构建通过。严格对照 526/526，新增 0、回退 0。原文和显式 1,052 条状态无变化。此阶段使用 gql-go v0.16.0，后续依赖升级单独验收。

## 文件来源混合查询

2026-12-17，固定版本的 [fstable_toplevel_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/fstable_toplevel_test.go) 属于 130 个外围声明。新增 3 个函数、5 份文档在三库的[独立回放](../../internal/graphjintest/files_test.go)，共 15/15，未计入 SQL 集成或编译器分母。最初未登记用户分组列，且错把字段公开名当作响应别名。现按 A02 在资源 Groups 登记 id 和 email，保留客户端隐式分组。原文 content_type、modified_at、count_id 用别名映射小驼峰公开字段，响应键保持原文。

| 上游用例 | 项目验收 |
|---|---|
| TestMixedRootDBPlusFilesystemContent | 一个文档查询用户和政策文件。独立 SQL 比对用户编号、邮箱、计数，实际数据 SQL 恰好一次，文本与 Base64 对照同一原文件 |
| TestFilesystemUnknownColumnErrors | 全错与部分错误的字段都在打开文件前被拒，错误指出类型和未知字段。合法请求核对七个字段，含文件修改时间、大小、摘要与空地址 |
| TestFilesystemTableFieldAliases | 同一 key 同时用原名和别名输出，正文和类型只以别名出现，完整对象严格相等 |

[可选扩展](../extensions.md#按键读取文件)未注册时查询不可见。仅元数据请求用禁止读取正文的文件验证，正文分支由已有 Projection 判断片段、别名与指令。另验无效 UTF-8、超限、拒绝、缺失与目录。该批仅核对显式键。[索引列表与翻页](#文件列表与来源授权)另测，远端存储管理仍需独立验收。

## 唯一列关联与仪表盘逐项编辑

2026-12-16，按 project.tsv 的数据库与函数对去重。显式通道尚未通过的 187 次按 [contracts.tsv](../../internal/graphjintest/contracts.tsv) 专项归组，普通读取 58、分区 27、JSON 成员 18、关联更新 15、表函数 11、聚合权限 9、冲突胜出行、停用账号、价格变量、别名更新各 6，其余 25。均有项目契约专项，不能当成未实现数。逐例上游预期、项目预期和原因保留在登记表。主键命中、未命中和多行分别严格核对单元素列表、空列表及按主键排序的全部记录。

编译器新增复合外键选路 3/3，按重复课程和学期比对双列 LEFT JOIN，反向按完整复合键匹配。[数组关联](11-array.md#唯一列关联)在三库用唯一编码和独立数字主键复核原用例 3/3，不重复计为新用例。构建时复用唯一索引目录，读取沿用同一数组成员表达式，绑定按每批去重的目标值一次查询。

CMS 的[仪表盘批量管理](21-cms.md#仪表盘批量管理)与授权变化专项 30/30。单页目录的其他仪表盘改名或授权变化不重查指标。跨页目录复用当前页订阅，另在每次轻量目录查询结束三秒后检查下一次，避免占满浏览器连接。条件预览保留所有匹配行的原值，内存随行数线性增长。仍需验证按角色共享。此处统计浏览器场景，不代表 Directus 功能覆盖率。

**本批回归**　2026-12-17，严格对照退出码 0。项目通道 PostgreSQL 202/202、MySQL 162/162、SQLite 162/162，共 526/526，新增 0、回退 0。与前一批逐字节比较 project.tsv 相同。原文和显式通道合计 1,008 条普通断言及 44 条 AdventureWorks 断言状态无变化。三库引擎脚本、四模块常规测试与竞态、vet、构建均通过。基准仅单次冒烟。新增的可选文件来源在严格对照启动后单独验证，见[文件来源混合查询](#文件来源混合查询)。

**浏览器**　内联与本地 S3 各跑三库，每组 164/164，共 984/984，比 162 项版本增加 12 次，回退 0。该矩阵在唯一列关联和大仪表盘复制改动前启动。最终构建另在六种配置复核大仪表盘复制和原有布局交互，共 12/12。新增测试覆盖取消、201 项拒绝和 200 项整批成功，独立 SQL 比对全部面板，未将专项计为 165 项全量回归。展示与移动仍受 50 个面板限制。

**后续分组**　外围清单中 schema_diff_test.go 有 18 个声明，其中 12 个单库用例涉及表、列、约束、索引和重复应用，6 个涉及多库分配。multidb_test.go 另有 11 个声明，已对照的[多库查询](#跨数据源筛选与多库查询)不能代替连接、配置和非 SQL 后端验收。下一批对照 Directus 的 schemaSnapshot、schemaDiff、schemaApply。先核对目录快照能否表示所需字段与索引，区分只读比较和迁移执行。控制台现有配置差异不能证明物理结构已更新。

## 跨页批量与成员范围

2026-12-16，[跨页批量操作](21-cms.md#仪表盘批量管理)在三库的内联和对象存储组合各通过 162 个用例，共 972/972，较上一批增加 6 次，无回退。目录仍按页读取全部可见编号、名称和范围，内存随目录长度增长。每 200 项分一组单独验证匹配数，单次请求同一事务。

[成员范围](19-permission.md#多对多成员范围)在三库通过竞态专项和独立 SQL 对照。仪表盘、面板、受限主键与计数共用行范围。保留上游原文，严格对照命令返回成功，项目 526/526，新增 0、回退 0，项目报告与上批逐字节一致。原文 27/526、显式 339/526，普通和 AdventureWorks 两条通道合计 1,052 次状态比较无变化。后续新增的编译器专项单独执行。

指定读者共享接入后，内联和对象存储各执行 PostgreSQL、MySQL、SQLite 三组浏览器回归，仍为 972/972。增强原有共享用例，新增通过数 0，回退 0。四组 PostgreSQL 与 MySQL 宿主并发专项通过。浏览器与严格集成对照均在后续文本数组主键匹配调整前完成。该调整只影响已配置文本数组关联的资源建模，CMS 没有此配置，单独按 B03 验证。

Apple M1 Max、Go 1.27.4，SQLite 50 行，比较成员范围改动前后。浏览器并行时短样本波动较大，收尾后固定 GOMAXPROCS=2，交替运行 800 ms × 6。列表中位数由 118.2 增至 122.7 μs，游标页由 208.4 增至 223.6 μs。分配次数分别保持 1,423 和 2,764。双侧精确秩和检验 p 分别约 0.24 和 0.18，样本不足以确认耗时回退，也不能认定性能相同。继续跟踪长样本及成员规模变化。

Go 回归首轮把临时目录下的源码备份当成了包，命令退出失败。实际项目包的三库竞态检查均通过。移除备份的 Go 后缀后核对包列表，复用已通过的控制台构建和三库包测试，接续运行余下模块、静态检查、构建及单次基准冒烟，均通过。

## 未通过项分组

2026-12-16，按 `coverage.tsv` 的 SQL 范围和 explicit 通道统计，每个用例在适用的每个数据库计一次。合计 526 次，339 次通过，剩余 187 次按首个差异分组。同一用例可能还有其他差异。跳过、未提供输出和仅测错误均保留在分母。

| 首个差异 | PostgreSQL | MySQL | SQLite |
|---|---:|---:|---:|
| 根和关联的读写返回形状 | 22 | 18 | 18 |
| 上游跳过或未调用候选实现 | 3 | 25 | 27 |
| 权限拒绝与错误契约 | 5 | 5 | 5 |
| 指令省略键与 null | 4 | 4 | 4 |
| 只有拒绝路径，缺少成功返回 | 5 | 2 | 3 |
| SDK、目录恢复与返回形状 | 3 | 3 | 3 |
| 表函数默认 VOLATILE | 8 | 0 | 0 |
| 上游没有 Output 断言 | 2 | 2 | 2 |
| 聚合包装与类型名 | 2 | 2 | 2 |
| 订阅帧形状 | 2 | 2 | 2 |
| 并发等待检测依赖 SQL 标记 | 1 | 0 | 0 |
| 非法排序路径的报错文本 | 1 | 0 | 0 |
| 合计 | 58 | 63 | 66 |

- 优先核对 58 次读写形状差异。复用[原始样本与独立 SQL](../../internal/graphjintest/replay_test.go)检查主键、视图、递归、多根、写入及恢复。严格断言继续执行。统一列表、[标准指令](17-directive.md#d02)、[订阅帧](16-subscription.md#l03)和权限拒绝契约保持不变。
- 55 次跳过中，分析模式占 25 次，JSON 键与合并占 16 次。先对照已有[分区和授权测试](../../analytics_test.go)，补未实际执行的上游分页及嵌套读取。其余按并发、空间、数组、游标及表达式排查。跳过不能直接算成功或引擎缺失。
- [表函数](09-function.md)单独核对只读副本，不改变原函数声明。[等待事件](14-mutation.md)使用数据库报告对照，不注入上游 SQL 标记。
- 本批集成新增 0，回退 0，编译器新增 `TestExprRelColMultiHop` 三库对照。Directus 样例新增两条浏览器场景，不折算为完成的官方操作数。三库脚本、宿主竞态、构建与文档检查通过。下一批按专项补证，避免重复跑同一版本的全量矩阵。

## 多层关联与译文编辑

2026-12-16，[编译器回放](../../internal/graphjintest/compiler_test.go)从上游提取 `TestExprRelColMultiHop`，测试适配器根据自省选择唯一最短路径。三库都用独立 SQL 对照四条采购分组，覆盖客户或用户缺失的情况。引擎只接受[显式路径](08-aggregate.md#多层数值引用)，不猜测表间路径。编译器测试不计入 202 项集成断言。

[三层自关联测试](../../aggregate_test.go)对同一查询的两个投影检查数据 SQL 数量和连接次数。共享三段路径只发一条 SQL，三次左连接，独立 SQL 核对合计为 30。覆盖不可见的中间行、租户隔离、授权变化后的游标、列表关系和超过三层的路径。

[浏览器回归](../../cms/tests/content.spec.ts)在 SQLite、PostgreSQL、MySQL 的内联与本地 S3 存储上各通过 160 项，共 960 次。新增用例覆盖 201 项语言跨页排序、只读选项同步、折叠与隐藏译文错误定位、冲突复查和草稿保留。全量使用接入多层公式前的宿主。重新构建后，三库内联各通过 14 项翻译、仪表盘、角色和排序专项。多层公式由引擎和编译器用例验证，尚无对应的仪表盘编辑交互。

从上述采购模型的真实自省结果用 GraphQL.js 重建客户端 schema，验证[两层关联示例](../stats.md)。规格文档另行验证 72 个主场景和 202 项来源映射。根模块、网关、CMS 宿主和 GraphJin 测试模块均通过普通测试、竞态检测、vet 和构建。

严格回放 `sh scripts/test-graphjin.sh --require-all` 仍返回 1。与上轮逐项比较，三库 1,008 条和 AdventureWorks 44 条状态均未变化。显式接口 PostgreSQL 144/202、MySQL 99/162、SQLite 96/162、AdventureWorks 22/22，原文分别为 15/202、6/162、6/162、1/22。[独立 SQL 核对](../../internal/graphjintest/replay_test.go)通过复合主键定位以及两个、三个别名根的更新和恢复，保留列表返回。上游要求单对象的断言仍计为失败。

## 条件聚合

2026-12-16，三库[引擎测试](../../aggregate_test.go)把首个命中、跨分支金额、按条件计数与无匹配平均值放进同一条数据 SQL。独立 SQL 确认租户 A 合计 18、空成本一行。禁止条件列、空分支、空条件、嵌套聚合、函数外分支均在数据查询前拒绝。按关联价格条件计算的分组排序检查续页，并在关联授权范围扩大时拒绝使用旧游标。

[编译器回放](../../internal/graphjintest/compiler_test.go)从固定版本上游提取 `TestExprCase`，测试适配器将 `col`、`num` 转为显式列和常量，保留原始条件。对照独立 SQL 验证六行，覆盖价格 50、75、空值与其他租户，SQLite、PostgreSQL 和 MySQL 各执行一条数据 SQL。该项来自编译器，不增加 202 项集成断言的通过数。

接入条件公式后的[浏览器专项](../../cms/tests/content.spec.ts)在三库内联模式各通过 3 项，包含语言映射、仪表盘和角色字段限制。测试使用真实自省 schema 校验公式操作，以独立 SQL 核对库存至少四件的商品金额，限制价格度量后拒绝执行该公式。当前通过 GraphQL 文档验证条件公式，仪表盘未提供图形化分支编辑器。

`sh scripts/test-graphjin.sh --require-all` 返回 1。逐条核对上轮三库 1,008 条与 AdventureWorks 44 条，状态无变化。显式接口 PostgreSQL 144/202、MySQL 99/162、SQLite 96/162、AdventureWorks 22/22，原文分别为 15/202、6/162、6/162、1/22。后续按[函数基线](09-function.md)继续区分返回形状、数据库声明和实际语义差距。

同一台 Apple M1 Max、Go 1.27.4、SQLite 内存单连接，临时基准写入同租户 1,000 行，数量依次为 1 到 1,000，单价为 2，两列均为 SMALLINT。以 500 为界，求数量不超过 500 与超过 500 的两段金额，结果分别为 250,500 与 750,500。两个别名根字段分别限定 `where`，对照同一根字段投影两个 `sum(case …)`。相同授权，均预热后测三轮，每轮 100 次。中位数如下。扫描次数另取 SQLite `EXPLAIN QUERY PLAN` 的原表扫描节点数，未计临时结果。并发回归期间的耗时只作本机参考。

| 请求 | 数据 SQL | 原表扫描 | µs/次 | 字节/次 | 分配次数/次 |
|---|---:|---:|---:|---:|---:|
| 两个根字段 | 1 | 2 | 199.4 | 39,695 | 451 |
| 同一根的两个条件指标 | 1 | 1 | 167.6 | 37,415 | 390 |

## 语言字段映射

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 各通过 9 项[翻译专项](../../cms/tests/content.spec.ts)。界面保存名称和方向来源后，独立 SQL 检查当前租户的两列。自省重建的客户端校验请求，管理员改名后未保存的译文、语言代码与另一租户的版本和数据保持不变。另测字段清空、空名称、不可识别的方向值和禁止映射租户列。语言选项、标签和方向共用原有分页快照与版本订阅。宿主[旧库测试](../../examples/cms/accounts_test.go)逐列移除映射与名称，再恢复列并检查启动。

完成映射调整后，三库内联和本地 S3 六组浏览器各通过 158 项，共 948 次。PostgreSQL 与 MySQL 两种存储的宿主专项竞态测试均通过。此轮浏览器全量使用加入条件公式前的宿主，公式与映射组合的验收范围见[条件聚合](#条件聚合)。

## 多列统计与翻译设置

2026-12-16，[统计测试](../../aggregate_test.go)对同租户同组非空值先减基数再乘各行系数，独立 SQL 计算两个结果的极差。总体标准差应为极差的一半，样本方差应为极差平方的一半。另测多参数顺序、统计后相除和除零，五个结果共一条数据 SQL。拒绝嵌套统计和受限列时不发数据 SQL。普通 SQLite 的自省隐藏四项统计输入。

[翻译测试](../../cms/tests/content.spec.ts)通过管理员界面保存语言优先级和初始布局，再用 SQL 核对。覆盖租户隔离、编辑者写入限制、无效语言、960 与 961 像素切换、按需读取第二语言、草稿保留、主表单取消和冲突回滚。

接入多列统计前，SQLite、PostgreSQL 18、MySQL 8.4.2 的内联和本地 S3 浏览器回归各通过 157 项，共 942 次。接入后，三库内联模式各通过 10 项翻译、仪表盘与权限专项。随后扩展仪表盘与字段限制用例，在三库重建自省 schema，校验库存乘单价的样本标准差，与独立 SQL 求得的样本方差开方对照，并确认限制价格聚合后同一公式被拒绝。

本次 `--require-all` 返回 1。与此前完整回放逐项比较，三库 1,008 条和 AdventureWorks 44 条断言记录的状态均未变化。按显式接口统计，PostgreSQL 144/202、MySQL 99/162、SQLite 96/162、AdventureWorks 22/22。按原文统计依次为 15/202、6/162、6/162、1/22。多列统计扩展单列能力，不增加集成用例通过数。

## 统计聚合与单列复用

2026-12-16，[引擎测试](../../aggregate_test.go)对分组后的四项统计和按总体方差排序计数。前两条记录为 1,000,000,001 与 1,000,000,003，另有空值、单样本组和其他租户。独立 SQL 先算均值，再求平方偏差和，验证总体系数和样本系数。四项统计和排序合计一条数据 SQL。另测空集、全空列、非数值列、只排序未选择的受限列。

[编译器回放](../../internal/graphjintest/compiler_test.go)在三库分别展开两种上游文档模板，核对四个统计函数，再检查同名别名不会触发聚合。共 27 次查询，每次一条数据 SQL。以上三处来源属于编译器清单，不计入 202 项集成断言。

[仪表盘测试](../../cms/tests/content.spec.ts)使用重建的客户端 schema，在 SQLite、PostgreSQL 18、MySQL 8.4.2 上逐项保存并读回库存统计。期望值按独立 SQL 计算的同租户非空数和平方偏差和推导。接入指标后六组浏览器各通过 155 项。SQLite 共用累积结果后，三库内联模式各通过 8 项专项回归，含权限过滤、仪表盘、联合保存与译本工作流。随后在优化后的 SQLite 宿主上复跑内联和本地 S3 完整浏览器测试，每组 155 项通过。

`GOFLAGS=-benchtime=1x sh scripts/test.sh` 通过。单次基准只验证运行。严格回放 `--require-all` 仍返回 1，显式结果 PostgreSQL 144/202、MySQL 99/162、SQLite 96/162，原文分别为 15/202、6/162、6/162。三库 1,008 项和 AdventureWorks 44 项中，只有 PostgreSQL 原文 `Example_queryWithFunctionReturningTableLike` 从断言失败变成超时。独立临时库单线程复跑该函数，原文和显式通道均报 Query 缺少 `get_users_up_to`，符合[上游函数声明限制](09-function.md)。保留本轮超时记录。

本机 Apple M1 Max、Go 1.27.4、内存 SQLite、一个连接，读取同租户 1,000 行连续整数，每次同时计算同列四项指标。临时基准预热后每轮 50 次，各测三轮。原实现每个函数单独调用 Go 聚合回调，改为 [SQLite 共用平方偏差和](../../dialect/sqlite/extended/variance.go)，样本和总体各由非空计数计算分母，每组结束后开方。两版均只扫描一次原表。

| 路径 | 分配次数/次，中位数 | 分配字节/次，中位数 |
|---|---:|---:|
| 四个独立回调，GraphQL | 31,232 | 745,677 |
| 共用累积结果，GraphQL | 7,990 | 201,223 |
| 四个独立回调，直接 SQL | 31,040 | 730,047 |
| 共用累积结果，直接 SQL | 7,793 | 183,812 |

两版 GraphQL 耗时分别在 4.78–7.90 ms 和 0.86–1.05 ms 之间。同期有浏览器和数据库测试，负载不一致，不据此推算线上耗时。单项统计仍有逐行调用 Go 的开销。

## 文章主表单联合保存

2026-12-16，[浏览器测试](../../cms/tests/content.spec.ts)在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 的内联与本地 S3 两种存储中各通过 155 项，共 930 次。本次浏览器使用加入统计指标前的宿主与前端构建。

[文章表单](../cms.md#并排翻译)先修改标题，弹窗继续修改原文、编辑英文、新增法文。应用后独立 SQL 读回旧值，主表单再次改标题并保存，只发出一份写入文档。主表单使用条件更新和 `expectedCount: 1`，后续根字段使用 `changes` 和 `insert`。并发修改文章时没有新增译本，译本冲突时文章与历史一并回滚。重新打开弹窗检查草稿，分别取消弹窗和主表单，验证两层取消各自的范围。

## 原文与译本事务及聚合排序

2026-12-16，[浏览器测试](../../cms/tests/content.spec.ts)在 SQLite、PostgreSQL 18、MySQL 8.4.2 的内联及本机 S3 环境各通过 152 项，共 912 次。工作台用自省构建客户端，验证包含原文修改、英文修改和法文新增的单份突变。另一会话抢先修改英文时，第一根原文修改及其历史写入回滚。独立 SQL 核对标题、正文、译文与活动数，失败后可继续编辑。

201 个译本的进度查询分两页，第二页带分组游标，最后一项显示 2/2。查询按语言读取 `countTitle`、`countBody`，浏览器断言未选取正文。验证单独编辑和并排编辑的语言方向跨会话更新，草稿仍在。完整浏览器测试启动后补充了旧库启动检查，另用 [TestLegacyLanguageDirection](../../examples/cms/accounts_test.go) 验证 SQLite 缺列时拒绝启动、补列后保留全部八条语言记录。

[聚合回放](../../internal/graphjintest/compiler_test.go)在 SQLite、上游 PostgreSQL 和 MySQL 三库各执行十份编译器文档。独立样本中本租户价格至少 10 的三条记录总价 54，最晚日期为 2026-01-03。按名称合计得到首组 29，按二倍金额表达式排序得到 58，按未选取的合计排序核对前三组。每份查询一条数据 SQL，五个无效选集各零条。原文和显式映射各 2,111 个源码位置与变更前逐项状态一致。新增对照不计入严格通过数。

本轮重新执行 `scripts/test-graphjin.sh --require-all`，返回 1。与上轮相比，三库 1,008 条断言及 AdventureWorks 44 条断言的状态逐项一致。PostgreSQL 原文通过 15/202，显式映射通过 144/202，含 AdventureWorks 显式映射 22/22。MySQL 分别为 6/162、99/162，SQLite 为 6/162、96/162。仍需核对单对象断言、函数声明、条件指令和权限错误差异。

## 并排翻译与窗口边界

2026-12-16，[并排翻译](../cms.md#并排翻译)在 SQLite、PostgreSQL 18、MySQL 8.4.2 的内联及 S3 两种存储中各通过 151 项浏览器测试，共 906 次。英文与法文通过同一次新增写入。随后修改英文并新建德文，浏览器检查同一份 GraphQL 文档包含批量更新与插入，使用自省结果验证文档。另一会话抢先创建日文时，英文修改一并回滚。另一会话抢先修改法文时，同批英文也保持原值。两次均从数据库读回核对。另检查 390 像素宽度下表单不横向溢出。此轮浏览器测试在修改窗口配置之前启动。修改完成后用新宿主在三库内联模式分别复跑内容语言、并排翻译、译本审核、持久化仪表盘与时间序列，15 次全部通过。

[窗口实测](../../window_test.go)在三库核对同值记录、排序值间隔、行偏移、向前和向后无界、空帧、分组后降序范围和双向续页。数据查询每次一条 SQL。用 GraphQL.js 从 SQLite 自省构建客户端，验证公开示例、范围窗口游标查询与订阅文档。[上游回放](../../internal/graphjintest/window_test.go)在三个数据库中执行五份明细文档和一份分组文档，逐个比较独立 SQL、正向及反向翻页。常规回放各 2,111 个位置的原文和显式映射状态与本次改动前一致。四份新增编译器文档单独验证，不计入下方严格通过数。

沿用[窗口分区续页](#窗口分区续页)的 Apple M1 Max 和数据规模，修改窗口配置后再测默认累计窗口，三轮各 15 次取中位数。以下是变更前后的深页耗时，单位毫秒。每页仍为一条 SQL，Go 分配次数差在 3 次以内。本次基准未测新增范围表达式的开销。

| 数据库 | 明细深页 | 分组深页 |
|---|---:|---:|
| SQLite | 2.106 → 2.115 | 1.434 → 1.369 |
| PostgreSQL 18 | 1.422 → 1.389 | 1.162 → 1.185 |
| MySQL 8.4.2 | 3.955 → 3.529 | 3.674 → 3.296 |

## 日期范围与内容语言

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 的 `TestReplay/<driver>/date_windows` 子用例均通过。四个[日期范围](03-filter.md#f01)查询按独立 SQL 得到 3、1、3、3。账户最新日期限定到租户 A，按该值回推两天，包含恰好命中下界的付费账户，共两行。取时间和筛选各用一条 SQL。用 GraphQL.js 从 SQLite 自省重建 schema，校验日期极值查询、分组续页和订阅。

内容语言上线后，三库分别跑内联和 S3 两种存储，每组 150 项浏览器用例通过。加入日期极值后三库各复跑 8 项，含翻译、仪表盘、活动流、关系分页和时间序列，均通过。

加入日期极值前的严格验收未通过。PostgreSQL 原文通过 15/202，显式映射通过 144/202。MySQL 分别为 6/162、99/162，SQLite 为 6/162、96/162。新增日期用例独立核对，未计入严格通过数。改动后三库各 2,111 个源码位置的常规回放状态与改动前一致。后续需逐项区分列表基数、命名、权限拒绝、负例和函数能力差异。

## 列间比较

2026-12-16，[TestColumnComparison](../../column_compare_test.go) 和 [TestTableCompiler](../../table_compiler_test.go) 已在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 通过竞态测试。普通单根读取一条数据 SQL。GraphJin 三库竞态回放各通过六份列比较正例、三份拒绝用例和四份列表变量查询，未把这 39 次编译器测试计为集成断言。

在 Apple M1 Max 上对照 SQLite 临时库。五轮各 250 ms 取中位数。12 张自关联表的在线建模从 2.465 ms、1,265,860 B 变为 2.944 ms、1,490,259 B。目录快照恢复从 1.818 ms、1,229,427 B 变为 2.222 ms、1,453,890 B。新增列枚举和关联输入类型有构建成本。共用运算符切片后，较初版每次在线构建减少 34,298 B。

50 行游标页从 219 µs 变为 235 µs，分配次数保持 2,765。双分支和八分支多态条件从 127、148 µs 变为 135、151 µs，分配次数分别增加一次和保持不变。上述耗时衡量已有路径，未证明列间比较比其他条件快。

使用 SQLite 运行时自省结果和 graphql-js 的 `buildClientSchema` 重建客户端。变量传入右列、单值关联、条件更新和订阅通过文档校验。跨类型比较、列表运算和一对多路径均在客户端被拒绝。三库原文和显式回放各 2,111 个来源位置与修改前的状态逐项相同。严格验收 `--require-all` 仍返回 1。三库 1,008 项和 AdventureWorks 44 项断言状态均未改变，详见[严格验收结果](#原文与译本事务及聚合排序)。

## 列间比较基准

[BenchmarkColumnComparison](../../column_compare_test.go) 在同一租户放入 10,000 条报价，每条都关联编号为 5、底价为 5 的同一供应商。价格循环取 0 到 9，分别与常量 5、同行供应商编号、关联底价比较。三者均按主键升序读取前 50 条，逐项核对编号，每次一条数据 SQL。五轮各 60 次取中位数，单元格依次为 µs/op、B/op、分配次数。

| 数据库 | 常量 | 同行列 | 关联列 |
|---|---:|---:|---:|
| SQLite | 111.0 / 119,725 / 1155 | 111.8 / 119,954 / 1143 | 132.0 / 123,166 / 1174 |
| PostgreSQL 18 | 556.2 / 119,595 / 1145 | 565.7 / 120,202 / 1144 | 626.0 / 123,436 / 1176 |
| MySQL 8.4.2 | 1056.0 / 119,445 / 1146 | 1064.4 / 119,998 / 1143 | 1191.8 / 123,322 / 1177 |

另行采集执行计划。PostgreSQL 未主动更新统计时，前两种读取 10,000 行再排序，关联比较沿报价主键读取 95 行，并按供应商主键查找 95 次。MySQL 三种均沿主键读取 95 行，关联比较额外查找目标 95 次。SQLite 显示相关标量子查询使用目标整数主键，未测实际行数。相同目标重复查找的开销仍在，不能由单次 SQL 推断只访问一条关联记录。

## 命名版本分页与工作台语言

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 分别在内联存储和本地 S3 下执行全量浏览器测试。六组各 154 项通过，共 924 次。前后静态构建文件校验和一致。三库引擎测试脚本、四个 Go 模块的常规测试、竞态检查、vet 和构建已通过。

[内容测试](../../cms/tests/content.spec.ts)在三个临时库分别创建 21 个命名版本。第一页从新到旧展示 20 个版本，继续读取时只剩最早一个。比较版本标题与初始标题，只有已修改的版本匹配。更新文章后，通过单值关联比较初始标题与最新原文标题，21 条均匹配，与独立 SQL 结果一致。版本合并仍由宿主校验两侧快照。历史记录复用同一分页函数，验证跨页恢复。

同时验证中文、英文工作台分别在可用时选择 `zh-CN`、`en-US`。移除英文地区选项后，重新打开选择前两项。修改中文书写方向时，左栏法文草稿保持不变，右栏中文输入框方向实时更新。

## 分组顺序与分区索引

2026-12-16，在 Apple M1 Max 上以 [BenchmarkWindowPage](../../window_test.go) 对照本次变更前后。临时库 10,000 行、20 个分区、1,000 组，每页 50 组。第二页和第 901 组开始的深页均只发一条 SQL。前三行取三轮各 15 次的中位数，最后一行在建索引后额外执行 `ANALYZE bench_readings`，取五轮各 35 次的中位数。分配按第二页、深页分别记录。

| 环境 | 第二页 ms | 深页 ms | 第二页 B/op | 深页 B/op |
|---|---:|---:|---:|---:|
| SQLite | 3.237 → 3.161 | 1.467 → 1.451 | 275380 → 275088 | 275797 → 274960 |
| MySQL 8.4.2 | 7.662 → 7.144 | 3.620 → 3.197 | 280613 → 279932 | 280194 → 280384 |
| PostgreSQL 18 | 3.941 → 3.942 | 1.260 → 1.416 | 275162 → 273361 | 274376 → 273859 |
| PostgreSQL 18 更新统计后 | 2.656 → 0.982 | 1.633 → 0.975 | 274681 → 274040 | 274795 → 273881 |

未主动更新统计时，PostgreSQL 深页变慢，第二页耗时基本持平。单独采样执行计划，两页位图堆扫描仍分别交付 10,000 和 1,500 行，`GroupAggregate` 输出从 1,000 和 150 组降至各 101 组。更新统计后深页从位图堆扫描交付 1,500 行变为复合索引扫描交付 1,011 行，第二页采样仍出现全表扫描。执行计划随统计与参数变化，不能保证固定加速比。SQLite 每页临时排序树从两棵减为一棵，MySQL 仍使用临时表聚合。

另测明细窗口的第二页和深页。SQLite 分别为 7.262 → 7.375 和 2.176 → 2.206 ms，MySQL 为 10.760 → 9.973 和 3.979 → 3.591 ms，PostgreSQL 未主动更新统计时为 4.630 → 4.842 和 1.530 → 1.701 ms。

本次 `GOFLAGS=-benchtime=1x sh scripts/test.sh` 通过，覆盖三库引擎、OpenAPI 扩展、CMS 宿主和网关。脚本中的单次基准仅验证可运行，耗时对照使用上表的独立多轮采样。重新执行 `scripts/test-graphjin.sh --require-all` 仍返回 1，与[优化前](#原文与译本事务及聚合排序)相比，三库 1,008 条及 AdventureWorks 44 条断言的状态逐项相同。

引擎变更后，三库各重放 2,111 个 GraphJin 来源位置，原文和显式映射的状态均与变更前一致。CMS 内联存储三库各通过六项浏览器测试，覆盖配置语言、并排编辑、原文与译本事务、译本历史、仪表盘和时间序列。

## 窗口分区续页

2026-12-16，Apple M1 Max，沿用[窗口分页基准](#窗口分页与面板排名)。同一数据和查询，对照修改前后的实现。每页 50 行，明细深页从第 9,001 行开始，分组深页从第 901 组开始。基准在计时前取游标，三轮各 15 次取中位数，均为 1 条 SQL。每次 Go 分配变化约 −0.3 至 +2.7 kB。

| 数据库 | 明细第 2 页 ms | 明细深页 ms | 分组第 2 页 ms | 分组深页 ms |
|---|---:|---:|---:|---:|
| SQLite | 6.962 → 7.259 | 6.819 → 2.106 | 2.897 → 3.222 | 2.882 → 1.434 |
| PostgreSQL 18 | 4.326 → 4.503 | 6.418 → 1.422 | 2.601 → 3.855 | 2.964 → 1.162 |
| MySQL 8.4.2 | 15.442 → 10.020 | 14.773 → 3.955 | 12.694 → 7.312 | 12.591 → 3.674 |

另以相同数据执行 `EXPLAIN ANALYZE`。深页时 PostgreSQL 位图堆扫描、MySQL 索引范围读取向上层交付的行数从 10,000 降到 1,500，含边界分区 500 行。第二页仍需 10,000 行，PostgreSQL 使用两次位图索引扫描合并，分组第二页变慢。SQLite 的 `EXPLAIN QUERY PLAN` 仍显示按租户使用索引，未测得实际扫描行数。不能据此推断所有分页都能加速。

[TestWindowFieldsGrouped](../../window_test.go) 对每个位置前后续读，覆盖双列分区、反向与混合排序、局部和全局窗口同时选取、普通分组及明细序号。[TestWindowPages](../../window_test.go) 另验空分区键与显式空值顺序。续页结果含令牌逐行比较，保留原始独立 SQL 校验。

## 窗口分页与面板排名

2026-12-16，[TestWindowPages](../../window_test.go) 在 SQLite、PostgreSQL 18、MySQL 8.4.2 下用独立 SQL 校验双向翻页、嵌套关系和多根查询，每次读取一条 SQL。另验跨月分组、隐藏排序列、续页撤权、变更粒度和明细连续订阅。使用 graphql-js 从运行时自省重建 schema 并校验分组续页、动态公式排序、明细反向翻页、窗口订阅和 CMS 排名元数据。[TestAggregateExpression](../../aggregate_test.go) 覆盖关联公式、变量、可变别名、空值、常量变化与统计权限变化。

GraphJin 竞态回放以完整明细 100 行和分组 8 行对照 SQL，再按第 3 行向后与第 7 行向前各取 3 行，比较字段和游标。首次回放发现 SQLite 分组反向翻页行数正确但内容错位。保留时间排序原值后，三库各 6 次查询均通过，每次 1 条 SQL。每库 2,111 个来源位置的原文与显式状态均与本次改动前一致。此处未重跑上游完整断言程序集。

CMS 以商品库存为例，三库搭配库内和 S3 兼容存储，六组各 149 项浏览器用例通过。时间游标与动态公式调整后，三库另以库内存储复测仪表盘、时间序列、活动流续读与嵌套游标，各 4 项通过。

Apple M1 Max，`BenchmarkWindowPage`，1 万行、20 个分区、1000 个分组，每页 50 行。三轮各 15 次的中位数。续页传入首批末行令牌，两页均读取累计值，不返回令牌。每次一条 SQL。

| 数据库 | 明细首页 → 次页 ms | 分组首页 → 次页 ms | 次页 Go 分配 kB 明细 / 分组 |
|---|---:|---:|---:|
| SQLite | 0.277 → 6.912 | 2.764 → 2.841 | 317.6 / 273.6 |
| PostgreSQL | 0.761 → 4.426 | 0.994 → 2.639 | 314.7 / 273.6 |
| MySQL | 14.252 → 15.411 | 11.799 → 12.541 | 318.5 / 278.4 |

明细次页在 SQLite 和 PostgreSQL 上明显更慢。外层筛选保证累计值正确，但可能导致完整窗口计算与再次排序。SQLite 的 `EXPLAIN QUERY PLAN` 显示两页都使用 `bench_reading_time`，次页另外扫描派生结果并用临时 B 树排序。测试没有测量实际扫描行数。

## 分组窗口和跨会话译名

三库 [TestWindowFieldsGrouped](../../window_test.go) 对照独立 CTE，验证两个分区键、隐式和显式分组、相同总量并列、累计、上一组计数、权限、分页和订阅。外层不选汇总值时，仍以统计操作检查底层列。每个读取一条 SQL。底层数据变化后按时段排序的序号从 1、2、3 变成 2、1、3。SQLite 真实自省由 graphql-js 重建，已验证明细、分组查询及开启订阅后的窗口字段。

GraphJin 固定源码新增混合汇总回放，按[分组口径](08-aggregate.md#分组窗口)单独核对 8 行。原有 100 行明细继续核对。三库竞态回放各 2,111 个来源位置的原文与显式状态保持不变。此轮未重跑上游完整断言程序集。

CMS 两个独立浏览器会话分别使用管理员和读者身份。读者停留在商品页，管理员依次创建集合译名、将翻译键改成商品价格、删除译文。双方都能看到变化，其他租户版本不变，唯一冲突导致的回滚不会改变版本。第二页故障时保留旧标签，手动重试后恢复。SQLite、PostgreSQL 18、MySQL 8.4.2 各搭配库内与 S3 兼容存储，每组 149 项通过。已有样例库需要[安装变更时钟](../cms.md#系统翻译)。

### 非空窗口排序列

Apple M1 Max，SQLite 本机、PostgreSQL 18 与 MySQL 8.4.2 临时容器。[BenchmarkWindowPage](../../window_test.go) 的 rowsWindow 读取 10,000 行中首 50 行，20 个分区，索引依次为租户、站点、传感器、时段和主键。只改变非空排序列是否额外判断 `IS NULL`。两种构建按 ABBA 顺序交替两轮，每次 30 次执行，表中为各 4 批中位数，均为一条 SQL。

| 数据库 | 保留空值判断 ms | 省略空值判断 ms | Go 分配 kB/次，前 → 后 |
|---|---:|---:|---:|
| SQLite | 8.013 | 0.334 | 309.8 → 309.4 |
| PostgreSQL | 1.767 | 1.307 | 307.0 → 306.5 |
| MySQL | 14.539 | 14.834 | 309.0 → 308.5 |

SQLite 同形查询的执行计划从两次临时排序变为沿复合索引读取。另两库未测实际扫描行数。MySQL 两组耗时范围重叠，中位数略升，未观察到提速。仅对声明非空的明细排序列省略空值判断。可空列和分组汇总仍保持空值在后。此对照不适用于无索引数据或任意窗口组合。

## 明细窗口与译名更新

[窗口测试](../../window_test.go)使用两个分区和两个租户，覆盖并列、空值、首末值、邻行、累计与滑动统计。先过滤再执行窗口，跳过第一行仍能读到前值。12 个窗口字段一次查询只发一条数据 SQL，列或指标被拒绝时零条。SQLite 实例的真实自省通过 graphql-js 的 `buildClientSchema` 和[示例查询](../operations.md#窗口计算字段)校验。

固定版本 `TestAnalytics_DialectRendering` 的九个表达式在三库各核对 100 行。对照在事务内重排商品分区和价格，覆盖重复排名，完成后回滚。每库一次数据查询。这是独立编译器语义验证，不增加 202 项集成测试的上游通过数。三库竞态回放逐库对照上次严格报告，各 2,111 个来源位置的原文和显式状态均未变化，包含仅登记项。本轮未重新执行全部上游 Go 断言。

`GOFLAGS=-benchtime=1x sh scripts/test.sh` 通过。单次基准仅验证可执行性。后续单独测量了[非空窗口排序列](#非空窗口排序列)。

CMS 使用 SQLite、PostgreSQL 18、MySQL 8.4.2，分别搭配库内和 S3 兼容存储，六组各 149 项浏览器测试通过。此轮验证译名刷新，浏览器宿主启动时尚未接入窗口字段。202 条译文用两页读取，第二页失败时保留完整旧译名，手动重试更新。

## 列值列表与手动排序

[查询顺序](04-order.md#按输入列表排序)与[写入顺序](14-mutation.md#有序集合移动)分别验证。三库的 `TestColumnListOrder` 按独立 CASE 查询核对重复值、同值的次序、未列值、空值和租户，另验游标、权限和订阅。GraphJin 转换用例在自省中查找非主键 `bodyList`，将 `order_by:{body:[$list,"asc"]}` 映射为该字段，核对真实记录。新增的转换回归不计入上游通过数。

三库 `TestManualOrder` 验证 4 行移动不回读时一次锁定查询和一次更新。两个竞争移动都应成功，结果必须符合两种串行执行顺序之一。205 行用例检查跨批更新、后续根字段失败回滚及排序值唯一性。SQLite 的该并发用例使用单连接，未覆盖多连接争用。

本轮 `scripts/test-graphjin.sh --require-all` 完整执行，退出码 1。与上次报告按数据库、轨道和函数比对 1,052 项，状态均未变化。PostgreSQL 原文 15/202、显式转换 144/202，其中 AdventureWorks 分别 1/22 和 22/22。MySQL 分别为 6/162 和 99/162，SQLite 分别为 6/162 和 96/162。完整结果见[逐项清单](../graphjin-cases.md)。单对象与列表的形状差异和表函数副本的限制继续保留。

SQLite、PostgreSQL 18、MySQL 8.4.2 与内嵌文件、S3 测试存储组合，六组浏览器回归各 148 项通过。提取共用锁行查询和调整元数据授权后，六组再各跑手动排序、工作流顺序和 JSON 成员排序三项。自省重建后的 schema 验证移动突变，编辑者只得到一个可手动排序的字段，只读角色无此入口，直接移动也被拒绝。并发引擎用例在三库另各执行五轮。

2026-12-16，Apple M1 Max，Go 1.27.4，darwin/arm64，SQLite 文件库。分别运行 `BenchmarkColumnListOrder` 和 `BenchmarkManualOrder`，每组 250 ms、两轮，与浏览器回归并行，耗时只用于观察量级。

| 10,000 行 | 每次 SQL 数 | 每次分配 | 每次耗时 |
|---|---:|---:|---:|
| 2 个排序值取 20 行 | 1 | 69 KB | 2.2–3.1 ms |
| 50 个排序值取 20 行 | 1 | 94 KB | 7.6–9.4 ms |
| 200 个排序值取 20 行 | 1 | 175 KB | 19.8–31.8 ms |
| 移动 2 行 | 2 | 2.09 MB | 10.4–12.4 ms |
| 移动 200 行 | 2 | 2.25 MB | 23.8–25.2 ms |
| 移动 10,000 行 | 51 | 10.16 MB | 191–193 ms |

移动基准每次开启事务并回滚，不回读结果，SQL 数只计数据语句。相邻移动也读取全部 10,000 行。将扫描目标移到循环外，同负载从约 39,600 次分配、2.57 MB 降至约 29,600 次、2.09 MB。耗时受并行任务影响，不据此推断提速。下节补充三库同负载比对。

## 手动排序的锁与分配

2026-12-16，Go 1.27.4，Apple M1 Max。复用 [三库基准入口](../../performance_test.go)，在本机 SQLite 文件库、容器 PostgreSQL 18 和 MySQL 8.4.2 各写入 10,000 个整数主键，初始排序值等于主键，只有主键索引。同一个租户从第一行移到指定位置，不回读结果，每次事务回滚。前后使用同一份 [BenchmarkManualOrder](../../manual_order_test.go)，每组 500 ms、三轮，取中位数。数据 SQL 数不含开启与回滚事务。分配是每次操作的 Go 分配字节数，不含数据库内存和池中保留的容量。

| 数据库 | 目标位置 | SQL 数 | 耗时 ms，改前 → 改后 | 分配 kB，改前 → 改后 |
|---|---:|---:|---:|---:|
| SQLite | 2 | 2 | 4.69 → 3.60 | 2089 → 182 |
| SQLite | 200 | 2 | 6.21 → 5.37 | 2244 → 337 |
| SQLite | 10000 | 51 | 91.47 → 92.48 | 10146 → 6868 |
| PostgreSQL | 2 | 2 | 7.09 → 7.51 | 2089 → 746 |
| PostgreSQL | 200 | 2 | 8.10 → 8.45 | 2343 → 1135 |
| PostgreSQL | 10000 | 51 | 84.71 → 80.45 | 15212 → 12854 |
| MySQL | 2 | 2 | 8.53 → 7.55 | 2089 → 725 |
| MySQL | 200 | 2 | 11.54 → 10.83 | 2288 → 1070 |
| MySQL | 10000 | 51 | 158.74 → 148.91 | 12410 → 9959 |

保留按主键锁定、Go 稳定排序和异值批改。扫描时复用清空后的缓冲，批量更新提前分配绑定参数，主键集合复用 `catalog.BindRows`。各组分配下降，PostgreSQL 短距离和 SQLite 全区间移动耗时略增。另测 `BenchmarkIndividualRelated`，SQLite 下 1、50、200 项仍各 6 条 SQL，200 项分配从 3114 降至 3042 kB，耗时 8.50 → 8.45 ms。没有据此推断所有查询提速。

在隔离事务中记录移动 1 到 2 的锁行 SQL 和参数，用 `EXPLAIN ANALYZE` 重放。PostgreSQL 的 LockRows 和 MySQL 的主键扫描均覆盖 10,000 行。写入后未提交时，另一个事务对第 9,999 行执行 `FOR UPDATE NOWAIT`，分别得到 55P03 和 3572。把重复检测、区间计算移入 CTE 的试验虽只返回两行，仍阻塞该行，且 300 ms 三轮试验的相邻移动耗时在三库均增加，已移除。基准耗时覆盖整个事务，不能当作锁等待时长。大集合锁定范围仍待改善。

`TestManualOrder` 与 `TestManualOrderTextKeys` 在三库各执行 15 轮竞态检查。新增行可能参加本次空值修复，也可能留到下一次，检查下一次移动后的完整顺序。另核对不同文本主键在同一事务两次移动后交给校验回调的顺序，直接查询物理表复核持久化结果。

最后一次调整通用绑定参数后，三库各用内嵌和 S3 测试存储运行 6 项浏览器用例，共 36 项通过。覆盖商品手动排序、状态选项顺序、JSON 成员排序、按 UUID 转移访问规则、按筛选条件批改与撤销、201 项跨批冲突。这里只统计本轮实际重跑的子集。

## 同组批量核对与共同条件

[冲突对照](../../cms/src/RelatedConflict.vue)从实际提交的关联组提取编号，把每个编号和原父键放在同一分支。使用[面板列表](../../cms/src/Insights.vue)共用的分页读取函数，受实例页长限制。比较两件商品的库存只读取一次。任一商品改绑时不展示部分结果。两件商品分别采用最新库存与保留草稿，第二件再次冲突后，核对重试请求只含该件且使用刚确认的旧值。文章、译文继续核对字段撤权和原子回滚。

[面板编辑](../../cms/src/PanelGrid.vue)沿用单次 `changes`。两块面板各自冲突后分别选用草稿和最新值。重新读取或调整草稿会清除选择。合并后只提交剩余差异，核对高度旧值 8、草稿 6，外部再次改到 9 后仍拒绝保存。全部采用最新布局后不再提交。清单变化和合并后重叠均保留原草稿。

[批量等值筛选](../../predicate_keys_test.go)复用主键和旧值配对检查。所有非主键参数相同时将它们移到主键集合外，只绑定一次。独立 SQL 对照包括否定、前后条件、不同排序规则、数值零、布尔 false、跨租户、缺键和空值。普通列、JSON 列和成员的授权失败均不发数据 SQL。

10,001 行，按主键查询表尾 50 或 200 个编号及两个相等的 JSON 成员，取前 20 条。对同一测试源用 Go overlay 切换优化前后的谓词实现。SQLite 两版均按整数主键搜索。PostgreSQL 18 两版均走主键位图扫描，200 个编号时实际读取 200 行。MySQL 8.4.2 两版均走主键范围扫描，返回 20 行时结束。200 个编号时，MySQL 绑定参数由 802 减至 204，PostgreSQL 与 SQLite 由 602 减至 204。

Apple M1 Max、SQLite 内存库、GOMAXPROCS=2，10,001 行，查询前 2、50 或 200 个主键并返回前两条。其他回归结束后交替运行相同测试源码编译的两个版本，预热后每组 500 ms × 3 取中位数。含租户及页长参数。下表只衡量非主键条件一致的场景。

| 条件与行数 | 耗时 µs | 分配字节 | 分配次数 | SQL 字节 | 参数个数 |
|---|---|---|---|---|---|
| 父键 2 | 60 → 52 | 23,087 → 22,994 | 269 → 268 | 145 → 143 | 6 → 5 |
| 父键 50 | 485 → 327 | 194,420 → 188,147 | 1,649 → 1,648 | 433 → 239 | 102 → 53 |
| 父键 200 | 1,822 → 1,202 | 731,810 → 704,395 | 6,004 → 6,002 | 1,333 → 539 | 402 → 203 |
| 两个 JSON 成员 2 | 101 → 80 | 33,642 → 32,791 | 301 → 299 | 590 → 590 | 8 → 6 |
| 两个 JSON 成员 50 | 670 → 484 | 291,703 → 279,640 | 2,113 → 2,112 | 974 → 686 | 152 → 54 |
| 两个 JSON 成员 200 | 2,536 → 1,754 | 1,100,610 → 1,050,327 | 7,818 → 7,817 | 2,174 → 986 | 602 → 204 |

2026-12-16，三库内联与 S3 六组浏览器各 146 项通过，构建产物摘要一致。全量运行使用本次前端和优化前的谓词实现。优化后重新执行六组仪表盘、规格、作者嵌套表单和商品联合编辑，共 24 项通过。三库 `GOFLAGS=-benchtime=1x sh scripts/test.sh`、各模块测试及类型检查通过。独立 GraphJin 测试模块通过，本轮未重跑上游严格断言。

## 时区分组省略日期边界

2026-12-16，三库执行 `GOFLAGS=-benchtime=1x sh scripts/test.sh`。首次 [网关](../../gateway/collection_test.go) 仍要求省略上海时区日期时报错。改为与独立 SQL 对照客户过滤和金额条件，验证单次目标请求，另以纽约检查范围过大。修正后整套脚本通过。单次基准只检查可执行性，耗时另测。

- [日历分组](08-aggregate.md#日历分组)沿用 `timeZone` 和顶层 UTC 列条件。[TestZonedBucket](../../time_bucket_test.go) 在三库核对上海两个年代的日期归属、无边界及两种单边查询，每个请求一条 SQL。另核对纽约回拨瞬间的分钟分组、无效日期、倒置区间和转换边界上限。
- [TestAnalytics](../../analytics_test.go) 沿用 GraphJin 分析模式的时间分区要求。省略边界不会自动放开分区，单边过滤和授权豁免均只统计当前租户的 257 行。超出转换预算时即使允许不加分区条件也在 SQL 前拒绝。此项不改变上游严格回放通过数。
- [仪表盘](../../cms/tests/content.spec.ts) 用真实自省校验文档和变量。内联、S3 两种存储分别连接 SQLite、PostgreSQL 与 MySQL，每组 7 项，共 42 项通过。覆盖上海无界保存、重载、单边过滤，按租户及 UTC 零点区间独立统计评论。纽约全时段保存失败后可改选固定日期或滚动天数。
- Apple M1 Max，SQLite 内存库，`BenchmarkCalendarZone` 使用相同的 1000 条逐小时记录和按月计数求和查询，预热后各跑三轮 500 ms。按最近转换点优先生成 CASE，上海无界查询中位耗时从 1619 降至 724 µs，分配约 84.8 KB、362 次。有起止日期时上海 590 → 595 µs，纽约 654 → 655 µs。测试与其他回归部分重叠，数据集中在近期，未测内部扫描行数，不外推历史数据占多数时的性能。

## 联合编辑与布局冲突对照

SQLite、PostgreSQL、MySQL 的引擎竞态回归覆盖 [N04](15-nested-mutation.md#n04) 中间层只核对旧值、混合更新、错误下标和事务回滚。三库分别使用内联和 S3 存储跑 [CMS 浏览器测试](../../cms/tests/content.spec.ts)，每组 4 项，共 24 项通过。

- 作者、文章、译文联合修改时，采用文章最新值后仍可更新译文，核对请求和写入历史。商品规格按键创建及分类联合编辑核对 JSON 成员、跳过已接受的记录与后续冲突定位。
- 仪表盘同一面板高度分别为原值 5、草稿 6、远端 8。查看后重试仍被拒绝，独立 SQL 确认高度为 8。另一面板移入造成重叠后，刷新对照并等其移出，原草稿可保存为 7。

本组只统计上述定向回归，不增加 GraphJin 原断言通过数。

## JSON 成员批量等值筛选

2026-12-16，[TestJSONKeySet](../../predicate_keys_test.go) 在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 上用独立的整型列作为对照。每个分支按主键、布尔和整数成员做等值比较，支持成员顺序不同、前置参数和否定。额外键、不同成员、空值条件按常规筛选处理。分别拒绝 JSON 列、布尔成员和整数成员，核对零条数据查询。深度超过 24 的成员条件不能通过集合优化绕过限制。

Apple M1 Max，SQLite，10,001 行，`BenchmarkJSONKeySet` 从同一数据集取两行。Go overlay 对比本轮修改前后的编译器，每组 500 ms × 3，取中位数。

| 分支数 | 耗时，毫秒 | 每次分配，字节 | SQL 字节 |
|---|---|---|---|
| 2 | 0.139 → 0.102 | 48,367 → 33,661 | 1,098 → 590 |
| 50 | 2.515 → 0.675 | 857,813 → 291,873 | 25,050 → 974 |
| 200 | 11.126 → 2.597 | 3,354,323 → 1,101,361 | 99,900 → 2,174 |

另取 10,001 行，查表尾 50 或 200 个主键，按编号升序返回前 20 条。使用每个分支外加一层单项 `and` 的普通 `or` 作计划对照。SQLite 从多路索引合并变为按主键查询，PostgreSQL 18 两者都使用位图堆扫描。MySQL 8.4.2 单独使用带 JSON 表达式的行值 `IN` 时曾选择全索引扫描。方言声明需要显式主键范围后，两个规模均恢复主键范围访问。200 项的最终语句绑定 802 个参数，其中 200 个用于额外的主键列表。MySQL 语句共 2,696 字节，普通对照为 121,100 字节。计划对比不代表三库实际延迟。

CMS 浏览器在三库分别使用内联与 S3 存储，每组 146 项通过，共 876 次。运行前后对照前端构建产物摘要。覆盖[分类与商品联合编辑](../cms.md#联合编辑已有记录)、[面板位置对比](../cms.md#面板布局)和连续两次旧值冲突。引擎增加 JSON 等值优化后，三库各重跑仪表盘、商品规格、嵌套表单及商品联合编辑，共 12 项通过。

本轮 GraphJin v3.28.38 严格回放退出 1，三库 1,008 个原文和显式改写断言状态与前轮稳定基线逐项一致，没有超时。含 AdventureWorks 的 PostgreSQL 显式改写通过 144/202，MySQL 99/162，SQLite 96/162。回放启动后又调整了 MySQL 主键范围提示和参数预分配，最终代码已重跑三库引擎竞态测试、表尾执行计划和上述 12 项浏览器测试。未把计划优化计为新的上游通过项。

## 面板布局并发校验

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 的 [TestPanelLayout](../../examples/cms/panels_test.go) 核对关闭回读、两根互换位置、批改回滚、两条独立连接争用同一位置，独立 SQL 检查只有一次成功。三库浏览器各跑仪表盘和嵌套表单两项，覆盖另一面板移动后的冲突、修正和重试。这里未重跑全部浏览器场景。

对每组最多 200 个主键，SQLite 检查重叠用一次查询。PostgreSQL 与 MySQL 先按编号锁定目标仪表盘，再执行重叠查询。查询只返回是否存在冲突。锁竞争导致的数据库失败仍返回通用错误。

Apple M1 Max、SQLite、50 个已定位面板，复用事务执行相同的 GraphQL 批改并回读编号，重复三轮取中位数。仅切换宿主是否注册布局检查。修改 1 项从 0.685 ms 增至 0.702 ms，分配从 25,809 增至 27,592 字节。修改 50 项从 1.698 ms 增至 2.071 ms，分配从 295,137 增至 302,510 字节。该测量不含提交及网络耗时。

## 批量等值条件与逐项修改

[条件编译器](../../predicate.go)识别包含主键的同形等值分支，复用 `catalog.BindRows`。在分支全部符合条件后才提交参数和授权字段。[TestKeySet](../../predicate_keys_test.go) 用独立 SQL 比较带排序规则的文本、可空列、否定、重复主键、前置参数、混合条件和租户过滤，核对字段拒绝时不执行数据查询。

三库一次性建表 10,001 条节点记录，按主键升序取前 20 条。每个分支同时核对编号、原上级和名称。用单项 `and` 包裹各分支保留普通 `or` 作为计划对照。50 和 200 项均观察到 SQLite 从多路索引合并转为按主键查找，PostgreSQL 18 都使用位图堆扫描，MySQL 8.4.2 都使用范围访问。200 项时均绑定 601 个参数。SQLite 与 MySQL 的查询文本从 14,276 缩至 1,720 字节，PostgreSQL 从 15,971 缩至 3,415 字节。对照多一层括号，文本大小仅说明这两份查询的差异。

[子项分别修改](../transactions.md#分别修改已有子项)与根字段批改共用输入解析、授权列汇总、校验和单条 CASE 更新。每层先按关联和原值锁定目标，再处理下层。缺少目标时只依据提交顺序返回冲突下标。CMS 将共享文本、日期与单项覆盖合并，始终生成一份 `changes` 列表。

2026-12-16，三库的 `TestRelatedChanges` 和 `TestNestedRelatedLimit` 覆盖两层逆序修改、重复与越界目标、原值冲突、输入校验失败及事务回滚。可选的 `expected: null` 跳过旧值校验，显式传入 `expectedCount: null` 仍报错。

Apple M1 Max 上 SQLite 三轮基准取中位数，关闭回读。根记录加两层各 200 条时，逐行核对原值并共用修改值的 `BenchmarkCheckedRelated` 从 16.50 ms 降至 5.17 ms，每次分配从 3,120,170 降至 2,448,402 字节。两层各 1 条时从 104 变为 106 µs。新增逐项传值的 `BenchmarkIndividualRelated` 在 401 条时为 8.56 ms。以上均执行 6 条 SQL。

CMS 浏览器首轮 868/870，两项超时，期间重建了前端。固定构建产物并核对运行前后摘要后，三库各跑内联和 S3 两组，每组 145 项全部通过。恢复可选原值的空值语义后，三库再跑关联修改、切换账号、日期范围、目录递归删除，共 12 项通过。

GraphJin v3.28.38 严格回放仍退出 1。原文与显式改写分别通过 PostgreSQL 15/202 与 144/202、MySQL 6/162 与 99/162、SQLite 6/162 与 96/162。SQLite 并行运行偶有单项超时，原因待查。单工作线程复跑的 324 条状态与前轮基线逐项一致。

## 已有关联的并发校验

2026-12-16，[关联更新测试](../../write_relation_test.go)在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 的临时库上执行。根记录旧值不符、根条件命中两条、下级只有部分记录仍匹配、计数越界、漏传计数变量或显式空值均失败。末层数量冲突返回输入路径，独立 SQL 核对三层没有部分写入。`TestNestedRelatedLimit` 用两组各 200 条的主键、原归属和旧值校验真实写入。关闭回读后仍为三次查询、三次写入。

[联合编辑表单](../../cms/src/RelatedRows.vue)按自省和字段授权生成入口。[浏览器用例](../../cms/tests/content.spec.ts)勾选两篇文章和一条译文，另一个请求先修改第二篇正文。表单按关系名提示冲突并保留译文标题，此时文章和译文的更新历史各为 3、1 条，包含先前的接口操作和并发写入。恢复旧值再保存后分别为 6、2 条。撤销正文修改权限并重载后，标题仍可编辑，正文入口消失，直接提交被拒绝，三表和历史均保持原值。

三库各运行内联与 S3 兼容存储两套浏览器测试，每组 145 项，共 870 次通过。执行 `sh scripts/test.sh`，补跑最终引擎三库 `go test -count=1 -tags sqlite_fts5 -p 1 -race ./...`、构建和静态检查。固定上游的 GraphJin 三库 Go 回放通过，包含关联范围和多层修改。此轮未重跑上游完整严格断言，原文差距沿用下节记录。

Apple M1 Max，SQLite，`go test -run '^$' -bench '^Benchmark(Nested|Checked)Related$' -benchmem -count=3 .`，下表取中位数。两组写入相同记录并回滚，均为六条 SQL。普通条件按每层同一名称筛选，逐条核对额外传入每行三列的旧值条件及层级计数，语义和输入量有差异。

| 总记录数 | 普通条件耗时 | 逐条核对耗时 | 普通条件分配字节 | 逐条核对分配字节 |
| ---: | ---: | ---: | ---: | ---: |
| 3 | 77.5 µs | 103.9 µs | 24,353 | 40,218 |
| 101 | 205.1 µs | 2.56 ms | 57,642 | 799,029 |
| 401 | 560.5 µs | 16.50 ms | 164,146 | 3,120,170 |

对 `BenchmarkCheckedRelated/200` 单独采样五秒。CPU 样本中 SQLite 的绑定与首次执行占 42.1%，准备语句占 15.5%。按分配字节统计，GraphQL 依赖中的 `isValidInputValue`、`specCoerceValue`、`coerceValue` 三者直接分配合计占 64.5%。下一步优先对照同形 `or` 与批量键值条件的 SQL 计划，核对三库的空值、排序规则、权限和部分匹配，保留变量类型校验。

## 多层关联更新

2026-12-16，SQLite、PostgreSQL 18 和 MySQL 8.4.2 上运行 [TestNestedRelatedUpdate、TestRelatedDepth 和 TestNestedRelatedLimit](../../write_relation_test.go)。根记录、条目、笔记与作者这四组记录按关系集合锁定，回读在内共五次查询、四次写入。中间连接键拒读、更新目标不可用、循环回到已处理的记录、修改路径上的外键、上层约束失败，独立 SQL 均未观察到部分提交。

[树形更新](../transactions.md#多层关联更新)用自省可见的递归变量写入八层，第九层执行零条数据 SQL。根节点、200 条中间记录、200 条末端记录关闭回读后共三次查询和三次写入。末端增加一条后，单个父项最多只有两条子项，整个关系却有 201 条，仍须拒绝，402 条记录保持原值。

[CMS 验收](../../cms/tests/content.spec.ts)在浏览器完成嵌套新增后从真实自省校验 `AuthorsRelatedUpdates` 文档与变量。一次修改作者介绍、两篇文章正文及其中一篇的译文。无德语译文时失败，改选英语后成功，分别用独立 SQL 核对三张表。这部分是 GraphQL 接口验证。[表单](../cms.md#联合编辑已有记录)另测并发修改、历史和撤权。

[GraphJin 回放工具](../../internal/graphjintest/explicit_test.go)按自省逐层拆分已有关系修改，移入和移出仍限根参数。[原例和扩展](../../internal/graphjintest/compiler_test.go)分别执行五条和七条数据 SQL。扩展示例的评论条件使用与、或、非组合，仅商品 2 的评论被更新。

Apple M1 Max 上单独运行 SQLite 的 `BenchmarkNestedRelated` 三次。分别更新 3、101、401 条记录时，每次均执行六条 SQL，耗时中位数为 80.8、197.2、536.8 微秒，分配字节数中位数为 24,274、57,541、164,076。该测试关闭回读，未包含网络开销。

三库集成、竞态检查和网关回归通过。CMS 在三库分别使用内联存储与本地 S3 兼容存储，每组 145 项，共 870 次通过。GraphJin 严格回放仍未通过。按原文、显式改写的顺序，PostgreSQL 为 15/202、144/202，MySQL 为 6/162、99/162，SQLite 为 6/162、95/162。SQLite 显式改写的 `Example_query` 首次超时，单独重跑 SQLite 全组恢复为 6/162、96/162，逐项状态与上轮一致。超时原因未确认，未调整断言或时限。

## 关联输入、布局批改与范围筛选

2026-12-16，[输入定位](../operations.md#批量修改失败的输入位置)在三库通过 [TestDerivedWritePaths](../../cms_test.go)、[TestInsertInputPath](../../write_relation_test.go)、[TestJSONMerge](../../json_fields_test.go) 和 [TestWriteJSONRows](../../json_rows_test.go)。过滤后解析文本失败只锁定一次，无写入。字段名在出错时从写入定义取出。整批目标检查仍不猜测行号。

[布局](../../cms/src/PanelGrid.vue)、归属调整、历史恢复共用 [guardedEdit](../../cms/src/api.ts)。按实际发送的补丁列表查找记录，先核对响应字段，避免套用到同一请求的其他根。三库浏览器验证面板高度超出策略上限时标记面板并保留草稿，按原值重试保存成功。SQLite、PostgreSQL 18、MySQL 8.4.2 分别使用内联与本地 S3 兼容存储，六组各 145 项通过，共 870 次。四组服务端数据库的宿主竞态检查通过。

[编译器语义对照](../../internal/graphjintest/compiler_test.go)使用固定种子库 SQLite、PostgreSQL 12 + PostGIS 3.3、MySQL 8.4.2。带竞态检查的 `TestReplay/.*/(range_|bulk_)` 三库各五组通过。每库执行 [F01](03-filter.md#f01) 的 14 份查询、三份拒绝文档、一份关联修改，以及 [M07](14-mutation.md#m07) 的三份批改、八组不合法输入与单对象缺少条件的检查。每个关联范围更新执行五条数据 SQL，三种按主键批改各三条。名称长度约束仍按原值拒绝，双字符名称用于验证成功路径。独立对照不增加严格通过数。

`sh scripts/test.sh` 通过。根模块、网关、宿主和 GraphJin 回放模块的常规测试、构建、vet 通过，CMS 构建和测试脚本严格类型检查通过。

本轮 `sh scripts/test-graphjin.sh --require-all` 返回 1，与前次的 `coverage.tsv` 逐项相同。PostgreSQL 原文 15/202、显式 144/202，含 AdventureWorks 1/22、22/22。MySQL 6/162、99/162，SQLite 6/162、96/162。关联范围更新和逐条件拒绝的独立测试在严格重放启动后另跑，未纳入该统计。

Apple M1 Max，SQLite，50 条父记录，其他测试结束后单独运行三轮 `BenchmarkChildInsert`。两层和三层新增中位数分别为 487、689 µs/op，上一轮为 493、714 µs/op。分配次数中位数仍为 4,281、5,890，未据此推断提速。

## 批改输入位置与编译器对照

2026-12-16，SQLite、PostgreSQL 18 和 MySQL 8.4.2 的 [TestChangeInputPath](../../validation_test.go) 与 [TestSnapshotRestore](../../snapshot_test.go) 验证了过滤后定位、输入条件、回滚及内部恢复路径。只有过滤掉部分记录且写入校验失败时才按主键查找原始序号。成功路径沿用原有压缩，不为记录下标另建数组。

[批改编译器对照](14-mutation.md#m07)独立使用 SQLite、PostgreSQL 12 + PostGIS 3.3 和 MySQL 8.4.2 的固定上游种子。带竞态检查的 `TestReplay/*/bulk_updates` 六个子例均通过。原变量按上游辅助函数提供，单字符商品名违反真实表约束。执行成功的对照改为双字符名称，保留主键、字段、查询和筛选条件。两条编译器文档在严格报告中仍为 inventory-only，未改写原始统计。

[浏览器回归](../../cms/tests/content.spec.ts)首次全量执行时发现前序用例已删除商品 2。库存校验现自行创建、清理跳过的商品，核对两笔库存、响应别名和原始下标。三级新增另验漏填标题时零突变、修正后清除标记、空白标题由宿主拒绝。修正后重跑 SQLite、PostgreSQL 18、MySQL 8.4.2 及内联、本地 S3 兼容存储的六种组合，各 145 项通过，合计 870 次。四组服务端数据库的 CMS 宿主竞态测试通过。

`sh scripts/test.sh`、四模块常规测试、构建与 vet、回放模块竞态测试、CMS 构建和测试脚本严格类型检查通过。Apple M1 Max、SQLite，浏览器回归结束后运行三轮 `BenchmarkChildInsert`，50 条父记录两层和三层新增中位数分别为 493、714 µs/op，分配次数中位数 4,281、5,890，与上一轮分配次数相同。该基准只衡量共用错误包装的新增路径，批改以执行语句数核对。

`sh scripts/test-graphjin.sh --require-all` 返回 1，`coverage.tsv` 与前次逐项相同。PostgreSQL 原文 15/202、显式 144/202，包含 AdventureWorks 1/22、22/22。MySQL 6/162、99/162，SQLite 6/162、96/162。本轮另加的编译器对照在独立临时库运行。

## 多外键新增与错误定位

[N02](15-nested-mutation.md#n02) 的三库测试把三条父记录中的子项合成一个批次，中间一条父记录无子项。第三条父记录的第二个子项未通过输入校验，`inputPath` 还原为 `["insert",2,"storiesByOwner",1]`。保留 GraphQL 响应字段别名和原校验错误的 `code`。正向新增与已有记录绑定混用时只计算实际新增的父项映射。独立 SQL 验证事务回滚、两个外键的反向归属。映射仅在发生错误时沿已有批次回溯，成功不生成输入路径或追加诊断查询。

[CMS 表单](../../cms/src/NestedRows.vue)按外键元数据区分同一对集合的多条关系。三库定向测试创建作者的两条推荐，SQL 对照推荐方向。分别展开两处引用，核对各自的推荐理由和必填外键不提供移出。跨租户目标拒绝写入。三级新增的错误定位到第二篇文章的第一条译文，纠正后整批保存。

2026-12-16，`sh scripts/test.sh` 通过，根模块、网关、示例宿主、GraphJin 回放模块的常规测试、构建与 vet 通过。CMS 构建和测试脚本严格类型检查通过。SQLite、PostgreSQL 18、MySQL 8.4.2 各跑内联与本地 S3 兼容存储，六组各 145 项通过，共 870 次。另有四组 PostgreSQL 和 MySQL 的宿主竞态测试通过。旧示例库需补推荐关系表、索引和相关策略约束，详见[多条外键](../cms.md#多条外键指向同一集合)。

Apple M1 Max，SQLite，`go test -run '^$' -bench '^BenchmarkChildInsert$' -benchmem -count=3 .`。两层与三层的中位数分别为 498 和 734 µs/op，上一版为 492 和 693 µs/op。两组分配次数中位数仍为 4,281 和 5,890。测试时并行负载不同，未验证延迟改善。没有为定位多行约束失败拆分批量 SQL。

`sh scripts/test-graphjin.sh --require-all` 返回 1，coverage.tsv 与上一轮逐项一致。原文与显式回放分别为 PostgreSQL 15/202 与 144/202、MySQL 6/162 与 99/162、SQLite 6/162 与 96/162。AdventureWorks 已计入 PostgreSQL，原文 1/22，显式 22/22。

## 从父记录调整已有子项

[归属编辑器](../../cms/src/ReferenceEditor.vue)复用候选项控件和带条件批改。第一次打开用一条 GraphQL 查询按别名读取移入与移出候选。移入候选在搜索和翻页时带回旧父键，无需逐项查询。移出候选受当前父键限制。保存只发送一条 `changes` 突变。

SQLite、PostgreSQL 18 和 MySQL 8.4.2 定向验证[作者引用和归属变更](../../cms/tests/content.spec.ts)。先翻阅 101 篇文章，再对另一批 54 篇文章搜索和翻页。另一账号把最后一篇从作者 1 移给作者 2，编辑者提交时三条改动全部拒绝。重新读取后提交，独立 SQL 验证已移入两条、移出一条。管理员撤销作者字段更新权限后，仍能查看引用，归属调整按钮消失，直接调用批改也被拒绝。该流程不要求更新父表。

2026-12-16，CMS 通过 `pnpm run build`、测试脚本严格类型检查和 Prettier 核对。最终版本在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 上分别运行内联和本地 S3 兼容存储，六组 Playwright 各 144 项通过，合计 864 次。另有四组 PostgreSQL 和 MySQL 宿主竞态测试通过。本次变更只涉及示例客户端、验收用例与说明，沿用已有引擎公开 API，未扩大 GraphJin 上游用例统计。

## 自省驱动的嵌套新增表单

[工作台](../../cms/src/Workspace.vue)从启动时已有的 Workspace 查询获取新增输入的列表字段。与可读反向关系和可新增父键取交集后，[嵌套控件](../../cms/src/NestedRows.vue)复用同一套字段组件、选项查询、类型转换与写入编码。关系信息和候选页仅在本次表单中共享。SQLite、PostgreSQL 18 和 MySQL 8.4.2 的 [Playwright](../../cms/tests/content.spec.ts) 定向测试分别通过两条表单场景和一条接口场景。

- 以编辑账号连续添加三篇文章并移除中间一篇。分类候选只查询一次，加载期间禁止保存。第一篇关联已有分类，第二篇新增英文译本。译文标题只有空格时提交失败，独立 SQL 核对作者和两篇文章均未写入，原输入可继续修改。纠正后一次提交成功，校验 GraphQL 变量和三表联查结果。
- 禁止新增正文时隐藏正文控件，仍能填写标题。取消重开后无残留子项。切换英文，390 像素宽的表单没有横向溢出。禁止新增作者外键后重新发现能力，添加文章入口消失。直接提交同一关联仍被服务端拒绝，父行未写入。

## 逐行省略新增字段

[M01](14-mutation.md#m01) 的 `TestGeneratedBatch` 在四行中依次写入下限、下限、上限、下限。两种列集合大小相同，按相邻关系分成三组，保留数据库默认值、显式空值和实际主键顺序。SQLite 和 PostgreSQL 共 3 次写入和 1 次回读，MySQL 逐行获取生成主键，共 4 次写入和 1 次回读。显式主键与生成主键仍须分批提交。

[N02](15-nested-mutation.md#n02) 覆盖三级写入、末组失败回滚和省略不同字段。CMS 的 Playwright 请求通过 GraphQL.js 从自省重建的 schema 校验。创建一名作者和三篇文章后，独立 SQL 按作者和租户查询标题并按主键核对顺序。该用例验证接口，嵌套表单仍需独立验收。

SQLite、PostgreSQL 18、MySQL 8.4.2 各跑内联存储和 S3 兼容存储，六组 Playwright 各通过 141 项，共 846 次。四组 PostgreSQL 和 MySQL 宿主竞态测试通过。三库回放额外验证了嵌套行的第二个外键，原始 202 个 SQL 用例没有增删。运行 `sh scripts/test-graphjin.sh --require-all` 仍返回 1，原文与显式回放分别为 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。两轮 coverage.tsv 与上一版逐项一致。

Apple M1 Max、SQLite，`go test -run '^$' -bench '^BenchmarkChildInsert$' -benchmem -count=3 .`，每次新增 50 对父子记录、回读父键并回滚。两层和三层耗时中位数分别为 492 和 693 µs/op，分配 4,281 和 5,890 次。上轮全套基准为 4,820 和 6,674 次。同列记录只需在每组首行排序列名。两轮并行负载不同，不据此推断延迟改善。

## 跨批动作与全文高亮

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2。[动作选键](../../action_rows_test.go)在列表最大页长为 1 时选择 201 条。按主键倒序返回 201 个结果，测试回调本身不访问数据库。引擎执行一次选键、两次回读。只写时一次选键、零次回读。末批返回 false、跨批重复键、预期数错误均被拒绝。[宿主](../../examples/cms/accounts_test.go)另用 401 条对照独立 SQL，中间 399 条和首尾两条按原次序更新，再跨三批撤销。

[BenchmarkRuleSelection](../../examples/cms/accounts_test.go)使用 Apple M1 Max、Go 1.27.4、SQLite，运行 `go test -run '^$' -bench '^BenchmarkRuleSelection$' -cpu 1 -count=5 -benchmem .`。同一外部事务中交替设置排序值，均按稳定主键顺序处理 401 条，关闭回读。每轮结束用物理表核对全部 401 条。五轮中位数如下。

| 调用方式 | GraphQL 操作数 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| 客户端指定页长 200，三次提交 | 3 | 6396890 | 756073 | 8463 |
| 一次提交预期数 401 | 1 | 5068826 | 730155 | 7910 |

这组对照只覆盖本地引擎、示例授权和数据库工作，不含网络或提交时延。两组都会执行三批物理修改。一次提交减少了重复选键、授权和解析参数的工作。并发验收期间耗时波动较大，不能据此预测生产吞吐。

[列级全文高亮](12-search.md#列级全文高亮)在 PostgreSQL 和 SQLite FTS5 逐项对照独立 SQL，两个来源列和相关度共一条查询，无投影时 SQL 不含高亮函数。MySQL 校验缺少高亮字段且直接选择时零条 SQL。示例手册用 SQLite FTS5 实例的真实自省重建客户端 schema，校验 9 个访问规则操作及高亮查询，新增名称为 Green Tea 的标签后验明两词分别带有命中标记。

两轮完整浏览器回归分别覆盖跨批操作和合入高亮后的版本。合入后的 SQLite、PostgreSQL 18 和 MySQL 8.4.2 各用内联存储、本机 S3 兼容存储验证 140 项，共 840 次，全部通过。四组服务端数据库另通过宿主竞态检查。工作台验证删改 201 条记录、最后一批约束冲突回滚，以及搜索标签后显示命中词和清除搜索后去掉标记。

常规测试、竞态检查、vet、构建及 `sh scripts/test.sh` 已通过。第一次合入高亮后的脚本在根模块 vet 阶段误收录临时冲突探针，移出 Go 包后重新完整执行通过。最终基准中 50 行普通列表、指定顺序列表、字面搜索分别为 1425、1472、1456 次分配。与上一轮差异在 1 次以内。CMS 构建、浏览器测试 TypeScript 检查、GraphJin 独立模块 FTS5 竞态测试、VitePress 构建和 72 个 Case 对 202 个函数的静态关联检查通过。

两轮 `sh scripts/test-graphjin.sh --require-all` 均退出 1，coverage.tsv 与搜索授权阶段基线逐字节相同。原文和显式通道依次为 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。PostgreSQL 已含 AdventureWorks 1/22、22/22。独立 [GraphJin 风格的嵌套高亮](12-search.md#列级全文高亮)通过，另对照了[冲突等待和上游 SQL 标记](14-mutation.md#m06)，两者均未改写上游断言或计入额外通过数。

## 跨字段搜索按列授权

2026-12-16，临时 SQLite、PostgreSQL 18 和 MySQL 8.4.2 启用竞态检查。[TestScopedCrossFieldSearch](../../search_test.go)用独立 SQL 核对名称和分数各自的行条件、租户、列表与计数。两根字段共一条 SQL。保持数据修订值不变，撤回分数读取权限后订阅由两条变一条，旧游标、显式读取、筛选和排序被拒绝，均未发出数据查询。撤回全部候选列后列表为空、计数为零。授权系统的普通错误和全文索引来源列被拒绝仍终止查询。

[TestJSONMerge](../../json_fields_test.go)在三库验证只用已登记的成员搜索，拒绝未声明、嵌套及公开名代替物理路径。限制重量后仍能查标签。整列中未公开的内容不参与匹配。[TestActionSelector](../../action_rows_test.go)核对批量动作中受限标题没有匹配，不执行回调，预期数不符时报错，仍能用编号选键。

[商品和文章验收](21-cms.md#跨字段搜索)使用 SQLite、PostgreSQL 18 和 MySQL 8.4.2，各运行内联存储及本机 S3 兼容存储。六组各 139 项通过，共 834 次。另有四组服务端数据库宿主竞态检查通过。使用 SQLite 示例实例从自省重建 schema，校验访问规则的 9 个文档操作及示例变量。根模块、gateway、示例宿主、GraphJin 独立测试模块通过常规测试、竞态检查、vet 和构建。`sh scripts/test.sh` 通过，包含三库临时实例、FTS5 和基准。

Apple M1 Max、Go 1.27.4、SQLite，执行 `go test -run '^$' -bench '^(BenchmarkList|BenchmarkCrossFieldSearch)$' -cpu 1 -benchmem -count=5 .`。同一租户 50 行，全部命中并返回编号和名称。五轮中位数如下。

| 操作 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| 普通列表 | 171082 | 145393 | 1423 |
| 编号和名称搜索 sample | 196960 | 147361 | 1454 |

搜索增加约 26 微秒、1968 字节和 31 次分配。此处采用固定租户策略，不包含 CMS 角色加载。与上轮默认并发基准比较，普通列表和指定编号顺序列表仍分别分配 1424 和 1472 次。负载不同，耗时不作跨轮速度比较。

`sh scripts/test-graphjin.sh --require-all` 退出 1。与上一次完整基线的 coverage.tsv 逐字节相同，1008 个适用通道结果未变。PostgreSQL 原文 15/202、显式 144/202，其中 AdventureWorks 原文 1/22、显式 22/22。MySQL 原文 6/162、显式 99/162。SQLite 原文 6/162、显式 96/162。全文检索与本次字面搜索分别验收，未将 CMS 测试计入上游通过项。

## 联合视图跨字段搜索

[引擎独立测试](../../search_test.go)在三库验证 `search` 跨字段匹配、与 `where` 取交集、数量、租户、撤权、游标隔离和订阅更新。查询页和计数共一条 SQL，拒绝显式字段时零条。仅数值列不能解释搜索词时返回零条记录。与 [CMS 扩展](../../extensions/cms/cms.go)共用存储类型映射。搜索范围由宿主登记。最初所有来源列统一授权，后续按候选列[动态授权](../policy.md#搜索字段权限)。

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 分别使用内联和本机 S3 兼容存储，六组各 139 项通过，共 834 次。四组服务端数据库分别通过宿主竞态测试。[访问规则](../../examples/cms/accounts_test.go)同一搜索词分别命中排序值和策略名，计数、未筛选总数和分页共一条视图查询。并发转移、撤销及替换策略后核对成员归属。数量相同仍不能证明成员未变。浏览器从自省验证跨字段搜索不公开相关度，并用账号、角色、公开访问三张物理表核对条件更新与撤销。另从 SQLite 实际自省重建客户端 schema，校验手册九份操作和 EditRules 变量。

[配置控制台](../console.md#跨字段搜索列)在三库和文件配置存储中验证宿主范围、停用、发布和恢复。另用本机 Chromium 在 SQLite 临时只读视图上选择名称列，确认保存草稿时仍拒绝搜索，预览显示 `Query.readings(search:)`，发布后自省校验通过，字面匹配 `mixed%_` 只返回编号 1。[组合网关](../../gateway/workspace_test.go)在 SQLite 验证远程根和跨服务关联两处新增参数及实际关联过滤。

普通列表基准沿用下节相同机器和 50 行 SQLite 数据。普通列表 360137 → 316128 ns/op，主键列表排序 302964 → 331930 ns/op，每次分配分别保持 1424 和 1472 次。测试期间并行运行浏览器及数据库回归，未隔离延迟噪声。这两项不衡量子串搜索吞吐。

`sh scripts/test-graphjin.sh --require-all` 退出 1。显式回放 PostgreSQL 144/202、MySQL 99/162、SQLite 95/162。AdventureWorks 显式 22/22，包含在 PostgreSQL 内。1008 条断言中 1007 条状态与上轮相同，SQLite 显式 `Example_insertWithCamelToSnakeCase` 本轮超时。重新创建 SQLite 种子，单独执行两个通道各 162 项，全部状态与上轮一致，显式 96/162。同一显式用例另用独立库副本连续三次通过。原文仍因未声明变量失败，未修改断言或延长用例时限。未确定超时原因。

## 业务动作按查询选择

[引擎三库独立测试](../../action_rows_test.go)使用最大列表页长 1，并在同一事务下统计 SQL。按显式编号调用布尔动作无需查询目标，按条件调用一次选键。按条件修改后返回资源记录，选键和回读各一条 SQL，结果保持选键次序。测试回调不写入，业务写入另见下文。条件无匹配时不调用回调，未指定数量和页长时超过 200 条、数量不符、视图主键重复时拒绝。主键读取、条件列或排序列被拒绝时不查询目标。按本表列排序覆盖空值位置、相同排序值用主键确定次序、页长和偏移。

单值关联排序在同一条选键 SQL 内连接目标。跨租户关联按空值处理，测试覆盖空值在前、空值在后、偏移、拒绝读取排序列时零 SQL。[全文检索测试](../../search_test.go)对照三库各自的相关度 SQL，跳过首条并选一条，另验证搜索词和普通条件的交集。空白搜索、缺少搜索词的相关度排序、无权检索任一索引列时都不执行数据 SQL。

PostgreSQL 限定锁定主表，避免锁定左连接中可为空的一侧。MySQL 8.4.2 初测外层锁定派生表时，另一连接仍能读到待操作的行。改为将索引命中结果按主键连接回物理表，仍用一条 SQL。两库均用独立连接在事务结束前执行 `FOR UPDATE SKIP LOCKED`，确认跳过目标行。SQLite 不提供同类行锁。

[示例动作](../../examples/cms/access_rules.go)从联合视图选择记录，沿用按物理表分组锁定、修改和撤销。查询范围按选键时的结果确定。未锁定联合视图，数量检查不提供成员或每行旧值的一致性保证。需要核对快照时使用显式修改列表。

2026-12-16，新增按账号编号升序、空值在前并跳过两行的访问规则修改，校验真实自省、账号 UUID 和三张物理表。SQLite、PostgreSQL 18、MySQL 8.4.2 分别使用内联与本机 S3 兼容存储，六组各通过 139 项，共 834 次。此示例使用联合视图，普通表全文锁定修复另用三库独立竞态测试和根模块三库回归验证。

同机 Apple M1 Max、Go 1.27.4、SQLite 临时库，50 条商品全部读取 id 和 name。与上一轮脚本对比，普通列表从 403117 变为 360137 ns/op，1424 次分配不变。主键列表排序从 493545 变为 302964 ns/op，1472 次分配不变。两轮均与其他测试并发，单次结果只用于检查分配回归，不能推断选键提速。

2026-12-16，加入按条件排序和分页后，SQLite、PostgreSQL 18 和 MySQL 8.4.2 分别使用内联与本机 S3 兼容存储，六组各通过 139 项，共 834 次。四组服务端数据库通过额外宿主竞态检查。浏览器验证按排序降序跳过一行、只更新一行，对照物理表确认目标账号的 UUID，另外两行保持不变。按策略关联名称统一更新、按主体类型撤销、后续根失败整批回滚、界面修改和撤销全部筛选结果也已通过。另从真实自省重建客户端 schema，校验访问策略手册中的七个操作与 EditRules 变量。通过三库脚本、各 Go 模块测试、竞态、vet、构建、前端构建、搜索边界用例与测试类型检查。

同轮 `sh scripts/test-graphjin.sh --require-all` 退出 1。三库 1008 条断言状态逐项未变，coverage.tsv 与上一轮逐字节相同。显式回放 PostgreSQL 144/202、MySQL 99/162、SQLite 96/162、AdventureWorks 22/22。业务动作条件选择的验收不计入 GraphJin 通过数。

## 访问规则按行批改

[示例表单](../../cms/src/AccessRuleForm.vue)与[宿主动作](../../examples/cms/access_rules.go)复用 [M07](14-mutation.md#m07) 的按键赋值。统一修改和逐行修改都走 `updateAccessRules(changes:)`。本次从 SQLite 的真实自省重建客户端 schema，使用 GraphQL.js 校验[手册](../cms.md#访问策略)中 Rules、RulePage、CreateRules、EditRules、RevokeRules 五个操作和 EditRules 变量。浏览器再检查实际表单请求和变量。

[BenchmarkRuleChanges](../../examples/cms/accounts_test.go) 在 Apple M1 Max、Go 1.27.4、SQLite 临时文件上交替写入两组不同的排序值。每轮 200 个角色绑定，使用同一事务、同一宿主回调和预先构造的输入。400 ms × 3 取中位数。运行时另有浏览器和数据库回归，耗时只用于本机对照。未计 GraphQL 解析、授权、回读和网络成本。

| 每次调用的行数 | 每 200 行 SQL | 耗时 | 分配字节 | 分配次数 |
|---|---:|---:|---:|---:|
| 1 | 800 | 11.058 ms | 1108571 | 26246 |
| 200 | 4 | 2.490 ms | 235038 | 2600 |

每次动作检查三张来源表，仅对有变化的来源写入。四条 SQL 适用于同一来源且未转移主体的这组数据。转移主体另有删除和插入。独立用例还检查 200 条统一赋值、按行写入与清空交替、重复保存不执行写入，并直接查询物理表核对 200 条结果。

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 各跑内联和本机 S3 兼容存储，六组各通过 138 项浏览器测试，共 828 次。四组服务端数据库另通过宿主竞态测试。三库都验证了 `TestPolicies/ruleWrites` 及混合主体原值冲突、重复主键、转移冲突、按请求序回读与表单逐行排序。通过 `sh scripts/test.sh`、Go 模块测试、竞态、vet、构建、前端构建和测试类型检查。

同轮 `sh scripts/test-graphjin.sh --require-all` 退出 1。三库的 `TestBulkUpdateMatchesRowsByPrimaryKey` 在显式通道均通过，原文缺少变量 `$data` 声明。三个库 1008 条断言的状态逐项与上轮一致，coverage.tsv 逐字节相同。原文和显式通道分别为 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。AdventureWorks 原文 1/22、显式 22/22。本次复用 SQL 生成逻辑没有提升严格通过数。

## 跨字段搜索

2026-12-16，SQLite、PostgreSQL 18 和 MySQL 8.4.2 分别使用内联和本机 S3 兼容存储。加入[跨字段搜索](21-cms.md#跨字段搜索)后，六组各 138 项通过，共 828 次。随后收紧数字解析，重新构建前端并在六组分别复跑五项，覆盖前导零、长编号越界、负排序、UUID 详情定位、JSON 成员、全文检索、关联选择及中英文筛选，30 次通过。新版本另通过三组 [Node 测试](../../cms/tests/search.mjs)。828 次全量数据属于收紧数字解析之前的构建。

[独立元数据测试](../../cms_test.go)验证字段权限与搜索提示，读取元数据执行零条数据 SQL。[宿主测试](../../examples/cms/accounts_test.go)通过两个突变别名给账号和角色规则写入不同的策略或排序，直接读取两张关联表核对。相同搜索词分别匹配策略名称和排序值，页数据与筛选前后计数合用一条视图查询。计数只统计访问规则数据 SQL。三库脚本、各模块测试、竞态、vet、构建与 CMS 类型检查通过。此批未重新运行 GraphJin 严格回放，沿用下文的未通过状态。

## 独立规则标识和排序

2026-12-16，[R03](06-relation.md#r03) 通过三库独立 SQL 对照与竞态检查。旧实现拒绝独立主键。新实现仅允许数据库可填充的独立主键，继续要求关联对有完整唯一约束。[反例](../../many_test.go)覆盖无默认值、复合主键附加列、缺唯一约束、额外必填值、可修改端点和可直接增删的附加字段资源。SQLite 另验两种不会自动生成行号的 INTEGER 主键。

[示例](../../examples/cms/policies.go)使用两张带 UUID、排序值、组合唯一约束和租户外键的表。[浏览器测试](../../cms/tests/content.spec.ts)从独立 SQL 取得四个不同标识，按 UUID 查询并核对账号、角色和策略。以自省确认关联记录只允许更新，不公开独立新增和删除参数。原值为空的两个排序值同时保存后，按排序值升序回读。第二条原值冲突时，数据库保持原顺序。另验不可直接更换目标策略，成员替换回滚后标识、排序值保持不变。浏览器打开账号关联详情，将排序值从 2 改到 5 并用 SQL 核对。详见[未覆盖的行为](23-directus.md#访问规则的持久化差异)。

独立主键与排序接入后，三库内联和本机 S3 兼容存储共六组全量浏览器测试，每组 135 项通过，含新增 UUID、原值冲突与排序编辑断言。三库 `sh scripts/test.sh`、四个 Go 模块的测试、竞态、vet 和构建、CMS 类型检查及文档构建通过。复跑 `sh scripts/test-graphjin.sh --require-all` 仍返回 1，三库 1008 行断言状态与上轮逐项一致，覆盖表、分组表和 AdventureWorks 文件均一致。下节新增的远程回放用独立的同版本三库种子另跑，不合并到严格通过数。

## 业务动作的选集回读

[独立测试](../../action_rows_test.go)将默认页长和最大页长设为 1。一次动作倒序交回 200 个键，不选择主键，逐行核对标题与预期顺序。每次操作一次写入，简单字段和包含片段、别名、单值关联的选集均为一次回读。关闭回读或回调返回空键集时零次回读。外部事务由测试显式回滚。自有事务拒绝动作、字段、关系、越权行、缺行、重复键、空键、超过 200 个键，以及同一视图键重复并且另一个键缺失的组合。每次失败后用 SQL 检查写入行保持原值。

[浏览器用例](../../cms/tests/content.spec.ts)验证真实自省可识别选集，缺少选集的创建操作在客户端被拒绝。角色、账号两条规则在一次创建中返回不同的关联。以反序主键更新，返回策略名称与两张表的独立 SQL 核对。[宿主测试](../../examples/cms/accounts_test.go)另用三个根别名读取总数、筛选计数和偏移一行的第二页，计数与三张来源表的 UNION ALL 结果对照。不计身份和权限读取，三项结果合用一条 SQL。

## 访问规则统一查询与撤销

[示例宿主](../../examples/cms/policies.go)使用 UNION ALL 视图和引擎的标准只读表查询。[独立扩展测试](../../cms_test.go)验证自定义删除动作的资源和签名、按请求授权、只读实例以及拒绝后不调用业务回调。无标准删除权限的集合不会仅凭自省中出现同名突变就显示可删除。

[宿主测试](../../examples/cms/accounts_test.go)统计统一列表只发出一条访问规则查询，另用相同 UUID 和缺失 UUID 混合输入，验证两张表的记录数相等不足以证明目标集合一致。[写入动作](../../examples/cms/access_rules.go)在事务内按角色、账号、公开访问的固定顺序分别查询目标，按 UUID 排序，PostgreSQL 和 MySQL 使用 FOR UPDATE。校验原值后按表分组写入，转移时沿用原 UUID。更新、删除均检查受影响记录数。`TestPolicies/ruleWrites` 以两个角色、一个账号和一个公共绑定验证创建执行三条 INSERT，按行修改排序和撤销分别为三读三写，重复保存为三读零写。与原来两类主体相比，每批修改或撤销多一次公开表主键查询，用于检查 UUID 是否跨表重复。身份查询和活动上下文单独执行。存量库缺少视图时停止启动并保留原数据。

`TestPolicies/ruleRace` 同时发起两条或三条 GraphQL 突变，核对返回结果和 SQL 终态。带原值的转移和带原策略集合的替换只能成功一个。转移成功时原 UUID 归角色，替换成功时账号的新绑定使用新 UUID。撤销只按 UUID 定位，允许在转移提交后删除同一条规则。若撤销未成功，转移后的记录必须完整保留。

`TestPolicies/public` 验证访客和无角色账号合并公开策略、已有角色账号排除公开策略。若同一策略既有公开绑定又有账号直属绑定，保留直属等级。两项商品读取只查询一次权限。公开新增仍校验商品名称长度、默认库存和可写字段，SQL 核对新增值及删除结果。浏览器从无凭证请求核对分类、价格限制和库存修改，活动表的 actor 为空且 operation_id 非空。

Apple M1 Max，SQLite，Go 1.27.4。`BenchmarkAccountPolicies` 在同一角色和账号分别绑定 0、1、32 条相同策略。用 Go overlay 交替对比两次关联策略表并用 NOT EXISTS 排除重复策略，与合并三种来源后分组、只关联一次策略表。每组 500 ms × 3，按中位数记录。0 条从 1150 µs 变为 730 µs，1 条从 1076 µs 变为 711 µs，32 条从 1053 µs 变为 908 µs。每次分配次数分别保持在 56、72、72。32 条从 5737 B 变为 5722 B。浏览器回归同时运行，不能外推到生产负载或其他方言。这两种实现均包含公共策略逻辑。

2026-12-16，业务动作选集回读和公开策略合并版本在 SQLite、PostgreSQL 18、MySQL 8.4.2 上分别跑内联和本机 S3 兼容存储，6 组各 137 项浏览器用例通过，共 822 次。每组都从真实自省重建客户端 schema。按规则主键分页、跨租户查询为空、批量创建、转移主体、批量修改策略和排序、管理员混合撤销、单条撤销、多根冲突回滚均用[独立 SQL 核对](../../cms/tests/content.spec.ts)。PostgreSQL 和 MySQL 四组额外运行宿主竞态测试，包含 TestPolicies。另通过 `sh scripts/test.sh`、各模块测试、vet、构建、CMS 测试类型检查。本轮执行 `sh scripts/test-graphjin.sh --require-all`。完整 coverage.tsv 与上次逐字节相同，严格门槛仍失败。显式通道 PostgreSQL 144/202、MySQL 99/162、SQLite 96/162，AdventureWorks 22/22。

## 远程 API 来源核对

[独立回放](../../internal/graphjintest/remote_test.go)从固定版本提取原始文档和输出，按真实自省改写参数。SQLite、PostgreSQL、MySQL 各运行 9 例，27 次结果均匹配。另按上游独立 SQLite 环境验证一次 HTTP 超时，共 28 次。前两个支付用例使用宿主定义的加载器，分别发出 2、1 次 HTTPS 请求。其余由 [OpenAPI 扩展](../extensions.md#openapi-查询) 读取规范建模。两种子关联各执行一条用户 SQL，支付对象发出两次 HTTPS 请求，项目对象一次。五个顶层查询各一次 HTTPS 请求，仅混查执行一条 SQL。服务均为本地测试服务。这些结果单列，不计入 202 项 SQL 严格断言。

子关联接入后，`sh scripts/test.sh` 完整重跑通过，含 OpenAPI 独立模块竞态和基准。修复[临时测试包](../../internal/graphjintest/suite.py)复制后本地模块路径失效的问题，复跑 `sh scripts/test-graphjin.sh --require-all` 完成统计并返回 1。三库 1008 行断言状态及 coverage、groups、AdventureWorks 报告与上轮一致。按项目自省转换后的 PostgreSQL、MySQL、SQLite 分别通过 144/202、99/162、96/162，原文分别通过 15/202、6/162、6/162。此轮未重跑 CMS 浏览器测试。

[子关联基准](../../extensions/openapi/source_test.go)在 Apple M1 Max、darwin/arm64、GOMAXPROCS=10、SQLite 和本地 HTTPS 上运行三轮。4 个父记录的键为 7、7、空、8。单次投影中位数为 178.6 µs、53,447 B、620 次分配。增加两个分别排序分页和筛选的别名后为 220.4 µs、79,541 B、859 次分配。两种查询均断言每次仅 2 个 HTTPS 请求。单键接口仍按不同键数发起请求，多别名增加本地计算和内存开销。

| 固定版本来源 | 验收行为 | 当前证据 |
|---|---|---|
| [RemoteAPIJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1500) | 两名用户各两条支付数据 | 三库加载器 |
| [RemoteAPIJoinAliases](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1575) | 限定一名用户并投影字段别名 | 三库加载器 |
| [OpenAPIJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/openapi_test.go#L33) | 按父键取单个对象及金额 | 三库从文档生成 payment 字段，核对自省中的 desc 和 amount 类型及父键隐藏 |
| [顶层、别名和数据库混查](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/openapi_toplevel_test.go#L29) | 查询参数、同一字段两个投影、SQL 与 API 同时返回 | 三库 OpenAPI 顶层查询共 9 次 |
| [文本响应](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/openapi_text_response_test.go#L16) | 按响应类型读取纯文本 | 三库 OpenAPI 文本查询共 3 次 |
| [筛选和空关联](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/openapi_query_regression_test.go#L104) | 两个变量筛选后倒序、跳一取一，以及关联对象不匹配时返回 null | 三库读取原始文档、变量、响应和预期值，均返回 a3。另用独立 SQL 核对首个父键，关联不匹配时保留该行。命中与未命中两个别名共用一次请求 |
| [下游超时](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/openapi_query_regression_test.go#L188) | SQL 根成功，失败根为 null 且报告超时 | 已回放上游 SQLite HTTP 用例，40 ms 下游超时，100 ms 写入期限，保留用户邮箱并校验 alerts 错误路径。另有[扩展 HTTP 测试](../../extensions/openapi/source_test.go) |

## 多集合关联编辑

2026-12-16，[浏览器场景](../../cms/tests/content.spec.ts)在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 独立运行通过。从角色管理选取两条角色，先勾选一项策略，再加入两个账号。两次 Members 查询分别读取两组父项，第二次跳过策略候选。一次 Edit 突变包含四个带原值的关联替换。独立 SQL 确认手动选择的策略分配给四者，半选项仍只属于两个角色。

再次混选后统一取消一项策略，另一个请求先更改第二个角色。提交显示关联变更提示。SQL 核对两个账号和两个角色仍保留第一项策略，并发请求撤销的第二项未被覆盖。复用通用关联元数据、分页选择器和引擎事务。示例未新增业务接口。

[R03 成员替换](06-relation.md#r03)的[基准](../../many_test.go)在 Apple M1 Max、Go 1.27.4、GOMAXPROCS=2、SQLite 单事务内比较。用同一份 GraphQL 变量传入当前成员和期望成员，预编译后新旧版本交替跑五轮，每轮 700 ms，取中位数。两种规模均断言每次读取 3 条 SQL，写入 0 条。复用单列主键查询后，不再把每个键包装成单行映射。以下仅测重复保存，不代表新增、移除或网络耗时。

| 成员数 | 耗时 µs/op | 分配 B/op | 分配次数/op |
|---:|---:|---:|---:|
| 1 | 43.092 → 41.746 | 11397 → 10054 | 197 → 183 |
| 200 | 592.944 → 412.059 | 283964 → 134340 | 3214 → 2387 |

浏览器完整回归使用混选界面和优化前的引擎。SQLite、PostgreSQL 18、MySQL 8.4.2 分别运行内联和本机 S3 兼容存储，六组各 135 项通过。优化后重新编译宿主，六组各复测 8 项通过，包含标签替换、跨页选择、活动记录、两种跨商品恢复、关联替换权限、策略合并及混选回滚。首次汇总脚本误按 7 项检查，核实两个独立的跨商品恢复用例后按 8 项重新检查六份日志。

引擎优化后运行 `sh scripts/test.sh` 通过，包含隔离三库、竞态、构建和基准。另在根模块、网关、CMS 宿主和 GraphJin 对照模块运行普通测试、vet、构建，对照模块运行竞态测试。CMS 构建、浏览器测试类型检查和文档构建通过。

同一轮 `sh scripts/test-graphjin.sh --require-all` 返回 1。原文与显式通过数分别为 PostgreSQL 15/202 和 144/202，MySQL 6/162 和 99/162，SQLite 6/162 和 96/162，AdventureWorks 1/22 和 22/22。三库共 1008 行断言状态与前次逐项比对一致，覆盖表、分组表及 AdventureWorks 结果文件一致。网关别名与故障用例单独验收，不能抵扣原始断言缺口。

## 跨服务单值别名和部分结果

2026-12-16，[R01](06-relation.md#r01) 与 [R02](06-relation.md#r02) 共用批量查询。对照 GraphJin 的[远端别名](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1575)和[超时部分响应](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/openapi_query_regression_test.go#L188)，这里的下游是 HTTPS GraphQL，未验证直接调用 REST 和 OpenAPI，未计入原断言通过数。

[TestJoinedAliases](../../gateway/partition_test.go) 使用 SQLite 订单和三个独立目标库，按客户键以独立 SQL 核对。目标默认页长 1、上限 2，两个别名跨页从 4 次 HTTPS 降至 2 次。覆盖变量、条件指令、键别名冲突、重复键、空键和租户过滤。第二次请求中断时保留已加载的姓名，剩余位置逐个核对错误。

[故障回归](../../gateway/failure_test.go) 经 HTTP 入口等待真实 HTTPS 下游超时。修复前独立根缺失且错误没有路径。修复后成功的订单仍可读，失败的根或关联为 `null`，`SERVICE_TIMEOUT` 定位到公开别名，默认跳过的根不出现在响应中。两笔订单复用同一客户时，嵌套失败分别定位到两笔订单。[非空集合](../../gateway/collection_test.go)下游中断时，修复前整个 data 为 null。修复后，独立查询的客户姓名保留，读取历史订单的根为 null，三名客户各有一条订单错误。若集合位于可空的客户字段下，则只清空客户，保留订单编号。网关三库竞态测试通过，超时用例自身使用 SQLite。详见[服务故障](../gateway.md#服务故障)。

[批量改造基准](../../gateway/relation_test.go) 使用 Apple M1 Max、Go 1.27.4、GOMAXPROCS=10、SQLite 和 HTTPS。100 笔订单引用 40 位客户，改造前后各三轮取中位数。双别名由 2 次 HTTPS、3 条 SQL 降至 1 次 HTTPS、2 条 SQL。耗时从 1.633 ms 到 1.637 ms，分配字节从 1198918 降至 1168641，分配次数从 11736 增至 11844。本机未观察到双别名延迟改善。单别名从 1.067 ms 到 0.924 ms，分配次数从 6879 到 6881。

## 跨服务集合别名

2026-12-16，[TestJoinedCollection](../../gateway/collection_test.go) 在 SQLite 客户服务与 SQLite、PostgreSQL 18、MySQL 8.4.2 订单服务间核对明细与合计。首次加请求数断言时观察到两次 HTTP，合并后一次。每位客户的金额筛选、翻页、合计和反向客户按独立 SQL 核对。客户端第二个别名使用与内部过滤变量相同的名称，仍能独立排序和分页。将两个投影的字段别名各扩大到 5,600 个字符后，合并文档超限，发送前分成两个请求，两批各自只携带使用的变量。

[TestCollectionAliasBatches](../../gateway/collection_test.go) 在 SQLite 上对 30 位客户分别查首末订单。60 个页面按 50、10 分批，第二个别名跨批次，验证各客户的返回值。通过 `@include` 关掉末单后，仅需一次远端请求，再次开启后恢复两次。嵌套关联仍按各自所属的投影处理。当前只合并连续发往同一服务的集合，不跨单值关联或不同服务重排。

**性能对照**　Apple M1 Max、darwin/arm64、GOMAXPROCS=10、SQLite、HTTPS。100 位客户、100 笔订单，40 位有订单。用 Go overlay 切换改动前后的网关代码，各运行三次，表内为中位数。SQL 包含客户与订单两端。单页基准耗时略增，未观察到单页提速。

| 查询 | 远端请求 | 数据 SQL | ms/op | B/op | allocs/op |
| --- | --- | --- | --- | --- | --- |
| 20 位客户各取首末单 | 2 → 1 | 3 → 2 | 2.746 → 2.598 | 1,062,748 → 1,038,265 | 13,591 → 13,257 |
| 100 位客户各取末单 | 2 → 2 | 3 → 3 | 6.718 → 6.789 | 2,387,884 → 2,388,503 | 29,840 → 29,744 |

**回归**　三库网关竞态检查（含 SQLite FTS5）、`scripts/test.sh`、Go 测试、vet、构建与文档校验通过。网关改动不改变公开 schema。下文 810 次 CMS 测试和 GraphJin 严格回放直连引擎，不作为组合网关的验收证据。

## 混合字段和批量关联验收

2026-12-16，[TestCMSMixedFields](../../cms_test.go)以数据库必填列为新增专用字段。SQLite、PostgreSQL 和 MySQL 均验证显示名退回主键、元数据不读业务表、不可按该列排序和统计。尝试回读新增专用字段时检查具体授权错误，独立 SQL 确认只保留获准写入的行。浏览器用例另验表单、CSV 导入导出及管理员修改商品名和价格后的实时更新。

[TestMany 的 membershipPages](../../many_test.go)将嵌套集合页长设为 1，对照独立 SQL 联查的可见成员。第一轮查询 3 个父项及首屏候选，第二轮查询 2 个父项，末轮确认剩余 1 个父项已无下一页。各轮一次数据 SQL，验证中间表条件、目标租户和 `@include` 对候选列表的控制。该用例覆盖[关联独立翻页](05-pagination.md#p04)中的偏移分页，不计入上游原始断言。

[批量账号和角色策略](../../cms/tests/content.spec.ts)使用现有多根突变和 `expectedIds`。两条父记录不分页时，一次 GraphQL 请求取关联、一次请求在同一事务内保存。保存仍按记录分别核对授权及原集合，不能将一次网络请求计作一次写入 SQL。

**回归**　SQLite、PostgreSQL 18 和 MySQL 8.4.2 分别使用内联与 S3 兼容存储，每组 135 项，共 810 次浏览器测试通过。四组服务端数据库示例宿主竞态测试通过。首次混合字段用例误把含“库存”的商品名当作输入框，现限定在对话框内。MySQL 批量分配曾在完整回归中超时，现用独立 SQL 核对当前租户的条数并在需要时扩展页面。另在临时库插入 12 条排在目标账号之前的记录，确认目标不在默认首页，批量分配通过。

**检查**　项目测试脚本、Go 测试及竞态检查、vet、构建、CMS 类型检查、测试脚本类型检查和文档构建通过。新增的分批加载测试在三库单独运行竞态检查。GraphJin 严格回放退出 1，覆盖表与上轮逐项一致。原文和显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。AdventureWorks 分别为 1/22、22/22。

## 只写结果验收

[引擎用例](../../write_relation_test.go)在三库验证拒绝读取、别名事务回滚、租户隔离及独立 SQL 结果。两行有值新增、直接更新、直接删除各一次执行、零次查询。逐条变更另有一次锁定查询。[CMS 元数据](../../cms_test.go)验证必填字段未获授权时隐藏集合，发现表单无需读取业务表。

2026-12-16，默认参数曾导致恢复操作只接受单个参数的旧校验失败。修正后，[快照恢复](../../snapshot_test.go)在三库同时验证返回行和仅写入。纯默认值两行新增在 SQLite 优化前查询两次取回主键，优化后三库各执行两次写入、零查询，独立 SQL 确认两条记录均包含默认值。

**浏览器**　修正恢复参数后，SQLite、PostgreSQL 18、MySQL 8.4.2 的内联与 S3 兼容存储各通过 133 项，共 798 次。四组服务端数据库宿主竞态检查通过。[只写投稿](../../cms/tests/content.spec.ts)验证中英文入口、字段裁剪、详情深链接、请求参数及独立 SQL。浏览器构建早于最后的纯默认值取键优化，投稿包含标题，纯默认值分支由三库引擎测试覆盖。

**回归与性能**　最后的引擎版本通过 `scripts/test.sh`、各模块常规测试、构建和 vet。CMS 构建、测试代码类型检查与文档校验通过。Apple M1 Max、SQLite、50 条父记录各含一个子项时，`BenchmarkChildInsert` 不含及含孙项分别为 819 和 971 µs/op，4,821 和 6,674 次分配，与上轮分配次数一致。浏览器与基准并行运行，耗时不作提速依据。

**GraphJin**　同期 `scripts/test-graphjin.sh --require-all` 退出 1，覆盖表与上轮逐项相同。原文与显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。该回放启动于恢复参数修正及纯默认值优化前，不计作最终版本全量验收。

## 单条状态动作验收

2026-12-16，[CompareAndSwap](../../extension.go) 将操作授权和状态列读取范围写入同一条条件更新。引擎仅对自己编译 SQL 的状态动作开放整数集合、分支和继承条件。任意宿主回调不自动获得这些能力。策略仍由业务宿主提供。

[单条预览](../../item_access.go) 用 `ItemSelection` 指定要计算的权限。CMS 用 `Projection` 一次解析字段选择、片段和指令。编辑器在同一个详情请求中增加动作预览，展开权限面板再刷新。客户端不会把预览作为执行授权。

[TestTransitionScopes](../../cms_test.go) 修改前复现了父表范围外的任务仍被发布。新用例核对不可见主键、状态列限制、动作分支、父表变更、重复提交和状态不匹配。未选择动作时不调用动作策略。预览每次执行一次数据查询，最终通过独立 SQL 核对 5 条记录的实际状态。

[独立扩展](../../extension_test.go)不加载 CMS，检查领取任务前、事务回调失败回滚后、领取成功后三次预览。状态变更没有预读 SQL，成功操作执行一次更新。按下节环境复测未选择状态动作的单条验权，固定编号与继承条件的耗时中位数分别为 14.28 和 21.68 µs，比上轮各增加一次内存分配。该基准不代表选择动作的延迟。

**端到端**　SQLite、PostgreSQL 18、MySQL 8.4.2 分别运行内联与 S3 兼容存储，每组通过 132 项浏览器测试，共 792 次。四组服务端数据库宿主竞态检查通过。额外在三库逐一重跑[译文发布和单条验权](../../cms/tests/content.spec.ts)。管理员撤销发布者访问原文的权限后，译文动作预览返回空值，先前可用的发布动作被拒绝。独立 SQL 核实原状态未变，恢复权限后发布成功。项目测试脚本、Go 模块测试、构建、vet、CMS 构建、TypeScript 检查与文档构建通过。

**GraphJin**　`scripts/test-graphjin.sh --require-all` 退出 1，覆盖表与上一轮逐项相同。原文、显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。PostgreSQL 包含 AdventureWorks 的 1/22、22/22。

## 关联写入与原文范围

2026-12-16，[引擎](../../policy.go)将 `Grant.Inherit` 用于标准读取、更新和删除，沿用已登记关联和现有的父表 list 条件编译路径。父表条件引用的本地关联键禁止改写。新增和自定义动作仍须独立授权。

[三库用例](../../policy_set_test.go) `TestInheritedWrites` 在修改前用 SQLite 复现了读取只返回一行、更新修改三行的差异。修改后对照 4 条工单，覆盖两层关联、空外键、停用行、批量原子性、改绑拒绝和切换区域后删除。独立 SQL 检查保留的具体编号、内容和归属。另设读取全部启用工单、写入只允许东区的策略。逐条查询 3 条记录的更新和删除权限共执行 3 条查询，未单独读取上级表。

[CMS 宿主](../../examples/cms/accounts_test.go) `TestPolicies/articleChildren` 使用两类文章与两位作者。修改前同一账号可见三篇译文，实际只有一篇原文在范围内。修改后译文及评论继承原文条件，评论还要匹配署名。切换分类后核对原范围的评论不能删除、新范围的译文可以删除。独立 SQL 核对结果。

**性能对照**　[BenchmarkInheritedItemAccess](../../policy_set_test.go) 在 Apple M1 Max、Go 1.27.4、GOMAXPROCS=2 的 SQLite 临时文件库中插入 200 个团队和 10,000 条工单，用同一条工单核对可编辑字段与删除权限。每组 3 轮，每轮 500 ms。固定团队编号的中位数为 14.25 µs、8,635 B、112 次分配。按团队编码动态继承为 22.34 µs、12,574 B、164 次分配。两者均为一次 SQL。固定编号不能反映团队编码变动。后续可测量一次单条验权内重复计算父表条件的成本。

**端到端**　[浏览器回归](../../cms/tests/content.spec.ts)从管理端更改文章权限，读者停留在译文列表，原有订阅自动从设计译文切换到旅行译文。SQLite、PostgreSQL 18、MySQL 8.4.2 的内联和 S3 兼容存储各 132 项通过，共 792 次。两个服务端数据库的四组宿主竞态测试通过。项目 `scripts/test.sh`、各模块测试、构建、vet 和 TypeScript 检查通过。

**GraphJin**　`scripts/test-graphjin.sh --require-all` 退出 1，覆盖表与上一轮复核结果逐项相同。原文、显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。PostgreSQL 包含 AdventureWorks 的 1/22、22/22。当前继承写入用例是本项目新增的规格验证，不增加上游严格通过数。

## 分类与作者组合

2026-12-16，原 `Grant.ReadAny` 改为 [Grant.MatchAny](../policy.md#合并多列行条件)，调用方同步迁移。查询、更新、删除复用同一组 SQL 条件。更新输入和派生列均检查分支用到的列。三库 [TestMatchAnyWrites](../../policy_set_test.go) 以 6 行数据检查两组配对条件，独立 SQL 确认恰好两行被修改和删除，交叉组合、不同租户和停用行保留。只读集合和范围仍不能用于写入。

[CMS 示例](../../examples/cms/policies.go)通过已有账号查询取回分类和作者。单维度用整数集合，混合条件按分类、作者稳定排序，保留字段之间及写入与筛选之间的交集。新增须能确定唯一预设。保留数据升级时按[策略权限表迁移说明](../cms.md#访问策略)增加作者关系与唯一约束。尚缺通用行条件编辑器、任意字段预设和完整关联权限。

[TestDerivedWritePaths](../../cms_test.go) 在三库用派生列作为分支条件。表级字段检查和单条记录可编辑字段都排除源字段，尝试更新在解析暂存输入前失败。批量写入、关联写入与普通更新共用授权检查。

[宿主测试](../../examples/cms/accounts_test.go) `TestPolicies/articleAuthors` 插入两类、两位作者共四篇文章。分类授予标题、作者授予正文，同时读取两列只返回一篇。两条更新规则分别授予两组交叉配对，按标题筛选时先允许更新一篇，放宽标题范围后允许两篇。SQL 核对剩余两篇未变。商品绑定作者和跨租户作者都拒绝写入。

[浏览器测试](../../cms/tests/content.spec.ts) 利用真实自省生成 GraphQL.js 客户端 schema，校验浏览器请求和变量。中英文表单在三库单独回归，默认所有作者，切换到商品再切回文章会清除原先选择的作者，保存后 SQL 核对三条权限与新增文章的作者和分类。修改读取分类后，界面订阅切换到新范围。

**回归结果**　SQLite、PostgreSQL 18、MySQL 8.4.2 各自使用内联和 S3 兼容存储，每组 132 项浏览器测试通过，共 792 次。两个服务端数据库的四组宿主竞态检查通过。项目 `scripts/test.sh` 通过。将派生列检查提前后复跑三库竞态、Go 各模块测试、vet、构建和上述六组浏览器测试，均通过。新增英文表单断言后三库单独执行作者场景和 TypeScript 检查通过。

**性能**　在下节相同的 SQLite 数据和参数下重测 [BenchmarkAccountPolicies](../../examples/cms/accounts_test.go)。单策略 32 个分类和 32 个策略各一个分类的中位数分别为 601 和 625 µs，原为 596 和 615 µs。两组均为 24,008 B、646 次分配，较原分类键增加约 3 KB。未增加账号查询次数。后续应关注组合键和字段条件集合的内存占用。

**GraphJin**　`scripts/test-graphjin.sh --require-all` 退出 1。SQLite 原文 `Example_queryWithNamedCursorInvalidVariable` 首轮超时，独立复跑 SQLite 全部 324 条后恢复为仅验证错误。重建的覆盖表与前次逐项一致。原文、显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。PostgreSQL 已含 AdventureWorks 的 1/22、22/22。严格验收仍未通过。

## 单策略多分类

2026-12-16，[CMS 宿主](../../examples/cms/policies.go) 保留一条权限一个分类的存储方式，将分类加入策略权限唯一约束。内部生成列把不限分类映射为 `*`，避免空值无法去重，也不占用整数编号。引擎仍用 `IDSet` 合并后的范围，账号读取沿用原查询。旧库按[迁移说明](../cms.md#访问策略)更新。

[宿主测试](../../examples/cms/accounts_test.go) `TestPolicies/categories` 验证同一策略同一字段的多分类并集、跨字段交集、撤销单项、重复插入、更新冲突、不限分类的重复授权，以及多个新增分类候选时不写入。文档中的批量授权突变在 SQLite 真实自省重建的 GraphQL.js 客户端通过校验，实际执行后用 SQL 核对两条记录，生成列未向客户端公开。

[浏览器场景](../../cms/tests/content.spec.ts) 从中英文表单分别添加商品读取权限，切换账号，先查看两个分类，再撤销一条并更换剩余分类。每步核对列表和独立 SQL 计数。首次双语测试发现新建表单没有选中空选项，现由关联控件显示空选项，保留未编辑字段的省略语义。

[BenchmarkAccountPolicies](../../examples/cms/accounts_test.go) 对比同一账号经角色和个人同时获得 32 个商品分类的修改权限。在 Apple M1 Max、Go 1.27.4、GOMAXPROCS=2、SQLite 临时文件库上，每组 3 轮，每轮 500 ms。单策略 32 条授权的中位数为 596 µs、20,958 B、644 次分配。32 个策略各一条为 615 µs、20,951 B、643 次分配。两组均核对有效范围包含 32 个分类，差异不足以判定提速。

**最终回归**　SQLite、PostgreSQL 18 和 MySQL 8.4.2 的内联及 S3 兼容存储六组浏览器测试各通过 132 项，共 792 次。首次单跑 PostgreSQL 和 MySQL 宿主测试时临时库尚未初始化，未计为通过。按完整流程初始化后，两个数据库的四组宿主竞态测试均通过。SQLite 另验旧库缺列时报迁移错误且原记录保留。项目 `scripts/test.sh`、CMS 构建、类型检查、宿主测试、竞态、vet 和构建通过。尚未开放任意字段的行条件表达式。

## 关联筛选与续读

2026-12-16，[TestMany/relatedCursor](../../many_test.go) 先在 SQLite 复现关联目标、关联中间表、子列表中间表的授权变化后仍能使用原游标，追加订阅在授权变化后没有终止。修复后按筛选树的稳定顺序收集已经求出的授权，交给原有游标范围校验，无额外策略求值或 SQL。SQLite、PostgreSQL 18、MySQL 8.4.2 竞态测试核对旧游标在数据 SQL 前失败，快照随目标字段变更而清空和恢复，追加订阅返回错误后关闭。只影响展示的子列表授权变化不改变父列表的分页范围。

[GraphJin 测试模块](../../internal/graphjintest/replay_test.go) 的 `TestReplay/cursor_under_inserts` 在三个上游种子库各插入 400 条消息。每次只读一条，使用返回的实际游标继续，逐条核对 1000 至 1399 的编号和正文。首次及末尾轮询返回空列表，所有轮询各执行一条 SQL。三库竞态检测通过。上游 `TestCursorPageAndCursorAreReadTogether` 只在 MSSQL 运行，三库原断言仍跳过，独立回放不增加通过数。

**回归结果**　四个 Go 模块的测试、竞态检测、vet 和构建通过，`scripts/test.sh`、文档构建和差异空白检查通过。CMS 三库内联与 S3 兼容存储六组各通过 132 项，共 792 次。新增的商品权限变化使分类列表游标失效的宿主测试在三库通过。

**严格回放**　`scripts/test-graphjin.sh --require-all` 退出 1。SQLite 原文 `Example_queryWithExprBare` 首轮超时，单独复跑 SQLite 全部 324 条后恢复为跳过。用复跑结果重建覆盖表，和本次修改前的覆盖表逐项一致。原文与显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。三个数据库均仅在显式通道通过 `Example_subscriptionWithCursor`，`Example_subscription` 和 `TestSubscription` 原断言仍未通过。

**性能对照**　Apple M1 Max，Go 1.27.4，GOMAXPROCS=2。用 Go overlay 构建修改前版本，在相同 SQLite 数据上交替执行三轮，每项 500 ms。下表为每次操作的中位数。100 位用户各有两个角色，[嵌套分页](../../cursor_test.go)每位用户取一条，[普通多对多](../../many_test.go)返回全部角色。加密游标的中间表授权校验增加 7 次分配。普通查询和原始主键分页的分配次数未变，耗时差异不足以判断提速。

| 场景 | 耗时 µs（前 → 后） | 字节（前 → 后） | 分配（前 → 后） |
|---|---:|---:|---:|
| 普通多对多 | 630 → 642 | 765336 → 765330 | 7371 → 7371 |
| 原始主键 | 516 → 509 | 542031 → 542023 | 5179 → 5179 |
| 加密游标下一页 | 517 → 510 | 544888 → 545201 | 5215 → 5222 |
| 加密游标上一页 | 516 → 517 | 545260 → 545644 | 5216 → 5223 |

## 跨源集合游标

2026-12-16，[TestJoinedCollection](../../gateway/collection_test.go) 使用 SQLite 客户和三个 HTTPS 订单目标环境。各目标库用独立 SQL 按客户、租户和金额降序取前两条订单。核对下一页、上一页的记录与稳定游标，在一个请求中按两个客户各自的游标续读。更换父键、排序或筛选均拒绝原游标。按主键升序传原始主键时，验证每个父键独立取一项并保留空列表。

三个网关的真实自省经 GraphQL.js 重建后，[游标](../gateway.md#续读每位客户的订单)和[月度统计](../gateway.md#每位客户金额最高的月份)文档校验通过。网关三库普通测试、竞态、vet 和构建通过。100 位客户的普通集合分页基准在同机并发运行项目回归时三轮中位数为 8.07 ms、2,379,897 B、29,843 次分配。未测游标编解码单项开销。

## 跨服务全文搜索

2026-12-16，[TestJoinedSearch](../../gateway/search_test.go) 从 SQLite 订单经 HTTPS 请求三个数据库的目标服务。单值和集合各用一次 HTTP 查询解析三条来源记录中的两个不同键。单值保留重复匹配与空值，集合按相关度倒序取每个键的第一项。用 SQLite FTS5 的负 bm25、PostgreSQL 18 的 ts_rank、MySQL 8.4.2 的 MATCH AGAINST 分别核对首项编号和分数。验证其他租户的数据不可见、空搜索词和搜索列授权拒绝。仅核对各库自身的语义。

六份自省结果经 GraphQL.js 重建和标准校验，两种关联均公开 `search: String`。未启用全文搜索和时间分组的[集合测试](../../gateway/collection_test.go)核对对应参数不存在。运行 `scripts/test.sh` 时网关竞态检测也启用 SQLite FTS5。

## 跨源日历分组

2026-12-16，[TestJoinedCollection](../../gateway/collection_test.go) 用 SQLite 客户经 HTTPS 查询 SQLite、PostgreSQL 18、MySQL 8.4.2 的订单。按上海时间统计闰日 UTC 15:59:59 和 16:00:00 两侧的月份，独立 SQL 用固定边界分组，逐客户核对月份、行数、合计、降序和空列表。另验每组取首项、同名外键与已有 `and` 条件、缺少时间范围和禁止分组。三个客户的月报共用一个目标 HTTP 请求。跨客户按目标字段合并统计仍未实现。

从三个网关自省结果分别用 GraphQL.js 重建 schema，校验[月度示例](../gateway.md#每位客户金额最高的月份)通过。三库网关普通测试、竞态检测、vet 和构建通过。[BenchmarkCollectionPage](../../gateway/collection_test.go) 在 Apple M1 Max、darwin/arm64、GOMAXPROCS=10 上读取 100 位客户各自第一页，三轮中位数 7.09 ms、2,387,424 B、29,846 次分配。此前并发运行其他测试时为 9.33 ms、2,389,318 B、29,879 次分配。负载不同，不能据此判定提速。该基准只覆盖普通分页。

## 文章分类与草稿权限

2026-12-16，示例宿主复用引擎的整数集合与固定值条件。文章分类和草稿状态同时参与写入筛选。分类选择、发布权限和草稿规则均留在 CMS 示例。

[宿主测试](../../examples/cms/accounts_test.go) `TestPolicies/articleCategories` 用独立 SQL 核对单字段与跨字段的可见行数、新增预设、批量修改和删除，另测显式清空、改分类和暂停策略。[浏览器测试](../../cms/tests/content.spec.ts) 从管理表单配置权限，切换账号后核对列表，修改读权限后验证订阅刷新。SQLite、PostgreSQL 18、MySQL 8.4.2 分别使用内联和 S3 兼容存储，六组各通过 132 项，共 792 次。任意行条件和完整关联授权仍待验收。

## 跨源集合与分页

2026-12-16，[R02](06-relation.md#r02) 通过目标坐标末尾的 `[]` 区分集合和单值。网关复用目标 schema 和引擎多根 SQL，以目标外键等值条件和用户条件的交集查询，不在网关拉全表分页。[三库测试](../../gateway/collection_test.go)从 SQLite 客户分别查询 SQLite、PostgreSQL 18、MySQL 8.4.2 订单。独立 SQL 逐客户对照最高金额、下一页、空集、总数、合计和嵌套客户。覆盖别名、分页变量与内部变量重名、目标过滤授权被拒绝、其他租户和空外键。另通过[工作区发布测试](../../gateway/workspace_test.go)核对配置生效及空列表。

**客户端自省**　使用 GraphQL.js 的标准自省请求分别读取三库组合入口，重建客户端 schema 并调用 `validateSchema`。在三个入口上校验[示例查询](../gateway.md#跨服务一对多集合)均通过。集合类型为 `[Orders!]!`，本例目标提供 `where`、`limit`、`offset`、`orderBy`，未提供的 `unrestricted` 均被客户端拒绝。

**批量与性能**　Apple M1 Max、GOMAXPROCS=2、SQLite、HTTPS，100 位客户、100 笔订单，40 位有订单。每位按编号倒序取一条。相同代码仅改变批宽，预编译后交替三轮各 750 ms。每批 100 键的中位数为 7120755 ns/op、2355061 B/op、31002 allocs/op。每批 50 键为 6473199 ns/op、2287393 B/op、29713 allocs/op。选择每批最多 50 个键，普通选集实测两次 HTTPS、三次数据 SQL。800 字符别名触发缩批，实测四次 HTTPS、五次数据 SQL，逐项核对父级顺序及子项编号。不同网络延迟下的最佳批宽可能变化。

**最终回归**　首次补测同列外键过滤时，SQLite 拒绝整数字面量。自省显示 SQLite INTEGER 的比较输入为 String，PostgreSQL 和 MySQL 为 Int。改用相应类型的变量后，三库均验证调用方条件与父键取交集。网关三库竞态测试连续两轮通过。四个 Go 模块测试、竞态、vet、构建、控制台构建及三库 `scripts/test.sh` 通过。本轮未重跑 CMS 浏览器矩阵。GraphJin `--require-all` 退出 1，三库 1,008 条断言状态与覆盖表均与上一轮一致。原文及显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。

## 跨源分组与服务故障

2026-12-16，[A02](08-aggregate.md#a02) 原先在网关把关联投影转成 `customerKey` 后要求显式提供 `distinct`。现在[引擎](../../table_query.go)按登记的来源列推断维度，仍验证分组白名单和统计授权。[三库测试](../../gateway/aggregate_test.go)用 SQLite、PostgreSQL 18、MySQL 8.4.2 分别统计订单，再通过 HTTPS 读取 SQLite 客户。独立 SQL 对照每组数量、金额、排序和可见客户。来源租户的 4 笔订单分为 3 组，合计依次为 8、4、1。后两组分别对应不可见客户和空外键，均保留统计。另一租户金额 99 不计入。显式和自动分组各调用一次客户服务，拒绝来源维度或缺少显式分组键时均未发出客户请求。按目标属性分组和跨库汇总仍未覆盖。

[故障测试](../../gateway/failure_test.go)在请求传输层模拟目标服务不可用。原先错误响应包含 HTTP 请求地址且没有 GraphQL 消息。改为公开稳定的消息和错误码，独立根查询保留成功数据，当时关联查询失败时不返回残缺关联。后续可空单值关联的处理见[部分结果](#跨服务单值别名和部分结果)。另在下游收到请求后取消上下文，检查取消传递和同一查询重试。两轮三库网关竞态测试通过。详见[网关使用说明](../gateway.md#服务故障)。

**性能对照**　Apple M1 Max，SQLite，GOMAXPROCS=2。预编译 [BenchmarkJoinedAggregate](../../gateway/aggregate_test.go)，100 笔订单、40 个客户、HTTPS 目标，三轮各 1 秒。自动推断和显式分组都校验每次请求 40 组、一次目标 HTTP、两次数据 SQL。中位数依次为 611054 和 610203 ns/op、456238 和 456509 B/op、4873 和 4883 allocs/op，耗时区间重叠。

**回归**　四个 Go 模块测试、竞态、vet、构建和三库 `scripts/test.sh` 通过。GraphJin `--require-all` 退出 1，1,008 条断言状态及覆盖表与上一轮一致。原文与显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。本轮没有重跑 CMS 浏览器矩阵。

## 跨数据源筛选与多库查询

2026-12-16，[H05](19-permission.md#跨数据源关联) 复用目标的 `where`、`unrestricted` 和主键批量查询。单个投影有 201 个不同键时，实测订单源一次 SQL、客户目标两次 HTTPS 和两次 SQL。显式主键过滤只选中首尾两个客户，另外 199 单保留空关联。筛选和授权按请求处理，缓存计划不持有过滤值。三轮竞态测试以别名和嵌套变量查询订单、客户和客户关联订单，无客户匹配时请求数从三次降到两次。同文档十个并发请求按两组变量分别匹配客户或空关联。

[小页长回归](../../gateway/partition_test.go)复现了目标每页最多两条时第三位可见客户显示为空。网关从自省读取默认页长，并用该请求已返回的最大页长更新上限的下界。只将仍未命中的键传到下一次目标查询。默认页长为 1、上限为 2、四个不同客户键中有一个不可见时，源端一次查询，目标端两次查询返回 2、1 条。两笔订单共用的客户均回填，另一租户的客户保持为空。若只剩不可见键且上一页恰好满页，仍可能有一次空查询。

[多库仪表盘](../../gateway/multidb_test.go)核对上游 [DashboardData、FilteredDashboard 和 FullDashboard](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/multidb_test.go#L296) 的 SQL 场景。PostgreSQL 用户和 SQLite 日志分别按独立 SQL 对照，交换两个分页变量后再次查询。三个数据源用同名操作 `Latest` 交替执行不同查询，再次使用首个文档，逐项核对缓存隔离。网关模块在三库临时环境下执行两轮完整竞态测试通过。三源场景以 MySQL 事件表验证第三个 SQL 服务。通过查询观察器让各根字段等到所有服务都返回页面，串行执行会超时。上游 MongoDB 事件源未验收。这里的多库测试属于基线清单的跨源工作流，不计入 202 个 SQL 断言。

首次组合发现同名 `TextComparison` 的字段数量不同。现按正则能力命名，普通 SQLite 保持原名，PostgreSQL、MySQL 和启用正则的 SQLite 使用 `RegexTextComparison`。同一查询使用两种输入变量，在允许的目标执行正则，在普通 SQLite 拒绝正则。另用 GraphQL.js 重建三库共六份[混合数组自省](11-array.md)，校验文本与数组过滤互不混用。

**性能对照**　Apple M1 Max，GOMAXPROCS=2，SQLite 订单和 HTTPS 客户，100 单、40 个不同客户。预编译 [BenchmarkJoin](../../gateway/relation_test.go) 的变更前后版本，交替三轮各 1 秒。不提供筛选时中位数从 791040 到 802789 ns/op，690750 到 691888 B/op，6788 到 6790 allocs/op。两版均一次目标请求、两次数据 SQL。本轮中位耗时增加约 1.5%，三轮范围有重叠。

**最终回归**　首次完整回归在新加入的小页长用例失败。修复后重新运行 `scripts/test.sh` 通过，三库临时环境覆盖引擎、宿主和网关，四个 Go 模块的普通测试、竞态、vet 和构建通过。文本输入类型调整后，CMS 三库内联与 S3 兼容存储六组各通过 131 项，共 786 次，另通过四组 PostgreSQL、MySQL 宿主竞态测试。CMS 直连引擎，网关另测。GraphJin `--require-all` 退出 1。与上一轮对照，1,008 条断言状态和覆盖表一致。原文与显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。

## 关联默认值

2026-12-16，[M02](14-mutation.md#按请求提供新增默认值) 在三库验证省略关联时使用默认 ID、显式连接或清空、upsert 保持旧关联、不可见目标拒绝且无写入。按批次构造一次连接输入，复用目标表的读取权限和批量查询。[示例宿主](../../examples/cms/field_defaults.go) 在原有账号查询中读取分类，不增加往返。只有商品和文章开放分类默认值，示例库升级要求见[新增默认值](../cms.md#新增默认值)。

[浏览器场景](../../cms/tests/content.spec.ts) 在原有默认值测试中增加管理表单选择分类、编辑新增时继承、改选和清空，独立 SQL 核对分类。SQLite、PostgreSQL 18、MySQL 8.4.2 的内联和 S3 兼容存储六组各通过 131 项，共 786 次。四组 PostgreSQL 和 MySQL 宿主竞态测试同时核对文章分类、跨租户拒绝和商品强制行范围冲突。四个 Go 模块普通测试、竞态、vet、构建及三库 `scripts/test.sh`、CMS 构建和测试代码类型检查通过。

**账号查询成本**　Apple M1 Max，SQLite 临时库，GOMAXPROCS=2，并行回归结束后交替运行三份预编译的 [BenchmarkAccountPolicies](../../examples/cms/accounts_test.go)。每组 750 ms，共三轮，取中位数。额外策略同时绑定到账号和角色，未分配策略与当前账号在同一租户。单位为 µs/op。

| 额外策略和默认值 | 增加分类前 | 当前 | 临时元组 IN 对照 | 当前 B/op | 当前 allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| 0 | 511 | 514 | 663 | 4585 | 55 |
| 1，无默认值 | 510 | 521 | 662 | 5137 | 71 |
| 32，无默认值 | 556 | 580 | 723 | 5149 | 71 |
| 1，默认分类 | — | 536 | 669 | 5908 | 90 |
| 1，另有 1000 条未分配策略和默认分类 | — | 912 | 666 | 5906 | 90 |
| 32，默认同一分类 | — | 618 | 775 | 11423 | 555 |

无默认值的三组分别增加 3、11、24 µs 和两次分配。SQLite 的 EXPLAIN QUERY PLAN 显示默认值表使用租户和策略联合索引，权限分支仍扫描策略索引。临时对照将有效策略连接改为按策略 ID 与租户的元组 IN 子查询，策略表转为主键查找。大量未分配策略时耗时下降，其余五组均变慢，未采用。后续继续核对其他两库的执行计划与共享默认值的分配成本。

**严格回放**　GraphJin `--require-all` 退出 1。三库 1,008 条断言状态及覆盖表与上一轮一致。原文和显式回放分别通过 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。

## 新增默认值与分析分区

2026-12-16，[M02](14-mutation.md#按请求提供新增默认值) 的新增默认值在批次内解析一次。授权、绑定、校验和派生列复用标准写入路径。SQLite、PostgreSQL 18、MySQL 8.4.2 分别对照四条记录，核对省略字段、显式零值和 null、upsert、嵌套新增以及无效默认值在数据 SQL 前拒绝。

[示例宿主](../../examples/cms/field_defaults.go) 仅在原账号查询中追加有效策略的配置。账号和角色可同时提供相同的值，冲突要求调用方显式填写。预设不能替代列权限。旧示例库需要先增加 `app_field_defaults`。

[H05](19-permission.md#上游分析分区对照) 从固定版本提取五个原始文档，三个临时库的 `TestReplay/数据库/partitions` 竞态检查通过。上游仅对 PostgreSQL 计分。无过滤条件的两项预期拒绝保持独立记录。[控制台](../console.md)分别在三库检查未绑定策略和四种授权组合，宿主及附加策略取交集。

**CMS 回归**　SQLite、PostgreSQL 18 和 MySQL 8.4.2 各用数据库内联和 S3 兼容存储执行 [131 个浏览器场景](../../cms/tests/content.spec.ts)，共 786 次通过。新增场景从管理员表单配置库存，核对非管理员读取限制、账号绑定、文本默认值、显式 null 和零值、冲突、最小值校验、暂停和级联删除。另在四组 PostgreSQL、MySQL 环境运行示例宿主竞态测试，验证角色和个人默认值合并、冲突及字段限制。

**性能对照**　Apple M1 Max，SQLite 临时库，GOMAXPROCS=2。用 Go overlay 还原增加默认值前的账号查询，预编译两份 [BenchmarkAccountPolicies](../../examples/cms/accounts_test.go)，交替执行三轮，每项 750 ms。额外策略同时分给账号和角色，无默认值记录，测量常规请求增加的成本。下表为浏览器和数据库回放结束后复测的中位数。

| 额外策略 | 原查询 µs/op | 新查询 µs/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| 0 | 412 | 514 | 4223 → 4575 | 51 → 53 |
| 1 | 412 | 512 | 4751 → 5106 | 67 → 69 |
| 32 | 460 | 559 | 4761 → 5104 | 67 → 69 |

三组均增加约 100 µs 和两次分配。并行回归时零策略组单轮新查询耗时介于 608 与 5090 µs，未用作基线。另以 overlay 尝试对生效策略分组、去重、合并校验与默认值子查询、整行去重四种变体，每组 400 ms。合并子查询在零策略组单轮约 452 µs，分配增至 55 次。未核对大量无关策略下的扫描量和其他两库执行计划，这些变体未进入代码。

**回归结果**　四个 Go 模块的普通测试、竞态、vet 和构建通过。基准用的临时 Go 源文件曾被全包命令误识别为独立包，移出编译范围后重跑 `scripts/test.sh` 通过。GraphJin 严格回放 `--require-all` 退出 1。与前一轮逐项比较，1,008 条断言状态和覆盖表一致。原文与显式回放分别为 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。只调用上游配置方法的用例仍跳过，未将独立引擎测试当作严格断言通过。

## 分类授权和整数集合

2026-12-16，[整数集合](../policy.md#按整数集合限制行)用于标准查询、统计、更新和删除。规范化与文本集合共用排序去重，过滤复用已有的参数绑定和行条件。三库 [TestIntegerScope](../../policy_set_test.go) 比较空集合、重复值、空列、不同租户以及作用域变更前后的游标，确认写入后只有授权范围内的两行发生变化。新增必须使用单值预设，不能把一个集合直接传入新增条件。

[示例宿主](../../examples/cms/policies.go)在原认证查询中同时取得授权分类。多个策略对同一字段可授予不同分类，请求涉及多列时求这些分类的交集。修改还要与筛选列可读范围相交。核对两类允许修改、一类仅可读取库存时，按库存过滤只修改一行，按两类都能读取的名称过滤修改两行。授权分类与原角色限制冲突时不能操作。新增只有一个可选分类时自动填写，多个候选时拒绝。复杂行过滤、单行字段动态屏蔽和任意字段预设仍有差距。

[GraphJin 分组对照](../../internal/graphjintest/replay_test.go)沿用上游 `Example_queryWithGroupsFilter` 的可信身份来源，另测整数主键。传入字符串分组 3、1、3 和同名请求变量 2。独立 SQL 及本引擎三库均得到 1、3，缺少可信分组时不返回记录，每次一条 SQL。固定版 GraphJin 的 PostgreSQL 与 SQLite 结果包含同样的编号，SQLite 返回 JSON 字符串。MySQL 上游对整数列与字符串分组的组合返回空列表。测试保留这一上游差异，本引擎继续按 SQL 验收。该组合用例不计入原始断言通过数。

**验收与性能**　SQLite、PostgreSQL 18、MySQL 8.4.2 在内联和本机 S3 兼容存储下六组各通过 124 个浏览器用例。分类变化后已打开的订阅移除旧分类样本并显示新分类样本。随后针对无分类、全部字段授权省去字段表的分配，再在六组上各通过 4 个策略与行范围场景，并复测宿主竞态。项目测试脚本、各模块测试、竞态、vet、构建和前端类型检查通过。

Apple M1 Max、Go 1.27.4、GOMAXPROCS=2、SQLite 临时库。对照加入分类授权后的初版，用 Go overlay 分别预编译优化前后的 [BenchmarkAccountPolicies](../../examples/cms/accounts_test.go)，交替运行 5 次，每次 500 ms。32 份重复的全字段授权每次认证的中位数从 4615 B、68 次分配降到 4327 B、65 次分配，耗时从 362.2 µs 变为 362.7 µs。1 份授权时从 4618 B、68 次分配变为 4335 B、65 次分配。未额外绑定时仍为 49 次分配。并行有其他回归，未验证多分类不同字段组合的耗时。

**严格回放**　GraphJin v3.28.38 的 `--require-all` 仍退出 1。逐项对比[上轮](#策略字段授权)的 1,008 条断言，所有状态一致，覆盖表逐字节相同。原文与显式组结果分别为 PostgreSQL 15/202、143/202，MySQL 6/162、98/162，SQLite 6/162、95/162，AdventureWorks 1/22、22/22。

## 策略字段授权

2026-12-16，按[字段权限](19-permission.md#按操作授权字段)分开验证引擎和示例。引擎的 `Access.PublicFields` 复用编译后的字段映射，按调用方提供的列序列迭代，保留未映射依赖和整列 JSON。未修改 GraphQL schema 或 SQL 生成逻辑。

示例把授权字段加入权限唯一约束，复用角色限制的字段目录和选择器。角色和个人策略在同一次认证查询中合并，全部字段覆盖单字段，暂停策略后按剩余策略重新计算。检查只允许修改库存时的单条权限和混合写入回滚，JSON 只允许修改材质，价格不能经筛选、排序、计算或聚合读取。角色限制在授权并集之外继续生效。测试还覆盖按字段新增作者及批量输入、按允许读取的字段定位删除。

浏览器按 SQLite、PostgreSQL 18、MySQL 8.4.2 和内联、S3 兼容存储分成六组。各组主回归 122 项通过后，单独运行含新增个人策略场景的两项策略测试，均通过。合计每组 123 个不同用例，重复的多策略测试只计一次。无角色账号用个人授权打开商品，真实表单仅允许修改库存，独立 SQL 核对库存和原价。六组都从实际自省重建客户端 schema。

**性能核对**　Apple M1 Max、Go 1.27.4、GOMAXPROCS=2，SQLite 临时文件库 WAL 模式。普通列表 [BenchmarkList](../../engine_test.go)每次读取 50 条商品的编号和名称，不启用字段白名单。以 Go overlay 移除新增的 JSON 权限状态和记录逻辑作为对照，预编译后交替执行 5 次，每次 500 ms。中位数从 136.7 µs、145485 B、1424 次分配变为 136.0 µs、145486 B、1424 次分配。并行执行其他回归，不能据此推断提速。宿主基准在 1 份和 32 份相同集合操作授权下均为 65 次分配，未测不同字段规则的耗时。

`scripts/test.sh`、示例和独立 GraphJin 模块的测试、竞态检查、vet、构建及前端类型检查通过。GraphJin v3.28.38 的严格回放 `--require-all` 仍退出 1。与[上一次回放](#多策略合并与撤销)比较，三库 1,008 条断言状态不变，覆盖表逐字节相同。AdventureWorks 原文 1/22、显式组 22/22。此轮补充了权限表达能力，未增加上游断言通过数。

## 多策略合并与撤销

[访问策略](../cms.md#访问策略)和角色继承属于示例宿主。策略绑定复用引擎的多对多替换、事务与原集合校验。账号、角色和策略之间的查询直接使用自省中的关联。个人和祖先角色共享策略时，先在数据库按租户与策略去重，再合并相同的授权规则。角色限制单独生效，不能用另一份策略解除。

[TestPolicies](../../examples/cms/accounts_test.go)以独立 SQL 检查分配、商品库存、操作者、撤销分享与级联删除。账号和角色同时绑定同一策略时，查询商品及文章仍是一条认证 SQL 和一条业务 SQL。移除最后的授权后，已建立的商品统计订阅返回拒绝并关闭。浏览器流程先产生过商品修改记录，宿主验证改为检查审计增量。一次去重试验在授权分支单独使用 `DISTINCT`，导致 PostgreSQL 不能完成认证。最终使用 `UNION` 合并授权和限制，并在浏览器重建客户端 schema 前先检查自省错误。

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 各运行内联和本机 S3 兼容存储两组，六组各通过 122 项浏览器测试。三库均覆盖个人策略和角色绑定、撤销与暂停。引擎、网关、示例宿主、GraphJin 对照模块分别运行测试、竞态、vet 和构建。示例宿主和浏览器以最终 SQL 复测。

**性能核对**　Apple M1 Max、Go 1.27.4、GOMAXPROCS=2、SQLite 临时文件库。[BenchmarkAccountPolicies](../../examples/cms/accounts_test.go) 在同一事务内重复读取账号，额外策略同时分配给角色和账号，授予相同商品修改权限。通过 Go overlay 仅将规则合并替换为 `UNION ALL`，预编译两个版本后交替执行，每组 5 次、每次 500 ms。末轮中位数如下。

| 额外策略数 | 合并前 µs/op | 去重后 µs/op | 合并前 B/op | 去重后 B/op | 分配次数变化 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 0 | 293.8 | 307.3 | 3798 | 3794 | 49 → 49 |
| 1 | 301.1 | 304.0 | 4321 | 4315 | 63 → 63 |
| 32 | 350.9 | 338.6 | 8597 | 4326 | 435 → 63 |

保留去重以减少重叠策略返回的记录与 Go 分配。少量策略耗时略增，并行回归期间另两轮 32 份策略耗时分别从 558.5 增至 967.4 µs、370.0 增至 376.4 µs，不能据此声称查询提速。

[GraphJin 角色并集](19-permission.md#h01)在三个真实数据库上对比重叠行范围、价格列限制、游标和统计。价格聚合使用自省已公开的 `countPrice` 并断言权限错误，避免将字段不存在算作授权拒绝。完整回放的 `--require-all` 仍退出 1，三库 1,008 条断言按库、模式及函数逐项比较，状态与上次一致，覆盖表逐字节相同。原文和显式组分别为 PostgreSQL 15/202、143/202，MySQL 6/162、98/162，SQLite 6/162、95/162。AdventureWorks 原文 1/22、显式 22/22。新增组合验证不增加原始断言通过数。

## 递归关联筛选

2026-12-16，[T01](07-recursive.md#t01) 复用输出字段的方向、深度和逐层权限。投影从当前行出发，筛选从符合条件的可见节点反向遍历，两者使用同一递归 SQL 生成器。SQLite、PostgreSQL 18、MySQL 8.4.2 的环路、权限、深度和取反测试通过。每个有效请求一条 SQL，越界在执行前拒绝。

[BenchmarkWalkFilter](../../walk_test.go) 使用 SQLite 的 1,023 个节点组成二叉树，按最后一个叶节点的名称找祖先，最大深度 16。每轮先核对 9 个编号、顺序和一条数据 SQL。在 Apple M1 Max、darwin/arm64 上三轮为 239,290、245,492、242,241 ns/op，中位分配 39,466 B/op、385 allocs/op。这组数据只覆盖单个叶节点命中。此前按起点逐行关联遍历的实现运行 618 秒仍无完整基准结果，已手动中止，不计算提速比例。

[文件夹浏览器场景](../../cms/tests/content.spec.ts) 从自省重建 `FoldersWalkWhere`，从 `CmsFilterRelation.maxDepth` 获得层数上限，核对一层和两层后代筛选、独立 SQL、保存视图、刷新恢复和按祖先反查。三库内联和 S3 兼容存储六组各通过 130 项，共 780 次。四个 Go 模块的测试、竞态检查、vet、构建和 `scripts/test.sh` 通过。

[上游回放](../../internal/graphjintest/replay_test.go) 在三个临时库分别运行 `native_reads/recursive` 和 `native_reads/aggregate_count`，六项竞态检查通过。三个递归文档继续核对节点顺序和计数。[A01](08-aggregate.md#上游范围计数) 已使用原始范围计数文档和变量，三库各一条 SQL 返回 100，严格断言仍要求嵌套对象。

[A02](08-aggregate.md#分组后的关联键) 补充后，三个临时库重新运行分组关联、范围计数与递归读取，九项竞态检查通过。三库在 SQL 前明确拒绝分组缺少购买者键，补齐后核对前三组。

严格回放最初遇到 MySQL 显式 `Example_insert` 超时，重建临时库全量复跑该项通过。范围计数适配后的 `--require-all` 退出 1。与上一轮逐项比较，三库 1,008 条断言状态和覆盖表均未变化。原文与显式回放分别为 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162，AdventureWorks 1/22、22/22。最后的分组枚举转换另跑四个相关用例、两个通道、三个数据库，共 24 条断言，状态与全量报告一致。

## 多态分支筛选

2026-12-16，[R04](06-relation.md#r04) 复用关联的授权与 `EXISTS`。类型标签放在子查询内，取反时即使类型列为空也能保留来源行。三库按商品的分类或分类本身筛选，一条 SQL 核对结果。未授权字段、空分支和多选分支在发出 SQL 前失败。[契约测试](../../polymorphic_test.go)另核对分支预算、元数据和订阅更新。

SQLite 上 `BenchmarkPolymorphicFilter` 使用 10,000 条来源行，按一个分支的标签取前 50 条，核对编号顺序和一条数据 SQL。Apple M1 Max，darwin/arm64，三轮中位数如下。两组命中率不同，不据此比较提速。

| 登记目标数 | 命中率 | ns/op | B/op | allocs/op |
| --- | --- | --- | --- | --- |
| 2 | 1/2 | 125593 | 121090 | 1035 |
| 8 | 1/8 | 146997 | 121365 | 1057 |

[L03](16-subscription.md#l03) 的 `user_pairs` 改用上游 `TestSubscription` 文档，三库与 `phone_snapshots` 共六项竞态检查通过。99 个订阅交替由第一或第二个编号命中，独立 SQL 核对首帧、批量更新和取消 98 个订阅后的剩余帧。测试适配器只转换 `@object` 的一行限制，保留根列表，单对象断言仍不匹配。

[CMS 浏览器回归](../../cms/tests/content.spec.ts) 在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 的内联与 S3 兼容存储下各通过 129 项，共 774 次。通过自省重建客户端 schema，核对 `EventsItemWhere` 的商品和文章分支。活动视图按当前商品名称过滤，刷新后仍命中一行。改名、恢复和删除后依次为 0、3、0 行，独立 SQL 确认四条活动仍保留。

同轮 `scripts/test.sh` 和四个模块的测试、竞态检查、vet、构建通过。GraphJin `--require-all` 退出 1，三库 1,008 条断言状态与上一轮逐项一致，覆盖表无变化。原文与显式回放分别为 PostgreSQL 15/202、144/202，MySQL 6/162、99/162，SQLite 6/162、96/162。AdventureWorks 为 1/22、22/22。

## 自关联写入回读

2026-12-16，[N03](15-nested-mutation.md#n03) 在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 上通过 [TestSelfReturning](../../write_relation_test.go)。基于快照恢复的引擎分别核对新增并移入、更新并同时移入移出、只移出三种场景，各执行 5、6、5 条数据 SQL。回读不包含其他主键，父记录的补丁不会写入子记录。按受限列筛选时回滚父子变更。GraphQL.js 从三库实际自省重建 schema，校验[同层回读示例](../operations.md#回读自关联变更)、变量和未知条件拒绝。三库配内联与 S3 兼容存储的浏览器回归各通过 128 项，共 768 次。

[上游回放](../../internal/graphjintest/replay_test.go)使用原始文档和变量，经自省转换后，第一例由一根突变按降序返回 5003、5，核对父键为 null 和 5003。第二例创建 5004 并移入 6，独立 SQL 核对商品 26 与评论者 3。两例各执行 5、7 条数据 SQL，与只回读父行和关联选集时一致。第二例上游要求单对象，根列表差异仍保留在严格报告中。

## 更新父记录时调整子项

2026-12-16，[N01](15-nested-mutation.md#n01) 在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 上核对主键换绑。[TestAttachRows](../../write_relation_test.go) 通过快照恢复后，移入两条并移出两条共 6 条数据 SQL。锁父行一次，合并两个方向的条件后按主键顺序锁子行一次，按方向各更新一批，修改父行一次，最后回读一次。重复、跨租户、旧归属不匹配和自关联成环均拒绝。GraphQL.js 分别从三库的可空和必填外键自省重建 schema，对照[示例](../operations.md#更新父记录并调整子记录归属)及变量。可空外键接受该文档，必填外键不公开 detach。

[固定上游用例](../../internal/graphjintest/replay_test.go)按用户主键更新，移入一条并移出一条也是 6 条数据 SQL。只对自省支持且精确匹配单个 id 的 connect、disconnect 做转换。断言保留姓名、商品列表和独立 SQL 归属检查。

在 Apple M1 Max 上使用同一组上游用户和商品数据，预热后各执行 100 次，计入事务开始、执行、读取用户对象和回滚。两种写法返回的用户对象一致，多根版本还回读两个变更编号。以下结果来自并行回归期间一次实测，包含不同返回体的成本。两者均执行 6 条数据 SQL。单根版本减少分配，MySQL 耗时略高。

| 数据库 | 多根 → 单根（ms/次） | B/次 | 分配次数 |
| --- | ---: | ---: | ---: |
| SQLite | 0.585 → 0.507 | 49,980 → 37,936 | 789 → 628 |
| PostgreSQL | 4.167 → 4.058 | 50,485 → 39,013 | 800 → 634 |
| MySQL | 6.811 → 6.887 | 48,797 → 37,004 | 762 → 599 |

最终三库竞态回归和六组 CMS 浏览器测试通过，每组 128 项。严格回放仍未通过，三库覆盖表与关联筛选阶段一致。显式通道的 `Example_updateTableAndConnectToRelatedTables` 此前在输入校验时报错，现在能正确执行，但根字段返回列表，上游断言要求单对象。原始断言保持不变。

## 关联路径筛选

2026-12-16，[F05](03-filter.md#f05) 在 SQLite、PostgreSQL 18、MySQL 8.4.2 以独立 SQL 核对同组、分组和无匹配三种结果。[多对多测试](../../many_test.go)对中间表加租户与启用状态限制，每个有效列表查询只执行一条数据 SQL，来源表、目标表或中间表拒绝时为零条。[CMS 元数据测试](../../cms_test.go)区分可读列、可筛选列和可投影的反向关系。

[浏览器测试](../../cms/tests/content.spec.ts)从商品进入分类再筛选文章。保存视图后撤销文章标题访问权限，旧视图和直接查询都被拒绝。另核对不同标签组、否定组和按分类筛选的库存金额。第一次全量回归中，前序用例删除了唯一的旅行商品，独立 SQL 返回空值，面板显示占位符。仪表盘用例改为自行创建带分类的商品。隔离测试配置后重跑，三库搭配内联和 S3 兼容存储共六组，每组 128 项全部通过，共 768 次。

GraphJin 严格回放仍未通过。按原文和显式查询分别统计，PostgreSQL 为 15/202 和 143/202，MySQL 为 6/162 和 98/162，SQLite 为 6/162 和 95/162。AdventureWorks 为 1/22 和 22/22，已计入 PostgreSQL。与上轮逐项比较，覆盖表一致。

## 嵌套筛选和文本比较

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 的内联与本机 S3 兼容存储六组浏览器回归分别通过 127 项，共 762 次。追加的闭区间用例包含首尾日期和相等价格，空文本用例使用实际新增的空字符串与 null 两条作者记录，正反选择对照独立 SQL 后清理。

[文本比较](03-filter.md#f04)为可筛选文本增加字面前后缀和忽略大小写的匹配。三库执行参数化 SQL，校验 `%_!` 保持字面值，`like` 与 `iLike` 仍接受通配符。有效查询各执行一条数据 SQL，非文本输入和受限字段在执行前拒绝。表字段和排序使用原有权限，筛选列通过 `Access.Filters` 授权。

[浏览器测试](../../cms/tests/content.spec.ts)使用真实自省校验发送的文档和变量。文章列表按嵌套条件查询后与独立 SQL 逐项对照，保存视图后重载并检查否定标记、子组运算符和非空值。关联字段在一个编辑器中只请求一次候选页。仪表盘使用 `stock in (4,16)` 核对筛选后的库存金额，重载、拒绝空组并移除筛选。

[SQLite 基准](../../sqlite_regex_test.go)在 Apple M1 Max 使用同一租户 1,000 行，每项都断言只命中 1000。一次并行回归中 `contains`、`startsWith`、`iContains`、`iStartsWith`、`iLike` 分别约 105、101、219、199、177 微秒，前四项各 198 次分配，后者 197 次。忽略大小写使用数据库 LOWER，不能假定普通文本索引仍适用。该记录只比较同轮输入，不说明版本间有提速。

GraphJin 两次严格验收均未通过。首次 PostgreSQL 显式通道 `TestAnalyticsMode_OffReturns20` 超时，得到 142/202。保留原始 15 秒测试时限，将 `GRAPHJIN_WORKERS` 从默认 4 调为 3 后重跑全部断言，默认 20 行用例通过。未确定首次超时原因。复测与改动前相比，三库共 1,008 条断言状态和覆盖表无变化。PostgreSQL 原文 15/202、显式 143/202，MySQL 原文 6/162、显式 98/162，SQLite 原文 6/162、显式 95/162。

## 去重聚合

2026-12-16，三项指标在 SQLite、PostgreSQL 18、MySQL 8.4.2 各自的内联和本机 S3 兼容存储环境中均通过仪表盘测试，每组完整浏览器回归 125 项，共 750 次。测试保存并重新加载分类去重计数，接着切换库存去重求和与去重平均值，逐项用独立 SQL 校对，再恢复库存总和。GraphJin 严格验收仍未通过，与加入去重聚合前相比，三库 1,008 条断言状态和覆盖表均未变化。

Apple M1 Max 上，SQLite `BenchmarkColumnCount` 使用同一租户 1,000 行。普通计数约 81 微秒，去重计数在 1 个不同值时约 100 微秒，1,000 个不同值时约 136 微秒。每次分配分别为 148、146、148 次。该次运行与浏览器回归并行，不能据此推断生产库耗时。

按 Directus 11.17.4 OpenAPI 的 `aggregate` 参数核对九个操作。项目用 `countRows` 统计行数，对应 `countAll`。单列指标包括非空计数、平均值、总和、最小值和最大值。[A01](08-aggregate.md#a01) 补充去重计数、去重求和和去重平均值。保留单一的平铺字段，自省中的公开范围取决于集合配置。

- [引擎](../../aggregate_test.go)在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 使用同租户 1、1、4、null 和另一租户 9。对照独立 SQL，普通总和 6、去重总和 5、去重平均值 2.5。全空时两个去重数值指标都为 null，去重计数为 0。查询和排序均检查指标权限，拒绝时零条数据 SQL。分组订阅把一行移至另一组，原组计数从 1 变为 0，新组从 2 变为 3。
- [真实自省](../../table_compiler_test.go)核对三项输出和排序输入。[固定上游数据](../../internal/graphjintest/replay_test.go)在同一条数据 SQL 中读取商品总数、不同国家代码数和其他根字段，再用独立 SQL 校对。三库 `TestReplay/*/native_reads` 通过。此项不替代 GraphJin 原文断言。
- [示例面板](../cms.md#去重指标)复用已有的字段指标元数据，无新增接口。数据库对字符串使用各自排序规则，跨库比较时应使用相同的比较语义。

## 策略写入校验

2026-12-16，SQLite、PostgreSQL 18 和 MySQL 8.4.2 的内联和本机 S3 兼容存储各通过 125 项，共 750 次。三库均运行宿主策略测试与竞态检查。

在 Apple M1 Max 上与浏览器并行运行 SQLite `BenchmarkAccountPolicies`，0、1、32 条额外策略分别约为 551、504、580 微秒，51、67、67 次分配。上一轮为 559、667、504 微秒，49、68、68 次分配。引擎 `BenchmarkList` 从 336 到 392 微秒，两轮均为 1424 次分配。浏览器回归结束后三次复测的中位数分别约为 426、457、498 微秒，列表为 150 微秒。两轮并行负载不同，不能据此判断提速或退化。

GraphJin 严格验收仍未通过。逐项对照上一轮，PostgreSQL 360 条、MySQL 和 SQLite 各 324 条断言状态相同，覆盖表一致。新增的写入检查没有改变上游文档兼容率。

[引擎测试](../../validation_test.go)核对认证上下文。[JSON 成员测试](../../json_fields_test.go)覆盖补丁、空值与删除。[示例测试](../../examples/cms/accounts_test.go)中的 `TestPolicies/validation` 在三库覆盖账号与角色约束合并、中文长度、批量失败、字段选择和暂停单个策略。浏览器在三库配置库存下限，验证第二个根字段失败后原值保留，修正后保存，再暂停策略。独立 SQL 核对阈值、库存和删除策略后的级联清理。

## 写入校验、时间分组和角色应用

2026-12-16，在三库验证[输入校验](../transactions.md#写入输入校验)。[TestValidateInput](../../validation_test.go) 对比注册前后的突变自省描述，拒绝重复注册。无关联批量新增的第二项不合格时，尚未发出读写 SQL。更新区分省略与显式 null。批量补丁、upsert 两个分支、反向子项及后一个根字段校验失败时，独立 SQL 核对旧值保留且没有残留新行。只读 CMS 关闭写校验注册，[只读工作台](../../examples/cms/readonly_test.go)验证仍可启动。

[固定上游样例](14-mutation.md#m02)使用原始变量在 SQLite、PostgreSQL、MySQL 单独运行 `TestReplay/*/write_validation`，三项通过。校验规则由宿主注册。上游原文中的变量定义、客户端约束和错误结构仍有差异，不计作严格断言通过。

[日历分组](08-aggregate.md#日历分组)扩展到七种粒度。三库使用独立 SQL 统计 2024-12-30 至 2025-01-06 左闭右开区间，与跨年周一分组结果比较。日期的小时、分钟在发 SQL 之前拒绝。时间戳在纽约夏令时结束时将两个不同 UTC 时间映射到同一 01:30。每种粒度用一条数据 SQL。浏览器从自省获取每列允许值，对照闰日、季度、年份和补零结果。

[角色共享和通知](../cms.md#角色视图与流程通知)用标准只读视图按租户提供选择项，保留完整角色管理的管理员授权。独立 SQL 检查视图的目标与默认范围、通知收件人、切换步骤类型后的空角色。验证仅大小写不同的角色无法互读默认视图，并拒绝删除仍被引用的角色。最终 SQLite、PostgreSQL 18 和 MySQL 8.4.2 的内联与本机 S3 兼容存储六组各通过 121 项，共 726 次。每组都验证了角色名含控制字符时显示中文错误并允许原表单修正。

**性能核对。** Apple M1 Max，Go 1.27.4，GOMAXPROCS=2，SQLite 内存库。在 [BenchmarkChildInsert](../../write_relation_test.go) 的临时测试副本里对照注册与不注册 entries 名称校验，每次写入 50 组父子记录后回滚，每组 700 ms，交错运行五轮。两层写入的中位数分别为 0.791 和 0.852 ms，4820 和 4821 次分配。再增加一层时分别为 1.004 和 1.127 ms，均为 6673 次分配。同期有浏览器回归，仅用来检查有无明显额外分配，不推断提速。

**严格对照。** 时间聚合改动后使用固定版本 v3.28.38 重跑 `sh scripts/test-graphjin.sh --require-all`，退出码 1。与上次比较，332 项覆盖文件完全一致。PostgreSQL 原文 15/202、显式 143/202，MySQL 6/162 和 98/162，SQLite 6/162 和 95/162。AdventureWorks 原文 1/22、显式 22/22。此后注册的 M02 校验另用三库种子测试，未改变严格对照适配器。单对象根、非标准指令、错误格式和函数声明差异仍保留。

## 角色继承与通用层级移动

2026-12-16，SQLite、PostgreSQL、MySQL 分别运行内联与 S3 两种存储，六组各通过 120 项浏览器测试。三库竞态检查及 CMS 事务测试通过。此轮未重跑 GraphJin 严格原文对照。

[引擎扩展](../transactions.md#批量更换上级)通过独立的 nodes 表验证。三库 [TestHierarchyMove](../../hierarchy_test.go) 对照 SQL 检查批量改挂、位置冲突、重复、环路、跨租户和额外行条件。成功移动两个节点只需一次查询和一次更新，后续拒绝路径没有额外写入。

[示例宿主](../../examples/cms/accounts_test.go)用同一个账号确认两层自定义角色继承、上级限制、角色改挂、注册默认值以及分享链接随所有者权限变化而暂停和恢复。浏览器场景「动态角色继承、上级变更和账号分配」在页面新建角色、检查邀请选项，通过 GraphQL 分配账号，再从页面更换上级，用 SQL 和原账号的下一次写入交叉验证。角色改名和多策略绑定仍有缺口。共享视图与通知的后续验证见上节。

## 媒体混选

[引擎](../../table_mutation.go)在按条件更新和删除时接受 `expectedCount`，复用锁定主键和写权限。没有额外的 COUNT 查询。[独立测试](../../backend_test.go)选中三个主键，其中一个属于另一租户。参数值缺失、为空或超出范围时零条数据 SQL，期望 1 或 3 时只查一次，期望 2 时更新和删除各返回两项，检查同值更新和其他租户记录。SQL 次数仅统计数据语句。

[媒体库](../cms.md#媒体目录操作)在一次请求中顺序执行文件删除和目录动作。对照[上游选择组件](https://github.com/directus/directus/blob/v11.17.4/app/src/modules/files/components/folder-section.vue)，验证 51 个子目录分两页读取、全选、导航后清理、只读浏览和混选时隐藏文件操作。用原目录条件选择一个当前文件和一个其他目录的文件，检查匹配不足时文件和目录均保留。另在确认前改名，检查第二个根失败时文件仍存在，再恢复原名，分别验证保留内容和递归删除。独立 SQL 核对文件、上级及目录归属。

2026-12-16，三库更新、删除在数量不匹配时各自遵循写权限，测试的删除冲突只读一次。成功路径 SQLite 与 PostgreSQL 锁定后用 RETURNING 回读，两条数据 SQL。MySQL 分开写入和回读，最多三条。项目测试脚本、竞态检查、Go 构建及前端类型检查通过。第一轮 MySQL S3 在深链接恢复时测试同时匹配到两层分页按钮。将定位限定在对应的上级后重跑，SQLite、PostgreSQL 18 和 MySQL 8.4.2 采用库内存储和 S3 的六组各通过 119 项。

同轮重放 GraphJin v3.28.38 的 `--require-all` 仍退出 1。逐项比较上版，三库 1,008 条断言状态不变，覆盖表完全相同。原文与显式组分别为 PostgreSQL 15/202、143/202，MySQL 6/162、98/162，SQLite 6/162、95/162。AdventureWorks 原文 1/22，显式组 22/22。

## 批量删除目录

对照 Directus 11.17.4 的[多目录确认框](https://github.com/directus/directus/blob/v11.17.4/app/src/modules/files/components/delete-folder-dialog.vue)和[内容处理](https://github.com/directus/directus/blob/v11.17.4/app/src/utils/delete-folder.ts)。列表与侧栏通过同一份 [GraphQL 输入](../cms.md#媒体目录操作)提交。示例将处理放进引擎[同一事务](../transactions.md)，逐项核对编号、原名、原上级。父子同时选中时，保留模式选择最近仍存在的上级。递归模式通过并集去重，按锁定后的父子关系重建层级，从叶向根分批删除。锁定后已脱离所选子树的记录会使操作取消。

[TestFolderBatch](../../examples/cms/folders_test.go)用独立 SQL 核对剩余记录数。保留内容时，单个目录与同级 200 个目录均为一次读取、三次写入。递归删除同级 200 个空目录为一次读取、两次写入。选中一个根目录，或再选它的 199 个下级，覆盖的 202 个目录相同，均为一次读取、五次写入。计数只含动作发出的数据语句。201 个显式选择会拒绝。

[浏览器测试](../../cms/tests/content.spec.ts)同时选中不同上级与重叠的目录，核对文件、未选中的下级和顶级归属，再以递归模式删除两棵树。首轮 SQLite 测试发现搜索刷新可能清除刚勾选的部分记录，已在输入等待与刷新期间禁用勾选，并核对确认框中的数量。被商品引用的封面阻止删除时，分别检查同一批和两个别名突变的回滚。

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 的库内存储和 S3 六组浏览器测试各通过 118 项。各组从实际自省重建 schema，校验页面请求和变量。三库目录批量测试及竞态检查、项目测试脚本、CMS 构建通过。此次改动限于示例及验证，未重跑 GraphJin 原断言。

## 批量移动目录

[目录操作](../cms.md#媒体目录操作)通过引擎自定义突变和事务执行。目录约束留在[示例宿主](../../examples/cms/folders.go)。使用递归查询取得目标上级链，连同所选目录按主键排序读取。PostgreSQL 和 MySQL 锁定实际记录，SQLite 由示例的即时写事务串行化。按实际读到的上级重新检查路径，排除环和失效的快照，逐项比对原上级，再一次更新需要移动的目录。

[TestFolderBatch](../../examples/cms/folders_test.go)对照独立 SQL，移动 1 个和 200 个目录时各执行一次数据查询和一次更新，201 个拒绝。两个连接同时尝试将甲移入乙、乙移入甲，每方另带一个独立目录。要求仅一方提交，数据库内恰好两项移到同一上级，且两项均属于该批。浏览器用真实自省校验突变和变量，在文件夹列表同时选中父子目录，核对未选中的下级保持归属，并检查移回顶级、重复项、无权限、旧位置、跨租户及移动到下级。

2026-12-16，首轮测试发现 PostgreSQL 拒绝在带 UNION 的派生表上加行锁。将候选编号合并放入独立的公共表表达式，外层只锁实际目录记录。修复后重跑 SQLite、PostgreSQL 18、MySQL 8.4.2 的库内与 S3 两种存储，六组浏览器测试各通过 117 项。三库均通过目录批量和并发测试，项目测试脚本通过。本轮未变更 GraphJin 适配或重跑原断言。

## 同名目录与打包路径

[示例宿主](../../examples/cms/archive.go)允许同级重名，目录树和上传选择器按编号区分当前可见的同名项。通过独立 SQL 核对两条同名记录的主键和上级，再逐个打开并核对文件。对目录下载与倒序选中文件的平铺下载，使用 `unzip` 列出全部路径并逐项对照原件字节。覆盖已有 `album (1)`、同名文件与目录、跨目录同名文件。Go 单测另覆盖 Unicode 规范化、大小写、保留设备名和长名称。

Apple M1 Max，Go 1.27.4，SQLite，`BenchmarkAssetArchive` 打包 16 个 64 KiB 文件。每组运行 5 次，每次 500 ms。中位数由 3.260 变为 3.206 ms/op，分配由 2,939,956 变为 2,941,714 B/op，699 变为 729 allocs/op。分配次数增加，耗时差异不足以断言提速。SQLite、PostgreSQL、MySQL 分别使用库内与 S3 存储，六组浏览器测试各通过 116 项。项目测试脚本通过。本轮未重跑 GraphJin 原断言。

## 侧栏目录菜单与深链接

2026-12-16，[媒体目录操作](../cms.md#媒体目录操作)将改名、移动、下载复用到侧栏。[目录组件](../../cms/src/FolderTree.vue)按上级键串起选中路径，未展开的兄弟目录不逐级发请求。35 层路径发出三次 `FolderRoute` 请求，每次读取目标和最多 16 个上级。第 51 项可直接打开，再加载前两页只有一个同名入口。只读用户仅看到下载，ZIP 核对内容字节和中文文件名。后续放开重名，改用并发改名覆盖旧名称提交。旧位置、旧名称、跨租户和只读请求不能删除目录。

[示例宿主](../../examples/cms/folders.go)在引擎事务内锁定目录，默认将直接下级和文件移到原上级，再删除目标。递归模式和 ZIP 共用租户内的递归查询，按主键分批删文件，再逐层从叶向根删除目录，避免额外的解绑更新和相应的活动记录。跨页的 201 个下级及 35 层路径分别验证删除范围。商品仍引用子目录内的封面时，核对两条文件、两层目录和配额完全保留。移除引用后再提交，配额恢复到上传前。

[TestFolderBatch](../../examples/cms/folders_test.go)在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 的隔离事务下插入一个父目录及 201 个直接下级。保留内容时为 1 次读、3 次写。递归删除时为 2 次读、5 次写，其中按目录编号删除文件两批，删除下级两批，删除根一批。统计自定义动作通过 Runner 发出的数据语句，不含触发器内部语句、鉴权和事务边界。此例验证宽度，深树的目录删除次数仍随层数增长。

三库各在内联存储与本机 S3 兼容存储下通过 115 项浏览器测试，合计 690 次。浏览器发出的 GraphQL 文档和变量按实际自省校验。四组外部数据库宿主竞态测试通过。另在三库独立运行目录批量测试并检查 SQL 次数。`scripts/test.sh`、CMS 前端构建、测试代码类型检查和规格校验通过。本次仅改示例及其验证，未重跑 GraphJin 上游严格断言。

## 媒体目录导航

2026-12-16，[媒体目录](../../cms/src/FolderTree.vue)只在媒体工作区加载。根据关联元数据和筛选运算符决定是否显示。根目录与当前账号共用一个请求，每个目录只投影一条可见下级的主键用于显示展开按钮。每层以游标追加，每次最多显示 50 项。当前目录不在候选首页时，上传表单在同一份候选请求中按主键读取选中项。切换目录沿用列表、计数与订阅的筛选条件。

[浏览器用例](../../cms/tests/content.spec.ts)覆盖 51 个同级目录、首屏与展开及追加合计三次目录请求、跨租户不可见、只读账号浏览、切换目录清空选择、上传预选值、打开与关闭详情、浏览器后退、中英文切换、创建下级并移入文件。独立 SQL 对照文件归属和当前上传者数量。浏览器时钟移到最后一次上传的五天后，检查最近记录消失。PostgreSQL 时间若精度超过毫秒，向上取整到浏览器可表达的第一个时刻。

SQLite、PostgreSQL 18、MySQL 8.4.2 分别在内联与本机 S3 兼容存储下各通过 113 项浏览器测试，四组外部数据库的宿主竞态测试通过。完整浏览器回归使用加索引前已创建的库。加索引后另建三库，在内联存储下各通过 8 项媒体与目录浏览器测试。示例宿主的普通测试、竞态、vet 与构建，前端构建与浏览器测试类型检查均通过。

### 媒体查询索引

[示例建表](../../examples/cms/main.go)为新库的媒体表增加三个索引，均以租户开头、主键结尾，中间列分别是目录、上传者和上传时间。已有示例库不会自动补索引。以下是 Apple M1 Max 上 SQLite 3.53.0 内存库的独立 SQL 对照，使用示例媒体表定义和模拟摘要，省略外键检查、触发器和文件读写。插入 5 万行，4 万行属于查询租户，编号分别对 1000、100 和 365 取余生成目录、上传者和距今天数。执行 ANALYZE 后，每种查询预热一次，取 51 次的中位数，返回值和顺序逐项一致。

| 条件 | 按主键倒序前 10 项，微秒 | 计数，微秒 |
|---|---|---|
| 目录 9 | 5020 → 6.71 | 3473.83 → 2.54 |
| 上传者 u8 | 6618.50 → 6.62 | 4144.62 → 16.58 |
| 最近五天 | 6897.17 → 83.96 | 6925.25 → 12.96 |

三次计数由扫描表变成覆盖索引查询。目录与上传者列表不再临时排序，时间范围列表按主键返回时仍需排序。单次批量装载由 107 毫秒增至 223 毫秒，库大小由 12,173,312 字节增至 15,802,368 字节。该对照仅衡量指定分布下的 SQL，不代表其他数据库或浏览器端到端耗时。

## 文件夹分页与关联更新

2026-12-16，[文件夹详情](../../cms/src/FolderPath.vue)沿用引擎生成的反向关系，和[查看引用](../../cms/src/References.vue)共用双向游标。首屏和详情合并，通常取 51 条显示 50 条，额外一条判断是否还有下一页。祖先通过 `walk` 分段读取，展开时从已显示的最上级继续查询。服务端隐藏反向关系时不请求下级。只验证详情导航，侧栏树仍待核对。

SQLite、PostgreSQL 18、MySQL 8.4.2 分别在内联和本机 S3 兼容存储下通过 110 项[浏览器测试](../../cms/tests/content.spec.ts)。用 GraphQL 写入 201 个直接下级，逐页与独立 SQL 排序结果比较。首屏没有单独的引用请求，前进四页再后退一页分别使用四次 `after` 和一次 `before`。进入第 201 个目录后沿路径回到上级首页。另建 35 层目录，核对 16、32、34 个上级和返回根目录。

[GraphJin 三库回放](../../internal/graphjintest/replay_test.go)追加 [M03 主键更新](14-mutation.md#m03) 对未选中描述列的 SQL 断言与数据语句次数检查。[N01 同时绑定和解绑](15-nested-mutation.md#n01)改用原始变量、预期用户对象和过期归属反例。两例均按项目列表契约对照，原始单对象断言仍有差异。

本次 `scripts/test-graphjin.sh --require-all` 返回 1。与上一版逐项比较，覆盖表无变化。原文和显式通道分别为 PostgreSQL 15/202 和 143/202，MySQL 6/162 和 98/162，SQLite 6/162 和 95/162，AdventureWorks 1/22 和 22/22。四组外部数据库宿主竞态测试通过。

## 新建父记录并移入已有子记录

2026-12-16，[attach](../operations.md#新增父记录并移入已有子记录) 复用关联更新的行范围、目标锁与批量更新。SQLite、PostgreSQL 18 和 MySQL 8.4.2 上的 [TestAttachRows](../../write_relation_test.go) 先恢复目录，再由数据库生成文件夹主键。新增、父行检查、两条子记录的锁定与原值判断、批量更新和关联回读共 5 条 SQL。另用 JOIN 核对两条归属。拒绝越权、跨租户、漏项、重复、空列表、超限和过期原值。三次竞态回归均确认两个请求中只有一个提交，另一请求未留下新文件夹。SQLite 内存库使用单连接，PostgreSQL 与 MySQL 使用连接池。

[N03](15-nested-mutation.md#n03) 自关联另测拒绝新行绑定自身或挂到自己的上级。GraphQL.js 从三库共六份真实自省重建 schema，分别校验递归和普通关联文档、缺少 ids 和非法外键。GraphJin 原始变量的两组递归业务对照，从两根写入改为一根写入和嵌套选集，数据 SQL 从 6、8 条变为 5、7 条。三库严格回放 202 项的各通道状态与上轮相同，未通过全量门槛。

[媒体库](../cms.md)的「移入新文件夹」在三库内联存储与本机 S3 兼容存储各通过 108 项浏览器测试。实际选择两份文件并创建文件夹，独立 SQL 核对文件夹与租户。混入其他租户的文件或沿用过期目录时，服务端拒绝整批操作，未留下新文件夹。文件夹自身的移动仍须走示例的移动操作。三库 `scripts/test.sh`、Go 模块测试和竞态检查、静态检查、构建、工作台类型检查均通过。

## 子记录的父键归属

2026-12-16，三库对照 [N02](15-nested-mutation.md#n02) 的单件和批量新增。上游把父键预留给嵌套关系。回放客户端先核对真实自省，只在普通新增输入到嵌套输入之间移除的父关系上，按这一规则处理重复的外键标量。生产 schema、写入和权限路径不变。

[独立数据对照](../../internal/graphjintest/replay_test.go)使用上游原始变量、返回断言和事务内 JOIN。分别确认商品 2003 属于用户 1005，20031、20032 都属于用户 10051。每次请求各 5 条 SQL，不含独立对照语句。另检查未知外键、空值、对象值和重复关联不会被回放客户端吞掉。

MySQL 和 SQLite 的静态样例回放与完整宿主共用商品数组配置。静态回放不装载每个 Go 函数的角色预设。`Example_insertWithPresets` 和 `Example_insertWithCamelToSnakeCase` 需要从当前用户写入负责人，静态回放仅用文档与变量时 owner 为空。两库执行带角色配置和用户上下文的原始 Go 函数时，两项显式断言均通过。以完整 Go 函数的结果计数。

## 复合主键定位

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 的 [TestCompositeRelations](../../table_compiler_test.go) 在恢复目录后用对象变量查询复合主键。一次 SQL 取出规格与反向订单，与独立双列 JOIN 对照。缺键、标量 id、混入 limit 以及策略拒绝均不执行数据 SQL。策略收到 get 和两列物理名。隐藏一个键列后自省不再提供该输入类型。快照订阅收到目标规格的初值与更新值，取消后关闭。GraphQL.js 从三库实时自省重建 schema，校验查询、订阅和两条无效文档。

[上游数据回放](../../internal/graphjintest/replay_test.go)中，三库分别按 `productId: 1, variantId: 2` 定位，与 where 结果和独立 SQL 的名称、SKU 一致。不存在的键返回空列表，按键查询的分页信息为单条且无截断提示。复用同一条多根 SQL。GraphJin 的 `TestCompositePKLookup` 要求直接反序列化单个对象，继续单独记录这一断言差异。

同日执行 `scripts/test-graphjin.sh --require-all` 退出码为 1。按原文和显式两种口径，PostgreSQL 通过 15/202 和 141/202，MySQL 通过 6/162 和 96/162，SQLite 通过 6/162 和 93/162。AdventureWorks 通过 1/22 和 22/22。与此前无超时基线逐行比较，唯一状态变化为 SQLite 原文 `Example_queryBlockWithGraphQLRoles` 从失败变为超时。单独重跑 SQLite 全部 324 条断言后状态与无超时基线一致，原断言仍失败。三库 `scripts/test.sh`、独立模块测试、竞态、静态检查及构建通过。

## 多层反向新增

[三库测试](../../write_relation_test.go)覆盖 [N02](15-nested-mutation.md#n02) 的显式主键和自动生成主键，SQLite 另验证循环表结构的输入类型可以重复引用。用 GraphQL.js 重建这四份真实自省，校验多层输入、[文档示例](../operations.md#多层新增)、八层变量和非法父键。单表自引用仍按 [N03](15-nested-mutation.md#n03) 处理。

Apple M1 Max、darwin/arm64、Go 1.27.4、SQLite。运行 `BenchmarkChildInsert`，以 Go overlay 还原改动前的单层写入，前后交替执行各 5 次，每次 500 ms，取中位数。每轮开启事务，写入 50 条父记录，每条附带 1 条子记录，均使用显式主键。回读父编号并回滚。第三组每条子记录再附带 1 条自动生成主键的末层记录。

| 场景 | µs/op | B/op | 分配次数/op |
| --- | ---: | ---: | ---: |
| 单层原实现 | 1226.130 | 369146 | 4864 |
| 单层当前实现 | 1138.499 | 356453 | 4821 |
| 两层当前实现 | 1325.141 | 481333 | 6674 |

初次接入多层类型时，分配分析显示 GraphQL 变量校验每个子对象增加一次分配。改为同批传递父键，在映射物理列后直接绑定，省去为注入父键而复制整个输入对象的开销。实测单层每次少分配约 12.7 KB。同期还有浏览器和数据库回归任务，耗时只供参考。

严格回放 `--require-all` 仍未通过。引入多层反向新增前后，202 个 SQL 范围函数的通过项一致。优化父键绑定后，SQLite 显式通道的 `TestEnableSchema` 有一次超时。单独重建 SQLite 种子库重跑后，该项恢复为返回列表与上游预期对象的形状差异，未计入通过。[两条递归换绑用例](15-nested-mutation.md#n03)单独在三库运行，保留上游两条断言的失败状态。

## 对象数组写入对照

[三库用例](../../json_rows_test.go)在 SQLite、PostgreSQL 18、MySQL 8.4.2 通过竞态检测。分别从真实自省重建 GraphQL.js 客户端 schema，验证新增、更新、按主键写入、关联子表、200 项边界和[文档示例](../operations.md#json-对象数组)，拒绝物理成员名和错误的变量类型。重复引用同一分类时，单行 200 个元素与两行合计 3 个元素均为 3 条数据 SQL，核对末项数量与关联分类。[上游对照](../../internal/graphjintest/replay_test.go)复用 `Example_insertBulk` 的两名用户与四条分类计数，在已登记类型和关系的实例上执行。每库各一次关联检查、一次批量新增、一次结果查询。独立 SQL 展开两组 JSON 并连接分类，核对分类编号与数量。此项强化已有用例的落库断言，不重复计入通过数。

本次严格回放 `--require-all` 仍失败。对照 202 个 SQL 范围函数，原文、显式通道均无状态变化。PostgreSQL 各通过 15/202、141/202，MySQL 各通过 6/162、96/162，SQLite 各通过 6/162、93/162。AdventureWorks 各通过 1/22、22/22。单对象断言与统一列表的差异继续按原断言记录。N02 后续进展见[子记录的父键归属](#子记录的父键归属)。

## 姓名与显示名称

在 [CMS 示例](../cms.md#个人资料)中，`registerUser` 分别接收 `lastName` 和 `firstName`。初始显示名称按姓在前、空格分隔生成。账号激活后沿用管理员管理的显示名称。单人邀请仍填写显示名称，旧账号不自动拆分。三库内联和 S3 兼容存储各通过 106 项浏览器测试，覆盖中文注册、英文验证、个人资料的姓与名独立编辑、切换语言后回读以及未验证账号停用。初测时单独填名会让显示名称与名相同，定位账号改为匹配邮箱所在行。宿主测试另核对重发不改原姓名、跨账号更新限制与清空字段。

## 注册设置和文本条件

2026-12-16，SQLite、PostgreSQL 18、MySQL 8.4.2 搭配内联存储和本机 S3 兼容存储，六组浏览器各通过 107 项。管理员在注册设置中选择不分配角色，关闭邮件验证并注册，随后把默认角色恢复为读者。SQL 确认设置及新账号保存的是 NULL，已创建账号不受后续默认值变化影响。验证同一会话下集合为空、业务查询拒绝、中英文提示、授予发布者后可读商品和创建分享、清空角色后分享删除与访问收回。首次回归中新增用例遗留英文偏好，影响后续全库计数，已在退出前恢复中文并重跑全套。

2026-12-15，六组浏览器各通过 106 项，均验证[在线切换邮箱验证](../cms.md#自助注册)、旧值冲突、邮箱列表编辑与忽略大小写的排除条件。覆盖 SQLite、PostgreSQL 18、MySQL 8.4.2 的内联和本机 S3 兼容存储。独立 SQL 确认关闭验证后新账号直接生效且没有待投递记录。启用验证时，仅名单中符合条件的账号进入未验证状态，本机 SMTP 接收一封邮件。初次测试时前端构建覆盖了正在使用的静态文件，MySQL 搭配 S3 的标签恢复用例等待变更面板超时。固定同一份构建后重跑六组，均通过该用例。`TestRegistration` 另验证关闭邮箱验证后仍能使用已发链接，拒绝指定新验证地址。策略、账号状态和邮件处理保留在示例宿主，通用条件归入 [textfilter](../../extensions/textfilter/filter.go)。

在 Apple M1 Max、darwin/arm64 上运行 `go test -bench Match -benchmem ./extensions/textfilter`，输入为已转小写的 `author@example.net`。预编译的两个地址集合查询和忽略大小写的后缀匹配各为 0 B/op、0 allocs/op。编译与大小写转换其他输入的成本不计在内。

## 引擎与示例隔离

2026-12-15，[提交后通知](../transactions.md#事务提交后通知)仅由引擎管理的写事务触发。[独立用例](../../mutation_scope_test.go)在 SQLite、PostgreSQL、MySQL 中核对跨根字段写入最终值、回调顺序、异常隔离，以及查询、外部事务、清理失败、重复键回滚时不通知。SQLite 另以延迟外键约束验证提交失败。示例宿主在事务中保存加密的待发邮件，提交后只唤醒投递端。账号与邮件均留在宿主。

Apple M1 Max、darwin/arm64、Go 1.27.4、SQLite，使用 Go overlay 对照，单次 500ms、三次取中位数。空表上的 `BenchmarkNotification` 每次执行一次返回布尔值的动作，notify 另登记一次计数回调。合并执行上下文前后的结果如下。

| 操作 | 耗时 µs/op | B/op | 分配次数/op |
| --- | ---: | ---: | ---: |
| empty | 10.852 → 11.120 | 3968 → 3912 | 57 → 55 |
| notify | 12.494 → 10.940 | 3976 → 3920 | 58 → 56 |

另与加入通知前的版本比较，空动作原为 9.242 µs、3929 B、56 次分配。50 行只读列表取编号和名称，原为 182.236 µs、145581 B、1426 次分配，合并后为 158.810 µs、145591 B、1425 次分配。测量期间有其他测试负载，仅以动作的分配次数减少作为优化依据。

2026-12-14，根包经 `go list -deps .` 核对，仓库内编译依赖仅有根包和 `catalog`。仅复制这两个包的生产源码及根模块文件，在临时目录关闭 workspace 后独立编译成功。另从 Git 暂存内容构建引擎、网关、控制台、CMS 前端与宿主，验证没有依赖未跟踪的本地文件。

| 验收 | 实测结果 |
|---|---|
| [独立引擎](../../extension_test.go) | 未注册时自省没有 CMS 或文件扩展类型。不同实例隔离。任务领取按主键、租户和原状态执行，回调失败一起回滚。拒绝重复注册及开放通用写入的受保护列 |
| [可选文件扩展](../../file_chunks_test.go) | 三库对照报告表的首段和末段。每段一条查询。跨租户、行约束、版本不符不可见。字段拒绝、负数与未对齐偏移均不发 SQL |
| [CMS 业务示例](../cms.md#测试记录) | `examples/cms` 单独维护对象存储、媒体与认证依赖。2026-12-15，两种存储在三库各通过 95 个场景，包括持久化查询跨租户授权、个人资料和账号语言跨浏览器持久化与保存失败重试、外部关联增删与改绑、单条关联替换验权、文章和译文按版本恢复、同名快照跨页定位、保存前撤权与并发修改、商品与标签双向删除快照、关系撤权、同号新增拒绝、跨商品联合撤销、多次修改合并、分类范围保护、商品和标签原子恢复与冲突回滚、商品多字段恢复、JSON 成员存在性校验、商品标签变更和恢复、目标删除、并发冲突和动态字段过滤、操作者、客户端与来源权限、活动历史分类授权、分类范围与新增预设、动态访问限制、计算字段条件和分享授权、按字段限制写入和聚合、跨时区报表、UTC 滚动日期和固定日期范围、闰日与跨年补零、仪表盘团队共享与面板继承权限、权限概览、审核前后单条验权、按月汇总与重载、反向引用翻页、活动流断线续读、业务权限、流程、审计和独立 SQL 对照。浏览器用 11 段取回 8 MiB 原件，另核对中断、撤权和换版 |

[查询提示](../operations.md#名称提示)在 Apple M1 Max、Go 1.27.4、SQLite 临时文件库复测。登记商品名称列，执行 `{products(limit:50){id}}`，同一二进制交替跑 5 轮各 700 ms，取中位数。普通查询 103.82 µs、113840 B、954 次分配。仅分页提示 105.09 µs、113885 B、955 次分配。同时检查满页和名称 106.94 µs、114542 B、961 次分配。每次查询只提示一次，每组返回同样的 50 个编号。策略仅检查上下文，不包含额外的外部鉴权开销。CMS 内联和 S3 三库各 90 项再次通过，两次严格重放的 202 项结果及分组统计相同。

此前[分页提示](../operations.md#分页提示)在 Apple M1 Max、Go 1.27.4、SQLite 临时文件库上用 `BenchmarkList` 的 50 条商品、相同的编号和名称投影复测。浏览器与上游对照结束后，用同一测试二进制交替运行 5 轮，每轮 700 ms。未注册回调的中位数为 132.58 µs、145602 B、1426 次分配。注册回调并检查满页的中位数为 138.40 µs、145684 B、1427 次分配。耗时区间重叠。观察者每页增加一次分配，不增加数据 SQL。CMS 未注册回调，六组各 90 个端到端场景再次通过。

[事务作用域](../../mutation_scope_test.go)在三库核对认证顺序、多根共用事务、初始化和清理失败回滚、外部事务出错后的清理。CMS [双连接测试](../../examples/cms/activity_test.go)让两个租户同时新增商品，随后在原事务内绕开 GraphQL 直接改价。首条活动归属对应账号，第二条活动没有身份，测试结束回滚。浏览器核对伪造转发头、删除事件、筛选和排序授权。

`cd examples/cms && GOMAXPROCS=2 go test -run '^$' -bench BenchmarkActivityScope -benchmem -benchtime=500ms -count=5 .` 在 Apple M1 Max 的临时 SQLite 上反复执行同一条商品更新。两组保留同一活动触发器，检查操作次数与记录身份，排除提交耗时。增加字段快照之前，五轮中位数，只有触发器时 74.2 µs、14070 B、234 次分配，绑定操作者时 86.4 µs、15215 B、260 次分配。新增的写入和清理每次突变各一条，不随根字段数增加。未测远程数据库往返开销。

2026-12-15，包含字段快照和请求头的同一基准与浏览器回归并行执行。触发器组中位数 147.4 µs、14086 B、234 次分配，绑定操作者组 140.4 µs、15313 B、260 次分配。耗时波动较大，不据此判断提速。商品标签替换复用引擎已读取的集合，仅变化时增加一条 INSERT SELECT。三库并发测试用两个相同旧集合提交不同新集合，独立 SQL 核对只有一条更新活动且快照与关联一致。

[私有加载键](../../loader_test.go)在三库核对重复键、别名、空值、租户、按列拒绝以及写入、过滤和排序入口。两条同键记录和一条空键记录共用一条 SQL、一次加载回调。未选择加载字段时不投影原始快照。固定修订号后切换身份，缓存命中仍重新执行加载回调，撤权后拒绝返回。SQLite 临时基准对照相同 256 KiB 文本键，保留同一加载器及查询，只替换字符串键的转换。Apple M1 Max、GOMAXPROCS=2，五轮各 500 ms 的中位数，通用格式化为 648.3 µs、1322148 B、170 次分配，直接复用为 141.7 µs、273421 B、164 次分配。仅反映此大键读取。

[名称提示示例](../operations.md#名称提示)已在独立 SQLite 宿主编译运行。GraphQL.js 从真实自省结果重建客户端 schema，校验只选 ownerId 和补选 owner.fullName 两份文档。结果依次包含编号 1 和名称 Ada，仅第一次触发一次提示。

从 SQLite 实例自省重建客户端 schema，校验手册中的 `Recover` 文档、变量和按需注册行为。实际执行 CMS 的文章恢复示例，用独立 SQL 核对标题、空正文、关联编号与审核状态。

SQLite + S3 首跑有 6 项失败。仪表盘保存期间，独立 SQL 对照连接遇写锁立即退出，残留数据影响后续 5 项。独占锁实验复现该错误后，仅为测试用 SQLite CLI 增加 5 秒锁等待，保留查询和断言。两个全新临时库分别重跑内联和 S3，各 90 项通过。

[快照恢复](14-mutation.md#快照恢复)在三库恢复带一条外键的单行时读取历史、锁定目标、检查关联并回读结果，共 4 次查询、1 次更新。SQLite 内存库单连接、同一事务、单行两个短文本列、相同原值条件和相同结果投影，5 轮各 500 ms。客户端直接提供两列补丁的中位数为 87.38 µs、23161 字节、390 次分配，按主键从快照读取相同值为 88.33 µs、25648 字节、442 次分配。此负载没有外键，不含网络与触发器。测试时有其他任务并行，不据此判断速度差异。

内联和 S3 实例通过 GraphQL.js 自省重建 schema，校验包括 `ArticlesRestore` 在内的 27 份 CMS 文档，原有 23 个集合的对照读取结果一致。

[历史编号](../../examples/cms/activity_test.go)在三库核对种子和后续新增编号、回滚重试、跨集合及自省隐藏。SQLite 删除后显式重建曾让旧活动指向同号新商品，现已拒绝，旧活动的 item 为空。新增内部表后，GraphQL.js 用内联和 S3 两个实例的真实自省分别验证 26 份文档，23 个集合元数据不变。SQLite 3.53.0 内存库每轮 500 次回滚至保存点并插入，5 轮中位数。1 条和 100 条商品的单条 INSERT 原为 8.14、230.70 µs，增加编号登记后为 9.79、264.13 µs。每条记录多写一个主键，触发器不增加客户端往返。

[单条关联验权](19-permission.md#关联替换权限)复用主键读取中的行条件。Apple M1 Max、Go 1.27.4、SQLite 内存库单连接，50 条记录，检查同一条可见记录 3 轮各 500 ms。不请求关联时 13.1–14.5 µs、约 6.0 KB、103 次分配。增加一项带价格限制的关联替换检查后 21.1–41.1 µs、约 9.6 KB、153 次分配。两者都只有一条数据 SQL，未读取关联成员。测试时有并行浏览器负载。GraphQL.js 从示例真实自省验证 `CmsItemPermissions.memberships` 为 `[String!]!`，执行[示例查询](../cms.md#查看我的权限)核对商品标签权限。

[个人资料](../cms.md#个人资料)通过既有 accounts 资源与行范围策略实现。三库对照列表与计数合并请求，包含会话校验共两次查询。跨用户和租户的更新只修改当前账号，独立 SQL 核对字段值与其他账号未改变。修改角色、状态、姓名、混合越权补丁、按受限字段过滤或排序都被拒绝。停用后无法再访问资料。六组浏览器回归用受邀读者保存三列，在第二个浏览器切换语言、读回内容并按 Esc 关闭。SQLite 宿主实际自省重建后，资料示例的查询与更新文档均通过校验。

[账号语言](../cms.md#账号语言)只在请求时查询。曾在角色授权 SQL 中增加语言列，Apple M1 Max、Go 1.27.4、SQLite 临时库上，同一个编辑者按编号查询，分别设置 0 和 9 条角色限制，三轮各 500 ms。原查询每次 47 / 154 次分配，带语言列增加到 52 / 175 次，因此保留原授权查询。[TestAccountLanguage](../../examples/cms/accounts_test.go) 检查仅取账号时读取账号表一次且不涉及语言列，附带语言时另加一次主键读取。停用后读取或修改偏好均被拒绝。保存时通常只需一条偏好 UPDATE，MySQL 同值更新返回零行时复查当前值。上述计数不含事务与活动记录上下文。

[外部关联变更](21-cms.md#外部关联变更)在三库直接新增、改绑、解除后，商品活动累计数从修复前的 0、0、0 变为 1、2、3。在 Apple M1 Max、Go 1.27.4、SQLite 临时文件库中，单事务用一条 INSERT SELECT 写 1 / 200 条关联并回滚到保存点，每组 500 ms，取三轮中位数。移除新增触发器时为 9.5 / 75.2 µs，宿主账号存在时逐行检查并跳过记录为 21.7 / 117.4 µs，外部写入并生成 1 / 200 条活动为 26.0 / 687.3 µs。三组 Go 端均为 184 B、12 次分配。未包含宿主 AfterSet、数据库内部分配和持久化提交。

[标签删除快照](21-cms.md#删除标签的关联历史)的两条活动合并读取，只发一条业务数据 SQL。删除时每个标签在触发器内聚合一次。Apple M1 Max 上 SQLite 临时文件库，同一事务内删除标签并回滚至保存点，每组 500 ms，1、100、1000 条关联分别约 68、144、979 µs，每次 Go 端 184 B、12 次分配。查询计划用 `product_tags_by_tag` 覆盖索引查关联，再按主键读取商品。未计 SQLite 内部分配、持久化提交或 API 序列化，未与旧版比较速度。

[商品删除快照](../../examples/cms/activity_test.go) 的三库测试同时删除有标签和无标签的商品。直接写入不匹配的中间表租户及标签租户，历史只返回可见的 11、2。浏览器核对删除失败时回滚、成功后中间表清空、发布者撤权后只能看到其余字段。商品删除使用 BEFORE 触发器，数据库内按商品编号读取关联并核对标签租户，不增加客户端往返。

SQLite 3.53.0 内存库使用两版示例触发器和相同表及索引。单件商品分别关联 0、2、200 个标签，每轮 500 次回滚至保存点并删除，5 轮中位数，单位 µs。原先只记录普通字段时为 11.32、13.49、98.70，增加标签快照后为 11.21、14.41、152.46。200 个标签的快照由 214 增至 915 字节。仅含数据库操作，未测网络和 GraphQL 读取。

[活动组可见性](../../examples/cms/activity_test.go)在 SQLite、PostgreSQL 和 MySQL 用同一个操作编号写入两个商品、另一租户和另一集合。分类限制隐藏第一个商品的末次活动时，`operationVisible` 对同一租户和集合下这次操作的两个商品都返回 false，另一次操作仍返回 true。只统计读取活动表的 SQL，未限制分类时一次，受限时两次，第二条按页检查可见记录，不逐条请求。操作编号和变更字段仍按活动读取权限返回。

[活动详情测试](../../examples/cms/activity_test.go)覆盖三库的大小写修改、空字符串与 null、未修改正文不重复存储、角色撤权。GraphQL.js 在内联和 S3 两套示例上分别自省，校验 26 份文档，包含删除成员的枚举变量与活动详情订阅。增加操作编号与索引后，两组中位数为 101.2 µs、119.0 µs，分别为 14,083 和 15,380 B，234 和 262 次分配。记录键存在性后按同一命令复测，触发器和绑定操作者的中位数为 106.1 µs 和 115.8 µs，分配次数分别为 234 和 260。新增活动快照后的 SQLite 商品更新基准，两组中位数分别为 110.5 µs 和 143.9 µs，分配次数仍为 234 和 260。本轮同时在跑浏览器回归，不能用前后两轮耗时直接推算快照开销。

## 高级查询回归

2026-12-15，[注册默认角色](../cms.md#自助注册)在三库内联和 S3 六组浏览器测试各通过 104 项。浏览器从真实自省校验枚举变量，管理员把默认角色从读者改为编辑，提交注册后切换为发布者，旧表单保存时检测到角色冲突。用本机 SMTP 收到的原链接激活，独立 SQL 确认账号仍为编辑。访客读取默认值、非管理员写入及指定管理员角色均被拒绝。`TestRegistration` 覆盖切换角色后重发与原身份保留。`TestRegistrationSeed` 验证初始化拒绝非法值，重启保留已保存设置。[独立的枚举输入测试](../../text_input_test.go)另测存储值和公开名不同、错误变量、批量更新及非字符串枚举的构建拒绝。

[复合外键正反向写入](../transactions.md#复合外键)由三库 `TestCompositeRelatedUpdate` 覆盖。在 3 个规格、5 个订单中用独立左连接核对每一行。分别拒绝缺少某一列读取权限、任一分量为 null 以及修改连接列的操作。正反向各 3 次查询、2 次写入。GraphQL.js 从三库自省重建 schema，正反向文档通过，反向省略 `where` 校验失败。此项是引擎扩展，GraphJin 的复合主键查找断言仍需单独核对。

性能复查发现 SQLite 在使用相关 `EXISTS` 时正反向都扫描目标表。改为从已锁定的源行读取整组键，目标表按行值等式查找。`TestCompositeRelatedUpdate` 对生成的锁定 SQL 执行 `EXPLAIN QUERY PLAN`，有对应索引时禁止出现 `SCAN`。SQLite 3.53.0 内存库独立对照，两表各 10 万行，`product=id/10`、`sku=id%10`，规格有联合唯一索引，订单有同列普通索引。执行 `ANALYZE` 后查询 99999，预热 4 轮、交错 20 轮，结果均只有 99999。正向中位数 43.62 ms → 6.40 μs，反向 9.10 ms → 6.77 μs。此数值只计两条定位 SQL 的独立耗时，测试期间有其他任务并行。

本轮重新执行 GraphJin 严格回放，无超时，逐例状态与上次基线一致。PostgreSQL 原文 15/202、显式 141/202，MySQL 6/162、96/162，SQLite 6/162、93/162，AdventureWorks 1/22、22/22。`--require-all` 仍失败。定位 SQL 优化后另跑三库根包全套竞态测试和上游 `related_updates`、`alias_updates` 事务对照，均通过。

Apple M1 Max 上以 12 张自关联 SQLite 表执行 `BenchmarkCatalog`，前后交错各 5 轮、每轮 700 ms。实时发现中位数 2.275 → 2.266 ms，962666 → 963351 B，16663 次分配不变。快照恢复 1.574 → 1.568 ms，922476 → 922705 B，15608 次分配不变。与三库测试并行运行，不据此推断提速。

2026-12-15，[组合过滤](../extensions.md#文本组合条件)接入普通文本列的 `TextInput.Type`。独立的 `TestStructuredTextInput` 使用规则表，验证未授权和原值冲突不触发解析、未知字段与非法分组拒绝、插入和更新由独立 SQL 检查。三库浏览器各运行内联与 S3 两组，每组 103 项通过。优化正则后，六组各重跑两项注册测试，增加英文界面编辑 `or` 嵌套 `not`，中文编辑 `and` 及冲突检查，按真实自省校验请求和变量，独立 SQL 比对规则与开关。外部库再次执行宿主 `TestRegistration`。

Apple M1 Max，`go test -bench BenchmarkMatch -benchtime 700ms -count 5 ./extensions/textfilter`，预编译后匹配同一地址。完整正则中位数 157.5 → 150.2 ns，每次 16 B、1 次分配降至 0。组合条件中位数 23.24 ns，0 次分配。不含编译与数据库读取。正则使用最左最长匹配并比较长度，另测空字符串、分支前缀和部分匹配。

2026-12-15，[自关联写入](15-nested-mutation.md#n04)在 GraphJin 固定数据的评论链上，以 50 为当前行，同时更新父评论 49 和直接子评论 51。三库 `TestReplay/related_updates/comment_chain` 均为 7 条 SQL，独立三表自连接核对链路和正文，测试事务回滚。此项是引擎原生回归，不增加上游原文通过数。`TestSelfRelatedUpdate` 另验租户隔离、主行约束失败、改绑拒绝、自环和同一行同时作为父子目标的回滚。GraphQL.js 从三库自省重建 schema，正例通过，省略反向 `where` 时静态拒绝。

同机 Apple M1 Max，SQLite 12 张自关联表，`BenchmarkCatalog` 开放自关联输入前后交错各 5 次、每次 700 ms。实时发现中位数 4.772 → 4.291 ms，886092 → 960757 B，15626 → 16661 次分配。快照恢复 2.728 → 2.776 ms，845063 → 922706 B，14571 → 15607 次分配。每张表新增三个输入类型。其他回归并行运行，不能据此推断提速。

2026-12-15，三库各以数据库内联及 S3 两种方式运行浏览器测试，六组各通过 103 项。新增[注册设置](../cms.md#自助注册)覆盖在线开关、规则校验、访客视图及保存时原值冲突。设置表、注册流程和账号权限仅在示例中定义。

2026-12-15，[N04](15-nested-mutation.md#n04) 的两份上游更新样例经显式转换，在三库按上游数据执行。购买记录与两张关联表共 7 条 SQL，用户与关联商品共 5 条。独立联表查询核对主键和修改值。回读列表的唯一元素与上游对象一致，原断言要求直接返回对象，仍记失败。`TestRelatedUpdate` 覆盖租户、权限、回滚和行数边界，反向命中 2 条和 200 条均为 3 次查询和 2 次写入，201 条拒绝。GraphQL.js 从三库真实自省重建 schema，校验[正反向示例](../transactions.md#更新已关联记录)，反向缺少 `where` 在文档校验时报错。

同机 Apple M1 Max，SQLite 12 张自关联表，`BenchmarkCatalog` 前后交错各 5 次，每次 700 ms。中位数，实时发现 2.166 → 2.165 ms，887511 → 886945 B，15628 → 15628 次分配。快照恢复 1.444 → 1.480 ms，846343 → 846378 B，14571 → 14572 次分配。同期有其他回归任务运行。此基准只检查未暴露关联更新时的开销，不代表跨表写入延迟。


[深层授权](19-permission.md#h01)调整前后在 Apple M1 Max、darwin/arm64、Go 1.27.4 的 SQLite 内存库交替运行两份测试二进制。每份 700 ms × 5 取中位数。50 行普通列表 121.73 → 121.69 µs，145602 → 145599 字节，均为 1425 次分配。返回游标的排序页 215.76 → 215.48 µs，261367 → 261360 字节，均为 2766 次分配。该对照衡量未开启关联继承时的主路径，未测深层 SQL 扫描量，不据此判定提速。

2026-12-15，四层关联的拒绝测试在修改前 SQLite 复现了缺失授权检查。修改后 [TestRelatedScopes 与 TestInheritanceLimits](../../policy_set_test.go) 在 SQLite、PostgreSQL 18 和 MySQL 8.4.2 通过。独立 SQL 用五张表和团队条件核对 6 条附件中仅 2 条可见。按键、计数和列表均检查祖先权限。模拟团队变更后订阅移除不可见行，普通查询不会返回旧缓存。三库 [GraphJin 合成表](19-permission.md#h01)已核对两条订阅跟随同一次归属变更。

[免验证注册](../cms.md#自助注册)的宿主测试包含配置冲突、未授权角色、邮件过滤、事务回滚和已有未验证账号。浏览器在三库各运行内联与 S3 两种存储，六组各通过 102 项。新场景使用同库的第二个进程关闭邮件服务，中文创建账号，英文重复申请，SQL 检查账号状态、角色与凭证数量，并用原密码登录。

2026-12-15，`sh scripts/test.sh` 通过。[邮箱过滤](../cms.md#自助注册)在示例宿主验证配置错误、完整域名、大小写与首尾空白。Chromium 连接三库，各用内联和 S3 两种存储，六组各通过 101 项。注册场景先提交不允许的域名后缀，独立 SQL 核对无账号，再重新填写密码并使用允许的邮箱，验证只收到一封邮件并按预期激活。该规则不在引擎内注册。

[主键查询](02-query.md#q01)与 [JSON 数组](10-json.md#j01)新增五份上游文档独立对照。三库每份文档各执行一条数据 SQL。列表形状和类型名按本项目契约校验，未更改上游预期或重算严格通过数。

[对象数组](10-json.md#j01)在 SQLite、PostgreSQL 18、MySQL 8.4.2 各按两种列顺序导出真实自省。GraphQL.js 重建六份客户端 schema，验证同表文本、标量数组和文本存储的对象数组。成员条件、统计和订阅文档有效，整列读取、字符串模式筛选和直接写入对象数组均被拒绝。五行样本的多根请求一次读取排序结果和条件汇总，损坏文档与非数组返回空列表。原生 JSON 列不额外生成文本校验。

复用下文 12 表目录基准，浏览器及三库回放结束后交替运行扩展前后的二进制文件，各 700 ms × 5。实时构建中位数 1.873 → 1.867 ms，887208 → 886158 字节，分配次数均为 15628。快照恢复 1.306 → 1.309 ms，847870 → 848220 字节，分配次数均为 14573。仅衡量普通表构建成本，未测大文档的数据库解析开销。

[目录构建基准](../../catalog_snapshot_test.go)在 Apple M1 Max、Go 1.27.4 上用同一 SQLite 文件库场景交替比较逐表和[批量读取唯一索引](../catalog.md)，各 500 ms × 3，取各指标中位数。12 张表各有生成主键、唯一列和自关联。实时构建的唯一索引查询由 12 次降至 1 次，其他元数据查询不计入此数。快照恢复仍为零 SQL。未测数据库内部扫描量，耗时样本有波动，不能据此推断稳定提速。

| 构建方式 | 时间（ms） | 字节/次 | 分配次数 |
|---|---:|---:|---:|
| 实时逐表 | 1.985 | 896401 | 15828 |
| 实时批量 | 1.940 | 886526 | 15629 |
| 旧版恢复 | 1.312 | 845753 | 14561 |
| 批量接口恢复 | 1.299 | 847817 | 14574 |

三库 `TestCatalogKeySets` 独立检查同名列、索引分组和请求子集。SQLite `TestCatalogBatch` 检查构建、只读模式和快照采集。PostgreSQL 另测两个 schema 内的不同表、INCLUDE 和输入表名不被修改。

[文本数组类型修正](11-array.md)后，三库各按两种列顺序导出共六份真实自省，均通过 GraphQL.js 正反例。复用上述 12 表目录基准，浏览器回归结束后交替运行改动前后两个二进制文件，各 700 ms × 5。实时构建中位数 1.945 → 1.982 ms，887290 → 888322 字节，15630 → 15629 次分配。快照恢复 1.323 → 1.311 ms，848695 → 847662 字节，14574 → 14573 次分配。实时构建中位数增加约 1.9%，样本有波动。此基准衡量普通表构建开销，不代表数组谓词吞吐。

2026-12-15，[自助注册验证地址](../cms.md#自助注册)接入后，三库分别使用内联和 S3 存储，六组各 101 项浏览器测试通过。工作台注册使用第一个地址，GraphQL 调用方可指定第二个地址。回环 SMTP 核对真实邮件链接，未登记的查询参数在创建账号前拒绝，独立 SQL 核对零条记录。宿主测试另验证移除目标地址后原密文不能改投。三库 [T01、T02](07-recursive.md#上游样例对照) 运行 `TestReplay/各库/native_reads/recursive` 竞态检查，每个上游文档一次数据查询，顺序和计数与独立递归 SQL 一致。

2026-12-15，[未验证账号与邀请主题](../cms.md#自助注册)接入后，SQLite、PostgreSQL 18、MySQL 8.4.2 分别使用内联和 S3 存储，Chromium 六组各通过 101 项，共 606 次。管理员从账号管理搜索未验证账号并停用，原邮件无法激活。首次全量运行中随机主键令目标账号落到第二页，改用界面搜索后整套重跑。批量邀请用本机 SMTP 核对中文主题、收件人和独立链接。浏览器通过数只反映现有示例场景。

[宿主测试](../../examples/cms/accounts_test.go)在三库核对验证码过期、重发保留账号和密码散列、撤销后恢复状态仍不能复用旧码，以及主题长度、控制字符和密文。旧注册表阻止启动的用例在 SQLite 验证。根模块、gateway、示例宿主和 GraphJin 测试模块的普通测试、竞态检查、vet 和构建均通过，严格上游回放结果见[GraphJin 对照](#graphjin-对照)。

2026-12-15，账号草稿和归档接入后，三库分别使用内联与 S3 存储，每组 100 项浏览器测试通过，共 600 次。固定编辑账号三种非活动状态都终止实时编辑并拒绝后续读写。受邀者设置密码后依次归档、转草稿和停用，每次用独立 SQL 检查动态会话已删除，非活动期间无法再次登录，恢复正常后旧令牌仍被拒绝。密码找回测试为三种状态各使用独立实例，保留同一邮箱的限流。

2026-12-15，重发邀请接入后，三库各跑内联和 S3 两种存储。每组 97 项通过，另在新库补跑批量邀请各 1 项，共 588 次。通过 Chromium 与回环 SMTP 检查收件人、独立链接、旧链接失效和投递后清除密文。MySQL 初次建库拒绝列级约束引用其他列，移至表级后两组通过。GraphQL.js 基于真实自省验证手册的批量邀请和激活文档。

[TestInvitation](../../examples/cms/accounts_test.go) 在三库检查每批 100 人。仅统计动作内调用 Runner 的 SQL，不含鉴权、触发器内部和异步发送。全部新增时 1 次查询、2 次写入。全部重发时 1 次查询、3 次写入。用独立 SQL 核对账号数和凭证数均为 100。另覆盖更换角色、已停用、已激活和跨租户跳过及失败回滚。

2026-12-15，批量参数生成在 Apple M1 Max、Go 1.27.4 上用 Go overlay 比较原多对多写入的逐行拼接和 [BindRows](../transactions.md#批量参数)。每批 100 行、每行 3 个参数，先比对输出完全相同。每组 500 ms × 3，按中位数记录。SQLite 从 12722 ns、13312 B、307 次分配变为 2305 ns、896 B、1 次分配。PostgreSQL 从 34160 ns、17648 B、808 次分配变为 12618 ns、6266 B、504 次分配。同期运行浏览器测试，只测生成占位符，未测数据库写入耗时。

2026-12-15，[邮件邀请](../cms.md#邮件邀请)在 SQLite、PostgreSQL、MySQL 各跑内联与 S3 两组 Chromium，每组 97 项通过，共 582 次。使用本机 SMTP 收取一次性链接，检查激活后会话数为零，再登录并验证重放失败。GraphQL.js 从真实自省重建客户端 schema 校验 Invite 和 Activate。[TestInvitation](../../examples/cms/accounts_test.go)另核对未配置时的自省、白名单变更、租户、摘要、过期和事务回滚，未测外部邮件服务。

[B03](11-array.md#b03) 在三库用 `TestArrayRelations` 加竞态检测验证关联目标变更租户后，嵌套列表、计数和双向条件保持一致。该测试单独验证项目语义，不改变下方 GraphJin 原断言统计。

[引擎控制台](../console.md#条件投影字段)在 SQLite 临时宿主中由 Chromium 完成选择 name、保存草稿、预览、确认发布和刷新。查询 `products { name(where:{id:{eq:1}}) }` 的第一项返回 A，第二项保留键且为 null。三库与文件存储另测禁用条件列、发布和重新继承宿主配置。

[逐行条件投影](17-directive.md#逐行条件投影)在 SQLite、PostgreSQL、MySQL 使用原始 CASE 对照。GraphQL.js 从真实自省重建客户端类型，验证 Show 查询、条件字段的可空性和普通字段的非空性。第一次测试暴露未取别名的 unitPrice 使用了物理键 unit_price，已改为按响应键读取。原生 RETURNING 无法完成条件判断时复用事务回读，三库验证筛选列被拒绝后原值仍为 11。

Apple M1 Max，SQLite 50 行，预热后同样读取 id 和 name，三次各 500 ms。未配置、允许但不传条件、传入全部命中的 `name(where:{id:{gte:1}})`，耗时中位数分别为 189、283、315 µs，分配为 1425、1476、1860 次。测试同时运行浏览器与其他基准，耗时仅供复测参考。条件投影有额外参数处理和结果解码成本，默认不启用。

计算字段在同机 SQLite 50 行上使用只返回 name 的 SQL 表达式，预热后测 5 轮各 500 ms。未开放条件、开放未传、传入全部命中条件三组耗时中位数分别为 131、128、181 µs，分配为 1433、1484、1864 次。前两组的耗时差距不足以判定提速。三库 [TestConditionalColumns](../../conditional_test.go) 覆盖绑定顺序、带条件的关联列、布尔值和多根合并，每次读取一条 SQL。GraphQL.js 从样例真实自省验证折后价同时具有必填 percent 和可选 where，查询与订阅均可通过静态校验。

[角色限制](19-permission.md#动态角色限制)用三库实测规则生效、批量修改与撤销。账号查询通过一次左连接读取限制。SQLite 的 EXPLAIN QUERY PLAN 显示账号按主键查找，规则表使用租户、角色前缀的覆盖索引。此处的覆盖索引结论适用于新增分类列之前。增加 category_id 后仍按租户、角色使用该索引，需回表读取限定分类。下表为仅支持集合规则时的历史基线，每角色 9 个集合各 4 项。字段规则可在同一操作上叠加。权限回调查当前请求的映射，不按字段访问数据库。正在运行的计数订阅在撤销权限后收到一次错误并关闭。直接测试使用持久化会话，浏览器使用演示令牌。原先隔离断言把另一租户商品数写死为 1，整套运行时前序测试已新增商品，改为对照该租户独立 SQL 计数，且要求非空。

Apple M1 Max，临时 SQLite 文件库，演示令牌账号解析，不含业务查询。5 轮各 500 ms 的中位数如下，采样时浏览器回归已结束。旧版基线用相同条件单表查询账号。左连接即使无规则也有额外成本，结果行数随规则数增长。实测不包含数据库内部扫描行数。

| 身份查询 | 微秒/次 | 字节/次 | 分配次数 |
|---|---:|---:|---:|
| 单表查询 | 12.06 | 1447 | 34 |
| 无限制 | 23.08 | 2079 | 45 |
| 4 条限制 | 26.50 | 2962 | 84 |
| 36 条限制 | 55.76 | 12619 | 443 |

增加字段规则后，在相同条件下重测上述四组，耗时中位数分别为 12.12、24.52、27.58、60.67 µs。36 条集合规则时每次 16411 字节、516 次分配，较旧版增加 3792 字节和 73 次分配。SQLite 仍用覆盖索引，额外开销包括每行的字段名扫描以及更大的映射键。这里的 36 条是固定负载，未测所有字段都受限时的峰值。

增加行范围后复测同一临时 SQLite 文件库负载。对照版本为加入字段规则、尚未增加分类列的可执行文件。浏览器回归结束后，每组测 5 次各 500 ms。每次账号解析仍发一条查询，规则扫描复用变量。36 条时相比对照增加 3.50 µs，少分配 1554 字节。与本次未复用扫描变量时相比，分配次数从 556 降至 486。未测试其他数据库的耗时。

| 规则数 | 对照 µs/次 | 行范围版 µs/次 | 行范围版字节/次 | 行范围版分配次数 |
|---|---:|---:|---:|---:|
| 0 | 24.55 | 25.08 | 2342 | 50 |
| 4 | 27.71 | 28.78 | 3327 | 94 |
| 36 | 60.34 | 63.84 | 14859 | 486 |
| 仅商品分类和本人评论 | 不适用 | 26.88 | 2872 | 71 |

[跨时区日历分组](08-aggregate.md#日历分组)通过三库独立 SQL、关系分组、权限拒绝和订阅更新验证。从真实自省重建 Query 和 Subscription，确认评论公开 `timeZone: String`，无时间戳分组的商品不公开该参数。评论时间可选时区，正文不可选。三库浏览器验证保存重载和纽约当地午夜刷新。

Apple M1 Max，SQLite 内存库，`BenchmarkCalendarZone` 对 1000 条每小时记录按月统计行数和金额总和，使用相同的 UTC 范围、变量查询和预热步骤。5 轮各 500 ms，部分时间与浏览器回归重叠。UTC、上海和纽约耗时中位数分别为 586、648、712 µs，分配 23394、24226、30253 字节和 302、304、343 次。纽约范围内有夏令时切换，转换成本更高。时区不同会改变各月归属，此处仅记录额外成本，未统计内部扫描行数。

[逐项原值校验](14-mutation.md#m07)与根过滤合用时，三库锁定和回读各一次，写入一次。任一原值过期只读一次，零写入，不触发派生处理。两名写入者基于同一价格并发修改，独立 SQL 核对仅一个提交。GraphQL.js 从示例自省确认 `ProductsChange.expected` 为 `ProductsWhere`，执行 [AdjustStock](../operations.md#写入) 后商品 1 库存为 41，商品 2 保持 16，重复执行失败。

Apple M1 Max，SQLite 内存库，200 行按主键设置单列库存为原值，仅返回 id，含 GraphQL 变量处理和事务。5 轮各 500 ms 的中位数如下。按主键用 CASE 选择该行条件，降低了本次逐项检查的耗时，但每次分配的字节略增。没有额外统计数据库内部扫描行数。

| 校验方式 | 毫秒/次 | 字节/次 | 分配次数 |
|---|---:|---:|---:|
| 不传原值 | 2.59 | 978086 | 7094 |
| 每行独立 OR 条件再取交集 | 5.54 | 1554232 | 13512 |
| 按主键 CASE 选择条件 | 4.87 | 1572815 | 13321 |

[面板布局](../cms.md#面板布局)在三库额外用页长 2 读取 3 个面板，并用一次突变复制，独立 SQL 核对副本。未修改时不拦截导航，修改后取消导航保留草稿，取消编辑或保存成功后解除提醒。另一会话先将面板高度从 6 改成 8，旧表单保存 7 失败，独立 SQL 仍读到 8。

CMS 回归中，SQLite 命令行对照连接默认未启用外键，删除仪表盘后残留的面板在主键复用时再次出现。测试工具现与宿主一致启用外键。当轮修复后 SQLite 内联与 S3 各重跑 69 个场景通过，既有仪表盘清理后新建的仪表盘仅含本次面板。

[单行函数](09-function.md#x03)在 PostgreSQL 18 通过原表读数对照、跨租户与空行、订阅和权限拒绝测试。GraphQL.js 从临时库真实自省重建 schema，验证[单行函数文档](../operations.md#单行函数)和必填 ID，普通表和具名 OUT 结果分别为 `[Sales!]!`、`[SaleRecord!]!`。单独验证 saleRecord 查询与订阅，省略必填参数或请求 tenantId 时客户端校验失败。上游函数仍按原定义执行校验。

Apple M1 Max、SQLite 内存库 50 条商品的相邻两轮全套基准中，普通列表 125、159 µs，均为 1426 次分配。按编号优先级排序 150、201 µs，均为 1473 次分配。测试期间有并行浏览器负载，不据此推断速度变化。

[JSON 数组成员](../../json_rows_test.go)通过独立 SQL 对照计数和求和。三库分别验证排序、关联、租户隔离、行权限、拒绝访问、订阅更新和取消。明细与聚合共用一条数据 SQL，自省和非法字段访问均不执行数据 SQL。GraphQL.js 从真实自省重建 schema 并校验[嵌套示例](../operations.md#json-对象数组)。MySQL 8.4.2 在数组成员再关联分类的过滤中，相关 EXISTS 漏掉匹配行，禁用半连接的对照查询返回正确结果。数组成员过滤改用只取一行的标量子查询判非空，普通关联保持原路径。

[关联权限回归](../../policy_set_test.go)用独立 EXISTS 查询对照不同父表取交集、同一父表多条外键取并集、空外键不匹配。跨三层的明细和计数一次请求执行一条数据 SQL。固定子表修订后修改父表，查询和订阅同步收回不可见数据。另测[复合外键](../../table_compiler_test.go)的整组匹配。三库各跑五次关联权限、游标续读与快照执行期间取消，均通过。

未启用继承时，以 Apple M1 Max、SQLite 内存库 50 条商品、预热后返回 50 条为基线。`BenchmarkList` 和 `BenchmarkListOrder` 前后两次全套运行分别保持 1425 和 1473 次分配。单独再跑三次，普通列表每次 149–153 µs、1426 次分配，按编号优先级排序 171–215 µs、1474 次分配。两轮负载不同，仅作回归记录。继承开启时已核对数据 SQL 次数，尚未比较大表执行计划和扫描行数。


H01 的 `TestReadAlternatives` 在三库核对多组授权与公共条件、租户、父表权限取交集。SQLite 临时基准使用 1000 行、两种名称命中 500 行，每次一条计数 SQL。Apple M1 Max、GOMAXPROCS=2，五轮各 500 ms 的中位数，使用同列 `OneOf` 为 85.3 µs、155 次分配，拆成两个 `ReadAny` 分支为 92.6 µs、170 次分配。相同列上的多个值保持使用集合。

[多角色读取](../../policy_set_test.go)核对同租户独立 SQL、关联、计数、排序过滤、聚合和游标限制。相邻和重叠整数范围合并后绑定参数。[单条验权](../../cms_test.go)按主键同时检查可见性、修改和删除，相同条件共用一个判断，一条数据 SQL 返回。实际写入仍重新执行权限检查。

[日历分组](08-aggregate.md#日历分组)在三库以闰年二月的原始时间范围 SQL 核对计数和求和，测试额外放入同月另一租户和空时间。单表按月统计、关联内按日统计各执行一条数据 SQL。订阅从空值分组移动到下一年后，对照新计数与排序。MySQL 启用严格分组时，空值位置排序复用投影别名。CMS 从真实自省输入字段与授权元数据交集构建选项，前端只将已排序的最近 20 组反向展示。

2026-12-15，对照固定版本中 [条件运算](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L402)、[JSON 键](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2277)、[排序](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L85)和 [PostgreSQL 查询](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L385)。在 [TestSpecification](../../spec_test.go) 增加以下断言，沿用主场景编号。这里核对细项，不累计为原始函数通过次数。

| 测试 | 实测范围 |
|---|---|
| advanced filters | 三库核对文本模式、列内否定、数组包含与被包含、JSON 全部键与任意键、空集合、错误类型与逐键授权。默认方言中 PostgreSQL 和 MySQL 开放正则，SQLite 可使用带正则的连接池和方言。成功查询一条 SQL，权限拒绝零条 |
| explicit null order | 三库按独立 SQL 对照四种显式空值排序、根列表逐行续读和嵌套列表。最后一页无重复，修改顺序后游标失效 |
| R01 target filter | 通过同一关联的两个别名验证独立条件，保留父记录和空目标，另验证隐藏行和过滤列权限 |
| O02 scope | 三库验证单值关联排序续读。隐藏行按空值排序且保留父行，每页一条 SQL。目标授权变化或缺失读取权限均在 SQL 前拒绝 |
| S01 | PostgreSQL 检查 GIN 索引可用性、绑定参数与全文相关度。两条命中按分数降序逐页对照独立 SQL，每页一次查询。分数投影、排序和游标受搜索列权限约束 |

后续逐项核对全文高亮、原生函数与更复杂的 JSON 路径。CMS 标签页通过搜索结果、翻页、清除条件和重新打开保存视图验证相关度排序。只针对当前数据规模核对 SQL 数量，尚无跨库大数据量性能结论。

## 首批三库实测

2026-12-14，版本 `cd1e102`，Go 1.27.4，PostgreSQL 18.4、MySQL 8.4.2、SQLite 3.54.1。通过临时容器和内存库运行，未修改引擎。使用 GraphQL.js 16.15.0 的标准自省请求，以返回结果重建客户端 schema 后检查文档。以下结论限于所列子场景。

| Case | 三库共同结果 | 仍需处理 |
|---|---|---|
| [Q01](02-query.md#q01) | 完整权限下查 1 返回茶，查 3 或 99 都返回空列表，每次 1 条 SQL。显式 null 失败，意外返回 1、2 | 仅 get 时不存在 products，需保留同名根并要求 id。显式空值必须在执行前拒绝 |
| [M03](14-mutation.md#m03) | 校验失败，Mutation.products 不接受 id，0 条 SQL，原名称不变 | 混用 id 和 where 也因未知参数失败。互斥、越权、回滚均未测，不能记为保护已通过 |
| [L01](16-subscription.md#l01) | 完整权限首帧价格 10，修改后 11，删除后空列表。取消后通道关闭。关闭刷新时无订阅根，直接调用也被拒绝 | 仅 get 时缺同名入口。未统计后台每轮 SQL，未测长时间无变化和中途撤权 |
| [I02](20-introspection.md#i02) | 自省请求通过，0 条业务 SQL。三个根均有 products 和 products_by_id。前者为 `[Product!]!`，后者为 `Product`，与目标不符 | 去掉旧根，将类型名改为 Products。不能只删除旧根，否则仅 get 资源将失去入口 |
| [I04](20-introspection.md#i04) | 校验失败，找不到 orderItems，0 条 SQL。当前实例缺少 stripTablePrefixes，实际公布 biz_shop_order_items | 先确定物理名映射和复合键标量规则。最长前缀、冲突及显式名优先级尚不可验收 |

### 主键空值复现

在完整实例下，以下三种请求均执行一次列表读取，返回当前租户的 1、2。第二个操作本应拒绝。变量版在传入 `{"id":null}` 时也返回两行。三库均未返回租户 B 的 3。此处发现的是查询范围被意外放大，未观察到跨租户泄漏。

```graphql
query Omitted { products { id } }
query Literal { products(id: null) { id } }
query Variable($id: ID) { products(id: $id) { id } }
```

逐个按操作名执行。Q01 自身的 `$id: ID!` 拒绝 null，因此需另测可空变量和字面量。[table_query.go](../../table_query.go) 以 `args["id"] != nil` 选择主键路径。这一步无法区分省略与显式 null。下一步追踪参数强制转换前后的值，覆盖变量未提供、默认值、显式 null 和仅 get 配置，校验拒绝时业务 SQL 为零。

### 可复现实验条件

使用独立空库，设置连接池最大连接数为 1。按下列 DDL 准备最小数据。SQLite 使用内存库，另两库用 [测试脚本](../../scripts/test.sh) 相同的临时镜像。示例未启用 NumericScalars。

```sql
CREATE TABLE products(id INTEGER PRIMARY KEY, name VARCHAR(20) NOT NULL, price INTEGER, tenant_id VARCHAR(5));
INSERT INTO products VALUES (1,'茶',10,'A'), (2,'咖啡',20,'A'), (3,'茶',30,'B');
CREATE TABLE biz_shop_order_items(order_id INTEGER, line INTEGER, PRIMARY KEY(order_id,line));
INSERT INTO biz_shop_order_items VALUES (7,1), (7,2);
```

1. 开启自动发现与 CompositeReads，策略返回租户 A，Refresh 为 50ms。分别用完整配置、products 的 Operations 仅 get、仅 list、Refresh 为零、订单行资源名覆盖为 ShopLine 五种配置构建。前三种保持订阅开启。
2. 完整自省后检查三个根的字段和参数。仅 get 时查询和订阅只公布 products_by_id，返回单对象。仅 list 时只公布 products 且拒绝 id 参数。两种受限配置都不开放商品写入。
3. 复用 [P1 目录](README.md)中的文档与变量。普通请求通过 ExecuteOn 配合 [counting](../../transport_test.go) 计数，写入失败后直接回读原行。最后通过 Subscribe 订阅 1，收到首帧后将价格设为 11，收到第二帧再删除 1。收到空列表后取消并等通道关闭。
4. I04 另用物理根名将 `where` 改成 `{order_id:{eq:7}}`。PG 和 MySQL 的比较类型为 IntComparison，返回两行。SQLite 为 StringComparison，必须传字符串 `"7"`，输出 line 也是字符串。两种输入交叉测试均校验失败。覆盖名 ShopLine 时三库均生成 shopLines。这里验证了现有自动复数化行为，尚未验证目标中的公开名直用。

本次使用本地临时的 TestP2Probe，通过 Go overlay 运行。采集文件留在本机 `out/p2/`，不纳入版本库。该探针只用于诊断，测试进程成功不代表目标 Case 全部通过。P4 将以上场景纳入长期断言。

## 证据要求

- 每条结论标记代码版本、数据库版本、配置和角色。附测试名、可重放命令与预期差异，隐藏连接凭证。
- 分别记录文档语法、真实自省重建后的标准校验、变量强制转换、授权、SQL 执行及响应断言。记录首个失败点，未到达的环节标记未测。
- 状态使用通过、失败、配置缺口、未测、不适用。拒绝类测试须命中预期错误并验证无副作用。不能把任意错误当通过。
- 同库查询记录 SQL 次数，写入记录事务边界及回读次数，订阅记录每轮查询、帧顺序和取消。性能对照保持同样投影、数据与负载。

## 统一入口后的回归

以下记录对应 2026-12-14 基于 `45b3092` 的工作区，前文保留改造前数据。复现命令见[工作台测试](../cms.md#测试记录)。只统计脚本实际执行的部分，多分支规格的主场景通过不代表所有边界条件已验收。

| 范围 | 已接入断言 | 证据 |
|---|---|---|
| 命名和列表返回 | 最长前缀、显式名、重名阻止构建、旧入口不可用。只允许 get 时主键必填。空值及互斥参数在发 SQL 前拒绝 | [TestPublicContract](../../naming_test.go) |
| 变量 | 复用同一文档，省略时采用默认值，传值覆盖，显式 null 不使用默认值。非空变量允许非空默认值 | [TestVariableDefaultIsolation](../../naming_test.go) |
| 读取、写入、订阅和自省 | 从 Markdown 提取文档与 JSON 变量，隔离库核对响应。普通读断言一条 SQL，写入用外部事务逐例回滚。I01–I03 自省零业务 SQL。L01 更新、删除和 L03 双租户独立取消、动态策略撤权后只发错误并关闭流 | [TestSpecification](../../spec_test.go) |
| 元数据与角色 | 同一实例轮换只读和编辑身份，检查隐藏列、操作和租户列，静态元数据业务 SQL 为零 | [TestCMSAccess](../../cms_test.go) |
| C01–C03 独立工作台 | 从真实自省构建客户端模型，检查页面操作和变量。只读、编辑、发布、另一租户分别行使权限。SQL 独立确认回滚、级联、媒体和版本 | [浏览器场景](../../cms/tests/content.spec.ts) |

### 执行路径

1. 发现阶段使用物理标识，显式公开名优先。授权沿用宿主资源名和物理列名。编译阶段预建公开列名与物理列名的映射，关系、输入、枚举、聚合与自省共享同一表模型。指向单列主键的可见关联列使用 ID，其他复合键分量按声明类型推导。SQLite 的 INTEGER 仍保留 64 位范围，测试中的行号明确声明为 SMALLINT。
2. 每个表在每种操作上只有一个根字段。读写都校验 id 和其他参数是否允许组合。读取检查 get 并绑定主键，更新和删除将 id 归一到原有写入条件。单行无额外拆包和二次读取。订阅每轮调用同一执行器，重新授权。
3. CMS 只在显式选择资源后才注册。构建时从表模型和实际写入输入提取字段与必填性，请求时按当前身份筛选。静态 GraphQL 类型描述实例能力，业务授权仍在每次执行时生效。中间表成员操作与 CMS 复用相同授权方法，宿主动作使用引擎提供的事务。
4. 实时列表只请求订阅首帧。短页省去计数，满页在允许计数时补一个聚合。详情和关联候选分开查询，同一表单的多个关联候选合并成一个多根查询。历史版本在用户打开面板后查询。当前限制见[工作台说明](../cms.md)。

### 仍需验收

优先补复合关联排序、JSON 子字段、数组和递归路径的额外权限边界。函数和地理检索须先确定宿主允许的映射。多根事务的返回和回滚已有覆盖，还需按写入路径记录每个方言的语句数。订阅初次断线后重连已覆盖，持续断网、外部身份系统的会话撤销和多实例部署仍需专项测试。

[可信分组](19-permission.md#h01)由身份上下文传入 `Grant.Match`。同一查询同时读取列表、计数与不可见主键，三库各执行一条数据 SQL。独立 SQL 对照固定租户和两个允许值。空组、伪造请求变量、重复组名、异常字符串不扩大范围。换序和去重后游标仍可续读，授权集合变化时旧游标在执行前被拒绝。写入不能把组集合当作单值预设。

### GraphJin 对照

2026-12-15，[S01 多列检索](12-search.md#多列检索与相关度游标)在临时三库运行 `go test -race -tags sqlite_fts5 -count=1 -run '^TestMultiColumnSearch$|^TestSpecification$/^pgx$/^S01$' -v .`。每页只有一条数据 SQL，拒绝任一来源列时为零。按分数和编号翻页核对全部行并读取末尾空页。SQLite FTS5 和 MySQL 的执行计划分别使用虚拟表索引和 FULLTEXT。MySQL 8.4.2 在上游 100 行商品上只按派生的分数大于零过滤时，EXPLAIN 为 ALL，预估 100 行。保留直接 MATCH 条件后访问类型为 fulltext，预估 1 行。这里是计划估计值。

Apple M1 Max、Go 1.27.4、SQLite FTS5 内存库。建 10000 行，名称均为 green，每 100 行有一条描述为 tea，其他为 fruit。检索 green tea，按相关度降序取 10 行的编号、相关度和游标。用 Go overlay 对照每请求拼接索引子查询和构建 schema 时预先拼接，500 ms × 3，取中位数。每次分配从 66581 B、743 次降为 66288 B、741 次。耗时分别为 766 µs 和 693 µs，同期运行其他测试，不据此推断加速比例。

[CMS 标签](../cms.md#标签搜索)使用独立文件库、真实 GraphQL 自省和 SQLite 客户端核对同步。新增后可反序搜到两词，改名后旧词消失。一次请求内先改名再插入同名标签导致冲突，回滚后仅原名可查。删除后直接查询 FTS 索引无残留。另一租户全程无匹配。

2026-12-15，提交后通知和自助注册接入后，固定版本 202 个 SQL 用例的各库状态与前一轮逐项相同。媒体库进一步接入 [SQLite 正则](03-filter.md#f04)后，SQLite 显式通道通过 `Example_queryWithWhere1`。原文仍使用 `order_by`。GraphQL.js 从 CMS 真实自省重建客户端 schema。三库分别使用内联和 S3 存储，每组 97 项浏览器用例通过，共 582 项。筛选先用忽略大小写的正则缩小到一条，再放宽模式并用标签集合过滤。两种情况都检查内容和结果数。

[BenchmarkSQLiteRegex](../../sqlite_regex_test.go) 在 Apple M1 Max、darwin/arm64、Go 1.27.4、SQLite 内存库以 `^product 1000$` 忽略大小写筛选 1000 行，返回末行。Go overlay 移除编译缓存与实际代码各运行 3 次，每次 500 ms。中位数分别为 26.371 ms、4802027 B、71213 次分配和 1.075 ms、230614 B、9198 次分配。同期有其他测试负载。缓存只复用模式编译结果，不减少扫描行数。

[G01](13-geo.md#g01) 已在 MySQL 8.4.2 与 PostGIS 3.6 临时库通过竞态测试。除共用的单条 SQL、越权零 SQL、租户与边界检查外，MySQL 用旧金山坐标验证经纬度顺序。独立 SQL 用 WKT 构造中心点，与方言用 POINT 构造中心点核对。另验证中心经度 -180 能在零半径命中经度 180 的记录。MySQL 当前按行计算，未验证空间索引加速。

2026-12-16 用 `sh scripts/test-graphjin.sh --require-all` 重放 v3.28.38。完整门槛未通过。下表按上游原断言计数，包含对象和列表差异，保留跳过与配置缺口。显式改写仅在测试模块执行，生产接口只接收标准 GraphQL。[逐例索引](../graphjin-cases.md)已按本轮报告更新。订阅原例每隔 3 秒插入一条，14 条至少需要 39 秒。该组示例的进程时限调整为 65 秒，不改变消息断言。

同日另用 `go test -tags sqlite_fts5 -race -count=1 -v -run '^TestReplay$/./^(user_pairs|phone_snapshots)$' .` 在脚本准备的三库副本运行 [L01](16-subscription.md#l01) 和 [L03](16-subscription.md#l03)。六项全部通过。每库核对 10 帧电话快照、99 个客户端首帧和仅剩一个客户端时的更新。后续三库复测用一次提交同时修改 99 行，独立 SQL 分别对照 99 个客户端的第二帧，关闭前 98 个后另验最后一个的第三帧。订阅结果均为列表，不计入原断言统计。

| 数据库 | 原文通过 | 显式改写后通过 |
|---|---:|---:|
| PostgreSQL | 15/202 | 144/202 |
| MySQL | 6/162 | 99/162 |
| SQLite | 6/162 | 96/162 |

本轮逐项比较三库 1,008 条断言与完整覆盖表。只有 [N03 自关联回读](#自关联写入回读)中的 `Example_insertIntoRecursiveRelationshipAndConnectTable1` 在三库显式通道从失败变为通过。原文各库计数不变，严格验收仍未通过。

此前与无超时报告逐项比较 202 个 SQL 用例。仅 [N02 子记录的父键归属](#子记录的父键归属)中的两项在三库显式通道由失败变为通过，其他状态不变。原文仍使用未声明变量与数据库列名。AdventureWorks 原文 1/22、显式 22/22。本轮无超时，严格门槛仍未通过。

此前 [B02](11-array.md#b02) 和 [N02](15-nested-mutation.md#n02) 比较两次完整 `coverage.tsv`。MySQL 和 SQLite 的测试宿主统一登记商品的字符串标签数组和整数分类编号数组。两库显式通道均新增通过 `Example_insertIntoMultipleRelatedTables`、`Example_insertIntoTableAndConnectToRelatedTables` 和 `Example_insertIntoTableAndRelatedTable2`。SQLite 还新增通过 `Example_setArrayColumnToValue`、`Example_setArrayColumnToEmpty`。其余状态均未变化。SQLite 上游原始标签种子为普通文本，覆盖写入前直接按数组读取仍会被拒绝。未修改上游种子或预期输出。

此前 [N01 和 N02](15-nested-mutation.md) 适配前后逐项比较 202 个函数的三库双通道结果。PostgreSQL 显式通道从 138 项增至 141 项。新增通过 `Example_insertIntoTableAndConnectToRelatedTables`、`Example_insertIntoTableAndRelatedTable2` 和 `Example_insertIntoMultipleRelatedTables`。其他状态均未变。测试客户端从自省查找唯一关联，并把变量转换成引擎标准输入。引擎未添加隐式写入语法。AdventureWorks 显式 22/22，已计入 PostgreSQL 分母。

此前 M06 改动前后比较 PostgreSQL 360 条以及 SQLite 和 MySQL 各 324 条原文和显式断言。仅三条显式结果变化。PostgreSQL、SQLite 的 `TestInsertOnConflictGetReturnsStoredRowUnchanged` 和 SQLite 的 `TestInsertOnConflictGetHandlesConcurrentSQLiteWinner` 从失败转为通过。原文仍使用 `on_conflict`，公开接口为 `onConflict`。PostgreSQL 等待断言的实现差异见下方 M06。

此前多列搜索接入前后，逐项比较 SQLite、MySQL 各 324 条和 PostgreSQL 360 条原文及显式断言。仅 SQLite 和 MySQL 的显式 `Example_queryBySearch` 从失败变为通过。原文未声明 `$query`，三库均由标准 GraphQL 校验拒绝。另用 GraphQL.js 从三库分别重建启用和未启用搜索的 6 份客户端 schema。启用时[手册中的 SearchPage](../operations.md#全文检索)及其变量通过校验，执行结果符合各库词序规则。关闭时 search、searchRank 和对应排序均不可用。

此前逐列核对地理筛选与正则接入前后 202 个 SQL 用例的 `coverage.tsv`，仅有三处显式状态从失败变为通过。SQLite 新增 `Example_queryWithWhere1`，MySQL 新增 `Example_queryWithGeoFilter` 和 `Example_queryWithGeoContains`。原文状态无变化。AdventureWorks 原文通过 1/22，显式通过 22/22。

[同名列排除](../discovery.md#配置发现例外)使用 `*.email`，覆盖已有表和重建时新发现的表。控制台把被排除的列标记为锁定。上游适配器只映射字面标识符，同时检查同名表，不转换一般正则。PostgreSQL 的 Example_queryWithFunctionReturningTableBlockedColumn 两个通道已能处理 Blocklist，但原库函数未声明为只读，查询根未公开，返回未知字段，仍未满足上游指定的列拒绝错误。[独立 STABLE 副本](09-function.md#x03-上游只读函数副本)覆核函数字段、过滤与排序。

此前核对 202 个 SQL 用例时，仅 TestEnableSchema 状态变化。三库的两个通道均从配置缺口转为失败。原文引用未公开的小写片段类型，显式改写返回商品列表，上游要求对象。上游断言在第一次请求失败后停止，另用 [I01 两次请求对照](20-introspection.md#物理目录恢复)验证重启前后的数据。AdventureWorks 原文 1/22，显式改写 22/22。控制台的 engineCatalog 也从同一目录读取注释，三库验证了注册视图，PostgreSQL 和 MySQL 在采集后修改表注释，恢复后的控制台仍显示采集时的值。

[H04 命名操作](19-permission.md#h04)在三库各新增两项显式通过。逐项比较 202 个 SQL 用例，只有三项状态变化。TestAllowListWithNamespace 和 TestAllowListWithMutations 从配置缺口转为显式通过，原文使用未登记的片段类型或未声明的变量，仍失败。TestAllowList 两种通道都执行了原断言，保留两处差异。项目按主键返回列表，提交全文时不按同名操作替换请求正文。测试宿主仅在开发阶段向上游临时文件系统写入校验并执行成功的文档，生产实例启动时加载。真实接入使用 Config.Documents，命名空间由宿主按可信上下文选择。

三库 `TestReplay/document_namespaces` 竞态测试将同名操作登记到两个实例，结果各自与独立 SQL 一致，未绑定的命名空间拒绝访问。三库 H04 按名称执行一次数据 SQL，错误身份、未知名称和替换正文均不执行数据 SQL。另以 [HTTP 写入和查询、WebSocket 同步变更](../../named_test.go)验证多操作文档、片段、变量、名称冲突及租户隔离。

同机并行回归期间用 Apple M1 Max、Go 1.27.4、SQLite 内存库一条商品，按主键查询 name，比较已登记全文与只传操作名的 Engine.Execute 热路径。固定相同操作名、变量和授权上下文，500 ms × 3 取中位数。两者均为 12292 B、178 次分配，用时约 46.3 和 40.7 µs。样本存在波动，不推断速度差异。

[I01 自省文件](20-introspection.md#i01)在 PostgreSQL 两条通道均由配置缺口变为通过。对照宿主直接接收上游临时文件系统，保留原文读取和非空断言。三库规格测试对比完整在线自省和导出文件，执行完整自省时业务 SQL 为零。用 SQLite 规格实例的导出文件在 GraphQL.js 重建并校验 schema，按编号查询、排序、带变量更新和订阅校验通过，旧根 products_by_id 与未公开的 tenantId 校验失败。

[H04 自动持久化查询](19-permission.md#h04)通过 HTTP、SSE 和 WebSocket 竞态回归。三库 `TestReplay/native_reads/APQ` 用固定上游文档执行首次登记与仅摘要读取，两次都与 `SELECT id FROM products WHERE id=2` 一致。原测试客户端仅保存操作名到摘要的映射。原文与显式通道仍保留上游的单对象断言，统一列表结果不计通过。[X03](09-function.md#x03-上游只读函数副本) 的静态列排除与动态权限也单独通过竞态检测。

同机并行回归期间对 HTTP 热缓存采样。Apple M1 Max、Go 1.27.4、SQLite 内存库一条商品，httptest 包含请求构建及响应编码，500 ms × 3 取中位数。按主键读取 name 的全文请求体 79 字节，约 101 µs、20995 B、227 次分配。仅摘要请求体保留空 query 键，共 159 字节，约 79 µs、21300 B、230 次分配。用时波动大，不据此推断加速。短文档的协议开销超过节省的字节，CMS 示例保留原有请求方式。

上一轮三库断言由完整脚本生成。原下载在 120 秒内未完成，另用 `--adventureworks --require-all` 在独立数据库中完整执行两次，分别验证首次下载与校验缓存后的读取，结果文件一致。两次均为原文 1/22、显式 22/22。[随仓查询文件](../../internal/graphjintest/testdata/adventureworks/queries.graphql)已更新为本次实际执行的 22 条命名查询，包含驼峰参数和 ID 变量。合并本轮三库与第二次 AdventureWorks 结果后重新运行 `coverage.py --require-all`，仍返回非零。对比上轮 202 项，未出现已通过项退化。

[Q05 多 schema 角色](02-query.md#按角色绑定-postgresql-schema)在 PostgreSQL 显式通道通过 `TestMutiSchema`，此前未识别该配置。原文保留下划线根字段和 `@schema`，未通过标准文档校验。单独运行 `TestReplay/postgres/schema_rule` 的竞态测试，补充非空数据、同名表、错误 schema、匿名读取与单条 SQL 预算。授权与 schema 选择只在测试宿主中映射，生产入口未增加动态 schema 指令。

三库新增 [H01 禁用账号](19-permission.md#禁用账号)两份宿主配置映射。`Example_queryBlockWithRoles` 和 `Example_queryBlockWithGraphQLRoles` 在原文和显式通道均由配置缺口转为断言失败。前者使用的 SQL 配置与后者的 GraphQL 配置都通过同一个受限文档查询状态。原文使用未公开的 `full_name`，显式通道均返回 `access denied`，上游要求用户字段为空且不报错。另用 `-race` 通过三库 `TestReplay/account_block`，验证双别名只查一次账号、事务内撤权、旧授权覆盖与订阅终止。与上轮比较，PostgreSQL 原文嵌套新增从超时恢复为字段校验失败，另 199 项无状态变化。

此前，三库以 `-race` 运行 [TestReplay/price_variables](18-variable.md#宿主提供的价格阈值)，分别核对 8 次结果与 SQL 次数。两例在严格报告的原文和显式通道均从配置缺口转为断言失败，原文仍缺变量类型。PostgreSQL 原文的 `Example_insertIntoTableAndConnectToRelatedTables` 在该轮全量回放中超时，单独用新库串行复测仍因 `full_name` 未公开被拒绝，显式通道仍报操作失败。两种结果均未计通过。其余 199 项状态未变。分组表按本次 `groups.tsv` 校正，先前已通过的用例不算作本次新增。

[浮点变量校验](../../operation.go)修复前，SQLite 聚合测试中字符串、布尔和正负无穷值在直接传参和嵌套输入时共执行了 8 次查询。修复后三库各 10 个反例（含 NaN）均在 SQL 前拒绝。Apple M1 Max、Go 1.27.4 在同一测试程序内分别调用修复前后的输入校验函数，单字段对象 `{value: 1.5}`，每组 500 ms，五轮中位数分别为 58.2 和 60.8 ns/op，均为零分配。同期有其他回归负载，未测端到端延迟差异。

2026-12-15 重放了固定版本的当前账号配置。三库两组中的 `TestParallelRuns` 都从缺配置变为通过。`Example_queryWithSyntheticTables` 已进入文档校验，因 `@object` 被拒绝，仍计失败。逐项比较，其余断言状态不变。三库各 2111 行原文与显式查询的普通重放和竞态重放状态一致。AdventureWorks 原文通过 1/22，显式组通过 22/22。

此前接入[具名 OUT 参数](09-function.md#x03)后再次重放，三库原文及显式组的逐项断言状态与上一轮一致。AdventureWorks 原文通过 1/22，显式组通过 22/22。上游脚本中的 VOLATILE 函数仍被拒绝。另见 [JSON 键排序与错误断言](10-json.md#j03)。

[C01 名称提示](21-cms.md#c01)新增后，202 项 SQL 用例中仅 `TestResultNamingGaps` 的显式通道在三库从失败变为通过。原文仍使用 `order_by` 等不在自省中的字段或参数。上游宿主登记商品的名称列，把购买记录的关系公开为 `products`。测试适配器将公开列名转回上游物理名，保留关系名和原始 Go 断言。普通盘点与竞态重放每库各 2087 个来源位置的状态与上次一致。AdventureWorks 原文 1/22、显式 22/22。

[TestReplay 的原生读取检查](../../internal/graphjintest/replay_test.go)使用默认关系名 `product`，先查第一条购买记录的 `productId`，再按回调给出的关系和字段名补选 `product { name }`。每次各一条数据 SQL，三库均用独立 JOIN 核对编号与商品名称，第二次不再提示。另查只含编号和计算字段的 `hot` 根，路径沿用响应别名。

此前 [P01 分页提示](05-pagination.md#p01)新增后，逐项比较 202 个 SQL 用例。仅 `TestResultTruncatedRoots` 的显式通道在三库从失败变为通过。固定上游 Go 断言依次检查满 3 行、纯聚合不提示、分组结果满 5 行。适配器只收集 [PageInfo](../../page_info.go) 并按引擎的 `MayBeTruncated` 过滤。原文仍使用蛇形聚合字段。AdventureWorks 原文 1/22、显式 22/22。三库各 2087 个来源位置的普通与竞态盘点状态没有改变，单条来源盘点不执行这组跨请求 Go 断言。

[TestReplay 的原生读取检查](../../internal/graphjintest/replay_test.go)在三库同一条数据 SQL 中增加了前五组商品名与计数。按独立的 `GROUP BY name ORDER BY name LIMIT 5` 核对结果。该组报告满页，纯计数和显式排序取第一位用户不提示。另用 [TestAnalytics](../../analytics_test.go) 核对实例限额、空结果、别名和按父级独立的页长。

此前加入按需注册的快照恢复后，202 项 SQL 对照结果与加入前一致。三库分别对照普通报告和竞态检测报告，每库 2087 个来源位置的原文与显式状态均无变化。AdventureWorks 仍为原文 1/22、显式 22/22。未执行位置不计通过。

此前 [N03](15-nested-mutation.md#n03) 的 `Example_insertIntoRecursiveRelationship` 在三库显式通道通过。对比上次完整报告，202 项 SQL 用例中只有这一项的状态改变。AdventureWorks 原文 1/22，显式 22/22。测试模块对每个方言分别复制变量映射，防止前一个方言的显式改写影响下一个方言的原始输入。竞态检查下另跑三库各 2087 条来源盘点，同样只有递归新增一项显式状态改变。盘点包含未执行项。

此前 [M01](14-mutation.md#m01) 新增突变结果排序后，三库显式通道的 `Example_insertInlineBulk` 均通过上游断言。逐项比较两次完整报告，其余 201 项 SQL 用例的状态未变。AdventureWorks 原文 1/22，显式 22/22。批量新增原例自行传入编号。另用 [TestGeneratedBatch](../../write_relation_test.go) 对照三条由数据库生成编号的新增记录。PostgreSQL 和 SQLite 一次 INSERT RETURNING、一次授权回读。MySQL 逐条获取生成编号，三次写入、一次回读，不推算后续编号。GraphQL.js 从 SQLite 示例自省重建 schema，校验 `AddProducts` 并核对两条新增记录的顺序。

此前增加表函数 JSON 成员后重跑严格对照，与上一次完整报告逐项比较，202 项 SQL 用例的适用范围和断言结果未变。JSONB 参数的副本验证另记在 [X03](09-function.md#x03-上游只读函数副本)。

此前用标量函数映射前后的完整报告对照 202 项 SQL 用例，已通过项无退化。PostgreSQL 的 `Example_queryWithFunctionFields` 和 `Example_queryWithFunctionFieldsArgList` 在两个通道均由缺少配置变为断言失败。原文仍使用未公开的蛇形字段名。显式通道中这两项及条件投影的字段值均一致，保留列表与对象的差异。AdventureWorks 原文 1/22，显式 22/22。三库各 2,087 条盘点记录的状态比较无变化，盘点数包含未执行项。

前次逐项比较两份完整重放的 `coverage.tsv`，已通过项无退化。三库的显式 `Example_queryWithNamedCursorInvalidVariable` 从断言失败改为仅验证错误。PostgreSQL 的 `Example_updateJSONColumnMerge` 两个通道都从缺配置变为断言失败，原文仍使用数据库字段名，显式通道的值正确但返回形状不同。AdventureWorks 显式断言 22/22。没有将预期拒绝、独立副本、单独列表语义验证计为通过。

测试脚本按[逐例索引](../graphjin-cases.md)的分组取函数名，用报告 `coverage.tsv` 中各库的结果生成 `groups.tsv`，下表取显式通道。分母只扣除不适用于该库的用例。

| 数据库 | 查询 | 突变 | 订阅 | 读写组合 | 自省文件 |
|---|---:|---:|---:|---:|---:|
| PostgreSQL | 117/161 | 16/31 | 1/3 | 6/6 | 1/1 |
| MySQL | 74/122 | 15/31 | 1/3 | 6/6 | — |
| SQLite | 70/122 | 16/31 | 1/3 | 6/6 | — |

较早一轮完整重放并对 `coverage.tsv` 逐项比较。[M02](14-mutation.md#m02) 的两条身份预设用例在三库的显式通道各新增两项通过，原通过项无退化。原文通道已能加载预设配置，仍拒绝未声明的 `$data`。AdventureWorks 的 22 条显式断言全部通过。查询与订阅的通过数未变。

此前用固定版本种子复跑 Go 对照模块，三库各 2087 条来源记录的原文和显式状态与前次一致，其中包含只登记的条目。新增独立对照 [TestReplay/role_union](../../internal/graphjintest/replay_test.go)，按编号上限或商品名称授权，三库的 GraphJin v3.28.38、引擎与独立 SQL 均得到编号 1、2、99。两端均拒绝价格列，引擎在发 SQL 前拒绝。GraphJin 在 SQLite 将该列表编码为字符串，单独断言此差异，引擎始终返回数组。本项不计入上游原用例通过数。另对[停用账号](17-directive.md#账号停用与动态授权)进行三库竞态检查。账号拒绝语义的差异仍保留。

[TestReplay 的原生读取检查](../../internal/graphjintest/replay_test.go)单独验证下列有契约差异的场景。三库从 v3.28.38 种子库用一条 SQL 同时读取商品 1 的变体 2、商品编号 1 到 100 的计数和首位用户游标。前两项与独立 SQL 对照。把用户游标放到名为 `productsCursor` 的变量用于商品列表时，三库均在发 SQL 前拒绝。另外从真实自省读取价格比较参数类型，分别验证默认编号 70、改传 71 和提高价格门槛后无匹配项。每次一条 SQL，结果对照独立绑定查询。[计算字段](17-directive.md#逐行条件投影)单独对照热门商品视图。原来 SQLite 和 MySQL 合并多根查询时，数值 0 被解码为非空字符串并转成 true。修复后，商品 50 为 false，51 为 true，加条件屏蔽 51 后返回 null。上述检查不改变上表结果。

| 上游用例 | 仍有的差异 |
|---|---|
| `Example_queryWithSyntheticTables` | [当前账号投影](02-query.md#当前账号投影)通过资源公开名和可信行条件实现。测试适配器已识别账号过滤和唯一编号上的单行上限，单对象指令仍未通过。 |
| `Example_queryWithFunctionFields`、`Example_queryWithFunctionFieldsArgList`、`Example_queryWithFunctionAndDirectives` | [标量函数](09-function.md#scalar-fixture)测试宿主显式登记当前行与独立编号参数。翻译器按自省区分 `args:{id:id}` 与 `args:{a0:51}`，`skipIf` 转为 `where.not`。PostgreSQL 使用上游原函数。单对象与列表契约仍有差异。 |
| `Example_queryWithVariables`、`Example_queryWithVariablesDefaultValue` | [V01 变量回放](18-variable.md#宿主提供的价格阈值)映射宿主价格阈值，显式通道统一使用 `where`。三库两例均得到商品 70，返回列表，未通过单对象断言。 |
| `TestCompositePKLookup` | [复合键](02-query.md#q04)已支持对象形式的 id，结果统一为列表。上游读取单个对象。 |
| `Example_queryWithHasuraCompatibleAggregation` | [范围计数](08-aggregate.md#上游范围计数)在显式回放中返回 `{"stats":[{"count":100}]}`。上游要求独立的 products_aggregate 根和嵌套 aggregate 对象。 |
| `Example_updateJSONColumnMerge` | 上游 `MergeOnUpdate` 在 PostgreSQL 测试宿主映射到登记的 rank、title 成员。显式重放只写 rank，返回 rank 为 3 且 title 仍为 Kept。列表与上游单对象不一致。 |
| `Example_subscription` | [逐帧验证](16-subscription.md#l01)核对首帧和九次外部更新。每帧返回列表，原断言要求对象。 |
| `Example_queryWithNamedCursorInvalidVariable` | [续读](05-pagination.md#p03)校验游标内容和作用域。上游用例转换时另验变量名。商品页传入 `$users_cursor` 时，即便没给值也拒绝转换。仅验证错误，不计成功读取。 |

[按主键批量修改](14-mutation.md#m07)的 `TestBulkUpdateMatchesRowsByPrimaryKey` 在三库显式通道通过，读写组合达到 6/6。对照程序根据自省把上游同列数组拆为主键和补丁，转换前拒绝缺少 id 或列集合不一致的输入。引擎的 `changes` 保留每条补丁选择不同列的能力。实际更新、附加筛选和再次查询均经引擎执行。原文通道未通过。对比上一版报告，三库各新增这一项，无已通过项转为失败。

[页长上限](05-pagination.md#p01)的 `Example_queryWithLimitVariableCappedAtDefaultLimit` 三库显式通道通过，保留此前全部通过项。测试宿主将上游显式配置的默认页长同时用作上限，请求仍传 50，结果只有编号 1 和 2。原文中的隐式变量和 `order_by` 仍不符合公开接口。

三库在临时独立宿主中通过 Chromium 验证。用 GraphQL.js 重建 schema，检查默认页长与说明，通过 `cms` 读取上限 2。5 条商品往返翻页依次显示 ED、CB、A、CB、ED、CB、A。商品 A 的 3 个标签按 2、1 加载，仅首屏读取候选。删除首页的 Blue 后保留 Green 和第二页的 Yellow。重新编辑时另一个请求只保留 Green，旧表单提交冲突。三库独立 SQL 核对 A 的 Green 和 B 的 Yellow 两条关联。常规浏览器测试也在[替换标签](../../cms/tests/content.spec.ts)时模拟并发修改，验证冲突提示和重新打开后的实际选中项。页长为 2 的临时宿主探测单独执行，未计入常规浏览器场景。

[数据源只读](19-permission.md#h03)在三库各新增四项读写组合通过。原文和显式通道都保留上游的匿名、无角色、仅角色和角色加表配置断言。可写对照 `TestWritableDB_MutationsAllowed` 仅显式通道通过。测试桥只映射已核对的单默认库和角色规则。三库显式通道原有通过项全部保留。

[条件投影](17-directive.md#逐行条件投影)的 `Example_queryWithSkipAndIncludeIfArg` 保留空值键，[多态关联](06-relation.md#r04)的 `Example_queryWithUnionForPolymorphicRelationships` 通过用户与商品两条分支。原文通道仍未通过这两项。

按表中顺序，仅看查询，原文分别通过 10/161、2/122、2/122，显式改写通过 117/161、74/122、70/122。显式通道没有未映射的配置，分别有 37、25、25 项断言失败，2、20、24 项跳过。仅验证错误的查询分别为 4、2、2 项，每库各有 1 项请求被拒绝。三库都通过正反向复合外键、复合键排序与筛选、根列表游标翻页以及 `Example_subscriptionWithCursor`。单对象主键定位与列表契约仍有差异。PostgreSQL 和 MySQL 的 `Example_queryWithNestedIndependentCursors` 均通过，SQLite 的上游样例没有执行查询，记为跳过。递归查询、表达式和宿主配置还有缺口。

[数组外键](11-array.md#b03)的 `TestQueryParentAndChildrenViaArrayColumn` 三库显式重放通过。正反向各取两条并按编号排序。`TestInsertIntoTableAndConnectToRelatedTableWithArrayColumn` 在 PostgreSQL 和 MySQL 通过，SQLite 上游跳过。仅在对照程序中将 `connect.id` 列表映射为自省声明的标量键列表，不接受附加过滤条件。

三库均通过 `TestVeryComplexQueryWithArrayColumns`。对照工具仅映射具有明确整数字段的 [JSON 对象数组](10-json.md#j01)。`TestQueryWithJsonColumn` 已能执行，仍计为断言失败。SQLite 返回的两个分类名称和计数 400、600 均吻合，根字段 `users` 为单元素列表，上游要求对象。

关联和角色授权三库各新增六项通过。`Example_queryWithRowRulesCarriedToRelatedTables` 从父表传递权限后仅有 3 条采购记录，数量合计 60。停止继承或使用无该限制的身份后为 20 条、合计 2100。屏蔽资源时返回 `resource not found`，共享自省仍包含此类型。[数据源授权](19-permission.md#h02)用例 `Example_queryWithSourceAccessGrants` 验证单角色读取价格、双角色合并行范围、拒绝未共同授权的价格列和无授权身份。另四项覆盖 `Example_queryUnionRoles` 的 `MergesRules`、`FirstModeUnchanged`、`WithGraphQLRolesQuery` 和 `WithSQLRolesQuery`。后两项在[测试适配器](../../internal/graphjintest/roles_test.go)识别固定身份查询后，均按可信用户编号执行参数化 SQL，再匹配角色。未实现任意身份查询解释器。

三库显式重放通过 `Example_queryWithGroupsFilter`。每库两次执行同一请求，客户端均传入伪造的分组变量。身份上下文含两个授权值时只读到对应的两人，缺少分组时返回空列表。

三库显式重放通过 `Example_queryManyToManyViaJoinTable1` 和 `Example_queryManyToManyViaJoinTable3`。上游测试宿主使用引擎已有的 [Many 配置](06-relation.md#r03)声明交易与自关联方向。PostgreSQL 和 MySQL 的 `Example_queryWithGeoFilter` 和 `Example_queryWithGeoContains` 使用真实空间列，显式通道通过原断言。只对登记的点列做单位、参数名与轴对齐矩形转换。未闭合的环和非矩形输入不能简化为外接矩形。

三库显式重放均通过 [Example_queryWithDynamicOrderBy](04-order.md#动态排序与视图)。逐库检查重放记录，两次使用同一个已声明变量类型的查询，分别绑定价格降序加主键升序和仅主键升序。两次均返回真实行游标，均未传入反向游标。三库两种存储下，CMS 多列排序、优先级调整、移除及已保存视图重新加载均通过浏览器和 SQL 对照。

三库显式重放通过 `Example_queryJSONPathOperations`、`Example_queryJSONPathOperationsAlternativeSyntax` 和 `Example_queryWithView`。测试层根据自省把已登记 JSON 成员映射到列下的比较条件，真实列优先。宿主按上游 DDL 显式登记 hot_products 只读视图和商品关联。按主键读取仍因统一列表契约与上游单对象断言不符。

[聚合分组](../operations.md#聚合分组)按指令求值后的实际投影推导普通列和本表关联键，显式 distinct 仍固定分组边界。测试适配器已删除按字段名前缀识别聚合并补写分组的逻辑。三库显式重放均新增通过 `Example_queryWithCamelToSnakeCase`，同时读取视图普通列、计数和关联对象，原文中的 productID 命名仍需转换。GraphQL.js 通过真实自省校验和执行 TeamVisits。[三库授权和订阅](../../aggregate_test.go)使用独立 SQL 核对关联键未投影的分组，覆盖跨租户、空外键、同列去重、同一片段按变量切换分组和全局统计、仅计数权限拒绝分组且零条数据 SQL，以及记录换组后的订阅更新。CMS 示例如实发送维度和指标，不再自行拼接分组参数。

[BenchmarkGrouping](../../aggregate_test.go) 在 Apple M1 Max、darwin/arm64 上用 SQLite 1,000 行、单一分组，读取成本列、数量合计和行数。单独运行三次，推导分组中位数 153913 ns/op、15045 B/op、219 allocs/op，显式分组 154242 ns/op、15108 B/op、222 allocs/op。耗时接近，不能外推到多分组和生产并发。另测无分组表达式 92681 ns/op、202 allocs/op。

PostgreSQL 上游四例 `Example_queryWithWhereInWith…ArrayColumn` 通过显式重放，覆盖 text[]、bigint[] 及常量和变量。测试层按自省核对原生数组声明，列比较已有 `in` 时保持原意，数组交集使用 `overlaps`。GraphQL.js 从真实 PostgreSQL 自省结果重建客户端模型，在物化视图上查询 `[BigInt!]!` 变量，准确区分 9007199254740992 和 9007199254740993。

三库显式重放均新增 `Example_queryWithAddAndRemoveDirective1`、`Example_queryWithAddAndRemoveDirective2`。断言覆盖条件省略根字段、列和空对象列表。四条 `SkipAndIncludeDirective` 仍因省略与 null 的差异失败，详见[角色条件](17-directive.md#d02)。

[条件与订阅](../../spec_test.go)验证了字符串、数字不能代替布尔变量，拒绝和跳过整个根字段均为零条数据 SQL，受限用户跳过价格片段时 SQL 不包含价格列。已启动的订阅不受调用方后续修改变量的影响。保存变量只在启动时执行一次。[基准](../../operation_test.go)在 Apple M1 Max、Go 1.27.4、darwin/arm64 上与回归并行运行，单个字符串游标 336 B、2 次分配，嵌套三项 ID 筛选 2422 B、39 次分配。仅测输入快照，不含重查数据库。

三库的 `Example_queryWithOrderByList` 通过显式重放。按[主键列表](04-order.md#按输入列表排序)取商品 3、2、1、5，顺序及价格与原断言相同。另用真实自省重建客户端 schema，经 GraphQL.js 校验并执行 `PinnedVisits`。

三库显式重放 `Example_queryByID`、`Example_queryWithRecursiveRelationship1`、`Example_queryWithRecursiveRelationship2` 和 `Example_queryWithRecursiveRelationshipAndAggregations` 时，单元素列表的内容与上游对象相同。报告在对应数据库 TSV 的显式差异列标记 `item matches`。该检查仅描述当前字段的内容，保留 `mismatch`，不调整通过数。

[分析模式](../operations.md#分析模式)在 PostgreSQL 新增 5 个通过项，分别为 `TestAnalyticsMode_PartitionSuppliedSucceeds`、`PartitionNoneConfigAllowsUnfiltered`、`UnrestrictedBypassesImplicitTemporal`、`OnReturnsAll` 和 `SingleAggregateQuery`。其中 3 个原文直跑通过。缺少显式及隐式分区条件的两个原例按预期被拒绝，仅计入错误校验。上游按数据库覆盖配置的测试未调用候选引擎，保留跳过。其他两库上游跳过这组测试，单独运行 [TestAnalytics](../../analytics_test.go)。三库通过集合与上批逐项对比，无已通过项退回。

三库均用 257 条租户 A 与 1 条租户 B 数据核对可见范围。根列表和嵌套结果与独立 SQL 对照，单次查询一条数据 SQL，拒绝零条。另验返回第 257 行、零页长、单边范围、跨分支约束和豁免后的订阅计数变化。SQLite 上用真实自省重建客户端 schema，GraphQL.js 校验并执行了 `VisitReport` 示例。未测超大结果的内存上限。

此前一批新增的显式查询如下。

| 上游查询 | PostgreSQL | MySQL | SQLite | 对照方法 |
|---|---|---|---|---|
| `Example_queryWithNestedOrderBy` | 通过 | 通过 | 通过 | 只在自省中能唯一确定关联时转换表名，保留二级排序 |
| `Example_queryWithWhereHasAnyKey` | 通过 | 通过 | 通过 | 登记 metadata 的两个布尔成员，按自省中的枚举校验键 |
| `Example_queryWithExprMul` | 通过 | 通过 | 通过 | 显式允许对测试商品主键求和，核对 10100 |
| `Example_queryWithExprBare` | 通过 | 通过 | 上游跳过 | 两个聚合值相除，核对 2，SQLite 另有引擎级除法测试 |
| `Example_queryWithExprRelatedColumn` | 通过 | 通过 | 通过 | 仅测试层解析裸路径，按关联和度量枚举改写，保留两份原响应比较 |
| `Example_queryBySearch` | 通过 | 通过 | 通过 | PostgreSQL 使用 tsv，MySQL 使用 FULLTEXT，SQLite 使用 FTS5。详见[独立 SQL 对照](12-search.md#其他方言的独立-sql-对照) |

匿名查询的 `Columns` 和 `DisableFunctions` 由回放模块映射到引擎策略。`Example_queryWithAggregationBlockedColumn`、`Example_queryWithFunctionsBlocked` 和 `Example_queryWithExprRoleAllowlist` 都返回统一的 `access denied`，与上游的详细错误文本有差异，均计为断言失败。[TestAnonymousReadPolicy](../../internal/graphjintest/replay_test.go) 检查允许字段可读、两种聚合被拒绝且执行零条数据 SQL。未支持的行级过滤仍保留为配置缺口。

上游的嵌套游标用例按原始字节比较 JSON 子数组。测试模块用 Go 标准库 `jsontext` 统一分隔符空格，保留原字符串、数字和断言。生产响应格式不变。仅测试层将上游 `SecretKey` 映射到实例密钥，将页末行的真实令牌还原为上游同级字段。PostgreSQL 为上游 JSON 表登记数值与文本成员，经自省匹配字段后，数字过滤、排序、翻页、聚合、列表、空值变量通过原断言。非法深层键被拒绝，错误文案仍与原例不一致。

PostgreSQL 中的 AdventureWorks 子集显式改写后为 22/22。单对象断言、变量缺失、嵌套结构和数据库扩展应分类跟踪，不通过给引擎增加多套拼写来提高通过率。

### 进阶读取与订阅

2026-12-15，SQLite、PostgreSQL、MySQL 分别运行以下引擎测试。

- [TestCompositeRelations](../../table_compiler_test.go) 用共享一列键值的三组记录和空外键核对正反向关系。用 `where` 同时匹配两个主键分量时只返回一行，仍保持列表。与独立 JOIN 比较，两个根字段共一条数据 SQL。隐藏第二个连接列后校验失败，不执行数据 SQL。
- [TestJSONFloat](../../json_fields_test.go) 覆盖整数与小数混排、缺键、错误类型、过滤、聚合、游标及局部更新。浮点成员按双精度处理。布尔成员覆盖真、假、错误类型、缺键、局部写入和存在性检查。三库分别运行 `TestJSONFloat`。
- [TestAggregateExpression](../../aggregate_test.go) 用独立左连接核对跨表乘积总和。验证一条数据 SQL 内多别名、带变量的分组排序、空集、非整数比值、零分母、跨租户、拒绝路径及订阅更新。SQLite 1,000 行单次汇总在本机一次基准采样为 97.6 µs/op，17,074 B/op，202 allocs/op，含引擎执行、SQL 和结果映射。无历史同口径基准。
- [S01](12-search.md#s01) 验证文本表达式索引及存储 tsvector 索引，后者直接匹配，不在读取时再次调用 to_tsvector。
- [递归权限与环路](../../spec_test.go) 在三库用同一查询验证倒序翻页、筛选和计数。未命中的可见中间节点不影响下级匹配，隐藏节点阻断分支。修改方向或深度后原游标失效。上游重放另外验证了[递归样例](07-recursive.md#t01)，仍按原始响应结构判定。
- [TestNestedCursors](../../cursor_test.go) 逐页核对父子两个排序位置，子表按可空优先级降序及主键排序，空值在后。多父行共用一条业务 SQL，换租户、换排序、换条件或混用根列表令牌在执行前拒绝。[TestCMSReverseLinks](../../cms_test.go) 在 SQLite 验证同一对表的两个关联不能互换游标，父关联或子表外键被禁止时不展示入口。
- [TestCursorReplicas 和 TestFollowSubscription](../../cursor_test.go) 校验同密钥跨实例续页、密钥轮换、篡改、快照稳定性和增量轮询。连续两页选中字段完全相同仍逐页交付。仅内部续读时只为末行生成令牌。
- 内联和 S3 模式分别通过 24 份 CMS 示例文档的真实自省校验，核对 23 个已有集合。新增限制表的查询、写入和订阅均返回 `[Restrictions!]!`，重新读取字段限制的五个字段与写入结果相同。ScopeEditor 批量规则在 SQLite 核对商品分类及评论规则的空分类。仪表盘复制面板并保存独立筛选后，刷新仍用一份 GraphQL 请求读取四个面板。库存金额、分组首项及筛选结果均对照独立 SQL。另验空集显示、清除条件和删除副本，原面板保持不变。六组均验证[面板布局](../cms.md#面板布局)，拖放和键盘修改通过一次批量突变保存，重载后继续调整。独立 SQL 核对坐标、尺寸和非法尺寸回滚。只读账号与其他租户不能修改。390 像素下单列阅读无横向滚动。作者详情在展开前不发引用查询。101 篇文章按 50、50、1 分页，从首页到末页再回首页，再到末页。七次请求逐页核对 SQL 标题顺序、游标方向、边界按钮和末篇详情编号。
- CMS 的订阅文档经 GraphQL.js 验证后，用 graphql-sse 客户端重连。每次先写入另一租户再写入本租户，返回的活动编号与本租户独立 SQL 的最新编号一致。

### 日历分组开销

2026-12-15 在 Apple M1 Max、darwin/arm64、GOMAXPROCS=2、SQLite 运行 `go test . -run '^$' -bench '^Benchmark(TimeBucket|Grouping)$' -count=3 -benchtime=500ms -benchmem`。每次扫描 1,000 条同租户记录，预热后取三轮中位数。

| 场景 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| 普通列，隐式分组 | 268076 | 15054 | 219 |
| 普通列，显式分组 | 367950 | 15116 | 222 |
| 时间戳按月计数和求和 | 604001 | 19787 | 255 |

普通列只有一组，时间戳按小时分布跨两个月，数据库需要计算时间表达式。期间还有浏览器与上游回归并行，耗时仅作复测参考，不用于推断优化幅度。

### 主键列表排序开销

2026-12-15，Apple M1 Max，Go 1.27.4，darwin/arm64，SQLite 内存库 50 行。停止其他回归后运行 `go test . -run '^$' -bench '^BenchmarkList(Order)?$' -benchmem -count=5` 对应的测试二进制，取各项中位数。两者均返回 50 行的 id 和 name。

| [查询](../../engine_test.go) | µs/op | B/op | allocs/op |
|---|---:|---:|---:|
| 默认主键顺序 | 124.411 | 145513 | 1426 |
| 指定前四项 3、2、1、5 | 150.495 | 150242 | 1473 |

显式列表排序增加约 26 µs 和 4729 字节分配。测试未覆盖大表、200 项列表或其他数据库的耗时。

### 加密游标开销

2026-12-15，Go 1.27.4，darwin/arm64，GOMAXPROCS=2。将相同的 [BenchmarkList 和 BenchmarkCursorPage](../../engine_test.go) 放入 `f465139` 和当前工作区，SQLite 内存库 50 行，单次一条列表 SQL，预热后交替执行各 10 轮，每轮 1 秒，取各列中位数，字节取整。普通列表投影 id 和 name，游标页额外按 name 排序并返回每一行的 cursor。

| 请求 | 版本 | ns/op | B/op | allocs/op |
|---|---|---:|---:|---:|
| 普通列表 | f465139 | 122871 | 145314 | 1425 |
| 普通列表 | 当前 | 124262 | 145419 | 1425 |
| 游标页 | f465139 | 207341 | 238825 | 2771 |
| 游标页 | 当前 | 213807 | 260888 | 2766 |

普通列表、游标页耗时分别增加约 1.1%、3.1%。游标页每次多分配约 22 KB。测量期间另有测试运行，未测实际扫描行数。数据用于检查开销，无法单独归因到加密算法，也不能外推生产延迟。

### 反向分页

[双向游标](05-pagination.md#p04)保持令牌绑定的原始排序，按相反顺序查找前面的记录。平铺单根查询在内存中就地反转这一页。多根与关联列表用原来的 JSON 聚合排序恢复顺序。没有额外计数或偏移扫描。GraphQL.js 从真实 SQLite 自省重建 schema，校验并执行 [Catalog](../operations.md)。42 条记录分三页，末页向前两次的记录、关联、令牌和总数与原页一致，在首行前读取结果为空。

- [三库分页](../../cursor_test.go)核对嵌套多父行、跨实例主键列表顺序、越权拒绝、双向边界冲突、非零偏移、快照订阅在删除后的补位，以及 follow 拒绝 before。
- [规格测试](../../spec_test.go)在 JSON 数值和空值混排下使用四种显式空值排序，按独立 SQL 得出的顺序向后再向前分页，每页一条数据 SQL。另核对递归遍历和[表返回函数](../../table_function_test.go)的反向分页。

### 关联列表的续页开销

[BenchmarkNestedCursor](../../cursor_test.go) 使用 SQLite、100 位用户和 200 条角色关系。每位用户有两个角色，向后只取第二个角色，向前只取第一个角色。三组都验证每个父行的实际结果和每页恰好一条数据 SQL。计时只包含续页请求，不包含上一页令牌生成。Go 1.27.4、Apple M1 Max、GOMAXPROCS=2，五轮各 500 ms，取中位数。

| 续读位置 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| 升序主键 | 505782 | 541935 | 5181 |
| 加密游标 after | 524953 | 544734 | 5217 |
| 加密游标 before | 523674 | 545214 | 5219 |

游标校验和条件构造发生在查询编译时。本轮等其他验收结束后单独测量，不能外推到其他数据库或更深层的关联。

### 三库规格入口

[规格测试](../../spec_test.go) 已接入全部 72 个主场景。三库脚本已包含 MySQL 的 G01 正例，PostGIS 的 G01 另跑扩展脚本。Q04、I04 的复合键订单行使用带前缀表。O02 使用带授权条件的左连接，核对隐藏行和拒绝排序。T01–T02 验证上下级、带别名和变量的遍历、下级商品计数、跨租户阻断、环路去重及深度越界不发 SQL。N01–N04 复用通用写入路径，批量核对目标主键，检查子项失败回滚、逆序输入和依赖环。

| 分类 | 主场景 |
|---|---|
| 查询、筛选、排序、分页 | Q01–Q06、F01–F05、O01–O02、P01–P04、S01（三库） |
| 关联、递归、聚合、JSON、数组 | R01–R04、T01–T02、A01–A03、J01–J05、B01–B03 |
| 计算字段与函数 | X01–X02、X03（PostgreSQL） |
| 空间筛选 | G01（MySQL、PostGIS） |
| 变更 | M01–M09、N01–N04 |
| 订阅、指令、变量 | L01–L03、D01、D02、V01、V02 |
| 权限、自省与详情 | H01–H06、I01–I04、C01–C03 |

PostgreSQL 的物化视图与普通视图共享显式登记和只读检查。修改基础数据后，普通视图立刻返回新值，物化视图在刷新前保持原值，刷新后两者一致。

Q05 使用真实 SQL 视图，租户 A、B 的根查询各执行一条数据 SQL。三库复测未登记视图、隐藏列、无键列表、写入拒绝、重复键、单表缓存绕过及公开名冲突。[PostgreSQL 跨 schema 回归](../../table_compiler_test.go)验证限定 schema 的视图读数及同名视图拒绝。视图中的键由宿主保证唯一和非空，引擎不在启动时扫描全部视图数据。

[控制台工作区测试](../../admin/workspace_test.go)覆盖宿主显式资源和自动发现两种配置，核对表白名单、隐藏视图、字段上限和写入拒绝。另用 Chromium 连接临时 SQLite 工作区，验证已登记视图只读标记、隐藏唯一键开关禁用、写入选项隐藏及未登记视图不可见。

R04 的 `FeedSubject` 包含商品和分类，按类型展开片段，真实三库验证缺失和不可见记录返回 null，字段拒绝时不发 SQL。别名、跳过指令及跨层读取仍使用一条 SQL。[单独的契约测试](../../polymorphic_test.go)覆盖配置冲突、来源列和分支字段权限、命名片段及配置构建后被修改的情况。

J02–J05 覆盖键存在性、数字过滤、加密翻页、聚合与局部更新。边界测试核对 SQL NULL、缺键、JSON null、错误类型、越界、批量变更和读写授权。[TestJSONMerge](../../json_fields_test.go) 另用文件 SQLite、PostgreSQL JSONB 和 MySQL JSON 并发写两个键，直接读取原列核对未公开成员。

[J05](10-json.md#j05) 三库验证 `removeKeys`。更新时删除一个成员并改写另一个，SQLite 与 PostgreSQL 各一条带返回值的语句，MySQL 一次更新和一次回读。未授权删除零条数据 SQL。独立读取原列确认其他成员保留、重复删除去重，删除最后一个成员为 `{}`，仅删除时 SQL NULL 不变。工作台通过同一条商品更新恢复价格、分类与规格，确认后写入前需比对所有变化的字段和键存在性。

X01–X02 从规格读取折后价格和分类名称。三库核对同字段多个别名、变量绑定、片段、指令、单条 SQL 和关联排序共用一次左连接。越界和字段授权拒绝在数据 SQL 前失败，目标不可见时保留商品且分类名为空。[计算字段契约测试](../../computed_test.go)另在 SQLite 验证配置冲突、CMS 可见性、只读限制、写后回读和缓存隔离。

X03 在 PostgreSQL 18 验证[函数 JSON 成员](../operations.md#函数结果中的-json-成员)。GraphQL.js 从真实自省重建 schema，校验文档中的筛选与求和查询。返回列表类型为 `[SalePayload!]!`，金额成员是可空 Int。测试以独立 SQL 核对租户内金额和合计。两个根字段只发一条数据 SQL，拒绝成员、整列、排序、筛选和聚合时均为零条。另在 GraphJin 固定种子的独立只读副本核对[JSONB 输入和结果](09-function.md#x03-上游只读函数副本)，没有修改严格重放库。

X03 在 PostgreSQL 18 验证[单列结果](../operations.md#单列结果)，从真实自省重建 GraphQL.js schema，查询通过标准校验，返回类型为 `[ScoreLevels!]!`，最低分参数为 `Int!`。另在 PostgreSQL 12 [单独的只读函数副本](09-function.md#x03-上游只读函数副本)验证七个完整结果及一个字段拒绝场景。

X03 在 PostgreSQL 18 对照独立的价格与上架条件 SQL。函数主动返回多租户记录，外层强制实施行范围。两个别名与普通查询共用一次数据 SQL，核对 JSONB 变量、聚合、关联、订阅首帧、游标参数隔离和单表缓存绕过。拒绝缺少函数、错误返回类型、VOLATILE 和 SECURITY DEFINER。其他两库拒绝启用。GraphQL.js 从 PostgreSQL 实例自省重建客户端 schema，校验并执行 [Report](../operations.md#独立结果列)，核对两个授权行的标签、主键和金额。[独立结果测试](../../table_function_test.go)还覆盖 bigint、text 参数、结果列白名单、命名复合类型、行权限和订阅。

G01 使用 `sh scripts/test-postgis.sh` 在独立的 PostgreSQL 18 / PostGIS 3.6 临时容器运行。验证严格矩形包含、米制半径、经纬度范围、坐标系、列权限、关联和租户。分别使用独立坐标比较和 ST_Distance 核对。测试事务中关闭顺序扫描和普通索引扫描后，用 EXPLAIN 检查 GiST 索引可用。三行数据不能代表生产计划。默认和显式 schema 自动发现都排除扩展自带的空间参考表。X03、G01 均已从真实自省重建客户端 schema，校验规格文档和对应订阅。

S01 在 PostgreSQL 用同一条参数化 SQL 检查英文词形、全部词匹配、未索引列、搜索词与租户隔离。无权筛选该列和空白输入均不发业务 SQL，换关键词后旧加密游标被拒绝。在测试事务中关闭顺序扫描及普通索引扫描，用生成语句的 EXPLAIN 验证 GIN 索引可用。小数据量下默认计划可能选择顺序扫描。三库都检查未启用时文档校验拒绝 search。

B01–B03 在 PostgreSQL 使用原生数组，在 MySQL 和 SQLite 使用 JSON。交集和数组关系读取各一条 SQL，关系查询按目标行去重。覆盖批量替换、嵌套读取、错误元素类型、缺省与空列表、SQL NULL、未授权关联和跨租户写入拒绝。[数组契约测试](../../arrays_test.go)另核对非空列、无效数据、配置冲突、PostgreSQL 自动识别、bigint[] 精确交集与写入及特殊字符回读。

C01、C03 使用同一份状态配置生成编辑元数据和送审、发布动作。三库核对角色、租户、附加行条件、重复发布和后续写入失败时的事务回滚。H05 验证显式列和自动选择的时间列，检查嵌套关系、聚合、逻辑分支、策略和自省提示。

H04 已覆盖命名操作、文档白名单和自动持久化查询，跨进程更新配置仍需验证。H01 只测最终授权范围。I04 未覆盖所有 schema 组合。X03 支持原表行集合和[显式投影](09-function.md#x03)，未覆盖默认 VOLATILE 的上游函数，G01 覆盖 MySQL 和 PostGIS 点的矩形和半径过滤，未覆盖任意多边形。完整退出条件仍以各 Case 的边界和失败检查为准。

### 测试隔离

三库脚本在同一个临时库中运行多个 Go 包。引擎测试会创建和删除 products 表，与 admin 的发现测试并发时会使其目录快照失效。根模块的竞态测试使用 `-p 1` 按包串行，保留包内并发和竞态检测。CMS 使用各自独立的空库，表结构调整后重新初始化。

### 性能记录

2026-12-15，在本机 darwin/arm64、Go 1.27.4、GOMAXPROCS=2 上对照 `f465139` 与本轮工作区。[BenchmarkList](../../engine_test.go) 使用 SQLite 内存库，预热后读取同一租户 50 行的 id 和 name。首次短测与浏览器回归并行，耗时波动大。回归结束后分别编译测试二进制，每次运行 1 秒，轮换先后顺序，各 10 次。中位数如下。

| 版本 | 每次耗时 | 每次分配字节 | 每次分配次数 |
|---|---:|---:|---:|
| f465139 | 118.46 µs | 145313 | 1425 |
| 工作区 | 118.38 µs | 145312 | 1425 |

此结果仅用于检查常规列表路径，未观察到明显变化。不能据此推断正则、相关度或关联排序的大数据量性能。

2026-12-15，三库 [TestAdminOperations](../../backend_test.go) 以 3 个不同主键及两种补丁验证 M07 附加条件。1 行命中时，锁定查询同时用 CASE 判断条件，随后 1 次更新和 1 次回读。再次提交时 0 行命中，只执行锁定查询。独立 SQL 核对 4 条记录，包括另一租户的数据。[CMS 场景](../../cms/tests/content.spec.ts) 使用同一文档核对只读身份拒绝、库存 42 改为 41 和库存 16 保持不变。GraphQL.js 通过真实自省校验了[库存更新](../operations.md#写入)和[成员替换](../many.md#保存一组标签)示例。

同日使用 Apple M1 Max、Go 1.27.4、SQLite 内存库，200 行单列库存补丁，按主键回读 id。使用临时 Go overlay 替换批量处理函数进行对照，其他代码相同。无条件批改交替各跑 5 轮，每轮 500 ms，取中位数。旧实现 2.559 ms、965832 B、6899 次分配，新实现 2.566 ms、965867 B、6898 次分配。两组耗时范围重叠。新实现增加主键条件后，命中 100 行为 1.227 ms、695813 B、5701 次分配，0 行为 0.538 ms、437162 B、3756 次分配。过滤减少实际写入和返回的行数，仍须检查全部输入主键。

2026-12-14，Apple M1 Max，Go 1.27.4，使用 `scripts/test.sh` 的临时环境。P03 和 L02 校验签名续读。M07 两条商品分别改价，执行一次锁定读取、一次 CASE 更新和一次回读。无关联的批改按列构造分支，最多 200 行。

J05 更新对象并返回整列时，SQLite、PostgreSQL 使用原生 `RETURNING`，MySQL 执行一次更新和一次授权回读。J03 两次游标读取共两条数据 SQL。

[M06 唯一键](14-mutation.md#m06) 在 PostgreSQL 和 SQLite 的生成主键表中使用完整非空的普通唯一索引。用 GraphQL.js 从 SQLite 实例自省重建 schema，校验手册 AddContact，执行两次后编号和姓名均未改变。三库竞态测试覆盖 MySQL 省略主键的拒绝与显式主键路径。PostgreSQL 和 SQLite 额外验证目录快照和唯一键并发，冲突时用新的查询快照回读，过滤列授权对成功插入和已有行相同。PostgreSQL 的原测试检查 SQL 是否出现 `_gj_inserted_0`，本项目使用实际阻塞进程编号验证等待和获胜事务提交的顺序。该项不计为通过上游原断言。

[目录构建基准](../../catalog_snapshot_test.go) 在 Apple M1 Max、Go 1.27.4、SQLite 文件库中用 12 张含生成主键、唯一列与自关联的表，交替运行关闭唯一索引发现的 overlay 和实际代码，每组 500 ms × 3。实时构建的中位数从 3.35 ms、15379 次分配变为 3.78 ms、15824 次分配。已有目录快照恢复从 2.79 ms、14462 次分配变为 2.98 ms、14558 次分配。同期有浏览器负载。该版实时构建每张符合条件的表多一次唯一键元数据读取，已由[批量读取](#高级查询回归)替代。快照恢复不查询数据库。请求时不读取元数据。

M06 的单行显式主键插入执行一条写入和一条授权回读。PostgreSQL 和 SQLite 使用以主键为目标的 `ON CONFLICT DO NOTHING`。MySQL 仅识别驱动 1062 错误中明确指向 PRIMARY 的索引名，无法识别时保留错误。涉及嵌套新增或文本引用解析时使用保存点，已有主键时回滚子写入，新增成功则直接释放。没有执行额外的冲突预查。验证见 [TestConflictGet](../../conflict_test.go) 与 [M06](14-mutation.md#m06)。

`BenchmarkConcurrentPage` 使用 1 万行、16 个租户、租户和主键联合索引、最多 8 个连接、10 个逻辑处理器。每次并行请求返回 50 行的 id 和 name。下表为单独运行三次后各列的中位数，未包含浏览器和网络传输，不能推断生产延迟或性能提升。

| 驱动 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| sqlite3 | 119160 | 146455 | 1484 |
| pgx | 200792 | 151140 | 1485 |
| mysql | 265033 | 147783 | 1569 |

本轮与上游重放并行的采样为 171175、502400 和 359752 ns/op。等其他验收结束后单独复测三次，耗时中位数相比上次独立基线 114901、197647 和 255209 ns/op 分别增加 3.7%、1.6% 和 3.8%，每次分配次数变化不超过一次。该基准使用普通表和普通列，不代表视图查询、数组交集或 JSON 路径过滤的成本。

### 多态关联读取

[BenchmarkPolymorphicPage](../../polymorphic_test.go) 在本机 SQLite WAL 文件库建立 1 万条记录，按 2 种或 8 种目标类型均匀分布。每页读取 50 条记录的 id 和目标的类型、名称，逐行核对结果及单条数据 SQL。执行 `go test -run TestUnionContract -bench Polymorphic -benchtime=500ms -count=3 .`，每列取三次中位数。

| 目标数 | 解码方式 | ns/op | B/op | allocs/op |
|---:|---|---:|---:|---:|
| 2 | 单值先构造列表 | 378209 | 296865 | 3330 |
| 2 | 直接解码单值 | 357775 | 296426 | 3280 |
| 8 | 单值先构造列表 | 623799 | 391259 | 4090 |
| 8 | 直接解码单值 | 622294 | 374385 | 3940 |

单值目标直接写入结果，行映射按实际输出字段预留容量，省去暂存列表。目标数增加仍会增加授权、编译和 SQL 表达式开销。采样期间同时有浏览器测试，耗时仅供参考。

### 目录打包基准

[BenchmarkAssetArchive](../../examples/cms/media_test.go) 使用 SQLite 内存库和单连接，根目录及子目录各有 8 个 64 KiB 的合成文件，共 1 MiB。计入递归查询、路径构造、Base64 解码、ZIP 原样存储和输出 data URL。未计入 GraphQL 响应序列化和网络传输。执行 `go -C examples/cms test -run '^$' -bench '^BenchmarkAssetArchive$' -benchmem -benchtime=500ms -count 3 .`，接入外部原件前，三次约 3.19 至 3.21 毫秒，每次分配约 2.94 MB、663 至 664 次。新增归档前的文件大小核对后，数据库内联样本在浏览器回归期间复测约 3.35 至 3.49 毫秒、698 至 699 次分配。中位数由 2939172 B/op 增至 2940047 B/op。查询仍为一条 SQL，增加读取 16 个文件大小值。这里记录的是累计分配量，不能用来推断进程峰值。真实 PNG 的解压路径、原图字节和空目录由[浏览器场景](../../cms/tests/content.spec.ts)另验。

### 外部文本与原件存储

[外部文本测试](../../cms_test.go) 在 SQLite、PostgreSQL 和 MySQL 核对了写入引用、等值过滤、批量修改、upsert、返回值加载、缺键回滚和元数据。只有选择原件才调用加载器。普通查询与直接返回变更行的路径都按去重后的引用加载。

[S3 隔离环境](../cms.md#s3-原件存储) 使用 Versity Gateway 1.12.0 和本机临时目录。独立 SQL 校验记录中的数据 URL 摘要，再按数据库命名空间、租户摘要和内容摘要定位文件，逐字节检查对象。这里验证的是 S3 兼容协议及本地 POSIX 存储，未覆盖云端 IAM、版本控制、读写延迟或其他供应商的一致性。

| [故障和读取测试](../../examples/cms/objects_test.go) | 核验结果 |
|---|---|
| 元数据列表、跨租户查询、混合租户 ZIP、已撤销分享 | 原件 GET 为零 |
| 详情重复别名、同内容两行、同内容两行的 ZIP | 每个操作各一次原件 GET |
| 拒绝 PUT 或 GET | 写入未生效且可以复用分片，读取失败不会返回引用 |
| 延迟外键导致数据库提交失败 | 恢复后仍可读旧版本。回收失败保留待清理对象，再次回收后只剩引用对象 |
| 一条连接写入，另一条连接回收 | 三库各复测两次，提交后新对象可读，删除最后引用并回收后不可读 |

另做 SQLite 进程中断实验。将本机 CMS 通过临时反向代理连到隔离桶。写入 3 字节旧文件后发起同大小替换。代理收到第二次 PUT 成功响应时，在转发响应前对示例宿主执行 SIGKILL。磁盘原件数由 1 增至 2。重新启动同一数据库后，对象数恢复为 1，原件仍为旧内容，上传偏移和配额用量均为 3 字节。复用已暂存分片提交后得到新内容。此项为手动实验，常规脚本用延迟外键覆盖提交失败。

### 上传状态与存储配额

[BenchmarkUploadStatus](../../examples/cms/uploads_test.go) 在 SQLite 内存库内放入两个租户和一份已上传首片的记录。调用上传状态动作，包含账号摘要计算与数据库读取，不含 HTTP、GraphQL 解析和序列化。使用 `go -C examples/cms test -run '^$' -bench '^BenchmarkUploadStatus$' -benchtime=500ms -count=3 .`，取三次采样各列中位数。基线通过 Go overlay 仅换回原偏移查询和返回值，仍保留两条租户记录。

| 查询 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| 只查续传位置 | 6073 | 1883 | 37 |
| 加租户限额和用量，调用时拼接 SQL | 14061 | 2284 | 45 |
| 注册时构建相同 SQL | 12717 | 2123 | 44 |

三种实现均执行一条 SQL。配额增加一次主键关联，上传状态只在每份文件开始或续传时查询。浏览器回归与基准同时运行，不能将耗时差直接外推到其他数据库。

[独立连接测试](../../examples/cms/uploads_test.go) 使用两个数据库连接。先同时插入同一租户、同一上传标识的 1 字节文件，仅一笔成功。再换标识插入相同内容，成功创建第二份。两条记录争用 3 字节配额，同时尝试各自增长到 2 字节。SQLite 执行 5 次，PostgreSQL 和 MySQL 各执行一次，每次均仅提交一笔替换，计量与独立汇总均为 3，活动记录保留两次创建和一次修改。该测试覆盖已保存文件的事务限额。临时上传和对象回收分别见双进程测试与 `TestObjectSweep`。

### 文件版本冲突与回执恢复

[写入路径测试](../../cms_test.go) 的 `TestDerivedWritePaths` 用事务内计数器核对受管文本输入，回调本身不访问数据库。版本条件没有匹配行时只执行一次选键查询，解析次数为零。匹配两行、返回标量主键时，输入只解析一次。SQLite 与 PostgreSQL 各执行一次选键和一次带 `RETURNING` 的更新，MySQL 执行一次选键、一次更新和一次回读。批量修改缺失目标时整批失败，解析次数为零。实际文件替换还有鉴权、分片读取、清理和对象存储开销。

[并发替换测试](../../examples/cms/objects_test.go) 的 `TestAssetReplace` 在同一连接池上构建两个独立引擎并发提交同一版本的两个替换。内联模式三库各执行三轮，S3 模式三库均运行。独立 SQL 对照文件内容引用、摘要、租户用量和活动次数。仅一笔提交，另一笔返回空列表，未发布冲突对象，随后使用新版本摘要和原分片重试成功。该测试不覆盖不同进程、网络分区或并发删除。

[浏览器测试](../../cms/tests/content.spec.ts) 分别在服务提交后和请求送达前模拟断网。刷新后恢复的是当前标签页待核对的请求标识。模拟首次核对断网后手动重查并打开文件，只有一次分片写入和一次创建。未送达的请求不会显示为成功，切换账号后不再发出旧回执查询。

### 双进程上传

[Playwright 用例](../../cms/tests/content.spec.ts) 在已经初始化的隔离库上用相同构建产物启动第二个独立的 CMS 进程。两端有各自的 HTTP 服务和连接池。PostgreSQL 修复前曾在已有 7 份上传时让两个首片同时提交，独立 SQL 查到 9 份。修复后，同一账号竞争最后一个名额只允许一笔提交，取消一份后另一笔可以重试。重复首片、重复末片和并发消费同一份分片也各只有一个成功。测试还核对并发替换、旧版本重试、取消与最后一片竞争后的对象字节、分片总量、悬空记录和租户配额。三库内联模式下另用 `--repeat-each=3` 各重复三次该用例，9 次均通过。测试使用数据库默认隔离级别，未验证自定义事务隔离配置。

[BenchmarkUploadAdmission](../../examples/cms/uploads_test.go) 在 Apple M1 Max、Go 1.27.4 下测量开始事务、申请一个空闲名额并回滚。每组执行 `-benchtime=500ms -count=3`，取各列中位数。对照通过 Go overlay 只跳过首次上传的父行锁。SQLite 使用临时文件，PostgreSQL 18 和 MySQL 8.4.2 使用回环地址的隔离容器。未包含鉴权、分片载荷和 HTTP。浏览器回归在同机运行，耗时受负载影响。

| 数据库 | 对照 ms/op | 当前 ms/op | 当前 B/op | 当前 allocs/op |
|---|---:|---:|---:|---:|
| SQLite | 0.305 | 0.301 | 2553 | 57 |
| PostgreSQL | 1.474 | 2.252 | 3435 | 76 |
| MySQL | 2.362 | 3.213 | 2416 | 58 |

SQLite 已在事务开始时取得写锁。PostgreSQL 和 MySQL 的首片增加一次按主键锁定父行的往返。后续每片仍为条件更新与插入各一次。提交合并在原查询上加行锁，不额外读取一次文件。

浏览器本地上传用 `hash-wasm` 按需加载 SHA-256，构建产物约 6.81 kB gzip。Chromium 149.0.7827.55 使用同一份 8 MiB 随机文件，预热后交替执行 7 次。仅测摘要与编码时间，逐片校验输出，不计比较和网络。原整文件 data URL 加 Web Crypto 中位数 34.2 ms，流式摘要和逐片编码 46.9 ms。本机观测到最大流块 2 MiB，浏览器自行决定流块大小。端到端测试确认 43 次编码中每次输入最多 192 KiB。此改动减少整文件副本，增加本地计算时间，未测整个进程的峰值内存。

### 分片合并基准

[BenchmarkUploadResolve](../../examples/cms/uploads_test.go) 使用 SQLite 内存库、单连接和固定种子的 384 × 384 PNG，旧版按 46080 字节分为 10 片，当前按 192 KiB 分为 3 片。每次在事务内读出所有分片，核对 SHA-256 并执行级联删除，逐字节比较数据 URL，然后回滚以复用样本。不计图片生成、网络、GraphQL 和缩略图计算。

同机执行 `go -C examples/cms test -run '^$' -bench UploadResolve -benchtime=500ms -count=3 .`，取每列三次采样的中位数。各版的数据库操作均为一次有序读取和一次删除。当前实现直接读取二进制分片，更新摘要时同步编码到预分配的输出。

| 实现 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| 拼接后整图解码校验 | 1059038 | 4378246 | 110 |
| 逐片校验并预分配 | 716399 | 1347396 | 110 |
| 逐片校验并识别首片 MIME 类型 | 699130 | 1347257 | 109 |
| 192 KiB，文本分片及分块解码 | 669781 | 1486365 | 88 |
| 192 KiB，二进制分片 | 683630 | 1053443 | 88 |

在同为 192 KiB 的样本中，二进制分片使合并时的累计分配字节数减少约 29%，分配次数相同。暂存载荷从 Base64 改为原始字节，减少约四分之一，未计入数据库索引和行开销。多轮采样时机器负载不同，耗时仅供本机对照。
