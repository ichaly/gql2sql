# Directus 功能对照

[开发计划](README.md) · [CMS 验收](21-cms.md) · [浏览器回归](../../tests/cms/content.spec.ts)

对照 [Directus API 参考](https://directus.com/docs/api) 与 [官方规范包](https://www.npmjs.com/package/@directus/openapi/v/0.4.0)。基线固定为 `@directus/openapi@0.4.0` 内的 `dist/oas.json`，版本 11.17.4。按 `paths` 下各操作的首个标签分组，保留所有 247 个不同的 operationId，共 34 组。保留路径中的零宽字符以区分单条与多条。以下操作标识用于追踪行为，客户端统一调用 GraphQL。

## 验收口径

本页保留已有证据，供[引擎里程碑](README.md#当前目标与验收)按需选取业务样例。2026-12-17 起不再逐项追赶 Directus，未覆盖的业务操作不阻塞引擎交付。

对齐 Directus 的目的是检验和完善 gql2sql。每个场景分别核对项目提供的通用能力、独立测试和示例交互。只在 CMS 内写死相同行为不能算引擎已支持。

每项核对调用者、输入、可见结果、持久化、副作用、拒绝和回滚场景。只对本次选取的样例给出验收结论。同组存在功能不等于全部操作达标。控制台负责建模和引擎配置，CMS 负责内容和业务管理。涉及第三方服务的流程独立验证，不能把模拟返回记为在线对接完成。

面板交互参照 [Directus 11.17.4 仪表盘](https://github.com/directus/directus/blob/v11.17.4/app/src/modules/insights/routes/dashboard.vue)。示例用 grid-layout-plus 管理拖动与缩放，位置和尺寸由示例表保存。复制使用[一层关联新增](14-mutation.md#一次创建父记录和子记录)。引擎处理通用关联写入、批量修改、授权和事务。

文件模块对照 [Directus 11.17.4 文件导航](https://github.com/directus/directus/blob/v11.17.4/app/src/views/private/components/files-navigation.vue)、[筛选条件](https://github.com/directus/directus/blob/v11.17.4/app/src/utils/get-folder-filter.ts)与[列表操作](https://github.com/directus/directus/blob/v11.17.4/app/src/modules/files/routes/collection.vue)。根目录与全部文件分开，目录内仅列出直接文件。「我的文件」按当前账号筛选，「最近上传」按五天前的排他下界筛选。文件查询、计数和订阅共享条件。[侧栏节点菜单](https://github.com/directus/directus/blob/v11.17.4/app/src/views/private/components/files-navigation-folder.vue#L184-L214)的改名、移动、下载与删除已接入。删除对照[保留内容和递归删除](https://github.com/directus/directus/blob/v11.17.4/app/src/utils/delete-folder.ts)。上级路径随深链接展开。文件夹列表支持跨目录批量移动。[媒体库混合选择与删除](22-compatibility.md#媒体混选)已接入。上游[文件列表](https://github.com/directus/directus/blob/v11.17.4/app/src/modules/files/routes/collection.vue#L447-L580)在目录被选中时隐藏文件专用操作。

[Directus 目录路径生成](https://github.com/directus/directus/blob/v11.17.4/api/src/services/folders.ts#L73-L98)在同一上级内对路径段[追加序号](https://github.com/directus/directus/blob/v11.17.4/api/src/services/assets/name-deduper.ts#L8-L32)。[目录表](https://github.com/directus/directus/blob/v11.17.4/api/src/database/seeds/06-folders.yaml)允许重名，[目录测试](https://github.com/directus/directus/blob/v11.17.4/api/src/services/folders.test.ts#L97-L126)覆盖同级重名。[示例](22-compatibility.md#同名目录与打包路径)已放开重名。与上游[文件打包](https://github.com/directus/directus/blob/v11.17.4/api/src/services/assets.ts#L76-L149)仍有差异，示例按实际输出目录统一处理文件与目录名称，忽略大小写，并按识别出的媒体类型确定扩展名。

涉及交互的样例可配合 [内容指南](https://directus.com/docs/guides/content/explore) 逐页验证布局、过滤组、预览、协同编辑、快捷键、多语言与移动端。系统翻译字符串、内容译本与界面语言分开验收。[命名版本](https://directus.com/docs/guides/content/content-versioning) 与审计快照分开验收。

| 分组 | 操作数 | 当前范围及待验收项 |
|---|---:|---|
| AI | 3 | [历史对照](#ai-操作与有限事件流)，三项均未计入通过，现已移除 |
| Access | 8 | [账号和角色多策略绑定](21-cms.md#账号和角色策略)、继承、并发替换和[账号与角色混选](21-cms.md#批量关联)，已支持[规则标识和排序](#访问规则的持久化差异)，支持跨主体分页、按 UUID 转移和撤销，已支持显式公开读写与无角色账号授权，已接入写后选集回读 |
| Activity | 2 | 八类内容的增改删活动流、按历史分类筛选商品活动、按当前权限导航及文章和译本快照。记录操作者以及管理员可见的对端地址、客户端和请求来源。详情按当前权限显示前后值，含商品标签集合替换及[商品和标签双向删除快照](21-cms.md#删除标签的关联历史)。已核对[外部商品标签写入](21-cms.md#外部关联变更)。缺其余集合和其他关联 |
| Assets | 3 | 按版本分段下载原件、缩略图、焦点裁剪、租户 PNG/JPEG 预设、混合文件与目录 ZIP 下载，缺变换链、格式协商和大文件流式下载 |
| Authentication | 7 | 邮箱登录、动态码、注销、轮换、本机 SMTP 找回，缺自定义重置链接、独立刷新凭证和第三方登录 |
| Collections | 5 | 表发现、显式登记只读 SQL 视图与配置控制台，缺集合建模全流程 |
| Comments | 8 | 文章评论、[按原文范围读取和写入](22-compatibility.md#关联写入与原文范围)、本人修改和删除，缺通用集合、提及与富文本 |
| Dashboards | 8 | 创建、重命名、删除仪表盘，支持多列乘积总和及分组排序，可复制仪表盘及可见面板布局，支持全团队、编辑团队或指定账号与角色共享与[批量新建、共享和删除](../cms.md#批量管理仪表盘)，支持按条件操作与逐项编辑，指定账号和角色可批量调整，半选项保留原值 |
| Deployments | 15 | 待实现或逐项核验 |
| Extensions | 7 | [已安装扩展、包状态、缺失配置和市场搜索](#扩展管理)已接入。已支持市场包安装、原版本重装和卸载。已接入不申请权限的独立沙箱操作，其他运行时待实现 |
| Fields | 7 | 字段发现、控件、授权、JSON 顶层整数和字符串键、文本及整数数组、只读计算字段，缺字段建模全流程 |
| Files | 12 | 按内容识别文件、分片上传、缩略图、格式与尺寸提取、编辑、标签交集及包含筛选、商品封面、下载、逐个提交的多文件队列、租户配额和 [S3 原件存储](../cms.md#s3-原件存储)、[从网址导入](../cms.md#从网址导入)，缺超大文件流式处理 |
| Flows | 10 | 文章审批事件、[手动触发](#文章手动触发)、启停和成功日志，已支持多集合和空选择，缺异步、定时触发与重试 |
| Folders | 8 | 侧栏操作、深链接导航、下级双向分页、移动防环、新建文件夹并批量移入媒体、删除时保留内容或删除整棵子树，允许同名，支持逐项和[按条件跨页改名、移动和删除](../cms.md#按条件管理文件夹) |
| Items | 10 | 通用表操作、[单值关联排序与视图恢复](22-compatibility.md#关联路径与查询文档)、导入导出、日历、列表、卡片、分页看板、状态流转和 PostgreSQL 全文检索，已支持[租户单例](#租户单例)，缺地图 |
| MCP | 2 | 待实现或逐项核验 |
| Metrics | 1 | 待实现或逐项核验 |
| Notifications | 8 | 审批动作通知、接收人隔离、[收件箱归档与恢复](#通知收件箱)，[手动发送](#手动通知)，[文章评论提及](#评论提及)和[来源定位](#评论定位)，[邮件偏好](#邮件通知)、[双语邮件](#邮件模板与重启恢复)和[补货提醒](#补货提醒)，仍缺完整品牌模板等 |
| Operations | 8 | [入口与成功、失败分支](#流程操作)、执行路径、指定角色通知，按键引用沙箱结果、文章状态触发数据和账号投影，缺其他触发器及外部服务操作 |
| Panels | 8 | 复制面板、跨仪表盘移动、条件筛选、[分组排名](../cms.md#分组排名)、[去重聚合](../cms.md#去重指标)和聚合指标，支持拖放与缩放、按分钟、小时、日、周、月、季度和年展示[时间序列](#时间序列外观与计数)，计数与求和可在最近 20 期内补零，支持按所选时区计算固定区间和滚动天数，转换边界预算内支持单边或不限日期，缺更多图表类型 |
| Permissions | 10 | [数据源只读](19-permission.md#h03)、操作、行列、租户、分区读取约束和属性预设，已提供账号权限概览与[单条修改、关联替换与删除验权](19-permission.md#关联替换权限)、[状态动作验权](19-permission.md#单条状态动作)，支持按角色、集合与字段动态限制访问、写入与聚合，已支持[商品分类和评论作者范围](../cms.md#行范围)，已支持按策略授予集合操作和[字段权限](19-permission.md#按操作授权字段)，支持[商品分类与文章分类、作者组合授权和自动预设](19-permission.md#整数集合行条件)、[译文和评论继承原文范围](22-compatibility.md#关联写入与原文范围)，[新增默认值](../cms.md#新增默认值)已覆盖库存、三类文本字段和商品及文章的分类，缺通用条件编辑、任意字段预设、完整关联权限和独立的只写验收 |
| Policies | 8 | [策略管理](../cms.md#访问策略)、暂停与集合操作合并，缺 IP 范围、强制双因素及独立后台访问开关 |
| Presets | 8 | 个人、角色和团队视图、[保存视图分页](#保存视图分页)、[批量管理](#批量管理视图)、多列排序、版本校验和默认值优先级，缺完整布局参数 |
| Relations | 6 | 关联读写、[跨页成员编辑及并发冲突保护](22-compatibility.md#graphjin-对照)、[反向引用翻页和详情跳转](../cms.md#查看引用)，缺关系建模全流程 |
| Revisions | 2 | 历史列表和载入，可撤销单次商品标签变更，也可一次还原同一商品活动中的普通字段、分类和规格。支持同次突变内多件商品的多次字段更新与标签替换联合撤销。文章与译文可按指定版本恢复，缺满页活动组与其他集合的完整关联恢复 |
| Roles | 8 | [角色树](../cms.md#角色管理)、账号分配与[角色限制](../cms.md#角色限制)，已支持多策略绑定，缺角色改名和完整批量管理 |
| Schema | 3 | [物理表快照、差异和应用](22-compatibility.md#物理结构迁移)已在三库验证。未覆盖系统字段、界面元数据、文件导入导出和交互式范围选择 |
| Server | 5 | 自省、[存活和服务状态](#服务状态)有专项，服务信息部分覆盖，指标与规范导出仍需逐项核对 |
| Settings | 2 | [站点设置与登录页](#公开站点设置)按租户读写，完整设置项与权限仍需逐项核验 |
| Shares | 10 | 文章、商品和文件分享，含明细、密码、时限、次数和撤销。已复核所有者继承权限，缺访客角色分配、关联范围及批量创建与更新 |
| Translations | 8 | [系统翻译](../cms.md#系统翻译)独立管理，支持集合标题和[字段译名](#字段译名)，[内容语言](../cms.md#内容语言)支持按租户维护和跨会话刷新，已支持逐行批改，界面语言扩展待核对 |
| Users | 18 | [邮件邀请](../cms.md#邮件邀请)、角色和状态管理、双因素认证、[个人资料](../cms.md#个人资料)的姓、名、职务、所在地、简介和媒体库头像、[账号语言](../cms.md#账号语言)、[上次页面](../cms.md#恢复上次页面)、[自助注册](../cms.md#自助注册)，缺其他偏好和第三方登录 |
| Utilities | 8 | CSV、[手动排序](#手动排序)和已登记字段的版本恢复，其余工具待逐项验收 |
| Versions | 11 | 文章命名版本、标题正文差异、冲突检查及合并，缺关系版本与批量版本 |

### AI 操作与有限事件流

> 以下生成协议、附件、对话和审批交互是 `81d7c70` 及之前的历史记录。当前版本已移除 AI 模块和界面。库存判定协议仅在本地测试中模拟。

11.17.4 操作清单要求启用 AI 且具有应用访问权限。三项均未计入通过。已有的订阅判定仅验证固定输出协议。

| 上游操作 | 项目验收目标 |
|---|---|
| aiChat · POST /ai/chat | 选择 OpenAI、Anthropic、Google 或 OpenAI 兼容提供商和模型，提交非空消息、工具及上下文，核对工具审批、结果与有序增量输出 |
| aiObject · POST /ai/object | 同四类提供商。提交提示和 JSON Schema Draft 7，校验可选令牌上限至少 256，核对分段文本和最终对象 |
| aiFileUpload · POST /ai/files | 前三类提供商，文件上限 50 MB。核对文件引用、归属及后续消息使用 |

上游路径仅作追溯。项目由可选扩展注册 GraphQL 突变启动一次任务，查询和订阅只读取已授权的事件列表。引擎负责通用游标推进和正常结束。测试需覆盖连续相同内容、隐藏游标、终帧后重连、权限撤销和取消，确认刷新与重连不会再次调用提供商。宿主负责开关、业务授权与模型配置，CMS 示例验证中英文交互。

#### 模型附件

2026-12-17，对照 11.17.4 的[上传入口](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/files/controllers/upload.ts)、[类型清单](https://github.com/directus/directus/blob/v11.17.4/packages/ai/src/files.ts)及[消息转换](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/lib/transform-file-parts.ts)。项目对外用[GraphQL 文件引用](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/docs/cms.md#媒体库-pdf)，不公开提供商凭证或远端文件 ID。

- [可选模块测试](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/extensions/ai/files_test.go)以本地 TLS 服务核对三家上传协议、中文文件名、九种允许类型的规则、50 MiB 边界、取消和错误回执。工具返回后权限失效时仅一次模型请求。
- [TestAIFile](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_file_test.go) 三库竞态 3/3。单连接跑分片上传、媒体入库、生成引用、对话及订阅。严格验证跨租户、其他账号、原始远端编号、错误版本、撤权和替换原件。独立 SQL 核对持久事件只含提示、普通文本与空错误正文。模拟提供商各收到一次上传和对话。
- 隔离构建将测试宿主的文件与模型请求指向回环模拟服务。三库双存储浏览器专项 30/30，原生成、对话、工具、上下文 24/24，新增 PDF 交互 6/6。核对真实自省、中英文选择、选中时零上传、发送时一次上传、消息形状、下一轮无附件。模拟传输只在临时构建中使用，不进入生产配置。仓库保留 Go 正反例和兼容端点的自省及界面负例。
- BenchmarkFileUpload 在 M1 Max 上每组 400 ms × 3，1 KiB、8 MiB 两组中位数分别为 40,386、39,058 B/op，均 82 次分配。用 Go overlay 将 multipart 改成预先缓冲，复验相同上传内容后测得 6,975、8,432,652 B/op 和 79、88 次分配。流式拼接减少大文件副本，小文件有固定开销。只测已在内存的字节组装并消费请求体，不含数据库读取、Base64 解码和网络传输。
- [多份模型附件](#多份模型附件)已接入 PDF。仍缺其他提供商的消息转换、其他媒体交互、真实提供商联调和远端生命周期验证。aiFileUpload 完整操作新增 0。

#### 多份模型附件

固定版[消息转换](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/lib/transform-file-parts.ts)按输入顺序转换文件编号，缺少编号的部分会被过滤。项目采用整组校验，防止模型漏看部分原件后继续作答。沿用工作台每轮十项的数量上限，PDF 引用与页面上下文分别计数。aiChat 只接受 files 列表参数，移除原 file 参数。每个引用来自一次独立的 aiFileUpload，远端已接收的上传不能由本地事务回滚。

- [通用 AI 适配](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/extensions/ai/files_test.go)按顺序检查单文件和十文件，空组、十一项、重复及非法引用均不访问模型。工具返回后再次检查权限，撤权后不发第二次请求。
- [宿主](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_file_test.go)使用本地 TLS 服务和单连接。逐项核对上传字节、账号与租户隔离、原始远端编号、重复引用、旧参数、文件替换、撤权与订阅事件。独立 SQL 核对持久化事件正文。使用真实自省重建客户端验证上传和对话文档，旧参数被拒。
- [浏览器](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/docs/spec/21-cms.md#模型多文件)专项在三库、内联和本地 S3 共 90/90，其中新增 6。核对逆序选择、失败重试、下一轮无附件、上传中关闭对话、真实自省和分段读取回归。使用回环模拟模型，不计在线提供商验收。

本批三库双存储先跑 15 项专项和其余 195 项，随后[主键续页](22-compatibility.md#原始主键与游标文本)修复后新增商品双向分页，复测保存视图和仪表盘跨页。按 Playwright 清单逐项去重，每个环境 211/211，合计 1,266/1,266。宿主附件专项在三库检查两个附件中仅一个仍可读时整组拒绝。

#### 模型附件发送前复核

2026-12-17，[示例宿主](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_file.go) 在读取指定版本 PDF 后，发送给模型提供商之前，对完整 data URL 计算 SHA-256，检查类型与大小。复用消息发送时的校验，再认证原调用者，按当前 get 权限和主键、版本读取 id、fileVersion、mimeType，核对精确版本和 PDF 类型，不再读取原件。已有引用继续整组校验。该检查覆盖读取期间发生的变化，不能撤回提供商已经收到的数据。

[宿主专项](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_file_test.go) 三库竞态 6/6。TestAIFile 确认撤权、版本替换和内联内容与版本不一致时没有上传请求，正常上传两次、可用对话两次。TestAIFileTransfer 用 MinIO 客户端访问回环 HTTP 测试对象服务，发出 PDF 头后分别截断、等长改写、取消和替换数据库版本，四次都返回错误且模型请求累计为零。完整读取后只上传一次。另用真实浏览器和本地 S3 核对多附件顺序及重试。没有调用在线模型。

同机 Apple M1 Max、SQLite 内联、单连接、Go 1.27.4。临时 overlay 对 6969a9f、直接计算摘要和最终实现各测三轮，每轮三次上传。回环适配核对 multipart 原件 SHA-256、大小和次数。下表为各指标中位数，累计分配不代表峰值。额外开销包含发送前重新认证、一次元数据查询和摘要校验。其他验证并行，耗时仅供参考。

| 样本 | 原版耗时 / 分配 | 直接校验耗时 / 分配 | 分块校验耗时 / 分配 |
|---|---:|---:|---:|
| 128 KiB | 1.29 ms / 437,965 B | 1.79 ms / 629,418 B | 1.70 ms / 448,608 B |
| 8 MiB | 19.00 ms / 19,746,184 B | 27.85 ms / 30,976,784 B | 26.44 ms / 19,755,517 B |

超过 32 KiB 的字符串按固定缓冲区计算同一摘要，避免再复制整份编码。字节切片不分块。TestDigestBoundaries 与标准库逐字节对照，含正好一块、跨块、多块及拆开多字节字符的情况。此处仅优化摘要分配，文件读取与解码仍会留存整份数据，当时宿主上限为 8 MiB。

#### 附件读取实验

2026-12-17，Apple M1 Max、本地 SQLite 内联存储、单连接、编辑者读取。临时 Go overlay 每组 3 次上传 × 3 轮，取中位数。回环传输适配检查每个 multipart 文件的字节数和 SHA-256，并断言每次调用恰好投递一份。下表为每次累计分配，不表示峰值内存。没有请求外部模型。

| 8 MiB PDF 样本 | 每次耗时 | 每次分配字节 |
|---|---:|---:|
| 当前 aiFileUpload 整份读取并解码 | 19.30 ms | 19,713,693 |
| 11 次 assetChunk 查询后拼入预分配缓冲区 | 104.06 ms | 19,883,424 |
| 保留整份编码，首次遍历校验后再流式解码外发 | 38.79 ms | 11,542,376 |

128 KiB 样本三者分别为 1.39、0.90 和 1.50 ms。分段和二次解码均为实验，未合入生产。前者在大文件上增加查询和授权次数，后者减少分配但重复解码。当时宿主上限为 8 MiB。

2026-12-17，同机临时 Go overlay 补测本地独立 S3。仅对照一次 GET 至获得已验证 PDF 字节的过程。每组 6 次 × 3 轮，中位数，和其他回归并行，耗时仅供参考。实验预分配实际长度加一字节，检查长度和类型，再把 data URL 头与增量 Base64 编码送入 SHA-256，与原对象键比较。逐字节比对原件，另外拒绝截断、超长、等长改写、错误文件头和已取消的上下文。

| PDF | 当前读取后解码 | 原始字节实验 | 每次累计分配变化 |
|---|---:|---:|---:|
| 128 KiB | 1.05 ms | 1.66 ms | 580,602 → 166,998 B |
| 8 MiB | 29.56 ms | 15.53 ms | 30,873,596 → 8,450,758 B |

该实验没有经过 GraphQL 授权、版本复核或模型上传。小文件未表现出稳定耗时收益。[现有路径](#模型附件发送前复核)已验证这些失败场景。候选原始字节路径仍需通过同一组验证。

#### 结构化生成进度

[Directus 表单工具](https://github.com/directus/directus/blob/v11.17.4/app/src/components/v-form/composables/use-ai-tools.ts)按当前表单可见字段和输入结构定义操作。项目[工作台](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ui/src/AiDraft.vue)从自省发现可用的突变与订阅，提取当前表单的可编辑文本字段，显式预览、重新生成、停止和应用。未接入读取表单原值的工具、非文本字段和协作工具调用。

[协议专项](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/extensions/ai/object_test.go)八个流分支核对正常片段、超出浮点安全整数范围的精确约束、多余属性、结构不匹配、截断、缺少终止标记、无正常停止原因、重复属性。另一个独立用例对照[上游对象限定](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/utils/add-additional-properties-to-json-schema.ts)，验证数组、联合类型、definitions 和 $defs 中的对象同样拒绝额外属性，保留示例中的字面值。另验证无效结构、外部引用、过低令牌上限和回调失败。[CMS 宿主](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_test.go)临时三库竞态 3/3，关闭时无公开字段，开启后只允许本人读取和取消。两次启动共两次模型请求，重复启动、读取、重连和拒绝不额外发起请求。使用本机 TLS 模拟 Chat Completions 服务，未连接在线提供商。

[工作台用例](../../tests/cms/content.spec.ts)由第二个实例连接同一临时库，用本地模型服务核对原有标题未外发，提示及字段准确。中文预览与应用后独立 SQL 校验文章没有自动保存，停止后校验取消终态和任务组释放，再切到英文检查入口与空提示。GraphQL.js 从示例宿主自省重建 schema，校验[四个示例操作](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/docs/cms.md#ai-填写)。仍需验证提供商差异、工具交互和附件等，官方完整操作新增 0。

#### 多轮对话

[工作台](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ui/src/AiChat.vue)通过自省决定入口，复用表单的事件订阅与取消。中英文界面可以新建与选择对话、读取更早的轮次、停止、重连和确认删除。上游 chat 接受消息数组。项目仅接收本次非空提示，由宿主恢复本人历史，避免提交未经授权的历史消息。提示和最近 20 轮成功问答会发给模型。账号与租户隔离、三个对话的上限及按轮分页见[通用任务](22-compatibility.md#多轮历史与隔离)。

[宿主专项](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_test.go)三库聊天和表单竞态 6/6。本机 TLS 模拟服务核对提交内容，跨实例查询与订阅逐条对照，未连接在线模型。GraphQL.js 从自省重建 schema 校验[八个示例操作](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/docs/cms.md#ai-填写)。[浏览器](../../tests/cms/content.spec.ts)在输出中途关闭后恢复，刷新后用英文继续第二轮，确认删除。两次提问恰好两次模型调用。

2026-12-17，SQLite、PostgreSQL 18、MySQL 8.4.2 各跑内联和本地 S3 两组 Chromium，六组各 206/206，合计 1,236/1,236。逐组核对上一批 205 项名称和顺序，原项回退 0，每组新增一个 AI 助手场景。根模块、gateway、独立 ai 模块与示例宿主的测试、竞态、vet、构建通过，工作台类型检查和构建通过。

#### 库存工具与审批

[审批续跑与自动写入](22-compatibility.md#审批续跑与自动写入)使用本地测试宿主复核事务，未增加公开模型写工具或 Directus 完整操作。

[Directus 工具转换](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/utils/chat-request-tool-to-ai-sdk-tool.ts)按名称查内置工具，未指定时默认 ask，always 无需逐次确认。自定义定义仅提供结构，由客户端执行。[流式对话](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/lib/create-ui-stream.ts)限制 10 步。项目中 [ai.Tool](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/extensions/ai/tools.go) 绑定宿主回调，使用同一 Draft 7 校验路径。示例仅允许自省中声明的 stockTool，默认 disabled，不向模型发布工具。启用后可逐次询问或仅本轮允许。客户端不能提供任意执行地址或 GraphQL 文档。

[宿主](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ai_test.go)三库竞态 9/9，覆盖结构化生成、多轮聊天和库存查询。两个引擎共享专用游标密钥，每页一行读回 run、asking、approved、action、result。真实 GraphQL 拒绝其他账号和重复决定，库存查询在执行时重验账号、所属租户、行与字段。已确认另一租户商品只返回空列表、归属不匹配拒绝。追加撤回库存字段权限的专项 3/3，未重复累计。自省重建后由 GraphQL.js 校验[九个示例操作](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/docs/cms.md#ai-填写)。

[工作台](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ui/src/AiChat.vue)刷新后从未决事件恢复确认，允许一次后复核发送给本地模型的商品编号和库存与独立 SQL 一致。下一轮默认关闭，再选择询问并拒绝时仅回传拒绝消息。浏览器在隔离模型服务上验证，未向在线提供商发送请求。

2026-12-17，SQLite、PostgreSQL 18、MySQL 8.4.2 的内联与本地 S3 六组 Chromium 各 207/207，共 1,242/1,242。逐组核对上批 206 个名称与顺序，原用例回退 0，每组新增一个工具审批场景。完整矩阵使用扫描优化前的宿主。优化后对六组重跑表单、多轮和工具专项共 18/18，未重复累加。根模块、gateway、独立 ai 模块、CMS 宿主的测试、竞态、vet 和构建通过。工作台构建和类型检查通过。Directus 官方完整操作新增 0。

#### 单轮上下文

固定版 [ChatRequest](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/models/chat-request.ts) 接受页面及最多十项附件。[格式化逻辑](https://github.com/directus/directus/blob/v11.17.4/api/src/ai/chat/utils/format-context.ts)将记录、可视元素或提示上下文追加到系统消息。项目采用[可自省引用](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/docs/cms.md#附上上下文)。页面路径由集合和可选主键生成，记录由服务端按当次权限读取。用户输入与快照留在本轮用户消息中，避免将客户端内容提升为系统指令。下一轮仅回放问答，回复本身可能含引用数据。

[工作台](https://gitee.com/ichaly/gql2sql/blob/81d7c707d92d380e7f4f343e174fd6261c18c21a/examples/cms/ui/src/AiContext.vue)根据 AiAttachment 自省与可读字段交集展示选项，复用关联选择器。中英文用例核对页面、移除提示、元素标识、库存与独立 SQL、下一轮消息全文。新建页仅提供集合，不传 ~new。刷新后待办按任务编号定位到原对话。宿主生成、聊天、工具、上下文三库竞态 12/12，真实自省重建后检查示例文档及变量。本地模型仅用于验证请求与回复协议。

[BenchmarkReferences](../../references_test.go) 在 Apple M1 Max 上按倒序读取十个不同编号，统一选择 name，先逐条核对编号与名称。每组 500 ms，与浏览器并行。对比十次单条调用和一次批量调用，仅统计引用读取，三库均从 10 条 SQL 减至 1 条。不同字段组合、页面主键和宿主身份复核另计。

| 数据库 | 耗时 ms/op | B/op | 分配次数/op |
|---|---|---|---|
| SQLite | 0.482 → 0.095 | 144796 → 29217 | 2301 → 399 |
| PostgreSQL 18 | 8.744 → 0.728 | 147812 → 29470 | 2321 → 411 |
| MySQL 8.4.2 | 9.922 → 1.254 | 146078 → 29974 | 2329 → 419 |

2026-12-17，六组 Chromium 合并 1,248/1,248。逐组核对原有 207 个名称和顺序，每组新增单轮上下文一例。首次 MySQL 内联 202/208，仪表盘六例失败，首次失败与重建静态资源重叠，未证实因果。固定目录后相关两例和该组 208/208 通过。其他五组各 208/208。完整矩阵使用新增待办按钮前的前端。待办版在隔离目录跑六组生成、对话、审批和上下文 24/24。修正新建页面编号后另跑上下文 6/6，不重复累计。后续为未初始化的 Completion 增加错误返回，独立 ai 模块及宿主测试、竞态、vet 和构建通过。

待补可视区域框选、提示模板参数与示例消息、其他模块页面、[其余附件路径](#模型附件)、其他工具、客户端工具和真实提供商。aiChat、aiObject、aiFileUpload 均未计入完整操作。

### 生成任务阶段回归

2026-12-17，SQLite、PostgreSQL 18、MySQL 8.4.2 各自运行内联及本地 S3 两组 Chromium。六组各 205/205，共 1,230/1,230。按组逐名核对上批 204 个用例与顺序一致，每组新增 AI 填写 1 个，回退 0。内联完整回归使用事件页优化前版本，S3 完整回归包含事件页优化。后续通用模块补充嵌套对象属性限定，最终版本再跑受影响的六组 AI 浏览器专项 6/6、三库宿主 3/3 和协议模块测试、竞态、vet 与构建。重复执行不累加到完整矩阵。模型均为本地测试服务，未验证在线服务。

### 删除审计与版本恢复

Directus 11.17.4 的[删除流程](https://github.com/directus/directus/blob/v11.17.4/api/src/services/items.ts#L990-L1074)记录删除活动。[恢复流程](https://github.com/directus/directus/blob/v11.17.4/api/src/services/revisions.ts#L9-L22)先读取指定版本，拒绝缺少数据的版本，再按当前身份更新对应主键。验收 `revert` 时需核对已有记录恢复到所选版本、缺失目标、权限变化、无数据和同编号被重新使用的情况。删除后重新创建记录不属于此接口。

商品撤销一次操作只改该次涉及的字段，保留其他修改。文章和译文的版本恢复则覆盖已登记字段的完整快照，保持审批状态。商品和标签删除活动只展示同租户快照，按当前权限过滤，商品分类以删除时为准。活动来源按集合永久保留已使用的编号。三库核对同号新增拒绝、事务回滚后重试及跨集合使用相同编号。

## 时间序列外观与计数

参照 [Directus 11.17.4 时间序列面板配置](https://github.com/directus/directus/blob/v11.17.4/app/src/panels/time-series/index.ts#L316-L435)，[面板编辑器](../../examples/cms/ui/src/Insights.vue)将非默认的曲线、填充和坐标轴选项随既有 GraphQL 面板配置保存。默认平滑曲线、渐变填充、双轴可见。图表配置不进入 SQL 或指标参数。移除时间分组时删除 chart，其他筛选规则按原逻辑保留。当前尚未覆盖连续跨缺口、手动上下界、精度与完整颜色选项。

[时间序列](../../examples/cms/ui/src/TimeSeries.vue)复用 D3 的单调曲线、直线、阶梯和面积生成器。每张图只处理当前返回的最多 20 期。按真实时段间隔定位，遇到缺口断开线段与填充，保留单点。共用明细、零线和原始值提示。Insights 按需加载包在本机 Vite 构建中 gzip 约从 59 KiB 增至 64 KiB。

浏览器核对由二月、三月、四月和次年一月构成的时序，只有前三个月连接。分别检查渐变、纯色和无填充，核对坐标轴、原始点值、中英文编辑和刷新恢复。独立 SQL 核对二月记录数、面板 JSON 及移除分组后的空配置。同组以有重复分类、无分类的商品核对记录数、非空分类数和不同分类数，三个结果严格递减，指标标签来自 @columns。

## 媒体容量与中断恢复

2026-12-17，SQLite、PostgreSQL 18、MySQL 8.4.2 分别使用内联和 S3 存储。[浏览器测试](../../tests/cms/content.spec.ts)每组验证 8 MiB 与 50 MiB 原件、超出上限一个字节的拒绝，以及 50 MiB 续传取消，专项共 18/18。其余场景按名称排除专项后每组 211 项，按 Playwright 清单比对六组均为 214/214，共 1,284 项次，未重复计数。最大原件上传 267 片，下载 67 段，逐字节对照，独立 SQL 核对文件大小与版本摘要。替换只提交旧摘要，旧版本条件更新返回空列表。第 44 片写入后丢弃响应，续传从第 45 片开始，取消后临时表、分片与目标记录均为空。

Apple M1 Max，SQLite 内联，临时 Go 基准将 BenchmarkUploadResolve 换为 50 MiB 文本，计时包括事务合并、摘要验证、分片清理、整份结果比对和回滚。单次 85.7 ms，累计分配 122,356,712 B，含样本和参考值的测试进程峰值常驻内存 344,883,200 B。

[SQLite 文件分段优化](22-compatibility.md#内联文件分段读取)合入前后，均单独核对受影响的九项内联浏览器场景，含 50 MiB 回读、图片编辑、访客中途撤销及损坏数据。复验结果不重复计入矩阵。PostgreSQL 与 MySQL 的隔离库宿主专项各通过 28 项。缺少 S3 时跳过的 TestObjectSweep 随后使用本机独立网关在三库通过，SQLite 的 TestObjectLifecycle 同时通过。

同机用一份 50 MiB PDF 样本执行 aiFileUpload，回环核对 multipart 字节和摘要，一次执行 153 ms，累计分配 122,743,984 B。系统测得整个测试进程峰值常驻内存 632,520,704 B，包含建库及样本准备。这是单次观测，不能作为并发容量估算。宿主仍会完整合并和解码，浏览器仍会组装 Blob。未验证真实模型服务，Directus 完整操作新增 0。

## 分离新增与读取权限

[仅新增集合](21-cms.md#仅新增集合)覆盖只授予新增字段、禁止读取记录的投稿流程。[浏览器用例](../../tests/cms/content.spec.ts)核对提交请求和实际入库记录。[混合字段权限](21-cms.md#混合字段权限)以商品名可见、价格仅新增时可填为例，验证表单、CSV 和实时更新。

## 跨模块验收证据

[Directus 11.17.4 各类型筛选操作](https://github.com/directus/directus/blob/v11.17.4/packages/utils/shared/get-filter-operators-for-type.ts)与[示例筛选](../cms.md#筛选与排序)逐项核对。已覆盖嵌套全部、任一、整组排除、集合包含与排除、空值与非空、字面前后缀及忽略大小写的匹配。否定通过逻辑组表达。闭区间双端输入和空文本判断复用现有列条件，对照[固定版本的操作符实现](https://github.com/directus/directus/blob/v11.17.4/api/src/database/run-ast/lib/apply-query/filter/operator.ts)。字面匹配会转义通配符，Directus 对应实现直接拼接 LIKE 模式，特殊字符语义不同。列表、保存视图和仪表盘已支持逐层选择正向、反向和多对多关联路径。活动列表可按当前记录的多态分支筛选并保存视图。文件夹可按祖先或后代匹配，限制遍历层数并保存视图。内容筛选不代表权限条件或自动化条件也已对齐。

[策略写入校验](../cms.md#写入校验)已覆盖必填、数值上下限、文字长度、策略暂停和事务回滚。示例按账号合并约束。权限条件分支、跨字段组合和自定义提示仍需分别对照 Directus，保留为部分覆盖。

下面按行为关联[浏览器场景](../../tests/cms/content.spec.ts)与服务端检查，标识沿用官方规范。关联只证明列出的行为，其他输入、角色和边界仍需核验。直接 GraphQL 调用可复用同一操作，不需要额外的业务 REST 接口。

| Directus 操作 | gql2sql 入口 | 已核对的行为 | 仍需核验 |
|---|---|---|---|
| `createAccessRule`、`createAccessRules` | [访问策略](../cms.md#访问策略)的 `createAccessRules(items:)` | 账号和角色混合创建、公开规则、排序、UUID 返回顺序、冲突回滚 | 返回字段与关系已验，待核对写后回读权限不足的行为 |
| `getAccessRule`、`getAccessRules`、`deleteAccessRule`、`deleteAccessRules` | `accessRules`、`deleteAccessRules(ids:)` | 三类主体合并分页、总数与筛选计数、按规则 UUID 读取、单条及混合删除、租户和角色隔离、重复或缺失时回滚 | [跨字段搜索](21-cms.md#跨字段搜索)、按条件撤销、本表及单值关联排序与分页已接入 |
| `updateAccessRule`、`updateAccessRules` | `updateAccessRules(changes:)` | 单条和批量编辑、双向转移、原值校验、显式清空排序、保留 UUID | 已验逐条不同的修改、条件更新和关联回读，已接入本表排序与分页 |
| `updateLastUsedPageMe` | [账号偏好](../cms.md#恢复上次页面)的 `setLastPage` | 跨浏览器恢复，明确链接优先，无权集合和记录回退，SQL 核对保存值，固定令牌和撤销会话拒绝写入 | 含特殊字符的主键、关闭前未完成的写入 |
| `getMe`、`updateMe` | [个人资料](../cms.md#个人资料)使用 `accounts` 的行范围和图片关联 | 仅本人，文本和头像保存后跨浏览器回读，缩略图随详情返回，清空后 SQL 核对空值，拒绝其他租户和非图片媒体 | 资料页直接上传、裁剪、其他偏好和字段权限组合 |
| `revert` | [文章与译文的 restore 参数](../cms.md#恢复历史版本) | 按主键和归属选取快照，检查当前读写授权、并发原值及关联，核对数据库结果和历史条数 | 其他集合、多值关联、文件版本、版本树 |
| `getPermission`、`getPermissions`，单条和批量增删改 | [角色限制](../cms.md#角色限制)通过标准表操作 `restrictions` 管理 | 管理员新增、按主键读取、修改、按条件批量删除、带原值批改和冲突回滚，三库 SQL 对照。非管理员拒绝读写 | 支持自定义角色和上级角色的集合及字段限制，支持按分类和当前作者限定行，缺通用条件表达式、任意预设和独立的只写授权 |
| `getUserPermissions`、`readItemPermissions` | `cms`、`cmsItemPermissions` | 按账号汇总集合和字段，按主键检查可修改字段和删除权限，审核后重查并用 SQL 核对状态，隐藏跨租户记录 | 条件规则明细、共享权限及行列策略编辑 |
| `getDashboards`、`createDashboard`、`deleteDashboard` | `dashboards` | 新建、刷新恢复、不同租户不可见、每页 2 项时读全 3 个面板，一次提交复制仪表盘和可见面板，改名和删除副本后原面板不变，删除后独立 SQL 确认面板级联清除 | 已验证 200 个面板的配置与布局，201 个时拒绝整次复制。展示和移动仍限 50 个 |
| `createDashboards`、`updateDashboards`、`deleteDashboards` | [仪表盘批量管理](21-cms.md#仪表盘批量管理) | 多名称新增，所选仪表盘统一修改共享范围或删除，跨页选择 201 项，末组冲突整批回滚，删除面板级联 | 已验证按条件修改与删除、逐项改名和修改范围。指定账号和角色可批量调整，半选项保留原值 |
| `updateDashboard`、`getDashboard`、`getPanel` | [仪表盘共享](../cms.md#仪表盘共享) | 设置团队范围或指定账号，名单冲突回滚改名，读者只能访问已共享仪表盘和面板，当前仪表盘撤权后自动清除，迟到的指标响应不会恢复旧内容，其他项变化自动更新目录，主键与计数同步受限，SQL 核对保存与级联删除 | 按直接分配的角色共享已验证，跨页目录仍需定期复核 |
| `getPanels`、`createPanel`、`updatePanel`、`deletePanel` | `panels` 和[库存金额](../cms.md#库存金额) | 多列乘积总和、分组首项对照 SQL、按分类汇总库存并与独立 SQL 的排名和总量逐项核对、清除分组恢复总计、三个面板单次读取、副本按库存筛选并验证空集、重载与移除条件，再单独删除。目标已有 50 个可见面板时拒绝移动，腾出空间后重试，用 SQL 核对主键、所属仪表盘和布局重置。[评论时间序列](../cms.md#评论时间序列)按月份与 SQL 对照，刷新恢复，跨年补零。独立 SQL 核对闰日截止边界、清除时段。模拟跨 UTC 和纽约夏令时零点刷新，七日窗口前移一天 | 无界跨时区报表、批量创建和删除、移动时保留尺寸 |
| `updatePanels` | [面板布局](../cms.md#面板布局)使用 `panels(changes: …)` | 拖动、缩放、键盘调整、取消、一次保存、重载与只读及租户隔离、同一面板冲突拒绝整批保存、切换集合或账号前确认放弃草稿、按策略上限标记错误面板并修正后保存、不同面板并发重叠拒绝后重试、原布局与草稿缩略图和坐标尺寸对照、按编号刷新远端布局、逐面板合并并发改动和再次校验旧值 | 面板增删或移走时仍须刷新后重编 |
| `createItem`、`createItems` | [批量与嵌套新增](15-nested-mutation.md#n02) | 根列表逐行选择字段。CMS 通过 GraphQL 新建作者和三篇文章，仅第二篇填写正文，按主键核对顺序、归属和默认状态。[嵌套表单](../cms.md#同时新增关联记录)验证作者、文章、译本三级新增和新增字段撤权，按输入路径定位译文错误，区分两条推荐外键 | 文件子项、多行约束冲突的分组提示 |
| `updateItem`、`updateItems` | [多层关联更新](../transactions.md#多层关联更新) | 作者、两篇文章与英语译文一次提交，末层无匹配时回滚。[表单](../cms.md#联合编辑已有记录)已核对共享文本与日期、单条覆盖、按行定位并重新读取冲突记录、三方对比、保留草稿重试、字段撤权和两类历史。商品补充数字、布尔与 JSON 成员清空，逐字段采用最新值，跳过无需写入的记录，同组多条冲突集中核对及改绑后拒绝部分结果 | 跨不同关联组的冲突汇总 |
| `updateItems` | [按项校验](14-mutation.md#m07) | 按策略限制最低库存，过滤后校验失败指向原始补丁，先前别名写入一并回滚 | 普通内容批量编辑的逐条异值输入与行内提示 |
| `updateItems` | [调整引用归属](../cms.md#调整引用归属) | 逐条核对不同旧父键、未关联、跨页移入、移出、并发改绑、字段撤权 | 同时保存父资料和归属的交互、两个方向分别执行改绑后的历史核对 |
| `createItem`、`updateItem` | [商品规格](../cms.md#商品规格) | 布尔值 false 落库，按旧值更新布尔和重量，保留材质，拒绝跨租户修改 | 多层对象、数组成员、并发覆盖提示 |
| `getTranslations`、`getTranslation`、`createTranslation`、`createTranslations`、`updateTranslation`、`updateTranslations`、`deleteTranslation`、`deleteTranslations` | `translationStrings` | 三库验证单项读写、按条件批量修改和删除、批量插入唯一冲突回滚、同租户读取、越权拒绝、中英文导航与删除回退。逐行批改只传变化项，并发冲突原子回滚且保留草稿 | 任意字段标签和语言管理 |
| `getActivities`、`getActivity` | `events`、`events(id: …)`、`item` | 发布者查询与实时更新、按游标断线续读、跨集合导航、编辑者拒绝、按租户隔离、事务回滚不留日志、认证账号和仅管理员可见的对端 IP、客户端和请求来源、字段变更、商品标签替换、外部新增与解绑、改绑、撤销、商品多字段恢复及动态撤权 | 其他集合及其余关联的内部和外部变更 |
| `registerUser`、`registerUserVerify` | [注册与验证](../cms.md#自助注册) | 默认关闭，动态开关、免验证注册、注册邮箱条件分组、排除与整串正则、验证链接白名单、未验证账号管理、停用撤销链接、验证码过期与重放、重发保留首次资料、在线调整默认角色、允许不分配角色、调整邮箱验证方式、姓与名独立保存、验证事务回滚、本机邮件投递 | 自定义角色、全部邮箱运算符对照、外部邮件服务 |
| `invite`、`acceptInvite`、`login`、`logout` | `inviteUser`、`acceptInvite`、`login`、`logout` | 批量邀请、自定义中文主题、待激活重发与角色调整、白名单链接、本机邮件投递、一次性激活、密码登录、注销与停用后清退 | 外部邮件服务、第三方登录 |
| `refresh` | `refreshSession` | 当前会话轮换并拒绝旧凭证 | 独立刷新凭证与 Cookie 模式 |
| `generateTwoFactorSecret`、`meTfaEnable`、`meTfaDisable` | `generateTwoFactorSecret`、`enableTwoFactor`、`disableTwoFactor` | 二维码解码为有效图片，独立验证器由密钥生成动态码，拒绝重复时间片，修改后撤销旧会话 | 真机扫描、强制开启策略 |
| `passwordRequest`、`passwordReset` | 同名 mutation | 本机 SMTP 实际收信，未知邮箱返回相同提示，拒绝过期或使用过的重置码 | 自定义跳转地址、外部邮件服务 |
| `createPreset(s)`、`updatePreset(s)`、`deletePreset(s)`、`getPreset(s)` | `saveBookmarks`、`deleteBookmarks`、`bookmarks`、`cms.defaultView` | 自定义角色默认视图、大小写区分、创建人限制、版本校验、权限回退、跨浏览器撤销、JSON 成员和普通列组合排序、切换优先级、移除和重载后对照 SQL | 统一按集合写入，仍缺完整布局参数 |
| `createShare`、`updateShare`、`getShareInfo`、`authenticateShare`、`deleteShare` | `saveShare`、`shareInfo`、`accessShare`、`shares` | 单条行范围、密码、最大访问次数、到期、创建人撤权、访客清退 | 自定义继承角色与关联访问 |
| `downloadFiles`、`downloadFolder` | [打包下载](../cms.md#打包下载)和 `assetArchive` | ZIP 解压后比对原图与 JSON 原件、重复文件名、多级目录、空目录、混入其他租户或重复 ID 时拒绝 | 最多 200 项和 10 MiB，未做异步大包 |
| `getAsset`、`updateFile` | `assets.focalX`、`assets.focalY` 和 `assetVariant` | 保存相对焦点、按指定像素裁剪、预览与下载、只读用户、跨租户不可见、原图字节不变 | 缺格式协商、更多处理选项及变体缓存 |
| `getAsset` 预设 | `assetPresets` 和 `assetVariant(preset:)` | 管理员配置尺寸、缩放、PNG/JPEG 和质量，读者选择预设，JPEG 白边及尺寸、越权和删除后失效 | 缺变换链、预设强制策略和无损 WebP 输出 |
| `getFiles` | `assets`、`folders`、`currentAccount` | 根目录、指定目录、全部、个人与最近五天，游标加载下级、只读账号浏览与上传目标预选 | 子目录与文件混选已接入，仍需逐布局对照 |
| `getFiles`、`updateFile` | `assets.tags` 和 `where.tags.overlaps` | 标签录入、交集筛选、移除全部标签与数据库回读 | 批量标签管理、历史标签建议 |
| `uploadFile`、`getFile`、`deleteFile` | `assets`、`assetChunk`、`products.assetId` | 逐段下载与摘要核验、中途撤销分享、文件原件比对、文本与图片双向替换、伪装扩展名、限时分享、商品封面仅允许同租户图片、替换冲突回滚、上传队列失败续传、创建响应丢失时在原表单重试、刷新后核对回执、同版本并发替换、配额争用与删除释放、S3 原件回读和孤立对象回收 | 超过 50 MiB 的文件、跨标签页恢复队列、超出白名单的格式 |
| `importFile` | `importFile(url:)` 暂存后使用 `assets` 保存 | 受信来源、拒绝重定向和凭证、按内容识别、分片归属、重复导入和回滚 | 需要显式配置来源，接口分为暂存与保存，单文件最多 50 MiB |
| `createTusUpload`、`uploadTusChunk`、`getTusUploadStatus`、`deleteTusUpload` | `uploadChunk` 首片创建、`uploadStatus`、`cancelUpload` | 丢失响应后续传、双进程争抢最后一个名额、重复首片与末片、取消与续传竞态、过期、身份隔离、错误摘要、保存回滚和清理 | 仅对齐续传行为，GraphQL 不提供 tus HTTP 协议兼容，跨设备恢复队列待实现 |
| `updateFile`、`uploadFile` | [图片编辑](../cms.md#图片上传和编辑)和 `assets` | 浏览器编辑旋转、翻转、裁剪、覆盖和另存，读回检查像素和尺寸 | [文件管理指南](https://directus.com/docs/guides/files/manage)中的 EXIF、自定义元数据和更多变体选项仍需核对 |
| `createFolder`、`createFolders`、`getFolder`、`getFolders`、`updateFolder`、`updateFolders` | `folders`、`walk`、[moveFolders](../cms.md#媒体目录操作) | 单个新增、CSV 父子批量新增、分段路径、下级游标分页、跨页统一改名、逐项改名、勾选或跨页筛选后统一改名并换上级、防环及原值检查 | 一批使用同一目标上级。待核对目录选择器的深层导航及键盘交互 |
| `deleteFolder`、`deleteFolders` | [removeFolders](../cms.md#媒体目录操作) | [列表多选和侧栏](22-compatibility.md#批量删除目录)默认保留内容、递归删除合并子树、文件引用冲突回滚、配额、租户、原名与原位置检查 | 可与文件同一事务删除，最多显式选择 200 个目录 |

**邮件邀请。** 固定规范包要求邮箱和角色，允许受信任的邀请地址。示例的[邀请弹窗](../../examples/cms/ui/src/Invite.vue)默认选首个地址。GraphQL 调用方可用 `inviteUrl` 选择其他已配置地址。激活凭证仅经邮件交付。Directus 两项操作成功时无返回体，示例两项突变返回布尔值，均不创建登录会话。[提交后通知](../transactions.md)由引擎提供，队列、地址和角色规则留在示例宿主。按 [11.17.4 用户服务](https://github.com/directus/directus/blob/v11.17.4/api/src/services/users.ts#L363-L439) 支持批量邮箱、重发、调整待激活角色和跳过非待激活账号。示例单批上限 100，同一请求去重，重发撤销旧凭证。邀请和重发可通过 `subject` 指定邮件主题，拒绝控制字符与超过 120 字符的输入。

按 [11.17.4 账号类型](https://github.com/directus/directus/blob/v11.17.4/packages/types/src/users.ts)和[会话清理](https://github.com/directus/directus/blob/v11.17.4/api/src/services/users.ts#L308-L328)，[账号状态](../cms.md#账号状态)支持草稿、待激活、未验证、正常、停用和归档。[自助注册](../cms.md#自助注册)按[用户服务](https://github.com/directus/directus/blob/v11.17.4/api/src/services/users.ts#L440-L561)在邮件验证模式下先创建未验证账号。管理员可以查看和修改状态。注册动作接受白名单中的 `verificationUrl`。示例将验证码放入 URL 片段，Directus 使用查询参数。配置邮件验证的宿主允许管理员在线切换验证方式。示例管理员可在线开关申请、切换默认角色并修改邮箱规则。默认角色只用于创建新账号。现有账号验证和重发时保留原角色。免验证模式仅对新邮箱创建正常账号。邮箱过滤支持嵌套分组、排除、列表以及[文本比较](../extensions.md#文本组合条件)。按 [Directus 11.17.4 校验器](https://github.com/directus/directus/blob/v11.17.4/packages/utils/shared/generate-joi.ts#L151-L263)核对，`_in` 对应 `in`，`_nin` 用 `not` 包裹 `in`，忽略大小写的包含、前缀、后缀分别对应 `iContains`、`iStartsWith`、`iEndsWith`，否定沿用 `not`。允许默认角色为空，未授权账号只有自助操作。尚缺自定义角色，正则、Unicode、空值与类型转换仍需差异对照。

[认证反例](../../examples/cms/accounts_test.go)覆盖重置码与邀请、会话的用途隔离、停用后旧码失效、绑定会话与持久化密钥。[引擎测试](../../cms_test.go)验证自定义订阅重新认证和默认视图按选集加载。[三库规格](22-compatibility.md#三库规格入口)单独核对 T01、T02 的语句数和结果。

### 流程操作

对照 [Directus 11.17.4 流程执行](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/flows.ts#L405-L429)。上游从指定操作开始，根据 resolve 或 reject 选择后继，并记录状态。样例在流程内按步骤编号引用操作。条件不满足或处理器拒绝可沿失败分支继续，停用操作或写入错误必须回滚。实际路径通过 [JSON 对象数组](10-json.md#j01)回读。[沙箱操作](../cms.md#沙箱流程操作)依据上游[操作注册](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/extensions/lib/sandbox/register/operation.ts)和[参数映射](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/packages/utils/shared/apply-options-data.ts)验证 JSON 输出和占位符。参照[操作编辑器](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/modules/settings/routes/flows/components/operation-detail.vue#L42-L55)核对同流程重名。上游缺省键由操作类型加随机后缀生成，示例留空时沿用唯一步骤编号，显式命名后只保留该键。首步 $last、$trigger 和 $accountability 采用[事件数据](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/flows.ts#L391-L422)的有限投影。拒绝时不记录第三方错误内容。尚缺可视化连线、非文章触发器、环境配置白名单、权限范围、包内子操作及失败尝试历史。

### 通知收件箱

2026-12-17，对照 [Directus 通知抽屉](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/views/private/components/notifications-drawer.vue#L54-L97)和[批量移动](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/views/private/components/notifications-drawer.vue#L178-L206)，示例在集合工作区提供[通知收件箱](../cms.md#通知收件箱)。复用通用筛选、批量更新、expectedCount 和不回读写入。非接收人操作、跨租户或少匹配一条时不能部分提交。

三库内联和本地 S3 各跑五项 Chromium 专项，30/30。新增一个场景六次执行，通过提交两篇文章产生通知，中文归档、英文移回，独立 SQL 分别核对已读、未读、归档状态和拒绝后的原值。其余四项是自省示例、中英文列表、审批回滚和流程管理。未计为完整 Notifications 对齐。当时尚未覆盖手动发送和提及。

2026-12-17，通知列表和详情可打开来源文章，复用只读关系的目标集合、主键和显示列。三库内联和本地 S3 [专项通过 36/36](22-compatibility.md#窗口边界和通知来源)。当前支持已发布的可见关联，未覆盖任意集合、外部链接和定位到特定评论。

### 公开站点设置

2026-12-17，对照 [Directus 11.17.4 项目信息](https://github.com/directus/directus/blob/v11.17.4/api/src/services/server.ts#L41-L69)。名称、简介、登录提示、项目颜色复用租户单例的 GraphQL 投影和行策略，单独授权注册设置。默认不公开旧站点数据。公开登录页绑定 A，跨租户请求不能指定其他站点。颜色格式由宿主写入校验，客户端把提示按文字渲染。[浏览器专项](21-cms.md#登录页与流程目录)三库双存储 54/54。后续站点标志使用媒体库图片。上游公开项目标志引用，示例通过只读视图直接返回缩略图，未公开媒体编号或原文件。三库双存储专项 42/42，增强既有项目设置场景，官方操作数不变。后续对照 [Directus 公开页](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/views/public/public-view.vue#L19-L88)增加前景图、背景图和浏览器图标。项目通过 GraphQL 返回已有缩略图，未开放原图地址。桌面端分栏，窄屏隐藏装饰区。[登录页外观](../cms.md)对照同一服务公开的 default_appearance，站点管理员可选跟随系统、浅色和深色。匿名访问只在站点公开时返回外观。三库双存储专项 24/24，逐项检查自省、单例更新、首次新增和登录页，增强既有场景，未增加官方操作计数。SQL 对照已保存的外观，大小写错误的输入连同同次改名一起拒绝。浏览器在深浅系统之间切换，验证自动模式随系统变化和手动选择优先。对照 [11.17.4 外观与主题合并](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/composables/use-theme-configuration.ts#L39-L68)，新增登录页深浅两套主色和页面背景。四个键共享一个 JSON 列，站点单例和公开视图复用相同的引擎成员定义。公开授权通过 Access.CoversFields 只接受已登记成员，请求成员时夹带原始 JSON 也被拒绝。新增与合并均按颜色格式验证。三库双存储各 9 条专项共 54/54，包含自省、站点、商品规格与邮件。浏览器实际检查按钮和页面计算颜色，修改浅色背景后独立 SQL 核对其余三个键不变。仍缺完整主题选项、视频背景、高清展示、默认插画及其他站点设置。

### 个人工作台外观

2026-12-17，对照 [Directus 11.17.4 的外观优先级](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/composables/use-theme-configuration.ts#L39-L68)，[邮箱账号偏好](../cms.md#工作台外观)以枚举 inherit 表示未指定，显式 auto 优先于站点固定值。站点默认外观按租户唯一键与个人偏好一起读取，未增加认证或订阅轮询的查询。站点设置中的“登录页外观”同时作为邮箱账号默认值。后续使用同一套 JSON 成员映射、表单元数据和输入校验接入个人主题配色。站点逐键覆盖个人值。公开 JSON 原文不在普通成员的个人资料权限内，头像关系单独允许，外键仍检查字段许可。

[浏览器专项](../../tests/cms/content.spec.ts)首次发现默认浅色未显式声明时，打包后的根背景透明。修正后 SQLite、PostgreSQL 和 MySQL 各使用内联及 S3 存储，个人外观与公开登录页 12/12。新增一个浏览器场景，测试账号持久化、语言切换、系统实时变化、强制浅色、继承站点深色、退出恢复和拒绝无效或越权调用。实际计算的根背景色和独立 SQL 一并核对。未新增 Directus 官方操作。

工作台配色合并后，浏览器完整矩阵每组 203/203。新增个人外观一项，前次 202 个场景名称和顺序均保留，三库双存储新增六次执行、无回退。实际登录和保存个人资料后核对深浅配色、站点优先、个人值不丢失、拒绝非法输入、刷新恢复及退出清除。独立 SQL 核对四个颜色键和账号模式，三库账号偏好竞态验证保留其他用户的原值。没有新增 Directus 官方操作。仍缺完整主题选择、扩展主题、订阅审核界面及其他未验收操作。

### 服务状态

2026-12-17，对照 Directus 11.17.4 的 /server/ping 与 /server/health。项目通过同一 GraphQL 入口返回 pong 和总体状态。按宿主授权返回版本、服务标识和有序的依赖检查列表。状态在数据字段内表达，不以 HTTP 状态码替代。示例检查数据库及启用的对象存储，未接入的缓存、邮件等依赖不计入覆盖。[检查与权限](21-cms.md#服务状态)按专项记录，不增加官方操作总数。

卡片与单例合并后，SQLite、PostgreSQL、MySQL 分别使用内联和 S3 存储，逐组核对 198 个用例名称，1188/1188 通过。服务状态随后加入，六组各运行自省、租户概览、单例、卡片和服务状态，30/30 通过。SQLite 内联专项首次启动时端口占用，换端口单独补跑通过。两次范围有重叠，不累加。

对照 [Directus 服务信息](https://github.com/directus/directus/blob/v11.17.4/api/src/services/server.ts#L41-L157)，已登录用户通过 serverInfo 查询版本、实例只读状态及实际分页配置。匿名和分享身份不开放此字段的数据。管理员的健康诊断另行授权。[公开站点设置](#公开站点设置)已部分覆盖，上传与实时连接参数仍需逐项对照。服务信息和空单例首次保存合并后，三库双存储各运行六项浏览器专项，共 36/36 通过。

### 租户单例

2026-12-17，[可选元数据扩展](../extensions.md#可选扩展)声明租户单例，复用唯一键校验、列表查询和标准更新。与直接返回对象的约定差异按项目列表契约验收，未新增单对象接口。三库[专项](21-cms.md#租户单例)及原有键读取和目录快照均通过。对照 [Directus 首次保存](https://github.com/directus/directus/blob/v11.17.4/api/src/services/items.ts)，上游服务先检查记录再选择新增或更新。项目按当前租户的可见列表选择操作。空表单提交 insert，已有记录带原值条件更新，竞争失败不自动改为覆盖。[Directus 单例测试](https://github.com/directus/directus/blob/v11.17.4/tests/e2e/tests/collections/singleton.test.ts)初读返回 id 为 null 的对象，本项目初读严格返回 []。三库已验证[受控转换](../extensions.md#租户单例转换)，存在重复记录时拒绝转换且保留数据，处理重复后预览、应用并重建配置，按租户恢复单例。尚无管理界面转换入口。

### 卡片布局

2026-12-17，参照 [Directus 11.17.4 卡片选项](https://github.com/directus/directus/blob/v11.17.4/app/src/layouts/cards/options.vue)新增[卡片布局场景](21-cms.md#卡片布局)。复用同一 GraphQL 投影和视图配置，按选择读取关联缩略图，不逐行请求原图。可从字段选择标题、副标题，直接选择宽度、图片来源、适配和缺图图标。后续增加多字段标题、副标题和逐像素尺寸调节，三库六组增强专项各 10 项通过，共 60/60。模板以字段集去重，关联字段并入同一投影，编辑草稿不触发列表查询。仍缺任意图标和多层关联模板。

三库各用内联和 S3 兼容存储验证卡片、看板、列宽、表格预设、默认视图、自省、封面和上传，48/48 通过，新增 6 次，无回退。未重计官方操作。上批六组各 196 项的结果保留，本批只执行相关专项。

### 列宽与表头菜单

2026-12-17，按 [Directus 布局指南](https://directus.com/docs/guides/content/layouts)补充[列宽与对齐](21-cms.md#列宽与对齐)。新增一项浏览器场景，六组各增加一次。保存沿用现有视图的 GraphQL 接口，拖动预览仅在本地更新，官方操作数不变。卡片选项和地图仍未完成。

首轮内联存储的三库各有四项失败。列宽手柄的名称干扰邀请与嵌套表单定位，现以列号命名并单独提供字段描述。角色测试点击行中部会误入父角色，现点击角色名并核对详情标题。三库内联各复测 15 项，S3 各 11 项专项和 185 项其余场景通过。按库、存储和用例名合并，196 × 6 全覆盖，包含修复前通过的内联场景，未发现剩余回退。

### 表格预设

2026-12-17，Presets 新增一项[浏览器场景](../../tests/cms/content.spec.ts)。按[表格预设](21-cms.md#表格预设)把前两列交换，保存 72 像素行高和每页 50 条，独立 SQL 读取保存的配置。清除会话列设置并刷新，逐列比较表头、实际单元格高度及页长。分别注入超限页长、负行高、重复列名，验证拒绝并保留当前分页和表头。

三库及两种存储各 10 项视图专项通过，共 60/60，新增 6 次，无回退。复用原有 GraphQL 视图接口，未增加官方操作计数。列宽、卡片和地图等布局选项仍需核对。未重跑无关浏览器场景。

### 批量管理视图

2026-12-17，对照 Presets 的单条和批量读写。[示例宿主](../../examples/cms/bookmarks.go)按集合、租户、创建人和版本约束修改与删除。上游批量修改按键应用公共数据，项目沿用完整视图快照，使用[列表输入](../cms.md#批量管理视图)提交每条视图。未开放第二套单条写入接口。复用引擎事务、GraphQL 输入校验、订阅和[批量赋值](../extensions.md#绑定批量更新值)，视图默认范围和共享规则留在示例。

[浏览器专项](../../tests/cms/content.spec.ts)首次发现共享成功后马上删除仍会选中旧版本。写入成功后重新订阅当前页，保留已选记录的原始版本用于并发检查。六组各九项，54/54。新增视图顺序与 SQL 相符，跨账号、重复键、旧版本和修改后新增重名均回滚。复制保留设置，读者只看到共享原件和自己的记录，确认前不删除。增加按编号读取并提取公共 SQL 逻辑后，六组复测每组六项，包含自省、单条命中、不可见及不存在的空列表、批量视图和访问规则。这两批有重叠，未累加计分。

[批量写入专项](../../examples/cms/bookmarks_test.go)三库分别核对 200 条创建、不同名称和配置的更新及删除，各执行一条业务写入 SQL。另核对输入顺序、全部行内容和版本，201 条在写入前拒绝。默认值转移另需清除旧范围，混合新增和修改分别执行 SQL。尚未逐字段覆盖 Directus 的全部布局及过滤参数，官方操作通过数不变。

### 保存视图分页

2026-12-17，原先 `bookmarks` 固定只读前 200 条，后续记录无法从弹窗访问。[示例宿主](../../examples/cms/bookmarks.go)先按用户、角色与租户筛选，再按名称和编号排序。单次 SQL 多取一条来判断 hasMore，不额外执行计数查询。[视图弹窗](../../examples/cms/ui/src/SavedViews.vue)只订阅当前页，删除末页最后一项后自动回退。

[浏览器专项](../../tests/cms/content.spec.ts)预置 201 条可见配置和两条不可见配置。独立 SQL 验证默认页、末页、空页的完整编号和顺序，拒绝零页长、超限和负偏移。浏览器逐页访问第九页并删除第 201 项，退回第八页后再回第七页。三库内联和本地 S3 每组五项，合计 30/30，包括自省、角色共享撤销、选项排序、动态角色和新增的分页场景。后续补充了[批量管理视图](#批量管理视图)。

### 审批通知入口

历史版本的对话入口已移除。以下为当时的验收记录。示例复用 [AI 待办与通知](21-cms.md#审批通知)。收件箱列表在阅读状态列隐藏时也读取状态和审批任务，点击未读审批进入对应对话。服务端仅在所属账号仍在同一工作区并处于活跃状态时投递，非收件人无法从通知读取关联编号。处理决定仍须使用当前授权和当前问题游标。此项补强通知和工具交互，未新增完整 Directus 操作。

### 通知提交重试

[发送弹窗](../../examples/cms/ui/src/NotificationComposer.vue)每次打开生成新编号，失败重试复用。服务端通过内部回执表按接收人去重。该表不参与自省。此项补强已有通知流程，不新增 Directus 完整操作计数。

[浏览器专项](../../tests/cms/content.spec.ts)先让服务器完成提交，再中断首次响应。重试后按接收人排序核对两行的租户、发送人、主题、正文、位置和状态。再验证已读和删除后重放，检查修改内容会整体失败。邮件开启场景复用同一请求，核对站内记录、待发队列和实际 SMTP 收件数。[宿主测试](../../examples/cms/accounts_test.go)另核对回滚不留回执、重试不再次唤醒和回执表不可见。

### 通知邮件编号

2026-12-17，[通知投递](../../examples/cms/notification_mail.go)复用示例数据库的 UUID 默认值，事务提交时每条待发通知持有独立编号。实际 SMTP 发送时只传编号摘要。账号验证等其他邮件没有使用该队列。迁移步骤见[示例说明](../cms.md)。

[浏览器用例](../../tests/cms/content.spec.ts)让本机 SMTP 完整接收正文后返回 451。停止发起实例，独立 SQL 读取待发编号，用另一实例等待真实的 30 秒重试。新发相同内容后检查两条站内通知、三次 SMTP 发送、每次唯一一行 Message-ID、前两次与数据库编号摘要相同、第三次不同、队列清空。该实验验证发送方提供稳定标识。接收端是否去重仍取决于其实现。

三库两种存储的浏览器专项各 11 项，合计 66/66。示例邮件、审核和补货三库竞态 15/15。

### 邮件投递权限

2026-12-17，[示例投递器](../../examples/cms/notification_mail.go)以 WithDocuments 登记 NoticeMail 和 MentionNames。宿主启动时校验两份文档，账号模块测试确认该实例不能调用发信突变。投递时通过引擎 ExecuteOn 以收件人身份查询通知正文。原先 SQL 直接读取正文，仅管理链接受通知权限限制。现在即使不设置公开地址也复核正文权限。明确拒绝或列表为空时取消当前任务，其他查询错误保留重试。收件人的语言决定流程和提及主题。提及按账号去重，一次 GraphQL 请求查询至多 100 个目录项，发信人权限不参与查询。

[浏览器专项](../../tests/cms/content.spec.ts)在无 SMTP 的同库宿主入队，再修改角色并启动投递宿主。撤销角色时不发邮件，独立 SQL 确认任务清空且站内通知仍在。第二轮入队后授予编辑角色，邮件显示当前可读姓名，同一账号重复出现仍逐处替换，跨租户账号显示未知，正文里的电子邮箱不变。另核对读者看不到姓名、中文与英文流程主题和正文。三库内联及本地 S3 共 108/108，逐名保留每组此前 17 项并新增 1 项，无回退。官方操作计数不变。切换到受限文档集后在六种组合复测三项邮件场景，18/18。复测和原专项重叠，未覆盖完整浏览器矩阵。

### 邮件模板与重启恢复

2026-12-17，对照 [Directus 通知服务](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/notifications.ts#L20-L86)。[示例邮件模板](../../examples/cms/notification_template.go)使用 Goldmark 默认渲染与标准库 MIME，附纯文本和 HTML 两个版本。上游按应用访问权显示账号链接，示例以接收人身份经公开 GraphQL 读取当前通知，命中才附[通知设置链接](../cms.md#邮件通知)。未配置公开首页时省略链接与额外读取。模板、偏好、投递队列均留在示例宿主。后续补充了[投递时授权与主题翻译](#邮件投递权限)，品牌模板仍未对齐。

[模板测试](../../examples/cms/notification_template_test.go)解码完整双语邮件，核对长文本、标题转义、图片省略、两个正文版本和链接缺省。宿主普通测试、带 sqlite_fts5 的竞态测试、vet 和构建通过。[浏览器专项](../../tests/cms/content.spec.ts)以本机 SMTP 核对 Markdown 与设置链接，实际访问通知页。停止接收器，确认原进程已安排两次重试后结束原进程。重启后两个实例各投递一封新邮件，再等待真实的 30 秒重试。按主题和收件人逐封检查，四封邮件各收到一次，独立 SQL 核对队列清空。此场景不涵盖 SMTP 已接收、队列尚未删除时进程中断的重复投递风险。

PostgreSQL、MySQL、SQLite 分别运行内联与本地 S3。逐名比较每组保留上次全部 16 项，增加重启场景 1 项，合计 102/102，无回退。未重跑全部浏览器用例，未增加 Directus 官方操作通过数。

### 补货历史保留

[三库宿主](../../examples/cms/stock_watch_test.go)在三次投递完成后，通过通用清理预览选出两条旧记录。确认后原账号经 GraphQL 仅看到第三条失败记录，其他账号回读空列表。独立 SQL 确认已投递的两条站内通知仍在。测试验证宿主调用，默认 CMS 未开启自动删除。

### 订阅恢复与标签创建回归

2026-12-17，三库内联与本地 S3 共六组 Chromium，每组 204/204，逐项比对上轮用例名称和顺序均一致。完整矩阵使用持久重试与无事件提醒版本。后续租户唯一键与投递字段修改后六组补跑自省和补货提醒 12/12，另用三库宿主验证[同名标签](../cms.md#按名称创建标签)重试 3/3。没有将重复执行累加到覆盖数。官方操作新增 0，完整对齐仍未验收。

### 补货提醒

2026-12-17，[独立审批](22-compatibility.md#写入目标、独立审批与重试)覆盖流程和通知动作。三库内联和本地 S3 共 6/6。读者把创建和通知审批别名放入同一操作时，接口只返回独立动作错误，没有数据，独立 SQL 确认该用户的提醒数为零。随后从界面创建、预览、批准流程，再单独批准通知，沿用原有邮件数量和撤回校验。同批其余 211 项按专项反选执行，每个环境逐项核对 Playwright 清单，完整矩阵 212 × 6，共 1,272/1,272。没有新增官方完整操作。

补货提醒支持中英文暂停和恢复。界面使用本人授权的 GraphQL 动作。宿主测试另验[事件送审](22-compatibility.md#观察事件与写入审批)，两者共用状态迁移，未新增 Directus 官方操作。三库双存储完整浏览器 1,248/1,248，逐组核对原有 208 个用例名称、顺序和结果。原提醒场景补充暂停、英文恢复、独立 SQL 对照与邮件数断言，不重复计数。

[收件箱示例](../cms.md#补货提醒)使用通用订阅、审批与队列实现个人提醒。补货条件、收件人、语言和站内通知处理都在示例宿主。通用扩展不依赖账号或商品模型。[可选结构化流程](22-compatibility.md#结构化判定与共享限流)只在独立测试宿主中接入，未改变默认补货规则或向外部服务发送业务数据。宿主三库竞态专项已核对其他账号和工作区不可见、重复创建失败、单项批准不启动、队列领取后撤销商品库存权限不投递。该场景用于验证引擎的复用能力，不增加 Directus 官方操作计数。

2026-12-17，SQLite、PostgreSQL、MySQL 分别使用内联与本地 S3 存储，Chromium 六组各 204/204，总计 1,224/1,224。与前次逐项比较，每组保留 203 项原场景并增加一项。新测试通过邀请并登录普通读者，分别用 0 和 2 预览，批准流程时复用证据且没有任务和邮件。批准通知后，独立 SQL 核对实际商品数、投递次数和通知内容。本机 SMTP 只收到一封目标收件人的邮件。切换英文后撤回通知，数据库保留流程批准。没有将本机 SMTP 记为生产邮件服务验收。

随后新增[订阅重启](22-compatibility.md#持久订阅重试)。浏览器以数据库夹具设置终止状态，英文界面确认后经 GraphQL 恢复，保留审批与原修订。实际连续失败由三库宿主测试验证，浏览器没有等待五次真实退避。

补货数量持续为正且不变时，示例再发一次提醒。三库宿主测试用 SQL 回拨最后一次数据变化时间，核对 24 小时到期、队列领取、再次授权与第二条站内通知。随后撤销权限，第三次投递失败且通知数量保持两条。未在浏览器等待 24 小时。

### 邮件通知

2026-12-17，对照 [Directus 通知服务](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/notifications.ts#L20-L86)。[示例宿主](../cms.md#邮件通知)采用主动订阅，复用账号偏好读写、引擎 AfterCommit、现有 SMTP 连接逻辑和多库触发器安装函数。账号和业务通知分开投递，使用相同的唤醒和退避逻辑。发信开关只影响当前邮箱账号。初版投递纯文本，提及正文保留原始账号 ID，流程主题使用操作名。后续补充了[邮件模板与重启恢复](#邮件模板与重启恢复)。未验证外部邮件服务，未增加官方操作数。

[Go 专项](../../examples/cms/accounts_test.go)检查 SMTP 开关对应的自省、隐藏队列表、事务回滚不唤醒和提交唤醒。首次浏览器切换英文后可见标签已更新，但开关的无障碍名称仍为中文，已按语言重新渲染控件。

[浏览器专项](../../tests/cms/content.spec.ts)覆盖 PostgreSQL、MySQL、SQLite 的内联与本地 S3，每组 16 项，共 96/96。逐名保留前批 11 项，增加邮件场景和四项相关回归，无回退。两个测试账号分别在中文和英文页面操作开关，独立 SQL 检查初始状态、重开后的偏好、回滚和失败重试。每组本机 SMTP 接收两封手动通知、一封提及和同一流程发给不同账号的两封独立邮件。关闭接收器后核对待重试任务，取消订阅后确认队列清空、站内记录保留。另回归注册、找回密码、个人资料和角色流程。示例宿主普通测试、带 sqlite_fts5 的竞态测试、vet、构建和 CMS 前端构建通过。未重跑完整浏览器矩阵。

### 手动通知

2026-12-17，参照 [Directus 11.17.4 通知服务](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/notifications.ts#L20-L43)，示例支持[手动站内通知](../cms.md#通知收件箱)。通用事务、动作授权和自省由引擎提供，账号状态、租户、发送人、正文及一次最多 100 位不同接收人的约定由[示例宿主](../../examples/cms/notifications.go)实现。复用已有的工作区账号选择器，发送时再次检查活跃状态。未对齐上游邮件偏好、邮件发送和 Markdown 渲染。

三库各在内联和本地 S3 运行六项 Chromium 专项，36/36。新增手动通知场景六次，原有归档、自省示例、审批、流程和仪表盘共享通过。中文发送、英文复开清空草稿。独立 SQL 比较两位接收人、发送人、主题、正文和默认状态，分别检查接收人及发送人的 GraphQL 结果。空名单、重复、未知、停用、跨租户、只读身份均校验错误和零落库。未增计官方操作通过数。

### 评论提及

2026-12-17，[Directus 评论服务](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/comments.ts#L59-L162)在新增时提取 UUID 提及，去重并检查原记录读取范围。[示例](../cms.md#评论提及)使用账号 ID。引擎仅提供事务内新增回调和批量可见性检查。识别提及、筛选账号和发送通知都在[示例宿主](../../examples/cms/notifications.go)中完成。每批先查询含 @ 的新增评论，有候选接收人时按账号加载策略，评论和文章可见性各用一条 SQL，通知每 100 条合并写入。

[浏览器测试](../../tests/cms/content.spec.ts)通过独立 SQL 核对重复提及、邮箱文本、跨租户、编辑、同事务后续失败回滚，分别拒绝无法读取评论或文章的账号。见[三库验证](22-compatibility.md#聚合排序和文档目录)。仍限文章评论，可跳转到文章，当时尚缺评论定位和邮件偏好。Notifications 的 8 个官方操作计数不变。

2026-12-17，参照上游按接收人权限替换姓名和未知账号的逻辑，[提及显示](../../examples/cms/ui/src/mentions.ts)在查看时用当前身份批量查询账号显示名。通知存储仍保留原始文本，GraphQL 读取正文也保留账号 ID。账号和角色分别标记为 dashboardReader、dashboardRole，避免按集合顺序误用角色目录。只有能读取账号目录时才显示选人入口。新增和编辑均支持光标插入和选区替换。

[浏览器专项](../../tests/cms/content.spec.ts)在三库内联和本地 S3 共 6 组各通过 10 项，60/60。新增两项通知详情场景，逐个核对编辑者与只读收件人的中英文显示、跨租户提及、邮箱、重复 ID 和未读状态。每次打开，编辑者一次请求查询三个去重 ID，读者零次。独立 SQL 核对原文及投递名单。增强评论专项检查选区、超长不截断、编辑原文和不重复投递。归档、手动发送、自省、评论隔离、两项仪表盘共享及批量策略均通过。首次测试在弹窗中尝试切换语言超时，已改为返回收件箱切换再复开，每个测试使用独立原文。官方操作计数不变。

### 评论定位

2026-12-17，[Directus 评论服务](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/comments.ts#L120-L162)在通知中提供来源记录地址。示例在[提及通知](../cms.md#评论提及)中保存原文章和评论主键。通知列表和详情的文章链接带评论编号，投影只增加来源编号，避免联查整条评论。点击后按文章和评论两个条件启动同一条 GraphQL 订阅，沿用评论权限与文章继承范围。删除评论时外键置空，保留通知快照。仍限文章讨论，尚未覆盖任意来源的评论及邮件通知偏好。

[浏览器专项](../../tests/cms/content.spec.ts)在 PostgreSQL、MySQL、SQLite 的内联和本地 S3 各 11 项，共 66/66。新增一个场景六次执行。发送后增加 51 条新评论、修改原评论，独立 SQL 核对来源编号和后续数量。打开链接核对最新正文，切换至最近评论后不含旧记录。文章编号错配和仅可见本人评论时不返回正文，恢复权限后可见。删除后订阅清空，SQL 核对来源为空、快照与未读状态不变，复开只链接文章。十项旧专项逐名保留，未重跑完整矩阵。CMS 前端构建、示例宿主和独立对照模块的普通测试、竞态、vet 和构建通过。官方操作数不变。

### 文章手动触发

对照 [Directus 11.17.4 手动触发](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/flows.ts#L269-L360)。上游根据配置检查目标集合、必选项、身份及每个主键的读取权限。示例支持八个集合，按配置允许空选择，同步执行，通过 [GraphQL](../cms.md#手动执行流程) 传递流程 ID 和主键。动作只向脚本提供受控的触发数据和当前账号投影。引擎只负责[可复用的主键授权](../extensions.md#按主键检查动作目标)。流程相关配置、通知和日志均在示例内。

对照 [确认表单与参数合并](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/composables/use-flows.ts#L81-L245)，管理员可编辑说明和八类字段。执行时复用读取操作图的查询，只在入口步骤取配置。表单值与受控集合、主键同级。三库 Chromium 各 5 项通过，新增确认表单各 1 项，原 4 项无回退。独立 SQL 核对保存内容、取消和无效请求零记录、成功执行的对象和账号。沙箱操作验证顺序、文本、0 和 false。

2026-12-17，日期、时间与本地日期时间的 Chromium 专项在三库各自的内联与本地 S3 环境通过（6/6）。原测试依赖前序文章已有正文，单独运行时没有目标。现通过 GraphQL 独立建文并清理。直接查库确认表单配置、拒绝和取消时执行记录为零，提交后只有一条对应文章和执行人的记录。检查实际突变变量中的闰日、午夜和本地时间，服务端拒绝无效闰日、24 点与时区后缀。操作模块另用 SQLite 竞态验证日期时间到达脚本且原样返回。三种字段沿用同一份确认表单，不增加官方操作通过数。

2026-12-17，[手动流程组件](../../examples/cms/ui/src/ManualFlows.vue)用确认配置是否存在决定交互。打开列表不执行，点击无表单的流程直接执行，有配置时先显示表单，取消后清空输入。选择主键变化时清空当前选择。三库内联与本地 S3 各两项 Chromium 专项通过，合计 12/12。独立 SQL 核对直接执行、取消、执行人、主键顺序、通知、拒绝和回滚。沿用原有两条浏览器用例，未新增官方操作通过数。

2026-12-17，目标集合和选择模式由[示例宿主](../../examples/cms/flows.go)登记。同一流程可绑定多个集合，每次调用只接收当前集合的主键。菜单和执行共用授权字段清单。三库各用 Chromium 保存商品、标签目标，核对文章菜单和旧请求失效、跨租户整批拒绝、商品有序选择和标签空选择。用独立 SQL 核对实际目标、执行人和日志数。用自省结果重建客户端，验证八组菜单与动作，拒绝未绑定集合的旧名称和错误变量类型。

纯确认沿用同一确认对象和执行路径，空对象要确认，空值直接执行。三库各跑内联和本地 S3，确认表单专项 6/6。逐项验证关闭后清空说明和字段，重新启用不带参数，拒绝未知参数，取消不新增日志，确认只新增一条，关闭后恢复直接执行。

2026-12-17，对照 [Directus 手动触发配置](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/modules/settings/routes/flows/triggers.ts#L432-L480)与[菜单筛选和执行](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/composables/use-flows.ts#L126-L245)。默认两处展示，仅详情时隐藏选择模式。菜单复用一次查询，按位置展示，未选择时禁用必选流程。成功后清空选择并刷新。首次测试发现详情参数传给了关联编辑器，已修复。三库各自内联及本地 S3 的商品、文章和确认专项 18/18。SQL 核对显示位置、空列表和有序主键、通知、拒绝及回滚。GraphQL.js 从实际自省重建 schema，验证三项位置枚举、八组菜单和动作以及未登记集合与错误参数类型。

手动触发配置界面没有独立的返回值选择器。仍需核对服务端自定义响应、更多字段界面和异步执行。部分触发路径通过不计作整组 Flows 完成。

### 扩展管理

对照 [Directus 11.17.4 服务](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/extensions.ts)、[设置页](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/modules/settings/routes/extensions/extensions.vue)和[注册表参数](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/packages/extensions-registry/src/modules/list/lib/construct-url.ts)。

| 上游操作 | 项目入口与已核对行为 | 仍有差异 |
|---|---|---|
| listExtensions、updateExtension | extensions 列表按类型分组，包内显示子项。updateExtension 在事务内同步状态，运行流程时立即读取 | 宿主内置操作，尚无第三方模块加载和热重载 |
| deleteExtension | 移除缺失扩展及其子项，仅管理员可用 | 示例以 kind 为空标记缺失，尚未自动检测文件消失 |
| listRegistryExtensions | [registryExtensions](../cms.md#扩展管理) 保留分页总数和数据数组。支持搜索、发布者、类别、排序、沙箱和分页。已接入版本检查、详情、账号与 Markdown 说明 | 图片改为外部链接，HTML 显示为文本 |
| installRegistryExtension、reinstallRegistryExtension、uninstallRegistryExtension | 按版本安装，按本租户安装记录重装或卸载。三库核对包内容、摘要、子项与回滚 | 支持自定义 HTTPS 注册表与 S3 文件副本。尚缺本地运行目录、其他类型运行时、热重载和独立磁盘选择 |

对照[市场版本](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/packages/extensions-registry/src/utils/get-api-version.ts)及[安装管理](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/extensions/lib/installation/manager.ts)。宿主在管理员授权后检查市场 API 版本 `2024-01-29`，成功后复用六小时。包保存在私有数据库表。配置 S3 后，按文件流式写入租户空间。上游以版本 ID 为目录并在卸载时直接删除。样例以原包摘要分组，后台在数据库提交后回收失去引用的文件。验证安装记录不等于验证扩展可用。

[列表限制](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/controllers/extensions.ts)和[下载选项](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/packages/extensions-registry/src/modules/download/lib/construct-url.ts)默认要求沙箱来源。列表参数通过 OpenAPI 固定，下载由示例宿主添加相同条件。[兼容提示](https://github.com/directus/directus/blob/1f9a051041029e59b17a1a36249f232e59e60e9b/app/src/modules/settings/routes/marketplace/routes/extension/components/extension-metadata-compatibility.vue)按所选版本更新，声明范围不含 11.17.4 时仍可安装。参照上游 preInstall，以已安装根包数量加上所选版本 bundled 长度核对上限，等于上限也拒绝。宿主按租户计数，并在包校验后、入库前检查。上游在下载前检查。

### 字段译名

参照 [Directus 11.17.4 字段存储](https://github.com/directus/directus/blob/v11.17.4/app/src/stores/fields.ts#L108-L151)，样例按 `fields.<公开集合名>.<公开字段名>` 匹配标签。工作台复用列表分页读取译文，语言和键名约定留在 CMS。引擎只负责公开筛选能力、绑定列表参数和执行查询。验收用例「字段译名跨页加载」写入 202 条中英文译文，核对两页读取、SQL 原值、切换语言时的请求次数、第二页故障和重试。当前工作台写入后自动重读译名，改键和删除会恢复旧键的默认名称。同租户的读者浏览器通过 `translationRevision` 订阅发现变更，管理员改键或删除时，读者停留在原商品页即可看到更新。另一租户的版本和失败批量写入前后的版本均应保持不变。时钟复用 [change](../../change/change.go)，资源名和读权限由示例宿主配置。

### 内容语言

[示例](../cms.md#内容语言)使用语言集合配置文章可用的语言，复用通用 CRUD、复合外键、输入校验、分页和变更订阅。工作台用两个独立的版本号跟踪标签和语言选项。已对照 [Directus 11.17.4 翻译界面](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/translations.vue)接入[并排翻译](../cms.md#并排翻译)、草稿切换和按字段计数。已支持选择原文与译本一起提交、语言列表中的字段进度和按租户配置书写方向。示例在文章内嵌编辑，主表单统一提交。已接入[按租户和字段保存的设置](../cms.md#翻译设置)。后续继续对照语言选项排序、翻译进度和键盘交互。

已核对 [11.17.4 接口配置](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/index.ts#L55-L94)与[默认语言选择](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/translations.vue#L220-L242)，以下行为已纳入[浏览器验收](21-cms.md)。

- [名称与方向映射](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/index.ts#L20-L54)由宿主声明可选字段，工作台只读取其中可见的列。清空名称映射时使用[语言记录主键](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/translations.vue#L192-L193)。示例初始显式选用 `code`。[语言排序](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/translations.vue#L270-L279)已覆盖显式排序字段及只读选项。未配置排序字段时仍按主键读取，按语言名称回退待核对。
- [译文校验](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/translations.vue#L289-L320)覆盖折叠、隐藏语言、字段定位和草稿保留。批量冲突只复查当前用户可见的主键，不能据此推断记录不可见的原因。
- 上游默认关闭 `userLanguage` 与 `defaultOpenSplitView`。示例对应 `languagePriority=field` 和 `initialLayout=single`，租户 A 为演示显式开启两项。关闭用户语言优先时，首栏先查找字段的 `defaultLanguage`，找不到时用第一项。开启后首栏按工作台语言查找，次栏按字段默认语言查找。次栏与首栏重复时改用第一个不同的选项。
- [分栏条件](https://github.com/directus/directus/blob/v11.17.4/app/src/interfaces/translations/translations.vue#L63-L88)由控件宽度和语言数共同决定。控件宽度超过 960 像素且至少有两种语言才能并排。验收应含 960 和 961 像素、单语言、同一语言重复命中、配置缺失与切换分栏保留草稿。

### 手动排序

对照 [11.17.4 排序服务](https://github.com/directus/directus/blob/v11.17.4/api/src/services/utils.ts#L20-L125)，以来源和目标主键确定区间，补齐空值、整理重复值并移动。通用实现见 [M07](14-mutation.md#有序集合移动)，交互对照[上游表格](https://github.com/directus/directus/blob/v11.17.4/app/src/layouts/tabular/tabular.vue#L127-L139)，见[商品表格](21-cms.md#手动排序)。差异包括仅调整授权交集内的记录，等值按主键稳定排列，以及超出 GraphQL Int 时重新编号。[并发插入和一万行基准](22-compatibility.md#手动排序的锁与分配)已核对。移动两条相邻记录时，区间外的可操作行仍可能被锁定。

### 访问规则的持久化差异

11.17.4 的 `components.schemas.access` 有独立 UUID、可空的角色和账号引用、策略与可空排序值。批量修改按规则主键定位，批量删除接收规则主键数组。示例使用账号、角色和公开访问三张表，各自用独立 UUID 主键和可空排序值。账号或角色与策略的组合仍唯一。普通 GraphQL 查询和更新读取这些关联记录，集合替换负责维护成员。只读视图统一查询三类关联，[宿主动作](../../examples/cms/access_rules.go)负责创建、转移、更新及撤销。通用校验见 [R03](06-relation.md#r03)。

[统一表单](../../examples/cms/ui/src/AccessRuleForm.vue)按集合动作授权显示入口。单条与批量更新共用同一突变，提交编辑前的主体、策略和排序。三库浏览器用例核对转移时 UUID 不变、原值过期与组合唯一约束冲突时整体回滚，并以物理表的 SQL 核对结果。

[Directus 的策略读取逻辑](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/permissions/lib/fetch-policies.ts)在没有角色时查找角色和用户都为空的绑定。[建表迁移](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/database/migrations/20240806A-permissions-policies.ts)将排序声明为 integer。示例按 GraphQL Int 范围校验排序，公开绑定要求显式提交两个 null。匿名访客和无角色账号使用公开策略明确授予的权限，后者同时保留直属策略。角色等级不通过公开绑定传递。示例的匿名入口固定为租户 A，尚未按站点选择租户。

转移、替换和撤销的两方及三方并发已通过[三库验收](22-compatibility.md#访问规则统一查询与撤销)。

[11.17.4 访问规则控制器](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/controllers/access.ts)只在列表读取时计算查询统计。创建与更新回读成功时只返回记录。上游允许回读被拒后保留写入，示例的选集回读失败会回滚。上游还支持按主键逐条提供不同修改，以及通过查询选择更新或删除目标。示例将不同修改合并到一次动作。统一修改和撤销可使用[按条件选择动作目标](14-mutation.md#按条件选择动作目标)。[AccessService](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/access.ts) 继承的 [ItemsService.getKeysByQuery](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/services/items.ts#L100-L114) 保留查询条件并将投影换成主键，随后批量修改或删除。示例支持本表列和单值关联列排序、偏移和页长，额外要求列表读取权限。引擎支持已配置索引的全文搜索及相关度排序。访问规则联合视图在查询、计数、订阅、修改和撤销中提供独立的 `search` 参数。指定目标数或页长可以跨批修改、撤销和有序回读，已用[201 条绑定](21-cms.md#按条件修改与撤销)验证。省略两项时仍限制为 200 条，显式逐条输入也有 200 条上限。

[上游搜索](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/database/run-ast/lib/apply-query/search.ts)在已授权的可搜索字段间取并集，排除隐藏内容。访问规则、商品和文章通过[引擎跨字段搜索](../operations.md#跨字段搜索)逐列核对读取与筛选权限。宿主用 `ErrFieldDenied` 排除受限候选列。各列仅在授权行内匹配，详见[验收用例](21-cms.md#跨字段搜索)。按[上游数字转换](https://raw.githubusercontent.com/directus/directus/1f9a051041029e59b17a1a36249f232e59e60e9b/api/src/utils/parse-numeric-string.ts)检查规范表示，见[边界用例](../../examples/cms/ui/tests/search.mjs)。通配符、数据库排序规则、无符号列和小数精度仍需逐项对照。

官方规范的批量更新请求使用 `keys` 与一份 `data`。示例把统一修改与逐条修改都表示为 `changes`，每项包含 `id`、`patch` 和可选的 `expected`。创建与修改已接入[业务动作的选集回读](14-mutation.md#业务动作的选集回读)。选取策略、角色和账号时直接返回当前关联。单条结果仍是列表。登记关联后，视图输出的账号、角色和策略编号为 GraphQL ID。查询用三个根别名一次读取当前页、总数和筛选计数，见 [RulePage](../cms.md#访问策略)。固定示例租户属于宿主约定，不计为 Directus 操作缺口。



## 操作索引

- **AI**　`aiChat`、`aiObject`、`aiFileUpload`
- **Access**　`getAccessRules`、`createAccessRules`、`updateAccessRules`、`deleteAccessRules`、`createAccessRule`、`getAccessRule`、`updateAccessRule`、`deleteAccessRule`
- **Activity**　`getActivities`、`getActivity`
- **Assets**　`downloadFiles`、`downloadFolder`、`getAsset`
- **Authentication**　`login`、`logout`、`oauth`、`oauthProvider`、`passwordRequest`、`passwordReset`、`refresh`
- **Collections**　`getCollections`、`createCollection`、`getCollection`、`updateCollection`、`deleteCollection`
- **Comments**　`getComments`、`createComments`、`updateComments`、`deleteComments`、`createComment`、`getComment`、`updateComment`、`deleteComment`
- **Dashboards**　`getDashboards`、`createDashboards`、`updateDashboards`、`deleteDashboards`、`createDashboard`、`getDashboard`、`updateDashboard`、`deleteDashboard`
- **Deployments**　`getDeployments`、`createDeployment`、`getDeployment`、`updateDeployment`、`deleteDeployment`、`getDeploymentDashboard`、`getDeploymentProjects`、`updateDeploymentProjects`、`getDeploymentProject`、`triggerDeployment`、`getDeploymentRuns`、`getDeploymentRunStats`、`getDeploymentRun`、`cancelDeploymentRun`、`receiveDeploymentWebhook`
- **Extensions**　`listExtensions`、`updateExtension`、`deleteExtension`、`listRegistryExtensions`、`installRegistryExtension`、`reinstallRegistryExtension`、`uninstallRegistryExtension`
- **Fields**　`getFields`、`getCollectionFields`、`createField`、`updateFields`、`getCollectionField`、`updateField`、`deleteField`
- **Files**　`getFiles`、`uploadFile`、`updateFiles`、`deleteFiles`、`importFile`、`createTusUpload`、`uploadTusChunk`、`deleteTusUpload`、`getTusUploadStatus`、`getFile`、`updateFile`、`deleteFile`
- **Flows**　`getFlows`、`createFlows`、`updateFlows`、`deleteFlows`、`createFlow`、`getFlow`、`updateFlow`、`deleteFlow`、`triggerFlowGET`、`triggerFlowPOST`
- **Folders**　`getFolders`、`createFolders`、`updateFolders`、`deleteFolders`、`createFolder`、`getFolder`、`updateFolder`、`deleteFolder`
- **Items**　`getCollectionItems`、`createItems`、`updateItems`、`deleteItems`、`createItem`、`getCollectionItem`、`updateItem`、`deleteItem`、`getSingleton`、`updateSingleton`
- **MCP**　`getMcp`、`postMcp`
- **Metrics**　`getMetrics`
- **Notifications**　`getNotifications`、`createNotifications`、`updateNotifications`、`deleteNotifications`、`createNotification`、`getNotification`、`updateNotification`、`deleteNotification`
- **Operations**　`getOperations`、`createOperations`、`updateOperations`、`deleteOperations`、`createOperation`、`getOperation`、`updateOperation`、`deleteOperation`
- **Panels**　`getPanels`、`createPanels`、`updatePanels`、`deletePanels`、`createPanel`、`getPanel`、`updatePanel`、`deletePanel`
- **Permissions**　`getPermissions`、`createPermissions`、`updatePermissions`、`deletePermissions`、`createPermission`、`getPermission`、`updatePermission`、`deletePermission`、`getUserPermissions`、`readItemPermissions`
- **Policies**　`getPolicies`、`createPolicies`、`updatePolicies`、`deletePolicies`、`createPolicy`、`getPolicy`、`updatePolicy`、`deletePolicy`
- **Presets**　`getPresets`、`createPresets`、`updatePresets`、`deletePresets`、`createPreset`、`getPreset`、`updatePreset`、`deletePreset`
- **Relations**　`getRelations`、`createRelation`、`getRelationByCollection`、`getRelation`、`updateRelation`、`deleteRelation`
- **Revisions**　`getRevisions`、`getRevision`
- **Roles**　`getRoles`、`createRoles`、`updateRoles`、`deleteRoles`、`createRole`、`getRole`、`updateRole`、`deleteRole`
- **Schema**　`schemaApply`、`schemaDiff`、`schemaSnapshot`
- **Server**　`serverInfo`、`ping`、`readGraphqlSdl`、`readOpenApiSpec`、`serverHealth`
- **Settings**　`getSettings`、`updateSettings`
- **Shares**　`getShares`、`createShares`、`updatesShares`、`deleteShares`、`createShare`、`getShare`、`updateShare`、`deleteShare`、`authenticateShare`、`getShareInfo`
- **Translations**　`getTranslations`、`createTranslations`、`updateTranslations`、`deleteTranslations`、`createTranslation`、`getTranslation`、`updateTranslation`、`deleteTranslation`
- **Users**　`getUsers`、`createUsers`、`updateUsers`、`deleteUsers`、`createUser`、`getUser`、`updateUser`、`deleteUser`、`invite`、`acceptInvite`、`getMe`、`updateMe`、`meTfaDisable`、`meTfaEnable`、`generateTwoFactorSecret`、`updateLastUsedPageMe`、`registerUser`、`registerUserVerify`
- **Utilities**　`clear-cache`、`export`、`importBatch`、`import`、`random`、`sort`、`revert`、`generateTranslations`
- **Versions**　`getContentVersions`、`createContentVersions`、`updateContentVersions`、`deleteContentVersions`、`createContentVersion`、`getContentVersion`、`updateContentVersion`、`deleteContentVersion`、`compareContentVersion`、`promoteContentVersion`、`saveContentVersion`
