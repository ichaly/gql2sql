# 无头 CMS 内容工作台示例

本示例用 Directus 的业务场景验收 gql2sql。通用能力由项目提供，宿主配置业务表和策略，前端演示如何消费公开接口。

业务用户通过独立的 [CMS 应用](../cms/src/App.vue)管理内容。网站、小程序或 App 可以使用同一 GraphQL 服务，自行决定内容怎样呈现。引擎管理员使用[配置控制台](console.md)维护资源、关系与策略。两套前端各自构建，示例宿主没有挂载控制台。

页面划分、模型设计与媒体直传方案见[无头 CMS 设计参考](headless-cms-references.md)。

## AI 填写

默认关闭。示例宿主仅在设置 `CMS_AI_ENDPOINT` 时注册对话、生成、取消和只读事件。启用时配置 `CMS_ADMIN_TOKEN` 和 `CMS_AI_MODEL`，按服务需要设置 `CMS_AI_KEY`。地址是完整的 HTTPS Chat Completions 地址，本地无凭证模型可使用 HTTP 的 127.0.0.1 地址。密钥仅由宿主持有。新库随示例初始化。已有库按 [aiDDL](../examples/cms/ai.go) 迁移三张内部表和到期索引。已有任务和事件的库先建对话表，再给任务表增加可空的 thread_id 和 turn_no、二者的联合唯一约束和指向对话的级联外键。原任务的两列保留 NULL。确认事件到任务的级联删除也已启用。

具有应用读取权限的登录账号可以生成结构化对象。表单中点击「AI 填写」，输入提示，检查预览后点击「应用到表单」。只发送提示、可编辑文本字段的名称与标签和输出结构，不自动发送当前表单值。应用只改草稿，保存仍走原集合的权限与校验。生成过程中可停止，停止不撤回已发送到模型的请求内容。事件表保留生成片段和最终结果，当前示例没有自动删除策略。

```graphql
mutation Generate($prompt: String!, $schema: JSON!) {
  aiObject(prompt: $prompt, outputSchema: $schema) { runId }
}
subscription Generation($id: ID!, $pos: String) {
  aiEvents(runId: $id, after: $pos, follow: true) { kind body cursor }
}
query Replay($id: ID!) {
  aiEvents(runId: $id) { kind body cursor }
}
mutation Chat($prompt: String!, $thread: ID, $stock: AiToolApproval! = disabled, $context: AiContext) {
  aiChat(prompt: $prompt, threadId: $thread, stockTool: $stock, context: $context) { threadId runId }
}
query Pending($after: ID) {
  aiPendingTools(after: $after, limit: 3) { runId threadId body cursor origin { kind id eventId revision } }
}
mutation Review($id: ID!, $question: String!, $allow: Boolean!) {
  reviewAiTool(runId: $id, cursor: $question, allow: $allow) { runId }
}
query Conversations {
  aiThreads { id title turns activeRunId }
}
query Messages($thread: ID!, $before: Int) {
  aiMessages(threadId: $thread, before: $before, limit: 20) {
    runId turn role body status
  }
}
mutation RemoveConversation($thread: ID!) {
  deleteAiThread(threadId: $thread) { threadId }
}
mutation Cancel($id: ID!) {
  cancelAiRun(runId: $id) { runId }
}
```

例如传入 `{"prompt":"给春游活动取一个标题","schema":{"type":"object","properties":{"title":{"type":"string"}},"required":["title"],"additionalProperties":false}}`。取回 runId 后传给 Generation 的 id。使用 Generate 时，只有 result 是通过校验的 JSON 文本。输出仅允许结构中声明的属性，嵌套对象同样受限。可选 maxOutputTokens 默认 2048，示例限制为 256 至 8192。一个账号同时只能执行一个表单生成任务，宿主最长运行两分钟。刷新或订阅不会重新发起任务。

## AI 助手

在工作台顶部打开「AI 助手」。首次调用 Chat 省略 thread，之后传回同一 threadId。每轮将 runId 传给 Generation 订阅，result 为回复全文。关窗只断开订阅，重新打开可继续接收。停止需调用 Cancel。使用与 [AI 填写](#ai-填写) 相同的宿主配置。

同一租户内每人最多保留三个对话，每个对话只能同时处理一个问题。首条问题去掉首尾空白后取前 100 个字符用作标题。发送时宿主会把本次问题和该对话最近 20 轮成功问答交给已配置的模型。请勿输入不应外发的信息。失败或取消的轮次保留在记录中，不会发送给模型。

Messages 每次按轮读取，按时间正序返回。将最早的 turn 作为 before 获取上一页，边界不重复。查询他人对话返回空列表。只有本人能确认删除空闲对话，同时清除本地任务和事件。删除不会撤回提供商已收到的信息。

### 媒体库 PDF

仅当宿主将 `CMS_AI_ENDPOINT` 设为 `https://api.openai.com/v1/chat/completions` 且配置了密钥时，才公开以下能力。模型须支持 PDF 输入。沿用媒体库的 50 MiB 文件上限。

在 AI 助手中点击「附上媒体库 PDF」，选择有权查看的原件。点击「发送」时才会把文件上传至 OpenAI。文件将离开当前工作区，使用前请确认允许外发。一次勾选一至十个不同的 PDF，按勾选顺序逐个上传。取消勾选可移除。上传中关闭窗口会取消当前请求并停止后续上传。中途失败可以在当前窗口重试，已收到的引用会复用。后续提问不自动附带原件，取消或失败也不能撤销已经到达提供商的文件。每个文件仍受宿主大小限制，提供商还可能限制总大小。

```graphql
mutation AttachPDF($asset: ID!, $version: String!) {
  aiFileUpload(asset: $asset, version: $version) { id size }
}

mutation AskPDF($prompt: String!, $files: [ID!]!) {
  aiChat(prompt: $prompt, files: $files) { threadId runId }
}
```

先从 assets 读取 id 和 fileVersion，依次作为 asset 和 version。每个文件调用一次 AttachPDF。将上传返回的 id 按顺序组成 files 列表，单文件也使用列表。无文件时省略 files，不传空列表。通过 aiEvents 订阅本轮结果。引用绑定工作区、账号、模型、资源和版本。每次调用模型前重新认证并用一条查询复核整组文件的可见性和版本。任意文件撤权或原件替换会终止生成。引用可由本人再次显式提交，不写入消息历史。

### 附上上下文

点击「添加上下文」，可附上当前集合页面或已保存记录的编号。可再添加最多十项提示或记录，勾选要提供的字段，也可以为记录填写可视元素标识。发送前点击附件可移除。调用 Chat 时的变量示例如下。

```json
{"prompt":"看一下","context":{"page":{"collection":"products","item":"1"},"attachments":[{"prompt":"简洁回答"},{"products":{"id":"1","fields":["stock"],"element":"card"}}]}}
```

附件仅供本轮使用。每次向模型发送请求前，宿主重新读取授权字段。记录不存在或权限不足时停止本轮。对话历史不保存附件快照，模型的回复仍可能引用这些内容。

### 审批通知

本人需要决定的操作进入通知收件箱。在「AI 操作待确认」上点击可打开仍在运行的对应对话，核对参数后再决定。标记已读不会代为批准，仍可从助手的待办查看。没有关联对话的固定任务通过 Pending 和 Review 处理。决定、取消或过期回收时，数据库同时将该任务的未读通知标记为已读。通知不含模型参数或回答，不投递到邮箱。

```graphql
query ReviewNotice($run: String!) {
  notifications(where: {reviewRun: {eq: $run}}, orderBy: {id: asc}) {
    id reviewRun subject state
  }
}
```

已有示例库升级前先停止所有写入，处理完旧待办。旧通知保留，升级不补发历史审批。执行以下变更后，按[示例初始化](../examples/cms/main.go)和[三库触发器生成](../examples/cms/activity.go)安装 settle_review，并按[邮件队列](../examples/cms/notification_mail.go)重建 queue_notification。PostgreSQL 同步替换对应触发函数。缺少 settle_review 会导致决定后通知仍为未读，沿用原邮件触发器会错误地发送审批邮件。

```sql
ALTER TABLE app_notifications ADD COLUMN review_run VARCHAR(40);
CREATE INDEX notification_review ON app_notifications(review_run);
```

### 库存查询审批

提问前可在「本次向模型提供库存」选择「每次询问」或「本轮自动允许」。默认禁用，每轮结束后恢复禁用。允许时会向模型提供该账号可读的商品编号和库存量，后续问答也可能引用回复里的库存信息。模型只能指定一个商品编号，不能提供查询文档。

重新打开助手，点击「待确认」进入对应对话。Pending 返回本人仍有效的待办，使用 runId 翻页，使用 cursor 提交决定。普通库存工具的 origin 为空。调用 Chat 时可将 stock 设为 `ask`。订阅 Generation 收到 asking 后展示 body 中的商品编号。将该事件的 cursor 传给 Review 的 question，id 仍用本次 runId。拒绝时只向模型返回拒绝消息。允许后以当前权限执行 `products(id: $id) { id stock }`，结果始终为列表。等待期间可关闭面板再打开，或用 Cancel 停止。审批时间计入两分钟任务上限，过期后请重新提问。

`always` 允许本轮内的多次库存查询。`disabled` 不向模型声明这个工具。启用多实例时各实例要共享任务表和引擎游标密钥，才能在另一实例直接复用已收到的游标。

## 仅新增表单

只给账号授予文章的新增权限和标题字段时，工作台只展示新增入口。提交后提示成功，不请求主键、列表、详情、计数或记录订阅。没有权限填写必填字段时，集合不显示。账号获得读取权限后，刷新权限即可按可读字段浏览记录。

同一个集合也可以分别设置字段权限。例如只允许读取商品名，新增时允许填写商品名和价格。填写价格即可保存，随后列表、详情和导出只包含可读字段。CSV 导入同样使用新增权限。

## 本机体验

从仓库根目录运行以下命令，打开 [本机工作台](http://127.0.0.1:18670/)。

```sh
(cd cms && pnpm install --frozen-lockfile && pnpm build)
go -C examples/cms run -tags sqlite_fts5 .
```

示例宿主有独立的 Go 模块，使用相对路径加载 `../../cms/dist`。从仓库根目录使用上述命令即可。默认使用内存 SQLite，重启恢复示例数据。SQLite 每连接由驱动复用最多 16 条预编译语句，每次执行重新绑定参数和读取当前权限。需要保留更改时，传入 `-db /path/to/new-demo.db` 指定独立的新文件。示例只初始化空库，不迁移旧示例库。多个进程共用同一数据库时，先由一个进程完成初始化，再启动其他进程。三库均通过现有 `app_store` 识别已初始化的示例。PostgreSQL 和 MySQL 仍限隔离测试库 `cms_e2e`。不要指向业务库。

**示例仅供本机测试。** 未配置任何令牌时，回环地址上的访客具有租户 A 示例管理员权限，能修改账号状态和发布内容。设置下列任意环境变量后，匿名用户可以使用自省、登录和已配置的邀请激活、自助注册与密码找回，访客还可按[公开策略](#访问策略)明确授予的字段和操作读写数据，其他业务读写需要 Bearer 令牌。各固定身份使用不同的随机值，未配置的固定身份不可用。

| 环境变量 | 示例身份 |
|---|---|
| `CMS_ADMIN_TOKEN` | A 管理员，独立于可编辑的账号表 |
| `CMS_READER_TOKEN` | A 只读 |
| `CMS_EDITOR_TOKEN` | A 编辑 |
| `CMS_PUBLISHER_TOKEN` | A 编辑并发布 |
| `CMS_OTHER_TOKEN` | B 编辑 |

### 邮件邀请

默认关闭。设置独立的 `CMS_ADMIN_TOKEN`、本机 SMTP 接收器端口 `CMS_SMTP_PORT` 和工作台首页 `CMS_INVITE_URLS` 后重启示例。多个地址用空格分隔，默认使用第一个。地址须为 HTTPS，只有 localhost 和 127.0.0.1 可用 HTTP。禁止凭据、查询参数和片段。关闭邀请时，界面和自省都隐藏邀请及激活入口，已激活账号仍可使用邮箱登录。

管理员在「账号管理 → 邀请用户」填写邮箱并选择角色。多个邮箱用英文逗号分隔，每批 1 至 100 个，同一批内忽略大小写并去重。单人邀请可填写姓名，留空或批量邀请时从邮箱的 @ 前部分生成。新账号为「待激活」。提交成功后，宿主只对新增或本租户待激活的账号投递邮件，已激活、已停用和其他租户的账号会跳过。

邀请和重发都可以填写邮件主题，最多 120 个字符，不能包含换行或控制字符。留空时使用默认主题。批量邀请共用主题，每人收到独立链接。

在账号列表点击「重发邀请」可以调整角色并发送新链接。原链接即使尚未过期也会失效。待激活账号不能登录，成功设置密码后状态变为「正常」。停用会撤销待激活链接。

管理员无法读取激活凭证。收件人在 12 小时内打开邮件链接，设置 12 至 72 字节的密码，再使用邮箱登录。链接中的凭证放在 URL 片段，进入激活界面后清除。仅打开链接不会激活账号。

```graphql
mutation Invite($email: [String!]!, $role: String!, $inviteUrl: String, $subject: String) {
  inviteUser(email: $email, role: $role, inviteUrl: $inviteUrl, subject: $subject)
}

mutation Activate($code: String!, $password: String!) {
  acceptInvite(code: $code, password: $password)
}
```

批量邀请的变量示例

```json
{"email":["one@example.invalid","two@example.invalid"],"role":"reader","subject":"加入我们的工作台"}
```

已有示例库需要先备份，按 [seed](../examples/cms/main.go) 更新账号表的状态约束和撤销触发器，并将 `app_sessions.delivery` 扩为 TEXT，避免加密后的主题被截断。旧库中有邮箱、没有密码且未停用的受邀者需要转成 `invited` 并重新发送邀请。示例启动时只初始化新库。

角色可选本租户内置和[自定义角色](#角色管理)。传入的 `inviteUrl` 必须完整匹配已配置地址。待发凭证和主题一起加密保存，绑定账号和所选地址，发送成功后清除密文。两个动作都只返回成功标记。动态会话有效期 12 小时，服务端保存令牌摘要和 bcrypt 密码散列。用户在「账号安全」中可以续期或修改密码。续期替换当前会话，修改密码会撤销该账号的全部旧会话并为当前设备签发新令牌。切换账号时注销当前动态会话。停用会删除该账号的动态会话和未使用的激活码，恢复账号也无法重用。环境变量中的固定令牌需在部署环境独立轮换。

除固定管理员外，每次业务操作和每轮订阅刷新通过一条参数化查询检查身份、角色和账号状态。普通账号停用后，新请求会被拒绝，活动订阅在下一次刷新时收到会话过期错误并关闭。客户端清除当前令牌和本地列偏好。角色调整后重新进入工作台以刷新界面权限。切换界面语言不会修改内容。

### 账号状态

管理员在「账号管理」中编辑状态。只有「正常」账号可以登录或继续使用会话。「草稿」「已停用」「已归档」保留账号资料，同时清除该账号的动态会话、待用凭证和拥有的分享。恢复正常后需要重新登录，旧会话不会恢复。固定示例令牌关联的账号在恢复正常后可以再次使用该固定令牌。

有邮箱但尚未设置密码的账号不能手动改为正常。需要把状态设为「待激活」，再从列表重发邀请。已设置密码的账号不能转为待激活。自助注册后，管理员可以在账号管理查看「未验证」账号。停用、归档或更改角色会撤销待用验证链接。管理员手动改为「正常」会直接允许登录，操作前应独立核实身份。

### 自助注册

默认关闭，登录页和自省都不提供注册入口。启用前设置独立的 `CMS_ADMIN_TOKEN`，通过 `CMS_REGISTER_MODE` 选择注册方式，重启示例生效。已有邮件注册实例需要补上 `CMS_REGISTER_MODE=verify`。模式与地址配置冲突时拒绝启动。

| 模式 | 配置与行为 |
|---|---|
| 留空 | 关闭自助注册，清空 `CMS_REGISTER_URLS` |
| `verify` | 需要本机测试邮件接收器端口 `CMS_SMTP_PORT` 与验证地址列表 `CMS_REGISTER_URLS`，默认验证邮箱后才能登录，管理员可在线调整 |
| `direct` | 清空 `CMS_REGISTER_URLS`，无需邮件服务。新账号直接生效，不验证邮箱归属。重复申请不改变已有账号的状态、角色、姓名和密码，未验证账号也不会因此激活 |

两种模式都使用 `registerUser`。部署为 `direct` 时自省不提供 `verificationUrl` 参数和 `registerUserVerify`，登录页显示「创建账号」。只有可信的注册环境才适合免验证模式，不要把邮箱域名作为已验证身份的依据。

工作台地址必须使用 HTTPS，只有 localhost 和 127.0.0.1 可用 HTTP。地址不能包含凭据、查询参数或片段。示例注册到租户 A，`CMS_REGISTER_ROLE` 仅初始化新库的默认角色，未设置时为 `reader`，显式设置为空字符串时不分配角色，另允许 `editor` 或 `publisher`。选择后两者前请核对匿名注册后应拥有的权限。

邮件验证模式下，多个地址用空格分隔，例如 `CMS_REGISTER_URLS="https://studio.example.org/ https://portal.example.org/verify/"`。登录页使用第一个地址。其他 GraphQL 客户端可用 `verificationUrl` 指定列表内的完整地址，包含路径和末尾斜杠。目标页面需要能处理 `#/~verify/` 片段。不能追加查询参数或借用邀请白名单中的地址。选定地址与凭证密文绑定，投递时若已移除该地址，不会改投其他页面。

选择「邮箱登录 → 注册账号」，填写邮箱、密码和可选的姓与名。示例按姓、空格、名初始化显示名称，未填写时使用邮箱的 @ 前缀。重复申请保留最早提交的姓名。通过验证邮件中的链接打开工作台，点击「确认注册」后再登录。链接有效期 15 分钟。验证码放在 URL 片段中，确认界面会移除片段。仅打开链接不会激活账号。若非本人申请，请忽略邮件。

```graphql
mutation Register($email: String!, $password: String!, $firstName: String, $lastName: String, $verificationUrl: String) {
  registerUser(email: $email, password: $password, firstName: $firstName, lastName: $lastName, verificationUrl: $verificationUrl)
}
mutation Verify($code: String!) {
  registerUserVerify(code: $code)
}
```

宿主启用注册后，管理员可以在账号管理的「注册设置」中开关注册、选择默认注册角色和修改邮箱规则。配置邮件验证的宿主还可以切换「注册时验证邮箱」。所有设置在同一个更新中保存，任何原值发生变化都会产生冲突。登录页通过 `registrationSettings(id: 1)` 读取开关。邮件宿主另返回 `verifyEmail`，值为 1 时要求验证。改为 0 后新账号直接生效，不接受指定验证地址，已发链接在有效期内仍能确认原账号。部署为 `direct` 时固定免验证，不公开该字段。旧示例库需为 `app_registration_settings` 补充 `verify_email SMALLINT NOT NULL DEFAULT 1 CHECK (verify_email IN (0,1))`。关闭开关后，服务端拒绝新申请，已发出的有效链接仍可验证。只有管理员可以读取规则或保存设置。保存时校验原值，若其他管理员已修改，请重新打开再编辑。

管理员可选择「不分配角色」。保存时传入 `defaultRole: null`，再次编辑用 `isNull: true` 校验原值。未分配角色且没有有效个人策略的账号可登录、修改语言和退出，工作台提示联系管理员。账号仍可使用个人会话和密码操作，不能查看业务集合。管理员给账号分配角色后，下一次请求按新角色授权。清空角色后，个人策略仍然有效。失去发布权限后，已有分享不可访问。

新申请使用提交时的默认角色。更改默认角色不影响已有账号、待验证账号和已投递的链接。待验证账号重复申请仍保留原角色。管理员通过 `roles` 查询角色名，`defaultRole` 为可空 String，由租户内外键校验，访客不能指定角色，也不能读取当前默认值。

```graphql
mutation SetRegistrationRole($previous: String!, $next: String!) {
  registrationSettings(
    where: {id: {eq: 1}, defaultRole: {eq: $previous}}
    update: {defaultRole: $next}
  ) { defaultRole }
}
```

在「邮箱规则」中选择「满足全部条件」或「满足任一条件」，点击「添加条件」后选择文本比较、完整正则匹配、排除或子分组。选择「不限」清除限制。规则检查在邮箱去除首尾空白并转为小写后、限流和密码散列前执行。未匹配时不创建账号、不发送邮件。邀请和密码找回不受影响。

新库用 `CMS_REGISTER_EMAIL_FILTER` 初始化[文本组合条件](extensions.md#文本组合条件)，留空时不限制邮箱。重启不会覆盖已保存的设置。管理员可以用「属于列表」逐行输入完整邮箱，通过「排除」取反。邮箱先统一为小写，名单按小写填写。包含、开头和结尾匹配也有忽略大小写的选项。例如以下配置允许两个域名，排除以 test- 开头的邮箱。

```sh
export CMS_REGISTER_EMAIL_FILTER='{"and":[{"or":[{"endsWith":"@example.org"},{"endsWith":"@example.net"}]},{"not":{"startsWith":"test-"}}]}'
```

管理员通过 GraphQL 读取的 `emailFilter` 是 JSON 文本。保存时将新的规则对象传给 `TextFilter`，条件中的 `$old` 保持原文。返回空列表表示没有匹配原值的可更新行。

```graphql
mutation SaveFilter($old: String!, $filter: TextFilter!) {
  registrationSettings(where: {id: {eq: 1}, emailFilter: {eq: $old}}, update: {emailFilter: $filter}) {
    enabled
    emailFilter
  }
}
```

**旧示例库迁移**　先备份设置。将 `app_accounts.role` 和 `app_registration_settings.default_role` 改为允许 NULL，改用[角色表外键](#角色管理)，并按新定义重建 `revoke_sessions` 触发器。按 `examples/cms/main.go` 新表定义创建 `app_registration_settings`，保留租户 A 的主键 1 和原开关。将之前部署使用的注册角色填入新增的 `default_role` 列。若已有 `email_filter` 列，直接保留其值。旧列 `email_pattern` 为非空正则时，将其用 JSON 编码为含单个 `regex` 键的对象，原值为空时写入 `{}`。写入 `email_filter` 后核对新旧规则和开关，再切换表。MySQL 使用 `utf8mb4_0900_bin` 保证原值比较区分大小写。尚无设置表时插入主键 1、租户 A、开关 1、初始规则和默认角色。旧环境变量 `CMS_REGISTER_EMAIL_PATTERN` 已移除。

新邮箱、已注册邮箱及触发限流的有效申请均返回相同的受理提示。租户由宿主指定。邮箱去除首尾空白并转为小写，密码要求 12 至 72 字节。密码仅存散列。邮件验证模式下，首次申请创建「未验证」账号。重复申请保留原有密码与资料，替换旧验证码。验证前不能登录。注册与邀请共用内部凭证表，按用途隔离。投递成功清除密文，凭证到期后不可使用。验证时校验用途、有效期、租户及账号状态，在同一事务中消费验证码并激活账号。

注册与密码找回复用[事务提交后通知](transactions.md#事务提交后通知)及同一个投递进程。该示例仅使用本机 SMTP。限流为进程内策略，多实例统一限流、跨实例投递去重未覆盖。

旧演示库需要先备份。建议用新库按 [seed](../examples/cms/main.go) 初始化。保留旧库时需要迁移账号状态约束和凭证撤销触发器，作废旧链接，并将旧申请表 `app_registrations` 移出自动发现的数据库。检测到旧表时宿主拒绝启动，防止暴露内部凭证。

### 个人资料

邮箱账号登录后，选择「个人资料」并打开本人记录，可分别修改姓、名、职务、所在地和个人简介，并从媒体库选择或清空头像。已保存的图片在编辑器中显示缩略图。显示名称和邮箱只读。修改姓、名不会改动管理员设置的显示名称。旧示例库需在 `app_accounts` 上添加允许为空的 `first_name`、`last_name` 两列，类型为 `VARCHAR(80)`，无需拆分已有显示名称。管理员仍从「账号管理」维护账号。固定的非管理员令牌没有个人资料入口。资料和管理员视图共用 `accounts` 集合及标准编辑器。

```graphql
query MyProfile {
  accounts { id name email title location description avatarId avatar { id name } }
}
mutation EditProfile($id: ID!, $patch: AccountsPatch!) {
  accounts(id: $id, update: $patch) { id title location description avatarId }
}
```

普通邮箱会话只允许访问所在租户的本人记录，服务端对列表、计数和更新使用相同的行条件。角色与账号状态不能用作读取、过滤、排序或写入字段。资料列可以显式传 null 清空。旧示例库需要先备份，缺少文本字段时先补齐。

```sql
ALTER TABLE app_accounts ADD COLUMN title TEXT;
ALTER TABLE app_accounts ADD COLUMN location TEXT;
ALTER TABLE app_accounts ADD COLUMN description TEXT;
```

头像还需要按[示例建表定义](../examples/cms/main.go)补齐可空的 `avatar_id`、固定为 1 的 `avatar_kind`、索引和两条外键。单列外键用于发现媒体关联，复合外键按媒体编号、租户和图片标志共同校验。SQLite 旧库需重建账号表并保留原始数据、索引和触发器。演示库可直接使用新文件启动。仅新增文本字段的旧库无法使用头像功能。

### 账号语言

邮箱账号首次进入工作台默认显示简体中文。使用侧栏或顶栏的语言按钮切换，保存成功后才切换界面。其他浏览器在登录或重新加载工作台时读取账号偏好。退出后恢复当前浏览器的本地语言。登录页与固定令牌只修改浏览器偏好。语言设置不改系统翻译、内容译本或 API 名称。

```graphql
query Preferences {
  accountPreferences {
    language lastPage appearance defaultAppearance
    lightPrimary darkPrimary lightBackground darkBackground
  }
}
mutation SwitchAppearance($mode: AccountAppearance!) {
  setAccountAppearance(appearance: $mode)
}
mutation SwitchLanguage($language: AccountLanguage!) {
  setAccountLanguage(language: $language)
}
```

`AccountLanguage` 可自省，取值为 `zhCN` 和 `enUS`。只允许已登录的邮箱账号读写自己的语言，接口没有目标账号参数。只有请求偏好时才按主键读取语言，普通集合不公开数据库列。旧示例库启动新版前需备份，并按 [seed](../examples/cms/main.go) 为 `app_accounts` 添加列。新库自动创建。

```sql
ALTER TABLE app_accounts ADD COLUMN ui_language VARCHAR(5)
  NOT NULL DEFAULT 'zh-CN' CHECK (ui_language IN ('zh-CN', 'en-US'));
ALTER TABLE app_accounts ADD COLUMN last_page VARCHAR(512) NOT NULL DEFAULT '';
ALTER TABLE app_accounts ADD COLUMN theme_overrides JSON;
ALTER TABLE app_accounts ADD COLUMN ui_appearance VARCHAR(7)
  NOT NULL DEFAULT 'inherit' CHECK (ui_appearance IN ('inherit', 'auto', 'light', 'dark'));
```

### 工作台外观

邮箱账号在侧栏选择站点默认、跟随系统、浅色或深色。个人设置为 `inherit` 时使用本租户的站点默认值。设为 `auto` 会直接跟随浏览器，包括系统在使用中切换深浅色的情况。固定的 `light` 和 `dark` 优先于站点与系统。其他浏览器在登录或刷新后生效。退出时清除工作台主题，登录页仍按公开设置展示。

站点是否公开登录信息不影响已登录成员读取默认外观。个人深浅模式只通过上面的偏好接口读写。固定令牌无法调用 setAccountAppearance。

在“个人资料”中分别编辑浅色和深色的主色、页面背景，颜色使用 `#RRGGBB`。账号资料与站点设置共用引擎的 JSON 成员更新。账号管理员也可以在账号管理中修改相应资料。工作台按键选择站点已指定的颜色，再取个人颜色，最后用内置值。例如站点指定了浅色主色，其余三项仍可使用个人设置。保存不会覆盖被站点配色遮盖的个人值。保存本人资料或本站设置后重新查询一次工作台偏好，退出后移除这些颜色。

```graphql
mutation PersonalColors($id: ID!) {
  accounts(id: $id, update: {mergeThemeOverrides: {darkPrimary: "#99bbff"}}) {
    id darkPrimary
  }
}
```

以上 mutation 返回个人保存值。查询 accountPreferences 的同名字段返回合并后的颜色，未设置时为 null。普通邮箱账号只能修改自己的资料。

### 恢复上次页面

邮箱账号从工作台首页重新登录时，恢复最后保存的集合、详情、概览或权限页。直接打开的链接优先。当前账号看不到该集合时，回到首个可用集合。详情仍通过授权查询读取，记录删除或失去访问权时关闭详情并显示提示。固定令牌和分享访客不参与。

```graphql
mutation TrackPage($page: String!) {
  setLastPage(lastPage: $page)
}
```

传入 `/products/1` 这样的内部路径，空字符串清除记录。路径最长 512 字节，详情编号限英文字母、数字、下划线和短横线。工作台不会记录分享入口、查询参数和新建草稿。停留 250 毫秒后才保存，快速切换页面时合并中间变化。同一标签页按顺序写入，多个浏览器以最后成功写入为准。网络中断或立即关页可能保留上一条记录。

语言与页面共用一次偏好查询。旧版的 `accountLanguage` 查询已替换为 `accountPreferences`，现有示例库需补齐上面的两列。两列都不公开给普通集合。新库的会话撤销触发器只在角色或账号状态变化时处理撤权。

### 双因素认证与找回密码

邮箱账号在「账号安全」输入当前密码，使用验证器扫描二维码或手动录入密钥，10 分钟内提交六位动态码。绑定请求与当前会话关联。启用和关闭都会轮换会话，其他设备需要重新登录。启用后邮箱登录和关闭认证均需未使用过的动态码。示例使用 30 秒时间片，接受前后各一个时间片，数据库条件更新拒绝重复或更早的时间片。固定令牌不参与验证器绑定。

文件库使用同路径的 `.key` 文件保护动态码密钥与待投递的重置码，首次创建时权限为 0600。该文件需保密，备份后分开保管，不要提交仓库。内存库只使用进程内密钥。此示例没有提供丢失验证器后的人工恢复流程。

启动前用 `CMS_SMTP_PORT` 指向专用的本机测试邮件接收器。宿主只连接回环地址，未配置时不注册找回动作，界面也不显示入口。选择「邮箱登录 → 忘记密码」，填写邮箱，使用收到的重置码设置新密码。对未知邮箱显示同一提示。新请求替代旧码，重置码 15 分钟有效，重置成功后注销旧会话，用户需要重新登录，双因素认证保持不变。待投递密文与摘要同事务写入，成功投递后清除密文。投递失败 30 秒后重试，空队列不轮询。限流在示例进程内按账号生效。

对应 [Directus 身份认证](https://directus.com/docs/api/authentication)和[用户管理](https://directus.com/docs/api/users)中的业务操作。此处使用一次性重置码，未配置自定义跳转链接和外部邮件服务。

### 分享单条记录

管理员和发布者可在文章、商品或图片详情中打开「分享链接」，设置名称、可选密码、开始与结束时间、访问次数上限。链接包含随机标识，请按访问凭证保管。链接可指向草稿，访问者看到的是该记录的当前内容。不要用真实业务数据做本机演示。

访客先通过 `shareInfo` 读取名称和是否需要密码，点击「查看内容」才通过 `accessShare` 获取限时只读会话。授权成功扣一次额度，错误密码不扣次数。获准会话最长 15 分钟，期间可订阅同一行的变更。访问次数用尽会拒绝新会话。密码和时间限制调整会清退旧会话。链接到期、撤销、删除原记录或创建人失去发布权限后，旧会话不能再读。分享页将凭证保留在内存，独立于登录工作台的账号。

访客只能查询该行对外开放的标量，不能访问其他集合、关联、聚合或写操作。当前没有自定义继承角色、附件打包和批量创建分享入口。示例只监听本机，链接用于同机浏览器测试。默认演示模式允许本机访问者直接以管理员身份进入工作台，需要验证隔离时请先配置固定令牌。

## 接入自己的服务

在 [Go 宿主](../examples/cms/main.go) 通过 `Config.Extensions` 注册 `cms.Register(collections, defaults)`，用 `map[string]cms.Collection` 指定可管理表，键和字段提示使用物理名。配置 `StripTablePrefixes: []string{"app_"}` 后，`app_products` 对应 `products`。展示名称、默认显示列和输入控件由宿主提供。集合的 `Display` 同时为引擎登记[名称提示](operations.md#名称提示)的显示列，不要对同一表重复登记。工作台仍通过授权后的 `cms.display` 选择显示字段。CMS 选表只决定工作台范围，数据库访问范围由资源白名单和 Policy 控制，必须独立配置。

```graphql
query Studio {
  cms {
    name zh en key display defaultView count live canCreate canDelete stateField editableState publishedValue
    transitions { name from to zh en }
    history historyKey historyFields
    memberships { name target set }
    fields {
      name type zh en control options target relation binding
      nullable required creatable writable operators sortable groupable metrics
    }
  }
}
```

工作台把上述结果和自省中的参数类型合并，请求时只将受信的字段名写入操作文档，表单值通过变量传递。业务请求、文件内容、元数据、查询及订阅都使用 `/graphql`。部署时可用 `VITE_GRAPHQL_ENDPOINT` 指定端点。服务端应接入自己的身份认证、令牌生命周期、白名单和审计策略，按请求校验行列权限。静态前端不需要数据库连接。

## 角色管理

管理员打开「角色管理」，新增角色时填写名称并选择上级。打开已有角色可查看路径、进入下级或新建下级。要调整继承关系，选择新的上级并点击「更换上级」。管理页面通过自省发现 `moveRoles`，与文件夹共用[批量更换上级](transactions.md#批量更换上级)。

内置根角色为 `reader`、`editor`、`publisher`，不可修改和删除。自定义角色名称在租户内唯一，最长 20 个字符，创建后固定。角色可维护说明和图标。名称不能包含控制字符或首尾空白。已有下级、账号、注册设置、视图、通知步骤或限制引用时，先调整这些引用再删除。账号、邀请、注册设置和角色限制使用同一份角色列表。

每个账号可分配一个角色。服务端每次认证在同一条 SQL 中沿上级查找基础权限，累加各层限制。商品分类范围冲突时拒绝认证。分享链接重新核对所有者是否仍有发布权限及可见范围。

### 访问策略

在账号管理或角色管理中勾选记录，打开「访问策略」。要给两类记录分配相同策略，点击「同时编辑」旁的另一个集合，勾选记录后点击「应用」。这一步只调整选择范围。核对已选数量和策略，再点击「保存」。

全选项表示所有记录都有这项策略，半选项表示只有部分记录拥有。保持半选可保留差异。勾选会统一分配，取消勾选会统一撤销。如果其他人在编辑期间修改了其中一条记录的关联，本次操作整体取消，重新打开后再编辑。

管理员在「账号策略关联」或「角色策略关联」中打开单条记录，可以修改排序值，按排序值列排序。排序不会改变策略继承或合并结果。关联记录使用独立 UUID。需要按账号或角色设置完整策略集合时，使用「访问策略」。

```graphql
query {
  accountPolicies(orderBy: {sort: asc}) { id accountId policyId sort }
  rolePolicies(orderBy: {sort: asc}) { id roleId policyId sort }
}
```

管理员在「访问规则」里可以同时查看账号和角色的策略关联。按策略名称筛选，勾选一个或多个关联后点「删除」，确认后只撤销选中的绑定。策略、账号和角色均保留。以下查询按规则 UUID 排序，下一页增加 offset。删除时传入查询返回的规则 id。撤销只按 UUID 定位，如果其他人已转移该规则，撤销会移除转移后的绑定。

```graphql
query Rules($offset: Int!) {
  accessRules(orderBy: {id: asc}, limit: 20, offset: $offset) {
    id policyName policyId accountId roleId sort
  }
}

query RulePage($filter: AccessRulesWhere!, $offset: Int!) {
  all: accessRules { countRows }
  matched: accessRules(where: $filter) { countRows }
  page: accessRules(where: $filter, orderBy: {id: asc}, offset: $offset, limit: 20) {
    id policyName ownerKind
  }
}

query SearchRules($q: String!) {
  page: accessRules(search: $q, orderBy: {id: asc}, limit: 20) { id policyName sort }
  matched: accessRules(search: $q) { countRows }
}

mutation EditSearchResults($q: String!, $n: Int!, $patch: AccessRulePatch!) {
  updateAccessRules(search: $q, expectedCount: $n, patch: $patch) { id sort }
}

mutation CreateRules($items: [AccessRuleInput!]!) {
  createAccessRules(items: $items) {
    id ownerKind sort policy { name } role { name } account { id }
  }
}

mutation EditRules($changes: [AccessRuleChange!]!) {
  updateAccessRules(changes: $changes) {
    id policy { name } sort
  }
}

mutation EditMatching($where: AccessRulesWhere!, $patch: AccessRulePatch!, $n: Int!) {
  updateAccessRules(where: $where, patch: $patch, expectedCount: $n) {
    id sort policy { name }
  }
}

mutation RevokeMatching($where: AccessRulesWhere!, $n: Int!) {
  deleteAccessRules(where: $where, expectedCount: $n)
}

mutation RevokeRules($ids: [ID!]!) {
  deleteAccessRules(ids: $ids)
}
```

指定主键时，单条和批量修改都使用 EditRules。每次传 1 至 200 项，每个 UUID 只能出现一次。以下变量给两条规则设置不同排序，第一条同时检查原值。替换为当前库中的 UUID 和策略编号后使用。

```json
{
  "changes": [
    {
      "id": "00000000-0000-4000-8000-000000000001",
      "expected": { "roleId": "1", "policyId": "859", "sort": 7 },
      "patch": { "sort": null }
    },
    {
      "id": "00000000-0000-4000-8000-000000000002",
      "patch": { "sort": -77 }
    }
  ]
}
```

`expected` 是该行修改前的完整快照。提供时必须包含主体和策略，省略排序表示原排序为空。任一行原值不符、目标缺失或关联冲突都会使整批失败。

按条件统一修改用 EditMatching。例如 `{"where":{"policy":{"name":{"eq":"库存"}}},"patch":{"sort":10},"n":3}` 只在恰好匹配三条时修改。RevokeMatching 只传 where 和 n。条件和显式主键不能混用。按条件修改的返回值默认按 UUID 升序排列。只改一页时可在动作参数中添加 `orderBy: [{sort: descNullsLast}], offset: 10, limit: 5`，跳过前十条并选取接下来的五条。预期数量 n 应等于所选页的实际行数。也可按单值关联排序，例如 `orderBy: {account: {id: ascNullsFirst}}` 会先排列无可见账号的规则，再按账号编号升序排列。

用 SearchRules 传入 `{"q":"库存"}` 核对匹配数。若匹配两行，可用 EditSearchResults 传入 `{"q":"库存","n":2,"patch":{"sort":10}}`。查询、修改和撤销都可同时提供 `search` 和 `where`，取两者的交集。

在「访问规则」里搜索或筛选后，不勾选单行即可选择「编辑筛选结果」或「删除筛选结果」。操作作用于提交时匹配条件的全部页面。能读取准确数量且至少匹配一条时显示操作按钮。窗口里会显示预期数量，保存时数量不符则整批失败。超过 200 条时仍只提交一个 GraphQL 突变，引擎在同一事务内[分批执行](extensions.md#按条件选择动作目标)。若需保证每个成员及原值保持不变，请勾选具体记录进行修改。

需要筛选前后的数量时使用 RulePage。例如传入 `{"filter":{"policyName":{"contains":"库存"}},"offset":0}`。all 只统计当前身份可见的记录，matched 应用同一过滤条件，两者均不受 page 的页长和偏移影响。

新增时选择账号、角色或公开访问，指定策略，可选填 -2147483648 至 2147483647 的排序值。批量创建按 items 顺序返回记录，更新按 changes 顺序返回。可直接选取策略、角色和账号。表单保存后会刷新当前列表，提交时设置 `returnRows: false` 省去重复读取。编辑时可以转移到另一主体，UUID 保持不变。批量编辑可统一更改策略或主体。勾选「修改排序值」后按行预填原值，每行可以单独更改或留空。省略字段保留原值，传入 `sort: null` 清空排序。更换主体只需传入新的 accountId 或 roleId。一个主体不能重复绑定同一策略。

「公开访问」用于设置本站访客和无角色账号可执行的操作。在访问策略中创建自定义策略，在「策略权限」为商品名称添加读取权限，可再限定分类。然后在「访问规则」选择「公开访问」并绑定该策略。列表的「主体类型」可以区分这三类绑定。

通过接口设置公开访问时，必须在同一输入中显式传入 `roleId: null` 和 `accountId: null`。新增时漏填主体会被拒绝。修改时省略这两个字段保留原主体。匿名访客使用本站租户 A 的公开策略。未分配角色的登录账号把本租户公开策略与账号直属策略合并，同一策略只生效一次。已有角色的账号不继承公开策略。公开绑定只使用明确设置的集合和字段权限，不继承策略的读者、编辑、发布者等级。

**公开绑定也可能允许写入。** 绑定前检查新增、修改和删除权限。写入沿用字段限制、行条件、默认值和校验，默认值对应的字段也需获准新增。匿名操作在活动表中保留操作编号，账号为空。暂停策略、转移或撤销绑定后，下次请求重新判断。测试时须配置至少一个固定令牌，否则本机示例按管理员运行。

表单保存时按 ids 顺序将原来的 accountId、roleId、policyId 和 sort 作为 expected 提交。任何一行已变更，整批回滚。直接调用时省略 expected 将基于数据库当前值更新。

一次可创建、更新或撤销 1 至 200 条规则。传入空列表、重复 ID、已删除或无权访问的 ID 时整批失败。不同来源出现相同 UUID 时也拒绝删除。请刷新后重新选择。

管理员可以把多个策略分配给一个账号、一个角色或两者。账号继承上级角色的策略。相同策略只计一次，暂停后所有绑定都保留，下一次请求不再使用该策略。内置角色初始绑定同名策略。角色限制、租户范围、审批流程和管理员专属操作仍由宿主约束。

以允许读者调整商品库存为例，先在「访问策略」新增策略，基础权限选择「自定义」，策略状态选择「正常」。在「策略权限」选择该策略、商品、修改和库存。打开「账号管理」或「角色管理」，勾选一行，点击「访问策略」并选择要保留的全部策略，保存后生效。没有基础读取权限时，再添加商品名和库存的读取授权。只有商品名和库存读取权限的账号可以按这两列筛选，不能按价格排序或汇总价格。

每条权限对应一个集合、操作和字段。读取、新增和修改分别取有效策略的字段并集，选「全部字段」覆盖同一集合及操作的单字段授权。读取授权包含定位记录所需的主键。删除始终针对整条记录。修改与删除的筛选条件还需读取权限。审批、关联替换等自定义动作仍受宿主单独控制。批量新增多条权限时，全部字段使用 `fieldName: "*"`。

商品和文章权限可以选择「授权分类」，默认的「全部分类」表示这条权限不限制分类。文章还可选择「授权作者」，默认「全部作者」。每条权限内的分类和作者必须同时匹配。同一策略中，集合、操作、字段、分类和作者完全相同的权限只能保存一次。读者、编辑和发布者的基础权限仍然生效。需要完全按分类限制可见行时，使用「自定义」基础权限并检查账号和上级角色的其他授权。

同一字段取所有生效策略授予范围的并集。仅限定一种关系时用 [IDSet](policy.md#按整数集合限制行)，组合条件用 [MatchAny](policy.md#合并多列行条件)，最多 200 组。跨字段请求只返回所有字段都被授权的记录，没有共同范围时拒绝该请求。例如商品名在分类 2、3 可读，库存只在分类 3 可读，同时请求两列只返回分类 3。修改和删除还要满足用来定位记录的字段权限。角色限定分类始终有效。新增时自动填写唯一组合指定的分类和作者，存在多个候选组合时拒绝新增。更新不能改动任何授权分支使用的关系。没有发布权限的账号只能修改或删除授权范围内的草稿。

译文与评论的读取、更新和删除还要满足[原文的读取条件](policy.md#继承关联表的行权限)。授权这些集合时，同时给账号授予对应文章的读取权限。新增时通过文章关联选择可见原文。修改评论仍限本人，译文仍遵守草稿和发布规则。调整文章分类或作者范围后，已打开的译文列表会随订阅刷新。

例如，标题允许读取旅行分类，正文允许读取林安的文章，同时请求两列时只能看到林安撰写的旅行文章。若另有两条更新规则分别允许「旅行、林安」和「设计、周禾」，则不能据此修改周禾的旅行文章。

下面示例假设新策略编号为 101，目标账号尚未直接绑定策略，为分类 2 和 3 添加库存修改权限。保存前可通过 `accounts(id:"reader"){policies{id}}` 读取当前集合，用作 `expectedIds`，遇到并发修改需重新加载。

```graphql
mutation AssignInventory {
  permissions(insert: [
    {policy: {connect: 101}, collection: "products", operation: "update", fieldName: "stock", category: {connect: 2}}
    {policy: {connect: 101}, collection: "products", operation: "update", fieldName: "stock", category: {connect: 3}}
  ]) { id }
  setAccountPolicies(changes:[{id: "reader", ids: [101], expectedIds: []}])
}
```

角色使用 `setRolePolicies`，角色编号为整数。删除策略会同时删除该策略的权限和两类绑定。

升级旧示例库前先备份。一次性测试库可直接重建。保留数据时按 [policyDDL](../examples/cms/policies.go) 和 [seed](../examples/cms/main.go) 对应方言的主键规则迁移。缺少策略表时还需初始化内置策略和角色绑定。

迁移前备份数据并暂停写入。按[宿主建表定义](../examples/cms/policies.go)重建 `app_account_policies` 和 `app_role_policies`，保留租户外键、级联规则、组合唯一约束和索引。排序列由 SMALLINT 扩至可空的 INT4。已有独立主键的库须原样复制 UUID 和排序值。更早的组合主键库只复制主体、策略、租户三列，由数据库生成 UUID。核对每租户行数、绑定和原有 UUID 后再切换。

新建 `app_public_policies`，初始为空，按租户和策略保证唯一。重建 `app_access_rules` 视图，通过 UNION ALL 合并三张表，保留 `owner_kind`、租户和策略名称。确认三表 UUID 无交集，每租户的视图行数与三表合计相等。启动检查覆盖缺失的表和列，排序列宽度需自行核对。示例不会自动迁移已有数据。

- `app_permissions` 保留策略、分类和租户外键。补齐非空 `field_name` 和可空 `category_id`，缺少这些列的历史记录分别填入 `*` 和 `NULL`。分类仅适用于商品和文章。增加可空的 `author_id`、作者外键及租户联合外键，已有记录填入 `NULL`。作者仅适用于文章。
- 按表定义增加存储生成列 `category_key` 和 `author_key`，用 `*` 代表该维度不限。将旧唯一约束替换为 `(tenant_id, policy_id, collection, operation, field_name, category_key, author_key)`。SQLite 需要重建表，复制普通列时不要写入生成列。两个生成列均不公开给 GraphQL。

### 新增默认值

管理员打开「新增默认值」，选择所属策略和集合。比如在商品集合选择库存，填写默认整数 12，保存后把策略分配给账号或角色。新增商品时留空库存将写入 12，显式填写 0 则写入 0。已有记录不会回填。

```graphql
mutation CreateStockDefault($policy: ID!) {
  fieldDefaults(insert: {
    policy: {connect: $policy}
    collection: "products"
    fieldName: "stock"
    integerValue: 12
  }) { id collection fieldName integerValue }
}
```

示例开放商品库存、作者介绍、文章正文、内容翻译正文，以及商品和文章的分类。在「默认值字段」选「分类」后，从「默认分类」选择当前租户的分类。新增时省略分类才会应用默认值。显式传入 `category: null` 保留空值。若行范围已强制指定商品或文章分类，请勿同时配置分类默认值，否则新增会被拒绝。库存允许 0 至 32767。文本字段填写默认文本。账号与角色绑定的多个策略给出相同值时合并，值冲突时须明确填写该字段。暂停策略后下一次请求重新计算。删除策略将级联删除默认值。默认值和手填值共用创建权限及[写入校验](#写入校验)，无权写入的字段不能靠默认值补入。

[示例宿主](../examples/cms/field_defaults.go)在加载账号权限时一并读取默认值，复用[引擎新增默认值](transactions.md#新增默认值)。旧示例库需备份后按 `defaultDDL` 和 [seed](../examples/cms/main.go) 中对应数据库的自增规则创建 `app_field_defaults`，已有旧版表时需按新定义迁移，补齐 `category_id`、外键和取值约束。缺表或缺列时启动检查会提示。

### 写入校验

管理员在「写入校验」选择策略、集合、操作和字段。比如要限制库存下限，选择「商品」「修改」「库存」「最小值」，填写 5。保存后绑定策略。编辑提交库存 4 时会收到错误提示，可直接修改为 5 再保存。暂停策略后，下一次请求重新计算规则。

- 必填拒绝空值、空白文本和删除 JSON 成员。新增还检查缺失字段，修改只检查提交的字段。
- 最小值和最大值按整数大小或 Unicode 码点数比较，包含边界。允许空值，需要非空时另加必填。
- 账号及角色的所有生效策略共同约束该账号，每条规则都须通过。规则自身不授予写权限，也不按商品分类划分。管理员免检。自定义动作中的直接 SQL 需单独处理。

[示例宿主](../examples/cms/validations.go)在九个集合中开放指定字段，复用[引擎输入校验](transactions.md#写入输入校验)。已有样例库需先按 `validationDDL` 增加 `app_validations` 表，再启动新版本。

### 搜索流程

管理员可以按名称、流程说明、事件和状态搜索自动化流程。流程说明和标签也会显示给有权手动执行该流程的用户，请勿写入内部操作参数。打开手动菜单后，如有多个可用流程，可在本地按名称、说明或标签筛选。再次打开菜单会重新查询。已有数据库需先执行 `ALTER TABLE app_flows ADD COLUMN description VARCHAR(500)`。

```graphql
query FindFlows($text: String!) {
  flows(search: $text, orderBy: {id: asc}, limit: 5) { id name description tags }
}
```

在「流程标签」中输入文字，按回车添加。已有数据库要给 `app_flows` 增加可空的 `tags` 列，PostgreSQL 用 `TEXT[]`，MySQL 和 SQLite 用 `JSON`。按标签查询使用数组条件，未填标签的记录与显式写入空数组的记录分别用 `isNull: true` 和 `containedIn: []` 筛选。

```graphql
query TaggedFlows {
  flows(where: {tags: {containsAll: ["integration", "catalog"]}}, orderBy: {id: asc}) {
    id name tags
  }
}
```

### 手动执行流程

管理员在「自动化流程」选择手动触发，指定一个或多个目标集合，配置入口步骤和操作后启用。支持文章、译文、商品、资产、作者、分类、标签和文件夹。省略目标时仅适用文章。「显示位置」默认为列表和详情（`both`），可选仅列表（`collection`）或仅详情（`item`）。位置只控制菜单展示，不能代替授权。已有示例库需为 `app_flows` 增加可空的 `location VARCHAR(12)` 列并同步示例约束。详情自动使用当前记录。列表默认必须选择记录，未选择时按钮禁用。成功后清空选择并刷新。设为可选后，未选择记录时也能在集合工具栏执行，传入空列表。每次只对当前集合执行。

从自省和集合元数据读取可用动作。菜单与执行检查同一组字段权限，文章还需要读取正文和日期。菜单只返回当前租户在该集合启用的手动流程。分享链接无法执行。点击「执行」加流程名直接执行，带省略号的流程需先确认。切换集合或更改选择会清空输入。文章详情有未保存的改动时先保存。

勾选「执行前确认」后，可以直接保存，也可以填写确认说明并添加参数。GraphQL 配置中，`confirmation: {}` 表示只确认，`confirmation: null` 关闭确认。每项设置参数名、显示名称、类型和是否必填。支持单行文本、多行文本、整数、小数、布尔值、日期、时间和日期时间，最多 64 项。日期（date）使用 `YYYY-MM-DD`，时间（time）使用 `HH:mm`，日期时间（dateTime）使用 `YYYY-MM-DDTHH:mm`。这三类值按本地日历字符串传递，不接收时区或秒数。提交时传原生 JSON 对象，例如 `{"reason":"复核","count":0,"approved":false}`。未填的可选参数可省略。服务端在执行前按当前配置检查类型、必填项和未知字段。必填文本不能全为空白，零和否均有效。取消不触发动作。已有示例库需为 `app_flows` 增加可空的 `confirmation JSON` 列及表级约束 `CHECK(confirmation IS NULL OR event='manual')`。

```graphql
query ManualFlows {
  manualFlowsOnArticles { id name location optional confirmation }
}
mutation ConfigureFlow {
  flows(insert: {name: "复核", event: "manual", targets: ["products", "tags"], selectionMode: "optional"}) {
    id targets selectionMode
  }
}
mutation TriggerFlow($id: ID!, $keys: [ID!]!, $values: JSON) {
  triggerFlowOnArticles(id: $id, keys: $keys, values: $values)
}
```

上例中查询与执行针对文章。配置示例另建商品和标签流程，启用后分别使用对应集合的菜单和动作，例如 `manualFlowsOnProducts` 与 `triggerFlowOnProducts`。目标列表类型为 `[String!]`，显式列表必须非空、名称有效且不重复。

最多选择 200 个不同主键，服务端在事务中[核对所选记录](extensions.md#按主键检查动作目标)。整批执行一次，脚本通过 `$trigger.body.collection` 和 `$trigger.body.keys` 读取集合和有序主键。正文、日期检查和文章通知只能用于已选文章。没有失败分支的步骤失败时撤销本次全部写入。同步响应为最后一步的 JSON 文本，无输出时为 null。执行记录保存 `collection`，单条保存 `itemId`，多条或空选择保存有序 `itemIds`。手动触发本身不改变发布状态。

已有样例库需按 [flowDDL](../examples/cms/flows.go) 更新约束。为 `app_flows` 增加可空的 `targets`（PostgreSQL 用 `TEXT[]`，其他两库用 JSON）和 `selection_mode VARCHAR(12)`。将 `app_runs` 的 `article_id`、`article_ids` 改名为 `item_id`、`item_ids`，两列可空。新增 `collection`，历史行回填 `articles` 后设为非空。示例不会自动迁移旧库。

### 通知收件箱

通知列表和详情中的文章标题可直接打开来源记录。返回收件箱不会自动改变阅读或归档状态。链接使用当前 GraphQL 结果中的关联对象和主键，手动通知没有文章链接。

「通知」默认打开收件箱。选择一条或多条通知后点击「归档」。在「已归档」选择记录可移回收件箱。归档位置 `status` 与阅读状态 `state` 独立，归档不会标记已读。切换时清空当前选择，列表、计数、搜索和订阅都使用当前位置。没有修改权限时隐藏移动操作。

有编辑权限时可点击「发送通知」选择同工作区账号。主题必填，最多 120 个字符，正文为可选纯文本，最多 4,000 个字符。发送时只接受 1 至 100 个互不重复的活跃账号，任一接收人不可用则整批回滚。发送人由当前身份确定，只有接收人能读取该通知。审批通知仍关联文章，手动通知不关联文章。

```graphql
mutation {
  sendNotification(requestId: "proof-2026-12-17-1", recipients: ["publisher", "reader"], subject: "校对安排", message: "请查看本期草稿。")
}
```

每次新发送使用新的 `requestId`，最长 128 字节，禁止空白编号和控制字符。发送弹窗在同一次打开期间重试沿用原编号。服务端每次都检查权限和账号状态，按工作区、发送人、请求编号和接收人去重。主题和正文去掉首尾空白后必须与该接收人的首次投递一致。部分接收人重复时只新增其余通知。已读、归档、删除都不会清除回执。关闭后重新打开弹窗会创建新编号。

已有库须先创建内部回执表，保留回执才能阻止旧请求重复投递。表中不存储通知正文或原请求编号。升级前发送的通知没有回执，不能追溯去重。

```sql
CREATE TABLE app_notification_receipts (
  event_id VARCHAR(64) NOT NULL,
  target_id VARCHAR(32) NOT NULL,
  payload_hash VARCHAR(64) NOT NULL,
  batch_id VARCHAR(32) NOT NULL,
  PRIMARY KEY (event_id, target_id)
);
```

已有示例库升级前须将 `app_notifications.article_id` 改为可空，保留原外键，扩展 `subject` 为 `VARCHAR(120) NOT NULL`，新增可空的 `sender VARCHAR(32)`、`message TEXT`。未启用归档的库还须在 `app_notifications` 新增 `status VARCHAR(12) NOT NULL DEFAULT 'inbox' CHECK(status IN ('inbox','archived'))`，并将索引 `inbox` 按租户、接收人、位置和编号排序。收件人由服务端身份决定。

### 补货提醒

使用普通账号登录，进入通知收件箱，选择「补货提醒」。创建后输入模拟的低库存商品数，先预览，再分别批准流程与通知。模拟数量为零时忽略，正数时通知。实际观察时，库存低于 20 的商品数保持正数且连续 24 小时不变会再通知一次。重新启动后从本次观察开始计时。旧规则需要迁移动作摘要并重新批准，不能沿用旧通知的批准。预览不会发送消息。两项都批准后开始观察。临时停用可选择「暂停提醒」，以后选择「恢复提醒」即可沿用原审批和进度。撤回任一项批准后需要重新批准才能启用。账号仍可从原有邮件偏好决定是否收取邮件。旧示例库须先按[示例建表定义](../examples/cms/stock_watch.go)迁移两张表和索引。

```graphql
mutation CreateStockWatch { createStockWatch }
query MyStockWatch {
  stockWatches { id flowHash actionHash approvedFlowHash approvedHash flowPreview state failureCount retryAt }
  stockEvents(orderBy: { revision: desc }, limit: 10) { id revision deliveryStatus seen }
}
mutation StockFlow($id: ID!, $hash: String!, $decision: WatchFlowDecision!, $samples: [StockSample!]) {
  reviewStockFlow(keys: [$id], expectedFlowHash: $hash, decision: $decision, samples: $samples) {
    id approvedFlowHash rejectedFlowHash flowPreview
  }
}
mutation StockAction($id: ID!, $hash: String!, $decision: WatchActionDecision!) {
  reviewStockAction(keys: [$id], expectedActionHash: $hash, decision: $decision) {
    id approvedHash rejectedHash
  }
}
mutation PauseStock($id: ID!) {
  pauseStockWatch(keys: [$id]) { id state }
}
mutation ResumeStock($id: ID!) {
  resumeStockWatch(keys: [$id]) { id state }
}
mutation RestartStock($id: ID!) {
  restartStockWatch(keys: [$id]) { id state failureCount retryAt approvedHash approvedFlowHash }
}
subscription Stock { lowStock { countRows } }
```

首次创建只返回新规则编号。读取本人规则后分别使用 flowHash 和 actionHash。预览传入 preview 及 `[{"count":2}]`，批准传 approve 并省略样本，撤回传 reject。宿主每三秒核对有效规则。当前可见库存低于 20 的商品数量首次为正或变化为正时提醒，重复快照去重。投递前在同一事务内以收件人身份重查补货清单，失去权限或清单已空时不创建通知。通过审核的提醒沿用现有站内通知、邮件队列和账号语言。投递成功后撤回审核不会删除已产生的通知。连续五次订阅失败后提醒停止。恢复补货权限后，重新打开提醒窗口并选择「重新启动」。重启保留原审批与已处理位置。

### 邮件通知

宿主设置 `CMS_SMTP_PORT` 连接本机 SMTP 接收器后，邮箱账号可在「通知」页面开启「邮件通知」。默认关闭。未配置 SMTP 时，自省隐藏偏好字段和突变。固定演示令牌无法更改该偏好。

```graphql
query DeliveryPreference {
  accountPreferences { emailNotifications }
}

mutation Delivery($enabled: Boolean!) {
  setEmailNotifications(emailNotifications: $enabled)
}
```

手动发送、评论提及和流程通知都先写站内收件箱。只有同租户、活跃、有邮箱且开启偏好的收件人才入队。每人单独收到一封邮件，同时提供原始纯文本和 Markdown 渲染的 HTML。HTML 忽略原始标签和远程图片。取消订阅、停用账号或变更邮箱会移除待投递记录，已交给 SMTP 的邮件无法收回。取消不影响站内通知、账号邀请或验证邮件。

可将 `CMS_PUBLIC_URL` 设为 CMS 的公开首页，例如 `https://cms.example.org/app/`。只接受 HTTPS，本机 localhost 和 127.0.0.1 也允许 HTTP。地址不含账号、查询参数或片段。配置后附上通知设置链接，链接不携带登录信息。未配置时省略链接。

启用 SMTP 时，宿主从同一模型派生[只登记两份查询的实例](operations.md#按名称执行已登记操作)，分别读取通知正文和提及目录。每次投递都以收件人身份执行 `notifications(id: $id) { subject message articleId }`，跳过结果缓存。失去通知读取权限或记录不可见时取消这次投递，保留站内记录。链接文案、评论提及和流程主题跟随账号的中英文设置。手动通知保留发件人填写的主题。评论中提及的账号按收件人当前权限批量查询目录，目录不可见、账号不存在或属于其他工作区时显示「未知用户」。

[投递队列](../examples/cms/notification_mail.go)只保存通知编号、账号编号、邮件编号和下次尝试时间。与站内记录同事务写入，回滚不发信。宿主通过引擎拥有的突变事务注册提交回调，外部事务不能直接使用此回调。启动时检查积压，空闲时等待提交唤醒。发送前重新读取当前账号和通知，通过[共用队列](extensions.md#投递租约与回执)条件更新领取 30 秒投递权，失败后重试。每条待发通知在入队时获得独立 UUID，重试和重启沿用该值。示例向本机 SMTP 接收器发送的 Message-ID 为 `<UUID 的 SHA-256 十六进制摘要@localhost>`，相同正文的新通知也有不同编号。接收器可按此编号去重。SMTP 接收后如果回执丢失或宿主未能删除任务，仍可能多次投递。仅通知邮件使用持久编号。

旧库需按[建表代码](../examples/cms/main.go)为 `app_accounts` 增加 `email_notifications BOOLEAN NOT NULL DEFAULT FALSE`，创建 `app_notification_mail`、外键及索引，安装 `queue_notification`、`cancel_notification` 两个触发器。SQLite 的通知主键使用 AUTOINCREMENT，旧库重建时保留原始编号、外键和索引。历史通知不补寄。

已有投递表升级时先停止全部写入和投递实例并备份。按 [uuidDefault](../examples/cms/main.go) 和建表定义为 `app_notification_mail` 增加非空 `message_id VARCHAR(36)`，默认由数据库逐行生成。SQLite 需重建表，先移除引用旧表的两个触发器，复制待发记录时只指定 notification_id、account_id、retry_at，再恢复外键、索引和触发器。逐条比对这三列并确认每行都有不同的邮件编号后再启用新版。旧版已发出的邮件没有这个编号。

PostgreSQL 18 已验证可直接增加带默认值的列。

```sql
ALTER TABLE app_notification_mail
  ADD COLUMN message_id VARCHAR(36) NOT NULL DEFAULT (gen_random_uuid()::text);
```

MySQL 8.4 对非空表一步增加带 UUID 默认值的列可能报错 1674。临时库保留默认日志配置，分步执行以下语句。每步 DDL 会独立提交，先核对表中已有的列和约束。若回填中断，保留已生成的编号，只处理空值。

```sql
ALTER TABLE app_notification_mail ADD COLUMN message_id VARCHAR(36);
UPDATE app_notification_mail SET message_id=UUID() WHERE message_id IS NULL;
ALTER TABLE app_notification_mail MODIFY COLUMN message_id VARCHAR(36) NOT NULL;
ALTER TABLE app_notification_mail ALTER COLUMN message_id SET DEFAULT (UUID());
```

### 评论提及

新建文章评论时输入 `@账号ID`，例如 `@publisher`。新建或编辑时，能查看账号目录的用户也可点击「@ 提及」选人。提及会插在光标处或替换当前选区。超过 4,000 字符时保留原文并提示缩短。每条评论对同一人只通知一次，编辑时不重复通知。每批新增最多提及 100 个不同账号 ID，超限整批失败。

仅同工作区的活跃账号且能读取文章和评论正文时才收到通知。通知与评论一起提交或回滚。通知保留发送时的原文，后续权限变化不会自动撤回。评论列表和提及通知详情按查看者能读取的账号目录显示姓名。无法读取、账号不存在或目录请求失败时显示「@未知用户」。编辑框保留账号 ID。仅更改账号姓名时，重新打开评论或通知可刷新显示。已有数据库需先完成通知表迁移。

点击提及通知中的文章标题，会打开来源评论，显示当前正文。即使评论不在最近 50 条内也可定位。点击「查看最近评论」回到文章讨论。访问旧链接时，评论已删除、当前账号不能读取或评论不属于该文章，均显示「评论不可用」。原评论删除后，收件箱保留通知，文章标题恢复为普通文章链接。

已有示例库需在 `app_notifications` 增加可空的 `comment_id INTEGER`，外键指向 `app_comments(id)`，使用 `ON DELETE SET NULL`，并为该列建立索引。旧通知保持空值，不按正文猜测来源。SQLite 的评论主键应使用 `INTEGER PRIMARY KEY AUTOINCREMENT`，避免旧链接指向新评论。原表未启用时需要重建并保留原始编号、索引和外键。示例不会自动迁移旧库。

### 角色视图与流程通知

编辑者可以按页查询 `roleChoices(limit: 50, after: $after) { id name }`，仅获取本租户可选角色。完整角色配置仍限管理员。共享视图、默认视图和流程通知按账号直接分配的角色名称匹配，区分大小写。下级角色继承权限，但不会因此收到上级的视图或通知。

在「自动化流程」设置入口步骤，默认从 1 开始。在「流程操作」给每一步分配同一流程内唯一的正整数编号。填写「成功后步骤」指定下一步，留空表示成功结束。检查正文或日期时，还可填「条件不满足时步骤」。没有指定该分支时，检查失败会撤销整个提交。通知步骤没有条件分支。

例如把入口设为 20，步骤 20 检查正文，成功后转到 30 通知编辑，正文为空时转到 10 通知读者。执行时只走其中一个分支。遇到重复步骤、缺失目标或已停用的操作会撤销同一事务中的状态、通知和执行记录。

管理员可在「执行记录」打开一次运行，查看按实际执行次序排列的步骤和结果。下面的查询同时取出执行路径和条件不满足的次数。

```graphql
query FlowTrace($id: ID!) {
  runs(id: $id) {
    trace(orderBy: {position: ascNullsLast}, limit: 50) { position step kind status outputKey result }
    rejected: trace(where: {status: {eq: "reject"}}) { countRows }
  }
}
```

已有示例库请先备份并暂停流程。参照[流程表定义](../examples/cms/flows.go)增加 entry_step、resolve_step、reject_step 和 trace。原流程入口设为最小步骤编号，按流程和租户分组，将每个旧步骤的成功目标填为下一编号，末步及失败目标留空。旧执行记录没有路径，回填空数组后再设置非空约束。启动时仅检查结构，迁移与回填由部署方执行。

在「流程操作」中选择「发送通知」，再选「通知角色」。保存后，文章流程通过一条 INSERT SELECT 向当前租户中分配了该角色且状态正常的账号投递。切换到检查正文或日期时清空角色。省略通知目标、为条件步骤设置目标或选择不存在的角色都会导致保存失败。

```graphql
mutation SetTarget($id: ID!, $role: String!) {
  operations(id: $id, update: { kind: "notify", role: $role }) { id kind role }
}
```

旧示例库不会自动迁移。新建隔离示例库可直接使用。保留数据时先备份，按[角色表定义](../examples/cms/restrictions.go)建立角色和每个租户的根角色，再将账号、注册设置和角色限制的固定枚举约束替换为租户与角色名联合外键。同时补建 `app_role_choices` 只读视图。按[流程表定义](../examples/cms/flows.go)将原有三类通知操作转换为 `notify` 和对应的角色名。按[建库定义](../examples/cms/main.go)为共享视图增加派生角色列及联合外键。MySQL 的引用列、目标列、共享范围和默认范围均使用大小写敏感排序规则。

## 扩展管理

管理员可在「扩展管理」查看已安装的本地扩展和扩展包。点击开关后，整包状态会同步到子项。允许单独启停的包中，开启任一子项将启用整包，关闭最后一项将停用整包。不可拆分的包只能整体启停。缺失的包可以移除配置，确认后同时清理该租户的子项。已安装的本地扩展不能通过这个操作删除。

示例内置审核检查包（正文、日期）和通知操作。启用中的流程如果引用了停用或缺失的操作，提交会失败，当前事务里的状态、通知和执行记录全部撤销。请先暂停相关流程或调整操作，再停用扩展。

```graphql
query Installed {
  extensions(orderBy: {name: asc}) { id name kind source releaseTag bundle enabled partialFlag operationKey }
}

mutation Toggle($id: ID!, $enabled: Boolean!) {
  updateExtension(id: $id, enabled: $enabled)
}
```

在「扩展市场」填写条件后点击「搜索市场」。浏览器仅访问 GraphQL，示例宿主向 Directus 公开市场发送查询条件。首屏省略 offset，续页使用正数偏移。点击包名可查看下载趋势、Markdown 说明和各版本的宿主要求、子项、发布者及维护者。可从账号页筛选该账号发布的包，返回搜索结果时保留原筛选。

```graphql
query Panels {
  registryExtensions(type: "panel", limit: 12, sort: "recent") {
    meta { filterCount }
    data { id name description publisher { username verified } }
  }
}
```

说明中的 HTML 按文本展示，外部图片由读者点击链接后查看。版本提示使用 semver 对照 Directus 11.17.4，仅表示声明范围是否包含基准版本。

`CMS_MARKETPLACE_REGISTRY` 指定 HTTPS 注册表地址，默认使用 Directus 公开市场。可以包含路径前缀。宿主在启动时按 OpenAPI 数据源规则校验地址，列表、详情、账号、版本和下载共用该地址。

示例宿主默认只向市场请求沙箱扩展，搜索和下载都附带 `sandbox=true`。仅当 `CMS_MARKETPLACE_TRUST=all` 时，搜索表单提供「仅沙箱扩展」选项。默认值为 `sandbox`。这个设置限制市场来源，宿主不提供执行环境。

可通过 `CMS_EXTENSIONS_LIMIT` 设置非负整数上限，未配置时不限。安装和重装均按当前租户已安装的根包数加上所选版本子项数计算，达到上限即拒绝。缺失配置不计数。卸载不受此上限影响。

默认仅在私有包表保留原始压缩包。已配置 S3 的宿主可设置 `CMS_EXTENSIONS_LOCATION=s3`，安装或重装时将验证过的普通文件按包内路径同步到同一存储桶，按租户和压缩包摘要隔离。已有安装需执行一次重装来补齐远端文件。关闭此配置不会删除仍在使用的副本。写入失败会回滚安装记录，卸载和回滚遗留的对象由回收器在启动时和每分钟检查，失败会重试。

选择版本后点击「安装扩展包」。宿主确认版本属于该扩展，校验压缩包及清单，将原包、SHA-256、安装记录和子项写入同一事务。限制为压缩包 15 MiB、解压流 64 MiB、清单 1 MiB。「重新安装」只重新获取原版本并核对摘要，保留启停状态。「卸载」使用本租户安装记录的 ID，删除包和子项。只能对市场安装的整包执行这两项操作。只有独立的沙箱流程操作支持执行。其他类型只保存和管理包。

#### 沙箱流程操作

宿主通过 QuickJS 加载清单中声明为 `operation`、开启 `sandbox.enabled` 且没有申请权限的模块。安装时会执行入口初始化，请只使用可信来源。宿主构建需要 CGO。入口是 `path.api` 指向的单个 ES 模块，最大 1 MiB，默认导出 `id` 和 `handler(options)`。同租户操作标识唯一，只能使用 1 至 100 个英文字母、数字、下划线和短横线。处理器可以异步返回 JSON。不提供网络、文件、数据库、其他模块或宿主 SDK。当前在宿主进程内运行，不能作为不可信代码的进程隔离边界。

在「流程操作」选择已安装的标识，在「操作参数」填写 JSON。比如第一步输出键为 `subtotal`，返回 `{"sum":19}`，下一步可填写以下参数。独立占位符保留 JSON 类型，文本中的占位符转为字符串。找不到的路径返回字符串 `undefined`。

```json
{"a":"{{ $last.sum }}","b":"{{ subtotal.sum }}"}
```

「输出键」可留空。填写后只按该键引用，留空时用步骤编号。键限 64 个英文字母、数字和下划线，不能以数字开头或使用 `__proto__`。同一流程不能重名，大小写敏感。执行记录保留当时的输出键，之后修改配置不会改变已有记录。

```graphql
mutation SetOutputKey($id: ID!, $key: String) {
  operations(id: $id, update: {outputKey: $key}) { id step outputKey }
}
```

| 参数中的路径 | 运行时取值 |
|---|---|
| `$trigger.body.reason` | 确认表单中名为 reason 的参数，其余参数同级，不能替换 collection 或 keys |
| `$trigger.body.collection`、`$trigger.body.keys` | 手动流程的目标集合 articles 和按选择顺序排列的 ID 字符串数组 |
| `$trigger.event`、`$trigger.collection` | 本次状态动作和目标集合，例如 submitReview 和 articles |
| `$trigger.keys[0]`、`$trigger.payload.status` | 文章 ID 字符串和目标状态，例如 review |
| `$accountability.user`、`$accountability.role`、`$accountability.admin` | 触发账号、直接角色 ID 字符串及是否管理员 |
| `$last` | 首步为触发数据，此后为上一步输出。内置操作或拒绝后为 null |

只读取本次执行已返回的结果。不同流程、不同执行不共享结果。环境变量、请求头、完整账号和文章正文不进入这些参数。

处理器拒绝时可沿「条件不满足时步骤」继续，未指定目标则撤销提交。停用或卸载后再执行也会回滚。执行路径中的 `result` 是 JSON 文本，单步最大 64 KiB，每条流程的结果总计最大 1 MiB。单次运行使用新的运行时，堆上限 32 MiB，栈上限 512 KiB，超时设置为 1 秒，检查精度为秒。

已有库需要迁移 `app_extensions.operation_key` 并创建租户内唯一约束，为内置操作回填名称。按 `examples/cms/flows.go` 更新 `app_operations.kind` 的长度和约束，增加 JSON 列 `options`、可空的 `output_key VARCHAR(64)` 和唯一约束 `(tenant_id, flow_id, output_key)`。MySQL 操作标识和输出键使用大小写敏感排序规则。

```graphql
query ExtensionDetails($id: String!) {
  registryExtensionLimit
  registryExtension(id: $id) {
    name
    versions { id version hostVersion publisher { id username } }
  }
}
query Publisher($id: String!) {
  registryAccount(id: $id) { id username verified }
}
mutation Install($extension: ID!, $version: ID!) {
  installRegistryExtension(extension: $extension, version: $version)
}
mutation Reinstall($id: ID!) { reinstallRegistryExtension(id: $id) }
mutation Uninstall($id: ID!) { uninstallRegistryExtension(id: $id) }
```

存量示例库需要先备份，再按[扩展表定义](../examples/cms/extensions.go)创建表和索引，为每个使用流程的租户登记操作。示例初始数据仅属于 A，其他租户需使用独立 UUID，并将子项的 bundle 指向本租户的包。启动时检查列，不自动迁移已有数据库。

## 角色限制

管理员从侧栏进入「角色限制」，点击「新增」，选择受限角色、目标集合、限制类型和受限字段。保存后，从受限账号的下一次请求或订阅刷新开始生效。已打开的页面进入「权限概览」点击「刷新权限」重新读取可见操作。删除对应规则可恢复原有权限，读者仍不能编辑。相同租户、角色、集合、操作和字段只能保存一条规则。

例如，禁止编辑修改商品价格。编辑仍能查看价格和调整库存，批量修改中包含价格时整批拒绝。

```graphql
mutation RestrictProductUpdates {
  restrictions(insert: { role: "editor", collection: "products", operation: "update", fieldName: "price" }) {
    id role collection operation fieldName
  }
}
```

- 角色可选读者、编辑和发布者。集合包括文章、译文、作者、分类、评论、商品、标签、仪表盘和面板。
- `fieldName` 使用公开字段名，默认 `*` 表示整个集合。删除只接受 `*`。限制外键也会拦截关联赋值。JSON 成员可以单独限制。
- `access` 禁止访问。限制整个集合时，该角色的 CMS 菜单隐藏集合，服务端同时拒绝明细、计数和写入。限制单个字段时，读取、计算、筛选、排序、关联、统计和写入都不能使用它。上例改为 `operation: "access"` 后，即使将 price 改名为 cost 或查询 discounted 也会被拒绝。已在订阅中使用该字段时，下一次刷新返回错误并结束订阅。
- `create`、`update`、`delete` 分别限制新增、修改、删除。修改限制还涵盖文章和译文的状态操作、应用文章版本。状态操作检查 status，应用版本同时检查 title 和 body。替换商品标签受集合修改规则约束。删除限制针对直接删除，不能单独拦截数据库级联。
- `aggregate` 限制计数和聚合，含关联查询与订阅。单独限制 price 会禁止涉及价格的聚合表达式，仍允许 countRows 和库存统计。它不会隐藏明细、独立视图或其他集合中已有的历史记录。
- 访问规则还约束样例的副本。隐藏库存后，补货清单的行数也能泄露库存范围，因此整张清单不可见。文章和译文历史继承同名字段限制，隐藏文章标题或正文会停用命名版本。活动记录混合多个集合，若某个来源的展示名不可见，统一隐藏活动标签。
- 分享提供整条记录。发布者失去目标集合任一字段的访问权时，不能新增或修改该集合的分享，已有链接和访客令牌暂停使用。撤销限制后，仍在有效期内且未撤销的链接和令牌重新按原条件验权。管理员分享和流程内部操作沿用宿主策略。行范围下，发布者只能分享范围内的商品。分类或规则变更后，访客每次请求都要重新验权。

新建示例库自动初始化规则表。已有示例库需在升级前备份，并按 [restrictionDDL](../examples/cms/restrictions.go) 和 [seed](../examples/cms/main.go) 中的方言主键规则创建 `app_restrictions`。已有旧版规则表时需为历史规则补齐 field_name 默认值 `*`，重建包含该列的唯一约束和合法值检查。升级字段规则表还需增加可空的 category_id、分类外键及同租户复合外键，重建 operation 和范围约束，并在 app_low_stock 视图中加入 category_id。没有此表时普通账号无法完成身份查询。

### 行范围

管理员在「角色限制」选择商品，把「限制类型」设为「行范围」，选择限定分类后保存。新增商品时服务端自动填入分类，编辑表单不能改动它。列表、关联、统计、补货清单、标签修改和批改都受同一范围约束。活动按[事件发生时的分类](#跨集合活动记录)过滤。

选择评论时，行范围仅允许访问当前账号发表的评论。作者取自登录身份。其他集合暂不支持行范围。每个租户的同一角色和集合只能保存一条范围，其他访问、写入或聚合限制仍然生效。以下示例批量限定编辑可访问的商品和评论，分类 3 需要属于当前租户。评论规则可直接省略分类。

```graphql
mutation ScopeEditor {
  restrictions(insert: [
    { id: 901, role: "editor", collection: "products", operation: "scope", category: { connect: 3 } }
    { id: 902, role: "editor", collection: "comments", operation: "scope" }
  ]) {
    id role collection operation categoryId
  }
}
```

范围变化后，普通订阅按新范围更新。使用旧游标会报错，需从第一页重新获取。

## 查看我的权限

从侧栏进入「权限概览」，按中文名、英文名或集合名搜索。展开集合可查看当前账号能读取、新增、修改和分组的字段，以及可修改的关联。此页复用登录时的受权元数据。点击「刷新权限」重新读取。集合允许的操作还会受记录状态和行级条件限制。

打开记录，展开「我的权限」查看可单独修改的字段、当前记录的删除权限和集合的新增权限。如果集合允许替换关联，还会列出这条记录允许修改的关联。对于有状态流转的集合，详情请求同时查询当前可执行动作，据此显示按钮。展开「我的权限」会重新查询并显示操作名称。记录被他人更新时先重新加载。

```graphql
{
  cms {
    name
    canCreate
    canDelete
    fields { name creatable writable }
    memberships { name target set }
    transitions { name from to zh en }
  }
  cmsItemPermissions(collection: products, id: 1) {
    memberships
    transitions
    update
    delete
  }
}
```

`cms` 表示工作台当前身份可访问的集合和字段。`cms { name maxLimit }` 返回各集合的[页长上限](operations.md)。工作台据此计算每页条数和下一页偏移，避免服务器截短列表后跳过记录。只读实例保留可见状态列的公开名和状态值，例如数据库列 `workflow_state` 对应 `stateField: "workflowState"`。只读时 transitions 为空，schema 不发布突变根。`cmsItemPermissions` 还会核对主键、租户和行条件。不可访问或不存在时都返回 null。记录的 `transitions` 返回当前可执行的动作名。编辑在文章草稿上可执行 `submitReview`，送审后该动作消失，发布者可执行 `rejectReview` 和 `publish`。商品的 `memberships` 返回可替换的关联名，例如 `["tags"]`。如果管理员限制了该角色访问商品的标签字段，重新展开时列表为空，旧表单也不能继续替换标签。提交时仍须检查原有成员、新成员和并发冲突。举例来说，编辑可修改草稿的标题，送审后不能再编辑或删除。发布者能删除送审记录，仍不能直接改写标题。权限预览不保证后续提交成功，状态流转、组合修改和写入校验以提交时的实际授权为准。

## 评论时间序列

在仪表盘添加面板，数据源选「评论」，指标选记录数，分组选「时间 · 月」。列表按时间从早到晚展示最近 20 个有数据的月份。折线按实际月份间隔排列，只有相邻月份才连线。悬停数据点可查看数值，图下方列出同一批数据。空时间不参与统计，默认保留空档。筛选条件作用在原始记录上。也可以按分钟、小时、日、周、季度或年汇总。选项从时间字段的自省类型读取。周以周一的日期标记，季度使用 `2025-Q1` 这样的标签。日期列不提供分钟或小时。

日期分组的「日期范围」可选择最近 7、30、90 或 365 天。按报表时区包含今天，默认 UTC，每次加载或刷新时重新计算，排除明天及以后的数据。保存滚动天数会清除原有固定日期。图表仍最多展示最近 20 个分组。

时间分组可选择平滑、直线或阶梯曲线，区域填充可选渐变、纯色或无填充。默认平滑、渐变，显示横轴首尾时段和纵轴范围。关闭坐标轴不影响下方明细和数据点提示。相邻时段之间才绘制曲线和填充，单独的时段只显示数据点。编辑设置并保存后，切换语言或刷新页面都保留配置。取消时间分组并保存会清除这些图表选项。

选择「自定义或不限」可单独设置开始日期、结束日期或同时设置两者。结束日期包含当天，查询按原始时间列从开始日到结束日的次日之前筛选，再与已有筛选条件取交集。只填一端时另一端不限。结束日期最迟为 9999-12-30。移除日期分组并保存会清除时段设置。

对时间戳分组时可选择「报表时区」。上海等时区支持不限日期或只填一端。纽约等时区的完整历史与未来超过 64 个转换边界时，保存会提示缩短日期范围或选择滚动天数。查询用当地当天零点和次日零点计算 UTC 上下界，不能直接加 24 小时。例如纽约在 2024 年 3 月 10 日进入夏令时，这一天只有 23 小时。下例统计当地这一天的评论。

```graphql
query NewYorkComments {
  comments(
    timeZone: "America/New_York"
    bucket: { createdAt: day }
    where: { createdAt: { gte: "2024-03-10 05:00:00", lt: "2024-03-11 04:00:00" } }
  ) { createdAt countRows }
}
```

计数、求和和乘积总和可勾选「空缺时段补零（最近 20 期）」。以最新一条可见统计所在时段为结束点，向前最多展示 20 个连续时段，到最早的可见时段为止。没有数据时不生成虚构时段。已有分组的空值保持不变。设置随面板保存，关闭后恢复原始分组。补零只影响图表和图下列表，不写入数据源。

```graphql
{
  comments(
    where: { createdAt: { isNull: false } }
    bucket: { createdAt: month }
    orderBy: { createdAt: desc }
    limit: 20
  ) {
    period: createdAt
    countRows
  }
}
```

数据库按时间倒序取最近的分组，面板反转结果后展示。时间字段和分组能力取自当前 GraphQL 自省和授权元数据。保存的分组为 `createdAt:month`，重载时再次校验。普通文本日期不提供此选项。

## 分组排名

仪表盘通过同一次 [指标查询](operations.md#查询结果列) 读取结果列说明，在面板标题旁显示实际使用的统计方式。切换仪表盘后，旧请求不能替换新面板的指标。

在仪表盘选择商品的库存总和，按分类分组。每行显示名次和库存，同值并列，例如两个第一名之后是第三名。清除分组后只显示库存总量。时间序列保留时间顺序。

宿主用 `Computed.Window` 为 `sumStock` 登记 `stockRank`。可选扩展通过 `Table.GroupRanks` 读取当前身份可用的全局降序排名，公开为 `cms { name groupRanks { metric field } }`。面板按指标匹配，排名与总量在同一条 GraphQL 操作中读取。未登记或未授权排名的指标仍按原方式展示。执行时再次检查分组、排名和汇总权限。

## 去重指标

在仪表盘添加面板，数据源选「商品」，在分类字段下选「去重计数」。未分组时显示当前可见商品涉及多少个不同分类，未分类商品不计入。选择其他分组字段可按组统计。同一商品分类在不同组会分别计数，不能把各组数值相加作为全局去重数。字段和指标取自已授权的 GraphQL 元数据，数据库执行[去重聚合](operations.md#去重聚合)。

可求和的字段还提供「总体方差」「样本方差」「总体标准差」和「样本标准差」。例如比较不同分类下全部商品的库存波动，选择库存的总体标准差并按分类分组。样本少于两条非空记录时，样本方差与样本标准差显示「—」。

对可分组且可求和的数值字段，还可选择「去重求和」和「去重平均值」。例如库存为 3、3、6，去重平均值为 4.5，普通平均值为 4。统计实际库存总量应选「总和」。

## 库存金额

进入仪表盘，添加面板，数据源选择商品，指标选择乘积总和，依次选择价格和库存。保存后按可见商品汇总，也可以按分类分组。面板重新加载时会核对两个字段的统计权限，再以 GraphQL 变量传入表达式。下面是按分类查看前 20 项的等价查询。

```graphql
query Inventory {
  products(orderBy: {aggregate: desc}, limit: 20) {
    categoryId
    amount: aggregate(expr: {sum: {mul: [{column: price}, {column: stock}]}})
  }
}
```

数值使用双精度浮点运算，适合统计展示。面板随仪表盘加载或手动刷新更新。点击「复制面板」可沿用数据源、指标、分组和筛选，修改后保存为独立面板。有多个仪表盘且允许修改归属时，可在编辑面板时选择目标仪表盘。移动保留面板编号和筛选配置，清除旧位置与尺寸，在目标仪表盘自动排版。保存前检查目标当前可见面板数，达到 50 时请换一个目标。这是界面容量检查，并发写入时不保证总数。

点击「添加条件」，选择库存、小于和 20，即可只计算低库存商品的金额。可以组合多个条件，选择全部匹配或任一匹配。筛选先于聚合，空集金额显示为「—」。保存时检查缺失值，重载时再按可用字段和操作符检查配置，失效的面板可重新编辑或清除筛选。

### 批量管理仪表盘

在仪表盘页打开「批量管理」。新建时每行填写一个名称，忽略空行，每个最多 100 个字符。新建默认全团队可见。修改共享范围时勾选仪表盘，明确选择目标范围后保存。删除会同时移除所选仪表盘下的面板，提交前可取消。

可按条件修改共享范围或删除，选择满足全部或任一条件。预览显示匹配总数和前 50 项，提交覆盖预览时匹配的全部记录。后来新增的匹配项不会被选中。提交时再次检查条件和原值。

逐项编辑可为每个仪表盘分别改名和设置共享范围，翻页保留草稿。恢复原值后该行不再提交。调整指定账号和角色时选择批量修改共享范围。半选表示只有部分仪表盘已授权，保持半选会分别保留原名单。勾选会全部授权，取消勾选会全部撤销。改变所选仪表盘将重新加载名单。名称冲突或任一行原值失效时整批回滚。

批量修改和删除支持搜索和跨页勾选，每页显示 50 条。每 200 个选中项生成一个突变字段，所有字段在同一事务中执行。单次请求仍受请求体、文档和数据库参数上限约束。提交时同时核对编号、名称和可见的共享范围。任一条被改名、删除或失去写权限导致匹配数量变化时，整批不生效。取消并刷新后重新选择。此检查不包含面板内容快照。

### 仪表盘共享

在仪表盘点击「新建仪表盘」或铅笔图标「编辑仪表盘」设置共享范围。默认「全团队」包含当前租户的读者。选「仅编辑、发布者和管理员」后，读者下次查询不能读取该仪表盘及其面板。启用订阅时，读者正在查看的仪表盘被撤权后会自动清空面板与指标并重查列表。列表为空时首次获权会自动加载。订阅终止会清除旧内容，点击刷新可重试。其他仪表盘新增、改名和变更共享范围也会自动更新，仍有权限时保留当前选择。读者端只订阅当前仪表盘所在的一页。目录达到单页上限时，每次核对结束后等 3 秒再按游标检查全部可见编号和名称，其他页的变化会稍晚显示。编辑已有仪表盘时可选择「编辑团队、指定读者和角色」，勾选同租户的账号和角色并保存。两份名单各最多 200 项。任一名单匹配即可查看。角色只匹配账号直接分配的角色，不包含其下级角色。仅编辑团队可以查看候选列表。其他共享范围不使用已保存的名单，切回指定读者时可再次检查。复制指定读者的仪表盘时默认仅编辑团队可见，名单不会复制。

名称、共享范围和指定名单在一次 GraphQL 请求中保存。选择指定账号和角色时，保存会同时核对两份原名单。有人先修改名单时，名称和范围也会回滚，请重新打开编辑窗口。

宿主在仪表盘上限制读者可见的范围，面板通过外键继承。面板里的指标仍按访问者对数据源的权限计算。读者不能通过 GraphQL 修改共享范围。新示例库自动初始化。旧库请先备份，按[示例建表定义](../examples/cms/main.go)增加 app_dashboard_members、app_dashboard_roles、按账号与角色反查的索引以及 app_dashboard_readers 和 app_role_choices 视图。已有 audience 列时应将检查约束扩展到下列三个值，SQLite 需要重建表并保留面板外键和已有数据。仅缺少该列时使用下列语句。

```sql
ALTER TABLE app_dashboards ADD COLUMN audience VARCHAR(12) NOT NULL
  DEFAULT 'team' CHECK (audience IN ('team','editors','selected'));
```

### 面板布局

桌面端点击「编辑布局」，拖动标题移动面板，拖动右下角调整大小。聚焦标题后可用方向键移动，按住 Shift 再按方向键调整大小。「取消」放弃调整。「保存布局」将变更合并为一次 `panels(changes: …)` 突变，任一项失败则整批回滚。编辑器只向有权修改全部四个布局字段的账号开放。

点击“对比布局”可并排查看原布局和草稿。两张图使用相同的比例，高亮移动或缩放的面板，下方按从 1 开始的列号、行号和宽度 × 高度列出变化。预览随调整更新，保存成功或取消时关闭。

保存时遇到并发修改或面板重叠，布局对比会自动展开。点击“查看最新布局”，可按面板编号对照原布局、草稿和当前账号可见的最新布局。再次点击可刷新对照。查看不会替换草稿或更新保存时核对的旧值。

点击“合并到草稿”前，检查三份布局。

- 只有一方调整的面板会保留该方的改动。两边调整成相同结果时也无需选择。
- 同一面板被改成不同位置或尺寸时，按编号选择“保留草稿”或“采用最新布局”。再次读取或调整草稿后需重新选择。
- 合并会先检查重叠。若面板清单已变，请取消编辑并刷新。合并失败会保留草稿。

合并成功后，最新位置和尺寸成为新的对照基准。合并本身不提交修改。检查剩余差异，再点击“保存布局”。如果已没有差异，会直接结束编辑，不发写请求。

保存时只提交变更的面板。服务端在[提交前](transactions.md#事务内结果校验)检查同一仪表盘的最终布局。边缘相接允许保存，自动排布且没有坐标的面板不参与重叠判断。两人分别移动不同面板时，如果最终区域重叠，保存失败并保留草稿，可继续调整或取消后刷新。

若单个面板未通过策略校验，编辑器标记该面板，提示记录编号与当前语言的字段名，并保留布局。例如高度上限是 6，改为 7 时保存失败，调整为 5 后可以直接重试。并发冲突或无法定位的整批失败不会标记具体面板。归属调整和历史恢复也使用同一套批改提交逻辑，按实际发送的列表定位记录。

布局采用 12 列，面板宽 3 至 12 列，高 3 至 30 行。首次保存前按每行两块自动排列。窄屏阅读按纵坐标、横坐标改为单列，不改写桌面布局。切换集合或主动切换账号前会确认是否放弃未保存的布局。取消会保留当前账号与布局草稿。保存中的布局会阻止主动离开。会话失效时直接退出。刷新或关闭页面时由浏览器决定是否显示提醒。保存时检查每个改动面板的原位置、尺寸和所属仪表盘。若有人先调整或移走其中一个面板，整批保存失败。可再次查看最新布局，按提示合并或刷新。未改动的面板不核对原值，仍参与最终布局的重叠检查。

示例只初始化空库。已有演示库需先备份，按[示例表定义](../examples/cms/main.go)为 `app_panels` 补上筛选列 `criteria JSON`、布局列 `position_x`、`position_y`、`width`、`height`（均为可空 SMALLINT）及联合检查约束。旧面板的四个布局值全部留空。

## 同时新增关联记录

打开「作者」→「新增」，填写姓名后选择「添加文章」。每篇文章可以分别填写标题、正文和分类。需要译本时，在对应文章下选择「添加内容翻译」，选择语言并填写译文标题。移除某一篇文章会一起移除该篇尚未保存的译本。保存前可以继续修改其他文章。

工作台将整份表单提交为一次 GraphQL 突变。下面的例子使用现有分类 2，作者和文章编号由引擎绑定。

```graphql
mutation {
  authors(insert: {
    name: "嵌套作者"
    articles: [
      { title: "嵌套第一篇", category: { connect: 2 } }
      { title: "嵌套第二篇", translations: [{ locale: "en", title: "Nested article" }] }
    ]
  }) { id }
}
```

任一层写入失败，整次提交回滚。表单保留当前输入，修改后可以再保存。取消后重新打开会清空子项。选项加载期间不能保存。英文界面使用 Add Articles 和 Add Translations。

可添加的子集合取决于父表 `insert` 自省中公开的列表、当前账号可见的反向关系、子集合新增权限及外键新增权限。表单只显示可新增字段，自动绑定的父键不提供输入框。支持最多八层关联，每层同一关系下所有父记录的子项合计最多 200 个。含上传控件的子集合仍需走独立文件上传流程。已有父记录的详情页保留原来的引用浏览和编辑入口。

### 多条外键指向同一集合

同一条推荐关系中，推荐人和被推荐人都是作者。新增作者时，「添加推荐关系 / 推荐人」自动把新作者设为推荐人，只需选择被推荐人并填写理由。「添加推荐关系 / 被推荐人」则自动绑定被推荐人。两种方向可以在一次保存中提交。

```graphql
mutation {
  authors(insert: {
    name: "双向推荐作者"
    recommendationsBySender: [{recipient: {connect: 1}, note: "向外推荐"}]
    recommendationsByRecipient: [{sender: {connect: 2}, note: "收到推荐"}]
  }) { id }
}
```

详情页的两个引用入口分别显示发出的推荐和收到的推荐。两个外键都必填，调整归属时不提供移出。推荐人和被推荐人必须不同，同一方向不可重复推荐。旧示例库需按[示例初始化代码](../examples/cms/main.go)补齐 `app_recommendations`、索引及允许配置推荐关系的策略约束，空库自动初始化。

### 修正嵌套输入

在多层新增表单中点击保存，浏览器会先检查必填项。漏填时标出首个无效子表单，显示从父项到子项的路径，保留已填写的内容，不发送突变。输入修正后可以重新提交。空白字符、策略规则等仍由服务端检查。

保存失败且服务端给出[输入位置](operations.md#新增失败的输入位置)时，工作台将路径转换成当前语言的集合名、必要的关联名和从 1 开始的序号。例如“文章 2 → 内容翻译 1”指向第二篇文章下的第一条译文。对应子表单会标记为无效。服务端未返回具体位置时，仅显示错误提示，所有未提交内容仍可继续修改。

## 联合编辑已有记录

打开作者，修改介绍，点击“联合编辑 · 文章 / 作者”，勾选多篇文章并填写正文。展开“联合编辑 · 内容翻译 / 原文”可继续选择译文、修改译文标题。点击保存即可一次提交所有修改。要重新选择上级记录，先移除下级编辑。

- 入口按真实自省的 `related` 关系和当前账号的字段权限生成。点开后按需读取，加载更多使用游标。每组最多选择 200 条，最多八层。
- 在共用输入框填写所有所选记录的文本、日期、数字或布尔值。点击某一条的“单独填写”，只覆盖需要区别处理的字段。“恢复共用值”会清除该条的单独输入。两处都未触碰的字段保持原值。当前记录需要有修改。首次提交时，每个所选子项也需要有修改。
- 例如在分类下联合编辑商品，库存填 0、可回收选“否”都会提交。数字框删除内容时，必填数字恢复为不修改或使用共用值，可空数字则写入空值。可空字段可点“清空”，或在下拉框中选择“清空”。“不修改”或“使用共用值”可撤销该字段的输入。
- 商品规格按已登记的成员写入。只改重量和可回收时会保留材质。冲突对比按界面显示的成员值进行，缺键和 JSON null 都显示为空值。
- 保存时核对根记录旧值，以及每个子项的主键、原归属和被修改字段的旧值。[逐项修改](transactions.md#分别修改已有子项)在一个事务中执行。发生子项冲突时保留输入，按请求下标提示关联路径和所选记录编号。点击“查看最新值”，按原归属和编号批量读取该组实际提交的记录。相同字段按记录编号区分，只有已编辑且有差异的字段会显示原值、最新值和草稿。若某条记录不再属于原关联或不可见，不显示部分结果。重新读取会清除上次的勾选。
- 勾选冲突字段的“采用最新值”，点击“应用所选值，其他字段保留草稿”。该条记录的这些字段会退出本次提交，不再套用共用值，也不会覆盖之后的改动。仍可单独重新编辑。全部采用最新值的末层记录会退出提交。如果还有下级修改，中间记录只核对编号和原归属，不产生额外的修改历史。
- 选择“以最新值为基准，保留草稿”只更新本地对比基准。检查草稿后再点击保存。期间若有人再次修改同一字段，保存仍会提示冲突。若关联已移除或权限已变更，请重新打开记录核对。

## 查看引用

打开作者详情，选择「查看引用 · 文章 / 作者」。每页最多显示 50 条。工作台在上限内多取一条判断能否继续翻页，上限为 1 时翻到空页才确定已到边界，仅保留当前页。下一页传末行游标，上一页传首行游标。点击标题进入对应详情。英文界面使用 References、Previous 和 Next。

```graphql
query References($id: ID!, $after: ID, $before: ID) {
  authors(where: { id: { eq: $id } }) {
    articles(limit: 51, after: $after, before: $before) { id title cursor }
  }
}
```

首次只传 `{"id":"1"}`。工作台从 `cms.fields.reverse` 获取普通单列关联的反向列表名，按原字段区分同一对集合之间的多条关系。图片详情中的商品封面引用复用相同查询方式。服务端重新校验父记录、关联、外键过滤和目标行权限。

## 调整引用归属

在作者详情中展开「查看引用 · 文章 / 作者」，选择「调整归属 · 文章 / 作者」。先保存作者本身的修改，再调整其文章。

- 「移入」列出其他作者的文章和未关联文章。勾选前可以看到当前作者编号。保存会替换原归属。
- 「移出」列出当前作者的文章。仅可空外键有此操作，移出后保留文章。
- 候选较多时可以搜索并加载更多，跨页勾选合计不超过 200 条。取消会重新读取父记录。
- 入口要求子项外键可修改、允许按原归属筛选且支持批改。自关联使用专门的层级操作。

工作台在一次子表 `changes` 突变中逐行校验勾选时的归属。任何一条被他人改绑、失去权限或不再可见，整批提交失败。取消后重新选择即可。下面把未关联的文章 20 和作者 2 的文章 21 移入作者 1，并移出该作者的文章 22。

```graphql
mutation {
  articles(changes: [
    { id: 20, expected: {authorId: {isNull: true}}, patch: {author: {connect: 1}} }
    { id: 21, expected: {authorId: {eq: 2}}, patch: {author: {connect: 1}} }
    { id: 22, expected: {authorId: {eq: 1}}, patch: {author: null} }
  ]) { id }
}
```

## 并排翻译

在文章中展开「内容翻译」，直接在表单内编辑译本。控件宽度超过 960 像素、可用语言至少两种时，可以点「双栏」切换布局。窄屏自动收为单栏，恢复宽度后沿用之前的布局。每栏可选一种语言或「原文」，同一种语言不能同时占用两栏。原文与文章表单共用输入，只显示与译本同名且可读的字段，按文章字段权限和审核状态控制编辑。

语言选项显示已填写字段数和总数。只填译文标题时显示 1 / 2，补上正文显示 2 / 2。对已有数据按非空值统计，对正在编辑的字段忽略空白文本。已有译本超过两个且具有统计权限时，工作台按译本编号和语言分组，查询各字段的非空数，用分组游标翻页。未打开的译本无需下载正文。缺少统计权限时，未读取的译本不显示猜测的进度。审核中和已发布的译本只读，审核操作仍在译本详情中进行。

「待保存」列出有修改的译本。切换语言、改变布局或收起翻译区都会保留草稿。「放弃译文修改」重新读取译本并保留原文修改。文章表单中的「取消」放弃全部改动。

点文章表单的「保存」，原文修改、已有译本修改和新译本新增通过同一份 GraphQL 突变提交。未填写的空白译本不会新增。若其他人已新增同语言译本或修改了同一字段，原文、译本和历史记录一起回滚。可再次打开并排翻译查看草稿，复制要保留的内容后重新加载最新记录。

### 翻译设置

管理员在「翻译设置」打开 `translations.articleId`，为本租户的文章译本指定默认语言、语言优先级和初始布局。保存后，下次展开无草稿的翻译区会读取新设置。示例租户 A 预设工作台语言优先、双栏，租户 B 使用默认语言优先、单栏。

「语言名称字段」和「书写方向字段」从内容语言集合选择。默认分别使用语言标识和书写方向。选择「语言名称」后，文章内的语言选项、待保存提示和译文链接会显示对应名称，名称为空时显示语言标识。清空名称字段映射会显示语言记录主键。方向值仅识别 `ltr` 和 `rtl`，其他值或清空映射时由浏览器自动判断。映射只影响文章内的翻译界面，译文关联键、表单值和文本框的 `lang` 仍使用语言标识。

| 语言优先级 | 首栏 | 次栏 |
|---|---|---|
| 默认语言优先 | 字段的默认语言 | 第一个不同的选项 |
| 工作台语言优先 | 工作台语言，中文为 `zh-CN`，英文为 `en-US` | 字段的默认语言 |

按完整语言标识匹配。没有配置、匹配失败或两栏相同时，按现有顺序选第一个可用且不重复的语言。已有译本和可新增的语言共用「内容语言」中的手动顺序，选项中缺失的已有译本排在最后。选择语言或开始输入后，内容语言更新不会重置草稿。默认语言受同租户外键约束，删除语言前应先清空或改选默认语言。

```graphql
query TranslationSettings {
  translationSettings(where: { fieldName: { eq: "translations.articleId" } }) {
    id locale languagePriority initialLayout languageField languageDirectionField
  }
}
```

保存时只校验有改动的译本。若必填项为空，工作台会展开面板、切换到对应语言并聚焦字段。点击错误列表或用回车选择其他错误可继续定位。若批量保存失败且服务端未指出具体记录，工作台会用原条件复查可见主键，保留草稿。复查只能反映当时的可见状态，无法区分记录删除、权限变化和并发修改。

## 内容语言

在「内容语言」选择「新增」，填写规范的 BCP 47 语言标识，例如 `pt-BR`。可填写便于辨认的语言名称，如「巴西葡萄牙语」。书写方向可选自动、从左到右或从右到左，默认自动。方向应用于译文文本框，界面语言和按钮排列保持不变。保存后，打开文章的「内容翻译」可新增该语言的译本。新增表单和嵌套表单共用这组选项。示例初始化 `en`、`ja`、`fr` 和 `de`。这份清单只控制文章译本，工作台界面仍提供简体中文与英文，系统翻译可独立保存其他语言的字符串。

管理员可维护本租户的语言，同租户有读取权限的成员可查看。语言标识最长 35 个字符。已有译文使用的标识不可改名或删除。要停止使用该语言，需先处理所有关联译文。译本的语言和原文在创建后固定。

```graphql
query ContentLanguages($after: ID) {
  languages(after: $after, limit: 50, orderBy: {position: ascNullsLast}) { id code name direction position cursor }
}
```

管理员可[手动排序](#手动排序)。工作台按排序值升序读取，空值在后，同值按主键排序。跨页时将末行 `cursor` 传入 `after`，监听 `subscription { languageRevision }`。同租户调整顺序、增删、改名或修改书写方向后自动更新，刷新失败保留上次完整选项。文章下的已有译文也按页读取，避免重复提供新增入口。

### 已有示例库

新建示例库由[宿主初始化](../examples/cms/main.go)安装表和变更时钟。保留已有数据时，先在备份副本中迁移并验证。

已建表的库应按需添加可空的 `app_languages.position INT4`、`app_languages.name VARCHAR(120)`、`app_translation_settings.language_field VARCHAR(32) DEFAULT 'code'` 和 `app_translation_settings.language_direction_field VARCHAR(32) DEFAULT 'direction'`。

旧语言表还需检查 `direction VARCHAR(4) NOT NULL DEFAULT 'auto' CHECK(direction IN ('auto','ltr','rtl'))`。MySQL 使用与语言标识相同的二进制排序规则。已有语言默认自动识别方向。已安装的表级变更时钟可沿用，缺少排序、名称、方向或映射列时示例启动会提示迁移。

没有内容语言表的库按以下顺序迁移。

1. 按宿主对应方言的 DDL 建立 `app_languages`，保留 `(tenant_id, code)` 唯一约束和自动主键。按租户填入现有译文的全部语言和仍需开放的语言。
2. 将 `app_translations.locale` 扩到 35 个字符，移除原固定语言检查，建立 `(tenant_id, locale)` 到 `app_languages(tenant_id, code)` 的复合外键。MySQL 两侧使用相同的二进制排序规则。SQLite 需按新结构重建译文表，保留主键、索引和审计触发器，检查外键完整性。
3. 按[系统翻译](#系统翻译)的时钟安装过程，为 `AppLanguage` 和 `app_languages` 单独安装时钟。两个时钟各自维护租户版本。重启前核对每个租户的译文数、历史关联以及禁止删除已用语言的行为。

完成语言表迁移后，按[示例宿主](../examples/cms/main.go)的方言定义建立 `app_translation_settings`。保留租户与字段名的唯一约束、关联语言的复合外键和两个枚举检查。MySQL 的 `locale` 与语言标识使用相同的二进制排序规则。为每个使用文章翻译的租户插入一条 `field_name = 'translations.articleId'` 的记录，默认语言可为空，优先级默认 `field`，布局默认 `single`。当前只通过工作台修改已有设置。

## 系统翻译

管理员在「系统翻译」中维护翻译键、语言代码和译文。勾选多条后点「批改译文」，按翻译键和语言分别填写。只提交有变化的译文，不能保存空白内容。如果某条待修改记录的键、语言或译文已变化，整批取消写入并保留草稿。请先复制需要保留的草稿，取消并刷新后再核对。

每个租户内，键与语言的组合唯一。已登录的同租户成员可读取，只有管理员可以修改。新示例库由[初始化程序](../examples/cms/main.go)创建 `app_translation_strings` 和变更时钟。已有示例库先备份，确认该表存在，再用同一数据库方言执行下列一次性迁移。若已有时钟则无需重复执行。MySQL 的 DDL 可能单独提交，执行失败时先检查已安装的表和触发器。

```go
clock, err := change.New(dialect, engine.Resource{
    Name: "AppTranslationString", Table: "app_translation_strings", Tenant: "tenant_id",
})
if err != nil { return err }
statements, err := clock.Migration("AppTranslationString")
if err != nil { return err }
for _, statement := range statements {
    if _, err := db.ExecContext(ctx, statement); err != nil { return err }
}
```

工作台初始化先读取 `translationRevision`，登录后通过 `subscription { translationRevision }` 接收当前租户的版本变化。版本只用于比较是否改变，不能用于统计写入次数。示例宿主每秒检查一次，写入回滚不会触发刷新。

例如添加 `collection.products`，语言填 `zh-CN`，译文填「商品目录」。字段键使用公开集合名和字段名，例如 `fields.products.price` 可以把价格列改为「门店售价」。在翻译键输入框可选择当前可见的集合和字段，也可手动输入业务键。另建一条 `en-US` 记录填写英文名称。

在工作台保存、改键或删除后，当前页面自动更新导航、表头、筛选和表单，缺少译文时沿用原标签。同一租户的其他登录会话也会自动更新。读取失败时保留上次完整译名，可在「系统翻译 → 更多操作 → 刷新」重试。初始化时按可见键分批查询，每批最多 500 个键，同时读取中英文，结果按集合的分页上限续读。切换中英文无需再次请求译文。其他键和值可以由业务客户端直接读取。系统翻译和需要审核的文章译本独立管理。

```graphql
query CollectionTitles {
  translationStrings(where: {translationKey: {eq: "collection.products"}}) {
    id locale textValue
  }
}
```

## 跨集合活动记录

发布者和管理员可查看本租户的「活动记录」。示例通过数据库触发器记录文章、译文、商品、图片、作者、分类、标签和文件夹的新增、修改及删除。事务回滚时记录也回滚。安装触发器前的初始化数据不会补记。活动的 `actor` 保存认证后的账号编号，管理员还可查看 HTTP 对端地址 `ip`、客户端 `userAgent` 和请求来源 `origin`。忽略转发头，通过代理访问时记录代理地址。后两项来自不可信请求头，最多各 512 字节，来源只接受无路径、凭证、查询和片段的 HTTP 或 HTTPS 源。不合要求的值留空。外部 SQL 写入没有操作者和客户端信息。发布者不能选择、排序或筛选这三个客户端字段。

`setProductTags` 在[成员替换回调](many.md#保存一组标签)中为发生变化的商品增加一条 UPDATE 活动。`changes` 的 `tags` 前后值是按字符串排序的编号数组文本。重复保存、旧集合冲突或同一事务后续失败均不留记录。撤销标签访问权后，已打开的详情也会移除标签编号。

删除商品或标签时，触发器在外键级联前保存另一端的编号。两端记录和中间表必须属于同一租户。删除标签时还会私下保存商品当时的分类，活动详情按当前分类权限过滤编号。商品后来换分类不影响历史。撤销目标集合的访问权或限制商品的标签字段，详情随即隐藏关联编号。标签字段限制同时禁止双向查询和替换关联。

删除失败时快照与关联一起回滚。删除活动只读。

外部程序直接写入 `app_product_tags` 时，活动详情用 `tagId` 显示单个标签编号。新增时旧值为空，解除时新值为空，改绑时同时显示旧编号和新编号。把关联从一件商品移到另一件时，原商品记录解除，新商品记录新增。每条记录按商品当时的分类和当前权限过滤，不带账号或操作编号，不能直接撤销。工作台通过 `setProductTags` 替换完整集合时仍只记录一次 `tags`，保留原有的并发校验和撤销功能。

已有示例库需增加中间表的 INSERT、UPDATE、DELETE 三个触发器，更新两端删除触发器、增加反向索引 `product_tags_by_tag` 并更新角色限制表的字段检查约束，详见[建库代码](../examples/cms/main.go)。旧活动不补录。

只修改标签时，在活动详情点击「撤销标签变更」，核对前后编号后确认。工作台从当前可访问的关联商品读取主键，通过 `cms.memberships` 声明的同一突变写回旧集合，`expectedIds` 取活动中记录的新集合。若期间发生其他标签变更、所需标签已删除、商品不可见或修改权限被撤销，恢复不生效。成功恢复会留下当前操作人的新活动，原活动保留。此操作只还原这一次标签变更，不还原商品的其他字段。

商品更新可用「撤销商品变更」一次恢复该活动修改的商品字段、分类或封面关联及规格。恢复只提交本次变更的字段，使用变更后的值作为同一条更新的条件。任一值冲突或权限不足时整次失败，其他人对无关字段的编辑会保留。关联恢复也会重新核验目标权限。

同一次 GraphQL 突变内的活动共享随机生成的 `operationId`。从任一条进入，详情按集合和操作编号读取本次变更，按商品主键分别合并字段更新与标签替换。涉及多件商品时，按编号展示各自前后值，确认后整批恢复。按活动编号升序逐项核对前后值，包括规格键是否存在。每个字段只保留首次修改前和最后修改后的值。已改回原值的字段不会写入，其他会话对它的修改会保留。若全部改回原值，详情提示无需恢复。

同时涉及商品和标签时，点击「撤销商品和标签变更」后确认。工作台在一次突变中先提交 `products(changes: …)`，用 `expected` 校验商品，再用 `setProductTags(changes: …)` 的每条 expectedIds 校验有变更的标签集合。任一失败会回滚商品、关联和新活动。成功时原记录保留，恢复操作另记一组活动。

一次最多取 200 条。若结果满页、变化不连续、存在空快照或差异不可完整读取，只展示所选活动并禁止合并撤销。受分类限制时，`operationVisible` 检查同次操作中全部商品的活动是否在范围内。商品曾在操作中移出允许分类，即使之后回到原分类也不能只撤销可见部分。任何商品被删除或不可访问时停止整批恢复。不同突变和不同集合分别处理。外部 SQL 和没有操作编号的旧记录按单条查看。

规格中的「未设置」表示缺键，`null` 表示键存在但值为空。恢复缺键使用 `removeKeys`，空字符串原样保留。仅还原已登记的成员，不还原整个 JSON 文档的存储形式。旧活动没有键存在性信息，涉及规格时不提供恢复。升级时需重建商品活动触发器。快照被权限过滤、商品已删除或字段不可写时，工作台不提供整次恢复。

点击活动行可查看「字段变更」。打开详情时才订阅 `changes`，关闭后取消。新增没有旧值，删除没有新值。字段值以字符串返回，空字符串与 null 分开显示。字段名沿用 GraphQL 公开名，按名称排序。未记录快照的旧活动返回 null，没有可见差异时返回空列表。撤销某列的访问权限后，已打开的详情也会移除这一列。

```graphql
subscription EventDetail($id: ID!) {
  events(id: $id) {
    operationId operationVisible
    changes { field before after beforePresent afterPresent reversible }
  }
}
```

记录范围由[触发器字段清单](../examples/cms/main.go)限定。商品规格只取材质、重量和可回收标记。媒体不保存原件、预览、文件摘要和上传标识。正文、作者简介和媒体描述未变时不重复保存长文本。历史原值仍存在数据库中，生产部署需对活动表设置访问权限和保留期限。

受分类限制的发布者仍可查看其他已授权集合的活动。商品新增、更新按写入后的分类记录，删除按删除前的分类记录。商品从 A 移到 B，A 的发布者能看到此前的名称，不能看到迁入 B 的事件。仅能访问 B 的发布者可以看到迁入事件，但该次变更详情为空，防止泄露在 A 时的字段值。详情链接按当前权限重新查询，商品不可见或已删除时不显示。若任一来源的展示名被禁止读取，活动标签仍统一隐藏。

活动链接按集合和编号定位。八个记录活动的集合在内部表 `app_item_ids` 保留每个用过的编号，包含初始化数据、手工指定的编号以及自动编号。新增触发器在同一事务写入，回滚后可重试。删除或级联删除不释放编号，避免历史链接和撤销操作落到另一条记录上。不同集合可使用相同编号。该表不对 GraphQL 公开，按累计新增量增长，清理活动时也要保留。

旧示例库迁移时先备份并暂停写入。按 [seed](../examples/cms/main.go) 建立 `app_item_ids`，对每个活动来源将当前表编号与历史 `app_events` 里该集合的 `item_id` 取并集后写入。已清除全部历史的旧编号需从备份补齐。若同一集合已复用编号，需先核实归属并处理旧链接，新增约束不能消除已有歧义。核对自动编号起点高于已登记的最大编号。

按[示例初始化代码](../examples/cms/main.go)创建 `app_actor`，给 `app_events` 补齐可空列 `category_at_event INTEGER`、`actor VARCHAR(32)`、`ip VARCHAR(64)` 和 `change_data TEXT`（MySQL 使用 `LONGTEXT`），并给 `app_actor` 和 `app_events` 都补齐可空列 `user_agent VARCHAR(512)`、`origin VARCHAR(512)` 和 `operation_id VARCHAR(36)`。确认临时上下文表为空后将 `app_actor.operation_id` 设为非空，为活动表建立 `event_operation(tenant_id,operation_id,collection,item_id,id)` 索引。重建活动触发器后恢复写入。历史操作者和客户端信息保留为空。`app_actor`、历史分类列和原始变更列不对 GraphQL 公开。缺少历史分类的商品事件对受限发布者不可见，不按当前分类回填。

[宿主回调](../examples/cms/activity.go)在同一事务内为有编辑权限的身份插入一行临时上下文，结束前删除。触发器按当前连接和租户匹配，使用左连接保留外部写入。SQLite 在开启事务时取得唯一写锁，PostgreSQL 和 MySQL 用连接编号区分并发事务。此设计给这些账号的每次业务突变增加两条 SQL，多根字段共用。活动表保存的地址属于敏感数据，部署前需确定保存期限。

需要顺序消费活动的客户端可保存每批末行的 `cursor`，重连时传入 `after`。首次省略变量。默认实例重启会更换密钥，跨实例续读见[读取与分页](operations.md#读取与分页)。工作台列表仍订阅最新窗口。

```graphql
subscription Activity($after: ID) {
  events(follow: true, after: $after, limit: 20) { id event label cursor }
}
```

列表保留操作发生时的名称。「当前记录」按实际类型打开详情。目标被删除或不可见时显示「记录不可用」。工作台从 `cms.typeName`、`fields.targets` 和 `fields.relation` 生成类型片段。下例选择其中两个类型。

```graphql
query {
  events(orderBy: {id: desc}, limit: 20) {
    id event actor label collection itemId createdAt
    item {
      __typename
      ... on Articles { id title }
      ... on Products { id name }
    }
  }
}
```

## 补货清单

工作台的「补货清单」展示当前租户库存低于 20 的商品。打开另一窗口修改商品库存，清单会实时更新。它使用[只读 SQL 视图](operations.md#只读-sql-视图)，列表和详情沿用通用页面。接口只暴露编号、商品名和库存。这里的 20 是示例库视图定义的业务阈值。

```graphql
subscription {
  lowStock(orderBy: {stock: asc}) { id name stock }
}
```

## 手动排序

在商品表格点击「手动排序」，将行内手柄拖到目标行，或点击上移、下移。按钮与拖动调用同一个 [moveTo 突变](operations.md#手动排序)，调整结果会写入数据库。界面只在自省提供该参数且当前账号可调整排序字段时提供入口。切换到其他排序方式后隐藏手柄。筛选只影响页面显示，移位时区间内未显示但有读写权限的记录也会调整。

旧示例库需先备份，在 `app_products` 增加可空的 `sort_order INT4`，按示例更新商品审计触发器和限制表的字段约束。新建隔离库会自动创建这些对象。

## 服务状态

进入“数据概览”，点击“检查服务状态”查看本次结果。已登录用户可查看版本、默认条数和每页上限。管理员还能查看数据库和已启用的对象存储的响应时间。出现警告时检查耗时，出现异常时检查连接及服务日志。公开地址仅在配置 CMS_PUBLIC_URL 后显示。

## 站点设置

在导航中选择“站点设置”可直接查看当前租户的站点名称和简介。管理员可以保存修改，取消会重新载入已保存值。普通编辑者只能查看。缺少记录时管理员可以直接填写并保存，普通编辑者显示不可用。如果两人同时打开空表单，只有一人能首次保存。另一人的草稿保留，点击“取消”重新读取已保存的内容。

登录页默认显示“内容工作台”。示例的公开入口绑定租户 A。管理员选择“登录页展示”中的公开选项并保存后，任何访问者都能看到站点名称、简介、登录提示、标志颜色和所选图片的缩略图。“站点标志”“登录前景图”“登录背景图”和“浏览器图标”共用本站媒体库的图片候选。未选标志时显示默认图标。宽度至少 450 像素时，前景图居中，背景图铺满右侧区域。小屏只显示登录表单。浏览器图标只在公开登录页生效。登录页外观默认跟随系统，也可以固定浅色或深色。浅色和深色各有主色和页面背景两个可选值，都使用六位十六进制颜色。保存时仅合并改动的颜色。公开查询只能选择四个具名颜色，不能读取整个 themeOverrides。撤回公开后恢复默认浅色，登录后的工作台外观独立。公开页面只读 `loginProjects`。管理端使用 `siteSettings` 编辑，图片被引用期间不能删除。登录提示按纯文本显示，颜色使用六位十六进制值，例如 `#1246ab`。改回“不公开”后，下一次加载登录页恢复默认标题。已打开的页面需刷新。

```graphql
query LoginProject {
  loginProjects {
    name tagline publicNote defaultAppearance projectColor projectLogo
    lightPrimary darkPrimary lightBackground darkBackground
    publicForeground publicBackground publicFavicon
  }
}
```

已有示例数据库升级时，先在迁移任务中创建 `app_site_settings`。以下为 SQLite 示例。PostgreSQL 将主键列改为 `id INTEGER GENERATED BY DEFAULT AS IDENTITY (START WITH 100) PRIMARY KEY`，MySQL 使用 `id INTEGER PRIMARY KEY AUTO_INCREMENT`。已有表也需支持自动分配主键，起始值要大于现有最大编号。预置记录可省略。

```sql
CREATE TABLE app_site_settings (
  id INTEGER PRIMARY KEY,
  tenant_id VARCHAR(20) NOT NULL UNIQUE,
  name VARCHAR(120) NOT NULL CHECK (trim(name) <> ''),
  tagline VARCHAR(255),
  login_visibility VARCHAR(10) NOT NULL DEFAULT 'private' CHECK (login_visibility IN ('private','public')),
  default_appearance VARCHAR(8) NOT NULL DEFAULT 'auto' CHECK (default_appearance IN ('auto','light','dark')),
  theme_overrides JSON,
  public_note TEXT,
  project_color VARCHAR(7),
  logo_id INTEGER,
  foreground_id INTEGER,
  background_id INTEGER,
  favicon_id INTEGER,
  image_kind SMALLINT NOT NULL DEFAULT 1 CHECK (image_kind=1),
  FOREIGN KEY (logo_id) REFERENCES app_assets(id),
  FOREIGN KEY (logo_id, tenant_id, image_kind) REFERENCES app_assets(id, tenant_id, image_flag),
  FOREIGN KEY (foreground_id) REFERENCES app_assets(id),
  FOREIGN KEY (foreground_id, tenant_id, image_kind) REFERENCES app_assets(id, tenant_id, image_flag),
  FOREIGN KEY (background_id) REFERENCES app_assets(id),
  FOREIGN KEY (background_id, tenant_id, image_kind) REFERENCES app_assets(id, tenant_id, image_flag),
  FOREIGN KEY (favicon_id) REFERENCES app_assets(id),
  FOREIGN KEY (favicon_id, tenant_id, image_kind) REFERENCES app_assets(id, tenant_id, image_flag)
);
INSERT INTO app_site_settings(id, tenant_id, name) VALUES
  (1, 'A', '设计手记'), (2, 'B', '摄影手记');
```

已有站点设置表但缺少登录展示字段时，先在迁移任务中执行以下变更。新建表无需重复执行。

```sql
ALTER TABLE app_site_settings ADD COLUMN login_visibility VARCHAR(10) NOT NULL DEFAULT 'private' CHECK (login_visibility IN ('private','public'));
ALTER TABLE app_site_settings ADD COLUMN theme_overrides JSON;
ALTER TABLE app_site_settings ADD COLUMN public_note TEXT;
ALTER TABLE app_site_settings ADD COLUMN default_appearance VARCHAR(8) NOT NULL DEFAULT 'auto' CHECK (default_appearance IN ('auto','light','dark'));
ALTER TABLE app_site_settings ADD COLUMN project_color VARCHAR(7);
```

已经有表的实例还要按上面的表定义补齐四个图片字段及外键。仅含标志的旧表将 `logo_kind` 改名为 `image_kind`，四组外键复用该列。先移除旧的 `app_login_projects` 视图，再修改表。SQLite 需在迁移任务中重建表并复制原数据。确保媒体库已具有对应的组合唯一键。新建或升级后均需创建登录页视图。

```sql
CREATE VIEW app_login_projects AS SELECT s.id,s.tenant_id,s.name,s.tagline,s.public_note,s.default_appearance,s.theme_overrides,s.project_color,
 l.preview AS project_logo,f.preview AS public_foreground,b.preview AS public_background,i.preview AS public_favicon
 FROM app_site_settings s
 LEFT JOIN app_assets l ON l.id=s.logo_id AND l.tenant_id=s.tenant_id AND l.image_flag=1
 LEFT JOIN app_assets f ON f.id=s.foreground_id AND f.tenant_id=s.tenant_id AND f.image_flag=1
 LEFT JOIN app_assets b ON b.id=s.background_id AND b.tenant_id=s.tenant_id AND b.image_flag=1
 LEFT JOIN app_assets i ON i.id=s.favicon_id AND i.tenant_id=s.tenant_id AND i.image_flag=1
 WHERE s.login_visibility='public';
```

```graphql
query Site {
  siteSettings { id name tagline }
}
```

返回列表，命中一条时读取第一项，无可见记录时返回空列表。

## 卡片布局

切换到卡片后打开“字段”，拖动滑块可将卡片最小宽度调整为 120 至 600 像素。标题和副标题可输入文字，或用“插入字段”添加当前可读字段和一层关联字段。商品标题可写成 <code v-pre>{{name}} · {{asset.description}}</code>。每个模板最多 512 个字符，内容只显示为文本。点击“完成”应用，关闭弹窗放弃卡片参数变更。集合有缩略图或关联封面时可选图片来源、完整显示或裁剪填充，以及缺图图标。选“无”关闭图片。保存当前视图可在下次打开时恢复这些选择。关联图片只请求缩略图，原文件不进入卡片查询。

## 调整表格列

拖动表头换列，拖动列边界调整列宽（88 到 800 像素）。聚焦边界后用左右方向键每次调整 10 像素，双击或按 Delete 恢复自动列宽。右键表头可选择对齐方式、恢复自动列宽或隐藏列。保存视图后，宽度和对齐跟随字段，换列后仍对应原字段。

## 表格视图

在「字段」中勾选列，用上下箭头调整顺序，选择行高。列表底部可选每页条数。保存当前视图后，这些设置随布局、筛选和排序恢复。可选页长受集合上限约束。

## 批量管理视图

在「保存与切换视图」勾选本人创建的视图，可跨页选择至多 200 条。复制生成私人副本，保留原布局和筛选。有共享权限时可批量更改范围，更改后取消所选视图的默认标记。删除所选需要确认。发生版本冲突时，整批撤销，重新选择最新记录再提交。

创建和修改统一使用 `saveBookmarks`。一批只操作一个集合，按输入顺序返回编号。新增时省略编号和版本，修改时同时传入 `id` 和 `revision`，并提交完整配置。删除也需提供版本。省略 `isDefault` 表示不设为默认视图。

```graphql
mutation SaveViews($items: [BookmarkInput!]!) {
  saveBookmarks(collection: "articles", items: $items)
}

query View($id: ID!) {
  bookmarks(collection: "articles", id: $id) {
    items { id name audience settings revision isDefault mine }
  }
}

mutation RemoveViews($items: [BookmarkKey!]!) {
  deleteBookmarks(collection: "articles", items: $items)
}
```

查询命中时 `items` 仅含一个元素，不存在或不可见时为 `[]`。可见的共享视图仍仅允许创建人修改和删除。保存的筛选与布局不授予业务数据权限。

## 筛选与排序

「添加条件组」可在当前条件下嵌套一组规则。每组独立选择「满足所有条件」或「满足任一条件」，勾选「排除此组」时对整组结果取反。例如，先选文章状态属于草稿或已发布，再排除「分类为旅行」或「标题以一张海报开头且作者不为空」的文章。对应条件如下。

```graphql
{
  articles(where: {and: [
    {status: {in: ["draft", "published"]}}
    {not: {or: [
      {categoryId: {in: [2]}}
      {and: [{title: {iStartsWith: "一张海报"}}, {authorId: {isNull: false}}]}
    ]}}
  ]}) { id title }
}
```

- 「属于」「不属于」支持多选选项、关联记录或直接输入多项。对空列表，属于不匹配任何行，不属于不排除任何行。SQL 中的空值用「空值判断」单独选择。
- 「空文本判断」的「空值或空字符串」同时匹配 `NULL` 和空字符串。「非空文本」同时排除两者。等价条件为 `bio: {or: [{isNull: true}, {eq: ""}]}`，反向选择将条件包在 `not` 里。
- 「闭区间」适用于可比较的日期和数值等字段，下限与上限都包含在内。例如价格 68 至 120 对应 `price: {gte: 68, lte: 120}`。需要排除该区间时，将条件放入排除组。
- 文本前缀、后缀和包含按字面匹配，通配符和大小写规则见[查询说明](operations.md)。否定匹配可在排除组内配置。
- 列表、保存视图和仪表盘共用同一套规则。编辑时未填的条件暂不参与查询。保存前须补全或移除未填条件和空子组。重新加载时按当前可用字段和操作校验。
- 「添加关联条件」可逐层选择关联，例如从商品进入分类，再按该分类下的文章标题筛选。每组匹配一条可见的关联记录。要找同时带「手作」和「精选」的商品，在根层选择「满足所有条件」，分别添加两个标签组。把两个名称相等条件放在同一组内，要求同一个标签同时有两个名称，结果为空。
- 在文件夹列表选择「添加关联条件」→「祖先或后代」。选择「后代」、最多 2 层，填写文件夹名称，可找到匹配文件夹的父目录和上一级目录。切换「祖先」可反向查找下级。保存视图会保留方向和层数。
- 在活动列表选择「添加关联条件」→「当前记录 · 商品」，按商品名称筛选。保存视图后仍按当前商品匹配。商品改名或删除会改变结果，已有的活动记录会保留。
- 勾选「没有匹配的关联记录」会保留没有任何可见关联记录的商品。保存的视图如遇关联或字段权限变化，会提示不匹配，避免漏掉条件后扩大查询范围。
- 编辑器为子组预留 20 层谓词深度，普通组占 2 层，关联组占 3 层，包含取反所需空间。关联候选在首次需要时按集合批量读取，同一编辑器内的条件组共用。

在「筛选」里选择排序字段和空值位置。「添加排序」可以按优先级排列多个字段，上一项相同时再比较下一项。用上箭头提高优先级，用叉号移除条件。同一字段只能选择一次。多列排序时表头数字表示优先级，点击首项表头反转方向，点击其他表头改为仅按该字段升序。日历按日期排列。

对于有 2 到 200 个选项且自省提供列表排序的字符串字段，可选择「自定义选项顺序」。例如将「待审核」上移到「草稿」之前。每次限一个字段使用此方式，切换到无选项字段时恢复升序。保存视图会记录选项顺序，恢复时校验选项集合。

单值关联默认按显示列排序。要按其他列排，在「排序字段」选择「分类 › id」这样的选项，实际名称随字段译名变化。只列出该账号可读且自省允许排序的目标列。不会再次列出显示列，也不会把一对多集合当成一个值排序。按分类编号升序、空值在后，然后按价格降序时，页面发送 `[{"category":{"id":"ascNullsLast"}},{"price":"desc"}]`。保存的视图用 `category.id` 标识这条路径，恢复前重新校验。

保存视图时按顺序记录全部排序项。例如，先按重量降序、空值在前，同重商品再按价格降序，会发送一个 GraphQL 列表变量 `[{"weightGrams":"descNullsFirst"},{"price":"desc"}]`。视图设置使用 `sorts` 数组，每项包含 `field` 和 `direction`。旧的单列 `sort`、`direction` 配置需重新保存。重开视图时会核对排序字段、方向、重复项和搜索条件。

方向来自 `SortDirection` 自省，列的可用条件来自 `cms.fields.operators`。媒体库可按标签交集、包含全部或属于给定集合筛选。文本列支持忽略大小写的通配符匹配，三库示例都可使用正则。SQLite 示例使用[带正则函数的驱动和方言](operations.md)，操作列表仍按自省生成。

## 按名称创建标签

同一工作区重复提交相同名称时保留原标签，其他工作区可使用相同名称。传入 name 即可，归属来自当前会话。首次创建与重试均返回仅含一条记录的列表。重复请求不会增加活动记录。

```graphql
mutation Tag($name: String!) {
  tags(insert: {name: $name}, onConflict: get) { id name }
}
```

## 标签搜索

示例在 PostgreSQL 和启用 FTS5 的新 SQLite 库为标签配置[全文检索](operations.md#全文检索)。SQLite 使用 app_tags_search，建库时写入存量标签并建立增删改触发器。旧库没有该索引时继续使用子串搜索。含该索引的库必须始终用启用 FTS5 的程序打开。工作台从自省读取 `search` 参数，列表、订阅和总数使用相同条件。输入 `tea green` 也能找到 `Green Tea`。搜索时可在筛选面板选择按相关度降序排列，保存视图会保留关键词和方向。清空关键词后移除相关度排序，保留其他排序项。没有剩余项时恢复按主键降序。PostgreSQL 使用 simple 配置，SQLite 使用 FTS5 默认分词，两者均未配置中文分词器。未配置全文检索的集合使用[跨字段搜索](#跨字段搜索)。

在支持[全文高亮](operations.md#全文高亮)的集合中，`cms.fields.searchHeadline` 给出该列可选择的高亮字段名。工作台只在表格搜索时追加投影。高亮片段去掉命中标记后与显示值一致时，工作台用文本节点和 `mark` 显示命中词。片段被截短或内容不同时保留原显示值。清除搜索后恢复普通列表。

### 跨字段搜索

访问规则、商品和文章由引擎执行[跨字段搜索](operations.md#跨字段搜索)。商品规格仅登记重量和材质两个 JSON 成员。只允许读取名称的账号仍能按名称查找商品，隐藏价格不会命中。文章标题和正文分别按允许读取的分类参与匹配。

工作台根据自省将搜索词通过 `search` 传给列表、计数、订阅和批量动作，只有排序输入含 `searchRank` 时才显示相关度。未公开 `search` 的集合由工作台按 `cms.fields.searchKind` 将可搜索列组合成 `where.or`，再和原有筛选取交集。文本和长文本用 `iContains`，百分号与下划线按字面匹配，大小写转换取决于数据库。数字、编号和原生 UUID 用 `eq`。整数按有符号位宽检查范围，ID 和大整数以字符串传输。输入 `01` 会匹配包含这段文字的字段，数值列不会匹配到 1。输入格式不匹配的列不参与当次搜索。若没有匹配输入类型的列，返回空列表。列表、计数和实时订阅复用同一条件。关联目标的字段仍需使用关联筛选。

## 商品规格

在「商品 → 字段」勾选「封面描述」即可读取封面图片的描述。在媒体库修改描述后，商品页随订阅刷新。解除封面关联后该列为空。折后价按查询提供的折扣计算，不更改商品价格。例如传入 `{"p":20}` 查询八折价格。

```graphql
query ProductQuote($p: Int!) {
  products { name price sale: discounted(percent: $p) coverDescription }
}
```

在商品编辑页填写材质、重量和是否可回收，保存后可以按材质搜索。可回收可选是、否或留空，选择否会在 JSON 中写入布尔值 false。工作台通过 `cms.fields` 的 `jsonColumn` 和 `mergeField` 生成输入，只提交修改过的成员，并用这些成员的旧值检测冲突。配置方式见[JSON 对象字段](operations.md#json-对象字段)。

同时删除材质和更新重量时可使用以下突变。变量示例为 `{"id":"1","keys":["material"]}`。

```graphql
mutation ReviseSpecs($id: ID!, $keys: [ProductsSpecsKey!]!) {
  products(id: $id, update: {mergeSpecs: {removeKeys: $keys, weightGrams: 165}}) {
    id material weightGrams
  }
}
```

```graphql
query {
  products(where: {specs: {has: material}}, orderBy: {weightGrams: asc}) {
    id name material weightGrams
  }
}
```

```graphql
mutation {
  products(id: 1, update: {mergeSpecs: {material: "陶瓷", weightGrams: 180}}) {
    id material weightGrams
  }
}
```

## 图片上传和编辑

媒体库通过 `assets.fileData` 提交上传摘要与替换文件，通过 `assetChunk` 下载原件。每个文件限 1 字节至 50 MiB。服务端用 mimetype 检测内容，支持 PNG、JPEG、WebP、纯文本、CSV、JSON、PDF、ZIP、DOCX、XLSX、PPTX、MP3、WAV、Ogg 音频、MP4 和 WebM。以写入输入的自省说明列出的 MIME 类型为准。检测依赖文件开头的内容，无法识别的类型拒绝保存。图片另做解码校验，其他文件没有进行完整格式解析或病毒扫描。

非图片详情和分享页提供原件下载，宽高和缩略图为空，不显示图片编辑和焦点控件。商品封面的选择器和数据库外键都限制为同租户图片。若用文档替换仍在引用的封面，整个事务回滚。解除引用后可复用已上传分片重试。

选择文件会预填下载文件名，名称为空时也会填入不含扩展名的文件名。可修改描述、标签和地点。上传者来自登录身份，上传时间来自数据库。服务端生成缩略图时同时记录原图的 MIME 类型、字节数、宽度和高度，旋转或裁剪后保存会重新计算。可在「字段」中显示这些只读列，也可以用它们筛选图片。以下查询只读取元数据。

```graphql
query LargePictures {
  assets(where: {width: {gte: 1024}}, orderBy: {fileSize: desc}) {
    id name mimeType fileSize width height
  }
}
```

「标签」每输入一项按回车确认，可逐项移除。在筛选条件中选择「标签 → 包含任一项」，输入一项或多项。移除全部标签后保存为 `[]`。原本没有标签的图片也可用「为空」筛选数据库空值。

```graphql
query TaggedMedia($tags: [String!]!) {
  assets(where: {tags: {overlaps: $tags}}) { id name tags }
}
```

「编辑图片」按需加载 [Cropper.js](https://github.com/fengyuanchen/cropperjs)，支持旋转、水平或垂直翻转、自由裁剪和固定比例。应用后先更新预览。保存会替换图片，有创建权限时也能另存，保留表单中的名称、文件夹和下载文件名。浏览器重新编码可能丢失原始 EXIF 信息。服务端会重新检查编码、格式、边长及像素数，生成最长边 256 像素的 PNG 缩略图。卡片只取缩略图，详情可下载原图。

### 按版本下载原件

示例宿主将 [文件扩展的分段查询](operations.md#按版本分段读取文件)映射为 `assetChunk`。先读取 `assets` 的 `fileVersion`，再按同一版本分段请求。详情和访客分享只加载元数据与缩略图。下载或编辑原图时按 768 KiB 分段，50 MiB 原件共 67 次请求。浏览器增量计算规范 data URL 的 SHA-256，校验通过后才生成完整 Blob。可以中途取消。撤销分享、替换或删除导致后续请求失效时，浏览器丢弃已收到的片段。此方式仍需要容纳整个文件，尚未实现直接流式写盘。

```graphql
query AssetChunk($id: ID!, $version: String!, $offset: Int!) {
  assetChunk(id: $id, version: $version, offset: $offset) {
    data mimeType size nextOffset
  }
}
```

### 图片焦点和变体

在媒体详情展开「图片焦点与变体」，点击要保留的主体或用方向键移动焦点，保存后重新打开。设置变体宽高，再点击「生成变体」即可预览并下载 PNG。原图和列表缩略图不变。焦点以图片左上角为原点，`focalX`、`focalY` 取 0 至 10000 的整数，5000 表示对应边长的 50%。相对位置在替换原图时保留。

```graphql
query PictureVariant($id: ID!, $width: Int!, $height: Int!) {
  assetVariant(id: $id, width: $width, height: $height)
}
```

宽高各限 1 至 1024 像素。服务端围绕已保存的焦点取目标比例的最大矩形，靠近边缘时向图内移动，再缩放到目标尺寸。变体以 PNG data URL 返回，变体与 ZIP 下载在同一配置实例共享两个处理名额。只读账号可读取本租户变体，其他租户的记录和不存在的记录均返回 null。访客分享未开放变体查询。示例未缓存变体。

管理员在「变体预设」配置名称、宽高、缩放方式、输出格式和 JPEG 质量（1 至 100，默认 85）。其他账号可以使用本租户的预设。打开媒体详情的「图片焦点与变体」后，选择「使用预设」即可按保存的参数生成图片。传入 `preset` 时不要传入宽高。删除预设后再生成返回 null。

```graphql
query PresetPicture($id: ID!, $preset: ID!) {
  assetVariant(id: $id, preset: $preset)
}
```

| 缩放方式 | 输出 |
|---|---|
| cover | 按焦点裁剪填满目标尺寸 |
| contain | 等比缩放并居中留边，PNG 透明，JPEG 白色 |
| inside | 限制在目标框内，保持比例且不放大 |
| fill | 直接拉伸到目标尺寸 |

### 媒体目录操作

在媒体库侧栏点击目录旁的省略号，可以重命名、移动、下载或删除。只读账号只能下载。重命名时校验原名称，移动时校验原上级并检查环路。上传、浏览和目录下载参见[媒体库流程](#可以验证的流程)和[打包下载](#打包下载)。

在「未归档」或具体目录中，文件上方显示直属子目录，点击名称可进入。选中任一文件或目录后，点击目录名称可切换勾选。搜索、筛选和日历视图隐藏子目录。全选范围为本页文件与已加载的直属目录，超过 200 个已加载目录时需手动选择。切换目录会清空选择。

文件和目录混选时可以删除。确认框的「将内容移到上级目录」只保留所选目录里的内容，直接勾选的文件仍会删除。页面在一次 GraphQL 突变里先按文件编号、当前目录和 [`expectedCount`](operations.md#写入) 删除所选文件，再执行 `removeFolders`。文件移走、目录原名或位置变更、商品封面引用冲突都会使整次突变回滚。

直接打开带 `folder` 的媒体库地址时，侧栏按路径展开到当前目录。路径上的项目可以先于同级分页显示，点击「更多文件夹」读取其他目录。普通翻页读到已经显示的路径项时不重复展示。

在「文件夹」列表中勾选记录，点击「批量编辑」，选择「上级文件夹」，选定目标后保存。清空目标表示移到顶级。同时选中父子目录时，两者移到同一层。未选中的下级仍跟随各自的直属目录。

```graphql
mutation Move($items: [ParentChange!]!, $parent: ID) {
  moveFolders(items: $items, parent: $parent)
}
```

```json
{
  "items": [{ "id": "11", "previous": null }, { "id": "12", "previous": "11" }],
  "parent": "20"
}
```

详情页、侧栏和批量编辑都调用这一突变。显式选择时每次提交 1 至 200 个不同的目录。每项的 `previous` 是操作前的上级编号，省略或传 `null` 表示原先位于顶级。目标可以是其中一部分的原上级，这些记录无需写入。任何一项原位置过期、目标形成环路或目录不可用时，整批取消。

**删除前请确认内容去向。** 在「文件夹」列表勾选一项或多项，点击「删除」，核对数量和处理方式。默认保留内容，把文件和未选中的下级移至最近一个保留的上级。删除顶级目录时，文件归入「未归档」，下级目录升为顶级。选择「同时删除所有文件和下级目录」会删除所选目录的所有子树。勾选父目录和它的下级时，重叠部分只删除一次。文件被商品封面等外键引用时整次操作失败。解除引用后可以重试。

```graphql
mutation RemoveFolders($items: [FolderRemovalInput!]!, $recursive: Boolean!) {
  removeFolders(items: $items, recursive: $recursive)
}
```

```json
{
  "items": [
    { "id": "11", "name": "项目", "previous": null },
    { "id": "12", "name": "素材", "previous": "11" }
  ],
  "recursive": false
}
```

侧栏和列表共用这一突变。显式选择时每次提交 1 至 200 个不同的目录，传入用户确认时看到的目录编号、原名和原上级编号，顶级目录的 `previous` 传 `null`。服务端以执行时的内容为准，原名或原上级不匹配时不执行删除。文件占用随事务提交释放，外部原件沿用对象存储清理流程。此操作属于 CMS 示例宿主。

### 按条件管理文件夹

勾选多个文件夹后，点击「逐项改名」可为每个目录填写不同的名称。只提交改动项，每项核对原名称和原上级。冲突时整批撤销，输入仍保留。勾选或筛选后移动到同一个上级时，可填写统一的新名称，留空则保留各自名称。移动和改名在同一次 GraphQL 突变中提交，目标成环时两项一起撤销。

例如把所有名称以「待审」开头的目录批量改名并移动到同一上级。先在列表确认总数，再传入 `$count`。改名后即使不再匹配原筛选条件，也会完整移动这批目录。

```graphql
mutation MoveAndRename($parent: ID, $count: Int!) {
  moveFolders(
    where: { name: { startsWith: "待审" } }
    expectedCount: $count
    patch: { name: "已归档" }
    parent: $parent
  )
}
```

用 CSV 批量新增时，可用 `id,name,parentId` 指明父子关系。子目录可以写在父目录前面。若引用了无权访问的上级，整批不会写入。

在「文件夹」搜索或筛选，不勾选单行时，点击「重命名筛选结果」「移动筛选结果」或「删除筛选结果」。重命名会把所有匹配的文件夹改为同一个名称，保留各自上级及内容。确认框显示跨页总数。移动时选择目标上级，留空移至顶级。删除时默认保留内容并移至最近保留的上级，勾选递归删除会连同匹配目录下**未命中筛选条件的所有后代和文件**一起删除。

```graphql
mutation RenameMatching($where: FoldersWhere!, $count: Int!, $name: String!) {
  folders(where: $where, expectedCount: $count, update: {name: $name}, returnRows: false) {
    id
  }
}

mutation MoveMatching($where: FoldersWhere!, $count: Int!, $parent: ID) {
  moveFolders(where: $where, expectedCount: $count, parent: $parent)
}

mutation DeleteMatching($where: FoldersWhere!, $count: Int!, $recursive: Boolean!) {
  removeFolders(where: $where, expectedCount: $count, recursive: $recursive)
}
```

提交时按当时的权限和条件重新选择。匹配数变化时整批取消。数量相同但成员变化时，以执行时的匹配记录为准。需要固定具体目录及操作前看到的原值时，勾选记录提交。两种提交方式不能混用。

### 打包下载

在媒体库勾选一个或多个文件，点「移入新文件夹」，填写名称后点「创建并移入」。工作台通过一次 [GraphQL 突变](operations.md#新增父记录并移入已有子记录)在当前目录下新建文件夹并移动所选文件，未选目录时在根目录创建。提交时逐项核对原目录。若有文件已被移动或不再可用，整批撤销，刷新后可重新选择。已有目录间移动仍可使用批量编辑。

在媒体库勾选文件后点击「打包下载」，或在文件夹列表勾选一个目录后点击「下载文件夹」。目录包保留所有子目录和空目录。文件和目录在同一输出目录中共用名称。名称按 NFC 规范化，去掉路径分隔符等特殊字符，主体最多保留 240 字节，空名及保留设备名回退到记录编号。文件扩展名按服务端识别的媒体类型确定。忽略大小写重名时，在完整名称后追加序号，如 `photo.txt (1)`，跳过已占用的名称。单独勾选文件时所有文件放在包的根目录，统一去重。

```graphql
query Archive($ids: [ID!], $folder: ID) {
  assetArchive(ids: $ids, folder: $folder)
}
```

传入非空的 `ids` 或单个 `folder`，两者互斥。返回 ZIP data URL。文件和目录合计最多 200 项，原件总量最多 10 MiB。重复 ID、缺失记录、越权、超限都会拒绝整个请求。目录与文件在一条 SQL 中按租户过滤。访客分享不可用。浏览器回归需安装 `unzip` 以核对下载内容。

### 用 GraphQL 续传

**批量上传** 支持选择多个文件和目标文件夹。队列依次读取文件，每份单独提交，避免同时在浏览器中展开所有文件。遇到错误会暂停。可移除失败项后继续，当前队列跳过已保存项。关闭后不会撤销已保存项。

**本地文件** 界面保留浏览器的 File 或裁剪后的 Blob，通过 Blob 流增量计算 SHA-256。按服务端返回的偏移切片，只对待发送的分片生成 Base64。恢复未完成的上传仍需完整读取一遍原文件来计算摘要。图片预览使用本地对象网址，替换或关闭预览时释放。浏览器需支持 WebAssembly 和 Blob 流，图片来源策略允许 `data:` 和 `blob:`。原件下载和服务端合并仍需要完整内容。

**保存确认** 新增、另存和批量上传时，界面为每个创建操作生成独立的 `uploadId`。如果提交后连接中断，在原表单或队列中重试会先通过 `assets(where:)` 核对结果。已提交的记录不再传输或计费，输入已改变时提示刷新。未提交则用原标识重试，租户内唯一约束防止竞争写入。允许主动创建内容相同的不同文件。

**刷新后核对** 发起创建前，当前标签页只保存随机请求标识，不保存文件内容、网址或表单。刷新后回到媒体库，页面按当前权限查询这笔请求。已确认的文件可直接打开。未查到记录或连接中断时可点「重新核对」，不会自动提交。关闭提示、退出登录或关闭标签页后不再保留该标识。原表单和批量队列不随刷新恢复。

**并发替换** 替换时用文件版本摘要匹配原版本。引擎先锁定符合写权限和版本条件的记录，再解析分片。若返回空列表，刷新文件后确认是否继续替换，原分片在过期前仍可用。SQLite 宿主使用 `_txlock=immediate`，写事务开始时取得写锁，避免请求先读取同一版本再争用写锁。PostgreSQL 和 MySQL 通过 `FOR UPDATE` 锁定目标行。

MySQL 示例默认将 CMS 连接的 `sort_buffer_size` 上限设为 4 MiB。显式传入的同名 DSN 参数优先。含透明通道的 256 像素 PNG 缩略图编码后可能超过 256 KiB，在默认排序缓冲下查询媒体列表可触发 MySQL 1038。此设置不改变全局配置。

**存储配额** 按租户计算，示例中每个租户默认 100 MiB。只累计原始文件字节，同内容的不同记录分别占用配额，不计预览、临时分片和 Base64 开销。实际数据库占用会更高。编辑者查询上传状态可见 `usedBytes` 和 `limitBytes`。本地单文件新增和替换在发送分片前预检，网址导入在暂存后预检，批量编辑已有记录时以数据库判定为准。每次新增、替换和删除都会在同一事务内更新用量。超限时文件、用量、活动记录和分片清理一起回滚。

#### 扩大媒体表容量

新示例库支持每份原件最多 50 MiB。内联存储会把原件编码为 data URL，最大长度为 69,905,228 字符，包含预留的 160 个前缀字符。MySQL 内联部署先将服务端 `max_allowed_packet` 设为 128 MiB 并重连，宿主从服务端读取包上限。S3 部署的媒体表只存 64 位摘要。

从上一版 8 MiB 示例库升级前，停止写入，等待上传结束并备份数据库。SQLite 预留重建表和事务日志所需的磁盘空间。仅对使用原始长度约束的 SQLite 示例文件运行以下命令。升级会在事务内复制数据，恢复索引与触发器并校验外键，不重放审计或配额增量。成功后按原命令启动。

```sh
go -C examples/cms run -tags sqlite_fts5 . -db /path/to/demo.db -upgrade-assets
```

PostgreSQL 和 MySQL 仅用于隔离的 `cms_e2e` 测试库。若要保留旧数据，先核对原约束名及 11,184,972 的旧长度上限，再按所用数据库执行对应语句。

```sql
-- PostgreSQL
ALTER TABLE app_assets DROP CONSTRAINT app_assets_file_data_check,
  ADD CONSTRAINT app_assets_file_data_check CHECK(length(file_data)=64 OR
    (length(file_data)<=69905228 AND file_data LIKE 'data:%;base64,%'));

-- MySQL 8.4
ALTER TABLE app_assets DROP CHECK app_assets_chk_1,
  MODIFY file_data LONGTEXT NOT NULL,
  ADD CONSTRAINT asset_data_length CHECK(length(file_data)=64 OR
    (length(file_data)<=69905228 AND file_data LIKE 'data:%;base64,%'));
```

**更早版本还需先迁移文件结构。** 文件表需增加可空的 `upload_id VARCHAR(36)`、唯一约束 `(tenant_id,upload_id)` 及只读 `file_version` 列，回填规范数据 URL 的 SHA-256。S3 部署可复用 `file_data` 的已有摘要。扩大内联文件长度约束，保证数据库支持单条 50 MiB 原件编码后的写入。临时分片改用二进制列，SQLite、PostgreSQL、MySQL 分别使用 BLOB、BYTEA、MEDIUMBLOB。升级前应让原有上传完成或过期，旧 Base64 文本分片不能当作新分片使用。为每个租户建立 `app_storage` 记录，按已有文件的 `SUM(file_size)` 回填用量并设置足够的上限，再添加外键和更新媒体审计触发器。启动不会自动升级已有 SQLite 表。

网络中断后重新保存即可续传。刷新页面后须重新选择相同文件并填写表单。每个账号最多暂存 8 份上传，从首片开始有效一小时。取消上传会清除本次分片。过期内容立即停止对外可用，下一次成功写入首片时清理。

1. 计算文件原始字节的 SHA-256 小写十六进制值。查询当前租户及账号的已接收字节数。
2. 从返回的偏移开始，按 `chunkSize` 切原始字节（当前 192 KiB），每片单独编码为标准 Base64，最后一片可短。首片创建上传。始终用变量传入分片，收到响应后使用返回的新偏移。丢失响应时重新查询偏移。
3. 全部上传后把摘要写入 `assets` 的 `fileData` 输入。读取同一字段返回文件数据 URL。写入失败会回滚事务中的分片删除，可修正其他字段后重试。摘要错误时取消后重新上传。

```graphql
query Upload($sha256: String!) {
  uploadStatus(sha256: $sha256) { offset chunkSize maxSize usedBytes limitBytes }
}
mutation Chunk($sha256: String!, $size: Int!, $offset: Int!, $data: String!) {
  uploadChunk(sha256: $sha256, size: $size, offset: $offset, data: $data)
}
mutation SaveImage($name: String!, $sha256: String!) {
  assets(insert: {name: $name, fileData: $sha256}) { id name }
}
mutation Cancel($sha256: String!) {
  cancelUpload(sha256: $sha256)
}
```

临时分片以原始字节存入示例数据库。偏移和配额共用一次主键关联查询，首片在事务中清理过期项、创建上传记录并写入分片，后续每片执行一次条件更新和一次插入。提交时按位置一次读出分片，校验摘要并级联删除。批量保存多份不同文件时每份单独解析，尚未做批量合并。浏览器示例使用单连接。[独立连接测试](../examples/cms/uploads_test.go)单独验证两个文件同时增长、只剩一个字节时仅有一笔更新提交。同账号首片和网址导入共用 8 份临时上传额度。PostgreSQL 和 MySQL 在统计前锁定账号行，内置管理员没有账号行，因此使用租户的存储记录。SQLite 在写事务开始时取得写锁。最终合并会锁定待消费的上传及分片。详见[双进程验证和开销](spec/22-compatibility.md#双进程上传)。50 MiB 文件需要 267 次分片写入，GraphQL 请求体上限仍为 1 MiB。读取原件会在内存中组装完整的 data URL。列表与详情只选所需元数据和缩略图，下载或编辑时再取原件。

### 从网址导入

宿主可通过 `CMS_IMPORT_ORIGINS` 指定受信的公开文件站点，例如 `https://files.example.org,https://cdn.example.org:8443`。每项只写协议、主机和可选端口。只允许 HTTPS，本机隔离测试可显式配置带端口的 `http://127.0.0.1`。切勿将管理接口、凭证服务或包含私有资源的站点加入名单。来源授权覆盖整个站点的路径与查询参数。未配置时自省中没有 `importFile`，CMS 也不显示入口。

在媒体库新建或编辑文件时选择「从网址导入」，填写完整网址。离开输入框时会从路径预填下载名。保存时宿主按来源精确匹配并直接 GET，不转发浏览器凭证，不使用环境代理，不跟随重定向。导入超时 10 秒，拒绝空文件、超限文件和压缩传输。只接受成功的 200 响应，按内容判定类型。宿主在该动作的事务中下载，示例的单连接在此期间可能阻塞其他请求。

启用后可使用以下突变。将返回的 `sha256` 交给后续 `assets` 写入的 `fileData`，文件名、目标文件夹、描述等仍使用普通资源字段。只执行导入会保留临时分片，不会创建媒体记录。相同账号重复导入相同字节会更新同一份暂存，其他账号不能消费。若无需保存，可用 `cancelUpload` 释放。

```graphql
mutation ImportFile($url: String!) {
  importFile(url: $url) { sha256 size mimeType }
}
```

替换时读取 `fileVersion`，再使用 `where` 同时匹配主键和该版本，返回空列表表示没有记录满足条件。这样无需把旧文件放进请求。输入摘要来自原始字节，版本摘要来自规范数据 URL，两者不可互换。

```graphql
mutation ReplaceFile($id: ID!, $version: String!, $sha256: String!) {
  assets(where: { id: { eq: $id }, fileVersion: { eq: $version } },
         update: { fileData: $sha256 }) {
    id fileSize fileVersion mimeType
  }
}
```

### S3 原件存储

不配置 S3 时，示例把原件存入数据库。使用已有私有桶时，启动前设置以下环境变量，并用 `go -C examples/cms run -tags sqlite_fts5 . -db /path/to/new-demo.db` 指向独立的持久化示例库。两种部署均支持 GraphQL 分段读取，授权调用方也可显式选择 `assets.fileData` 获取完整 data URL，单文件上限为 50 MiB。

| 环境变量 | 用途 |
|---|---|
| `CMS_S3_ENDPOINT` | 服务源地址，使用 HTTPS。本机隔离测试允许 `http://127.0.0.1` 加端口。使用路径形式访问桶 |
| `CMS_S3_BUCKET` | 已创建的专用私有桶。示例需检查桶、列举前缀及读写和删除对象 |
| `CMS_S3_ACCESS_KEY`、`CMS_S3_SECRET_KEY` | 仅由宿主进程读取，勿写入前端或仓库 |
| `CMS_S3_REGION` | 可选的签名区域 |

首次绑定时，`app_store` 记录存储后端标识及数据库随机命名空间。缺少必需参数、桶不可访问或后端与已有记录不一致会阻止启动。旧示例库还需要迁移存储配置表和文件列约束，已有内联原件不能直接改成 S3 配置。**不要让独立运行的数据库副本共用同一桶下的同一命名空间**，副本可能回收另一方仍在引用的文件。

对象按数据库命名空间、租户摘要和内容摘要隔离。数据库保存规范数据 URL 的 SHA-256，桶里是原始文件字节，上传分片协议仍使用原始字节的 SHA-256。相同租户的同内容记录可引用同一对象，配额按每条记录的大小累计。编辑器替换文件时使用旧记录的 `fileVersion` 做等值校验。S3 模式下 `fileData`只支持等值、不等值和判空，不参与排序或分组。

写入时在事务内锁定租户配额行，再写入对象和数据库引用。对象写入失败会回滚分片消费。数据库提交失败时，新对象可能暂留，原引用仍有效。回收器启动时运行一次，之后每分钟检查一次。列举当前前缀后，它在同一租户锁内重新核对引用，再移除无引用对象。失败留待重试。列举和扫描的成本随租户文件数增加，回收不是实时的。桶历史版本的保留由存储服务管理。

[隔离测试脚本](../scripts/test-s3.sh) 使用 Versity Gateway 的 POSIX 后端和临时凭证。需要本机文件系统支持扩展属性，并将安装目录加入 PATH。

```sh
go install github.com/versity/versitygw/cmd/versitygw@v1.12.0
sh scripts/test-s3.sh
```

[故障注入测试](../examples/cms/objects_test.go) 用本地代理拒绝 PUT、GET 和 DELETE，通过 SQLite 延迟外键让提交失败，关闭后重新打开数据库并重建引擎，核对旧文件、可重试分片和待清理对象。按页去重后每个不同的对象读取一次，单次加载最多并发 4 个 GET。目录归档先核对选中的记录、项数和字节数。详情重复别名、同内容多条记录、重复内容归档、访客分享均有实际 GET 计数。跨租户和撤销后的请求不得读取原件。

## 恢复历史版本

在草稿详情打开「历史版本」，按编号倒序查看差异。每次最多显示 20 条，可用「加载更早版本」继续。点击「载入此版本」进入只读预览，取消不修改数据库。点击「保存」后，服务端重新读取指定版本。文章恢复标题、正文、作者、分类和日期，译文仅恢复标题和正文。审核状态、所属原文和语言保持不变。已删除的目标不会重新创建。

`cms.Collection` 的 `History`、`HistoryKey`、`HistoryFields` 分别指定只读历史表、归属列和允许恢复的同名物理列。CMS 扩展按配置登记[快照恢复](operations.md#从只读快照恢复)。客户端从自省读取 `restore` 参数类型，从集合元数据读取公开列名。缺少任意一列的读取、比较或写入能力时不提供整版恢复。

```graphql
mutation Restore($input: ArticlesRestore!) {
  articles(restore: $input) { id title body authorId categoryId date status }
}
```

```json
{
  "input": {
    "id": "12",
    "revision": "1",
    "expected": {
      "title": { "eq": "建筑修订稿" },
      "body": { "isNull": true },
      "authorId": { "eq": "3" },
      "categoryId": { "eq": "2" },
      "date": { "eq": "2026-04-12" }
    }
  }
}
```

示例编号和原值需要替换为当前可见记录的数据。工作台提交预览时读取的所有可恢复字段原值，包括选中版本与当前记录中相同的字段。历史值由服务端读取。保存前正文被其他会话改动、进入审核或权限撤销时，操作失败且不增加历史记录。

## 可以验证的流程

- 文章列表支持搜索、组合筛选、排序、分页、列选择、保存视图与卡片。含枚举选项的集合可以切换到看板，优先以发布字段分组，列数值仅统计当前页。通过卡片进入详情操作，不能拖动绕过业务动作。关联选择器和多对多候选按主键每次最多加载 50 项，显示列支持文本搜索时可远程检索，切换结果时保留已选项。多对多最多保存 200 个成员。编辑时按主键排序，按页批量读取所选记录的关联，候选列表只随首屏请求。未搜索时，取消勾选的原有成员仍可在列表中重新选择。读取失败或已有成员超过 200 时禁止替换。保存时提交[原成员集合](many.md#保存一组标签)，若其他人已更改关联，请重新打开表单后再编辑。选中单件商品，可在工具栏中替换标签。标签写入与编辑表单各自提交。
- 表单由字段提示和可写范围生成。普通更新对已修改的标量字段附加原值条件。当前页可见字段被其他会话修改时提示重新加载。JSON、数组、批量写入及关联集合尚无统一的版本冲突检查。
- 编辑者保存草稿并提交审核。发布者可驳回、发布或撤回。宿主以 `StateField`、`EditableState`、`PublishedValue` 和 `Transitions` 声明状态与业务动作。引擎自动生成动作，在同一条 UPDATE 中核对原状态、租户、主键和附加行权限。后续流程通过 `AfterTransition` 在同一事务中执行。只有草稿接受通用更新。默认流程在文章状态变化时生成角色通知，接收人可以标记已读。示例的状态列不进入通用写入输入。活动表在同一事务中记录文章变更，更新和删除保留变更前的内容。历史面板按需读取最近 20 条，载入只替换表单中同名、类型兼容的可写标量，保存后才提交。发布状态不会随历史内容恢复。
- 管理员在「自动化流程」新建暂停的流程，选择文章审核事件，在「流程操作」中添加顺序唯一的步骤，再启用流程。可检查正文或日期非空，或通知指定角色的活跃账号。按流程编号从各自入口沿分支执行，每个非空流程成功后写一条「执行记录」。条件失败且未指定处理分支或执行出现错误时，状态、通知、审计和执行记录一同回滚。暂不记录失败尝试，译本不触发文章流程。
- CSV 导出范围是选中记录或当前页，使用公开列名。导入上限 800000 字节、200 行，批量要求每行有主键和相同的可创建列。
- 媒体库侧栏可查看全部文件、我的文件、最近上传、未归档文件或某一目录的直接文件。「我的文件」按登录账号筛选。「最近上传」保留上传时间严格晚于五天前同一时刻的文件，计算条件时按浏览器本地日历减五天，再用 UTC 与示例库比较。若页面长期打开，切换视图后重新计算时间范围。选择目录会保留现有搜索和筛选，打开文件再关闭或使用浏览器返回时按网址恢复筛选。侧栏展开时读取下级，主区进入目录时读取直属子目录，每次最多显示 50 个，点击「更多文件夹」继续加载。单文件新增和批量上传默认选中当前目录，可在提交前改选。「移入新文件夹」在当前目录下创建下级，在全部文件等跨目录视图中则创建顶级文件夹。
- 文件夹详情可沿路径跳转、新建下级和移动目录。路径先展示最近 16 级，点击省略号可继续向上展开，每次最多 16 级。下级按主键排序，每页最多 50 个，使用「上一页」和「下一页」浏览。打开下级后可沿路径返回上级首页。翻页期间目录可能因其他人的移动而变化。移动在事务中检查完整上级链和原位置，拒绝跨租户、环路和过期提交。同级和跨级均可重名，当前选项中同名目录显示记录编号。旧示例库需单独移除 `app_folders` 上的 `(tenant_id, name)` 唯一约束，并将名称列调整为 `VARCHAR(255)`。启动时不会自动迁移旧表。商品详情可选择同租户的图片作为封面。图片详情的「查看引用」按需列出有权查看的商品，每次最多 50 条。点击商品名可回到编辑页。删除图片前，先清空或替换所有引用它的商品封面。
- 启用实时刷新时直接显示订阅首帧。满页且允许计数时，额外查询一次总数。短页根据偏移和行数计算。其他会话仅修改页外数据且当前页投影不变时，总数需要手动刷新。未开启订阅时列表与计数合并为一个查询。
- 在更多操作中保存私人、角色或团队视图。视图按租户和集合保存搜索、筛选、排序、列及布局。视图弹窗按名称、编号稳定排序，每页订阅 25 条。翻页时停止上一页订阅。末页清空自动退回前页。GraphQL 的 `bookmarks` 支持 `offset` 和 `limit`，默认返回前 200 条，`hasMore` 表示后续还有可见配置。仅创建人可以修改和删除。编辑时默认保留原布局和筛选，可选择以当前配置替换。服务端核对版本号后才会更新，共享视图不会授予额外数据权限。个人可设自己的默认视图，管理员还可指定角色和团队默认值。进入工作台时按个人、角色、团队依次取首个匹配项。删除后下次加载会回退。日历按本地月份查询日期字段，点击某日新增会预填日期。
- 文章详情按需打开评论、内容翻译、历史版本和命名版本。评论作者由授权策略填写，最近 50 条实时更新。命名版本和历史记录按编号从新到旧排列，每次读取 20 条，点击「加载更早版本」沿游标继续。命名版本保存标题与正文，在原文仍为草稿且两侧未冲突时合并。若原文已改动，保留候选版本供核对。
- [内容语言](#内容语言)由管理员配置，译文按文章和语言唯一，使用与原文相同的审批动作和历史恢复流程。未翻译的语言显示新增入口，不用原文冒充译文。
- 数据概览汇总可计数的集合。仪表盘支持新建、复制、重命名、删除和面板管理。复制时输入新名称，按已加载的可见面板快照复制配置与布局，之后可独立编辑。按实例页长上限用游标读取仪表盘目录，只取编号、名称和可见的共享范围，切换时中止旧请求。超过 50 个可见面板时，点击复制才会重新分页读取完整配置。一次最多复制 200 个可见面板，超过上限会提示且不写入。跨页读取不保证同一时点的快照。指标和分组由授权元数据重新校验，多个面板用一份带别名的 GraphQL 文档请求。每个仪表盘展示前 50 个面板，每个分组面板按指标降序显示前 20 项。

更多边界见 [Directus 功能对照](spec/23-directus.md)。本机示例初始化需要新的空库。升级旧库前应单独迁移英文标题、审核状态、历史表和媒体元数据。旧库需要将 image 迁移为 file_data，回填类型、大小、图片标记及尺寸，增加封面类型外键及变体预设表。焦点列默认为 5000。

## 测试记录

2026-12-16，三库内联和 S3 兼容存储六组各通过 132 项，共 792 个环境与用例组合。见[单策略多分类](spec/22-compatibility.md#单策略多分类)。

2026-12-15，独立 Go 模块下，Chromium 在 S3 和数据库内联两种模式分别连接 SQLite、PostgreSQL 18 和 MySQL 8.4.2，六组各通过 97 个 Playwright 场景，共 582 次。每组完整运行 97 项，包括[持久化查询](operations.md#自动持久化查询)跨租户授权、本机邮件验证注册、重复激活拒绝、个人资料的中英文界面、头像选择、缩略图回读、清空、跨租户与非图片拒绝、编辑器焦点和 Esc 关闭、账号语言跨浏览器持久化和保存失败重试、上次页面跨浏览器恢复与权限回退、外部关联增删与改绑、单条关联替换验权、角色关系撤权与恢复、中英文权限展示、文章与译文按指定版本恢复、跨页选择同名快照、撤权与并发保护、商品和标签删除前的双向快照、历史分类与关系权限、级联回滚、同号新增拒绝、跨商品和标签的联合撤销、最后一组标签冲突时整批回滚、双向冲突、多次更新按首尾值恢复、无净变化时禁止重复写入、分类范围隐藏末次活动时拒绝部分撤销、商品多字段恢复、缺键和 JSON null 冲突、商品标签变更和撤销、清空后恢复、恢复期间撤权与目标删除、动态撤权、操作者、客户端与来源权限、历史分类与当前链接分离授权、分类行范围、跨范围批改拒绝、新增预设、管理员动态限制角色、字段访问限制、条件折后价和封面描述、按字段拒绝修改与统计并保留库存编辑、跨租户隔离与撤销、纽约夏令时的固定区间和跨当地零点刷新、跨 UTC 零点刷新七日滚动范围、自定义日期范围、时间序列跨闰日和跨年补零、刷新、撤销、仪表盘共享和撤销、面板继承读取权限、权限概览中英文切换、切换账号后的字段权限、提交审核后按主键重新验权、评论按月汇总、重载及独立 SQL 对照、多列排序、优先级调整、保存视图后重载、仪表盘与面板单次突变复制、副本独立修改与删除、跨仪表盘移动与原编号核对、面板拖动、鼠标缩放、键盘调整、取消与重载、手机单列、只读和跨租户写入拒绝、非法尺寸批量回滚、面板独立筛选、刷新后合并请求、空集与清除条件、作者文章反向引用翻页、活动流断线续读、系统翻译、文本和标签集合过滤、JSON 成员与空值排序、按版本分段下载及中断处理。PostgreSQL 还核对了全文相关度排序和保存视图的恢复。两种模式都包含通过 HTTP GraphQL 请求验证的[双进程争用](spec/22-compatibility.md#双进程上传)。开启网址导入后，两种存储配置均从真实自省重建 schema 并校验本页 23 段 GraphQL 文档。网址导入、8 MiB 原件上传下载与版本冲突、丢失创建响应后核对回执、刷新后重查和切换账号清理均已覆盖。新增场景覆盖批量上传、失败项移除、并发请求争用最后一份配额、替换差额、回滚和删除释放。另有[双连接竞争测试和上传状态基准](spec/22-compatibility.md#上传状态与存储配额)。文件场景还验证文档和图片互换、封面约束失败后的分片重试、伪装扩展名的 JSON、混合文件归档、共享撤销和 JPEG 预设的生成与删除。三库均使用双色图验证焦点裁剪、下载尺寸和原图不变，解压 ZIP 核对空目录、重名文件路径和原图字节，并检查越权及重复选择拒绝。独立 SQL 验证封面描述、原图字节数、旋转副本和裁剪覆盖后的尺寸，同时核对另一租户不可读、只读字段不可写。[分片基准](spec/22-compatibility.md#分片合并基准)单独测量校验和清理开销。使用独立示例宿主，未挂载配置控制台。其中失效令牌场景通过替换浏览器会话凭证触发真实 HTTP 401。引擎的动态撤权由 [L03 测试](../spec_test.go) 另行验证。

```sh
sh scripts/test-cms.sh
GQL2SQL_CMS_E2E=1 sh scripts/test.sh
```

第一条命令构建 CMS 并使用临时 SQLite。第二条还会使用临时 PostgreSQL 和 MySQL 容器，运行引擎和网关的竞态检查与基准。需要 pnpm、Go、SQLite 命令行和 Docker。Playwright 使用本机 18750 端口、随机测试令牌和 Chromium，邮件场景临时监听本机 18751 端口。失败截图留在本地测试目录。

[浏览器测试](../cms/tests/content.spec.ts)通过真实自省重建客户端 schema，校验页面发出的 GraphQL 文档和变量，再用独立 SQL 检查业务数据。覆盖中英文、移动布局、看板分页、失效令牌、切换租户后的概览计数、分类和标签、发布权限、租户隔离、事务回滚、实时变更、批量编辑、CSV、图片回读、并发提示、版本恢复、首次断线重连、账号激活与撤权、审批通知、译本、评论、共享视图、日历、分组统计、流程回滚、会话续期、改密后其他设备退出、动态码绑定与重放拒绝、本机 SMTP 密码重置、默认视图回退、受限分享与实时撤销、多级目录导航、移动防环、封面引用与解除后删除、分片丢失响应后的续传、取消与过期清理、配额、事务回滚及图片旋转、翻转、裁剪、覆盖与另存。覆盖范围随用例更新，不能据此推断全部 Directus 功能等价。
