# 接入配置控制台

控制台用于管理一个模块的 GraphQL 能力。同一份页面可以部署在根路径或应用子目录，桌面和手机都可以编辑。控制台采用 Vue 3、Nuxt UI 和 Tailwind CSS，图标随页面打包。桌面使用常驻资源导航，手机通过侧边抽屉选择页面和数据表。前端随 Go 包内嵌，宿主部署时只需要 Go 二进制。

## 本地开发

首次在仓库根目录运行以下命令。

```sh
cd extensions/console/ui
pnpm install --frozen-lockfile
pnpm dev
```

日常开发在 IDEA 的 `extensions/console/ui/package.json` 里运行 `dev`，或在 `extensions/console/ui/` 运行 `pnpm dev`。打开[本地控制台](http://127.0.0.1:5173/console/)即可编辑 Vue 和 CSS 并查看热更新。演示数据来自内存 SQLite，停止开发服务后清空。`examples/console` 的本机演示由开发代理注入测试身份，仅用于本地调试。生产环境须由宿主验证用户会话。

## 挂载到已有应用

导入独立 Go 模块 `gitee.com/ichaly/gql2sql/extensions/console`。原 `admin` 的版本存储、管理字段和控制台页面已合并到同一包。只运行普通业务查询时，可以直接使用核心引擎，无需安装控制台。

`console.Options.Enabled` 默认关闭。此时 `console.Open` 仍加载已发布配置并提供业务 GraphQL，控制台页面和资源返回 404，自省中没有控制台管理字段。宿主单独注册的迁移等能力仍由各自的权限策略控制。已发布配置无法加载时，关闭管理的实例会返回错误，避免意外放开资源。

需要内嵌页面时，在源码根目录运行 `(cd extensions/console/ui && pnpm install --frozen-lockfile && pnpm build)`，再通过 Go workspace 或 `replace` 引用这份源码并编译宿主。未构建页面时，已授权的页面请求返回 503。下例中 `pool` 是宿主的标准连接池，`ctx` 随服务关闭而取消。GORM 可通过 `db.DB()` 取得连接池。

```go
const base = "/tools/gql/"
workspace, err := console.Open(ctx, pool, postgres.Dialect{}, console.Options{
    Enabled:  true,
    Module:   "catalog",
    Prefix:   base,
    Base:     gql2sql.Config{Policy: authorize},
    Identify: identifyCatalogAdmin,
    Poll:     5 * time.Second,
})
if err != nil { return err }
mux.Handle(base, authenticate(workspace))
```

启用时必须提供 `Identify func(context.Context) (string, error)`。宿主认证中间件将可信会话放入请求上下文，回调检查整个模块的管理权限并返回审计用标识。匿名用户返回 `"", nil`，页面和静态资源响应 401。无权限时返回错误，响应 403。管理查询、写入和订阅也检查管理员身份。开启后管理字段名可能通过共享 GraphQL 自省可见，管理数据和操作仍需授权。业务行、字段和租户权限由 `Base.Policy` 执行。模块内的租户共享配置，租户管理员身份本身不授予模块配置权。

浏览器访问 `/tools/gql/console/`，通过同源相对地址请求 `/tools/gql/graphql`。代理已剥离前缀时仍将外部路径传给 `Prefix`，在内部挂载 `/console/` 和 `/graphql`。根路径部署可省略 `Prefix`。

## 配置与发布

1. 打开资源页选择物理表或[宿主登记的只读 SQL 视图](operations.md#只读-sql-视图)。只读视图标出唯一键，禁止隐藏该键，不提供写入操作。无键视图不提供按键查询。侧栏及资源标题显示表注释，字段名下方显示字段注释。PostgreSQL 和 MySQL 读取当前库表的原生注释。SQLite 直接显示表名和字段名。在字段页隐藏单个字段，或在规则页指定公开字段、可写字段、条件投影字段、跨字段搜索列、操作、分组、求和、资源名与租户列。「默认」沿用宿主配置和引擎自动发现结果。选择「指定」后可以手动勾选，也可以留空。
2. 在关系页查看物理外键。没有外键时，选择本表关联列和目标表添加对象关系。多对多选择中间表、两端关联列与关系名，按需暴露集合写操作。实际键和唯一约束要求见[多对多](many.md)。
3. 在引擎设置中管理整表可见性。自动发现模式下，在「排除表清单」中选择要隐藏的表。指定表清单模式下，只纳入「表清单」中的表。切换模式时保留当前表的可见性和字段隐藏设置。以后新增的表只在自动发现模式下自动纳入。开启[数据源只读](policy.md#数据源只读)，发布后停用该源的业务突变。关闭后再次发布可恢复原有写权限。宿主锁定只读时该选项不可修改。在设置页绑定宿主已注册的策略、缓存存储、版本源、动作、错误处理器，设置订阅刷新和 GraphQL 操作白名单。资源级批量加载器在资源页绑定。可以导入旧关系文件，或导出当前编辑文档。
4. 保存草稿，预览候选 schema 增删的字段与参数，再发布。保存草稿允许暂未完成的关联。发布以真实数据库、已注册扩展和下游 schema 重新校验。若有人已更新配置，重新载入并核对自己的改动。
5. 在历史页按版本查看操作者和完整快照。恢复历史发布版同样经过校验，生成下一版。已加载版本是处理当前请求的实例状态；多副本采用数据库存储并设置 Poll，按轮询间隔收敛。

### 查询结果缓存

宿主在 `Options.Base` 中设置 [引擎缓存配置](cache.md)，在 `Registry.Caches` 和 `Registry.Revisions` 中登记可选的存储与数据版本读取函数。管理查询 `engineConfig.bindings` 返回 `cacheStores`、`revisionSources` 和 `cacheTables`。未指定表范围时返回 null，空列表表示禁用全部根查询缓存。

1. 在「引擎设置」中选择结果缓存存储和数据版本源。留空沿用宿主配置。外接存储需要宿主预先设置 `CacheNamespace`。Console 只保存登记名，不保存连接信息，也不会执行触发器迁移。
2. 按需开启「指定缓存表」。只能选择宿主允许的物理表。开启后清空列表会全部直读。关联表仍参与依赖校验。
3. 在「资源配置 → 规则」填写有效期秒数。留空继承，不能超过宿主已设的正数上限。无版本源时零秒表示直读，有版本源时按版本判断命中，正数限制旧结果保留时间。
4. 保存草稿、预览并发布。模块名及配置正文摘要自动加入外接缓存命名空间。宿主切换数据库或改变授权逻辑时仍需更新基础命名空间。

例如宿主登记 `shared` 存储和 `db` 版本源后，配置文档可写为

```json
{
  "cacheStore": "shared",
  "revisionSource": "db",
  "cacheTables": ["products"],
  "resources": [{ "table": "products", "cacheSeconds": 60 }]
}
```

旧文档的 `cache` 表示数据版本源，升级前把它改为 `revisionSource`。未登记的名称、超出宿主范围的表或无效期限都会导致预览失败。

### 发布预览与目录修订

打开“预览发布”或“预览回滚”可查看目标目录摘要和预览到期时间。确认时提交本次预览编号，服务器按版本存储的正文重建候选实例。若提示预览过期，关闭弹窗再预览。自动保存成功后即使发布失败，也会保留草稿。版本冲突时重新载入并核对其他人的更改。

```graphql
query Review($input: EngineAdminPreviewInput!) {
  previewEngineConfig(input: $input) {
    previewId expiresAt catalogRevision added removed
  }
}
mutation Publish($input: EngineAdminPublishInput!) {
  publishEngineConfig(input: $input) { revision sourceRevision }
}
```

预览输入包含 module 和 document。发布输入包含 module、expectedRevision、sourceRevision 和 previewId，恢复历史版本使用相同输入类型。发布草稿时，两个版本号都使用刚保存的草稿版本。回滚时，expectedRevision 是当前编辑版本，sourceRevision 是目标历史发布版本。仅查询差异且不选 previewId 和 expiresAt 时不登记编号。

每个工作区最多保存最近 128 个预览，最长十分钟。记录只含身份、加载序号、摘要和到期时间。实例重启、切换实例、成功重新加载或缓存淘汰后需重新预览。多副本部署要将一次预览和确认发送到同一实例，配置版本冲突仍由共享版本存储判断。

engineConfig 查询和订阅的 catalogRevision 对应当前已加载配置。摘要覆盖业务字段、参数坐标和配置 JSON。相同正文与坐标会产生相同摘要。只改变列类型或约束且未影响坐标的物理变更不能靠这个摘要判定，结构迁移另用 schemaDiff 的 hash。

### 目录汇总和分页

只显示表名时，在 `engineCatalog` 的选集中只写 `name` 即可。展开表后再读取列、外键和唯一键。仅选择 `lockedFields` 时仍需读取列名，但不会生成整份列详情。

一个工作区管理一个模块。engineNamespace 返回模块名、目录项总数和有行数估计的项数。目录包含物理表及宿主登记的视图，排除引擎内部表。锁定项仍对模块管理员可见。这里的数量不能代表业务账号可读取的表数。

```graphql
query CatalogPage {
  engineNamespace(module: "catalog") { module tableCount estimatedTables }
  engineCatalog(module: "catalog", limit: 1, offset: 1) { name estimatedRows }
}
```

目录默认按物理名升序排列，offset 从零开始，limit 必须为正数。可用 `engineCatalog(module:"catalog", search:"users", limit:5) { name score }` 搜索表名。忽略检索词两端空白和大小写，完全匹配、前缀匹配、包含依次得 3、2、1 分，同分按物理名升序，最后分页。省略或传入空白检索词时不筛选，得分为 0。超出末尾返回空列表。省略 limit 返回全部剩余项，控制台编辑跨表关系时使用完整目录。翻页期间若表结构发生变化，请重新加载。

### 最近配置操作

历史页刷新时读取本工作区最近 20 条操作，按完成时间倒序。管理员也可通过查询或订阅读取相同字段。

```graphql
subscription {
  engineConfigEvents(module: "shop", first: 20) {
    createdAt operation revision changeCount errorCount
  }
}
```

`first` 取 1 到 100，默认 20。预览、保存草稿、发布和恢复记录操作名及结果。预览和失败没有提交版本。变更数按相对当前加载配置新增、移除和修改的顶层选项计，失败时为零。事件不保存配置正文、操作者或错误详情。每个工作区在进程内保留最近 100 条，重启后清空，持久历史仍以版本存储为准。

### GraphQL 操作白名单 {#已加载的注册文档}

发布与回滚前，控制台从 `previewEngineConfig` 读取 `addedDocuments` 和 `removedDocuments`。两个列表复用已加载文档的签名和摘要。即使同名操作只改了投影，也会同时列出旧版与新版。无变化时两个列表都为空。预览不写入版本。

在引擎设置的「GraphQL 操作白名单」中粘贴客户端发送的完整操作原文，点击「加入白名单」。原文中的空格和换行也参与匹配。展开「当前生效的白名单」可核对操作签名和摘要。管理查询和配置订阅都需要通过宿主的身份检查。保存草稿不会改变清单，成功发布后才切换到新实例。每个生效版本按需生成清单并复用。

```graphql
query Loaded {
  engineConfig(module: "shop") {
    loadedDocuments {
      sourceHash
      operations { name operation variables }
      fragments { name typeCondition }
    }
  }
}
```

`sourceHash` 按完整文档原始字节计算 SHA-256，改动片段或空白也会改变摘要。变量只列名称和类型，例如 `$id: ID!`。片段列出名称和公开类型条件。清单不返回文档正文、变量默认值或 APQ 预热记录。编辑草稿仍使用原有设置表单。

### 发布与旧连接

工作区成功切换生效配置、恢复或显式重载后，会结束旧实例的业务订阅。即使文档原文未变，字段、授权策略或数据源也可能改变。SSE 和 WebSocket 客户端收到 complete 后，重新连接当前入口，并重新提交仍已登记的订阅。原连接继续发起操作会收到 `engine configuration changed; reconnect`。已提交给客户端的数据无法撤回。

保存草稿、预览、发布失败以及未切换版本的普通刷新不会中断业务订阅。副本以自己切换版本的时间为准。已建立的管理订阅继续读取工作区最新配置，每轮重新确认管理员身份。

### 订阅已加载配置

在引擎设置中启用订阅刷新后，可通过 GraphQL SSE 或 WebSocket 订阅当前工作区加载的版本。查询和订阅使用同一个字段。管理模块的授权由宿主 Identify 每轮独立检查。业务文档白名单仍适用于业务订阅。

```graphql
subscription WatchConfig {
  engineConfig(module: "catalog") {
    loadedRevision
    loadedSources
    generation
    coordinateHash
    resources { table fields }
  }
}
```

首帧返回本实例已加载的资源。发布、恢复、其他副本刷新或宿主调用 `Workspace.Reload(ctx, snapshot)` 成功后，下一轮会返回已变化的结果。多个变更可能合并为一个快照。草稿和失败的加载不会替换当前实例。每轮只读内存中的资源，不重查表结构和版本历史。宿主鉴权可能另行查询数据库。

- loadedRevision 是配置发布版本，generation 是本进程内的加载序号。进程重启后应重新读取首帧。
- coordinateHash 是已排序的业务字段和参数坐标摘要。只由管理根引用的类型不计入，业务和管理共用的类型仍计入。它不涵盖完整类型定义、权限和数据，不能用作完整 schema 校验。需要识别相同配置的重新加载时请选取 generation。
- 外部迁移后，实时发现的工作区用 `Reload(ctx, nil)` 重建。使用目录快照时，先用 `catalog.Version.Restore` 校验文件、来源和版本，再用 `Reload(ctx, snapshot)` 载入。新快照和引擎一起生效，配置版本不变时 generation 仍会增加。已使用快照的工作区拒绝空快照。池或方言不匹配、构建失败时保留上一代。Refresh 仅检查发布版本，版本不变时跳过构建，变化时沿用当前目录。
- loadedSources 按顺序列出本地模块和已加载的下游服务。「引擎设置」的「网关组合」会展示这份名单。候选服务来自 bindings.services，保存草稿不会改变已加载名单。配置加载失败、仅开放管理接口时名单为空。
- resources 返回已加载的本地资源。未公开的目录项请通过 engineCatalog 查看。需要行样本或列统计时，以实际业务身份调用该资源的列表与聚合，目录管理权限不授予业务数据读取权限。

### 表行数估计

资源配置标题下方的行数来自数据库统计。它代表物理表的近似规模，包含模块内所有租户，只对有权管理整个模块的用户开放。缺少统计时不显示。统计可能滞后，精确业务数量请在当前身份下查询 countRows。

```graphql
query TableIndex {
  engineCatalog(module: "catalog") {
    name
    estimatedRows
  }
}
```

estimatedRows 使用十进制字符串保存大整数。SQLite 从 ANALYZE 产生的完整索引或表统计读取，PostgreSQL 读取 reltuples，MySQL 读取 information_schema.tables。未知值、无统计的视图与静态快照返回 null。控制台不会主动分析表或逐表计数。

### 跨字段搜索列

在资源的「规则」页把「搜索字段」从「默认」改为「指定」，选择可搜索的物理列，保存草稿。第一次开启时，发布预览会出现 `Query.readings(search:)` 一类的参数变化，发布后客户端才能传入 `search`。更换搜索列但保留参数时，字段和参数名称不变，预览不会列出这类配置值变化。指定空列表可关闭跨字段搜索，恢复「默认」重新采用宿主配置。

自动发现的表可显式指定搜索列。宿主已限定搜索列时只能缩小范围。显式注册的资源须先由宿主开启跨字段搜索。不要在控制台覆盖全文索引配置。隐藏参与搜索的列时，同时将该列从搜索范围移除。详见[查询规则](operations.md#跨字段搜索)。

### 条件投影字段

在资源的「规则」中将「条件投影」切换到「指定」，勾选允许[逐行条件投影](spec/17-directive.md#逐行条件投影)的物理标量列。发布后这些列的 GraphQL 输出可空，字段上增加本表的 `where` 参数。选空列表可停用。显式配置资源时不能超出宿主的 `Resource.Conditional` 范围。隐藏列会从条件投影配置中移除。客户端可以省略字段条件，敏感列必须由服务端授权。

## 扩展与网关

「网关组合」中的来源字段使用 `服务.类型.字段`。目标填写公开主键时为单值关系，填写外键并加 `[]` 时为集合关系。例如从 `crm.Customers.orders` 指向 `sales.Orders.customerId[]`。先在来源表的引用配置中登记 `orders` 对应客户主键。参见[跨服务一对多集合](gateway.md#跨服务一对多集合)。

[分析模式](operations.md#分析模式)由宿主在各模块的 `Base.Analytics` 中指定。同一数据库上的普通模块和分析模块可以采用不同配置。控制台绑定附加策略时，无分区条件读取需要宿主和附加策略同时授予 `AllowUnboundedRead`。只使用宿主策略时按宿主授权执行，租户和其他行条件仍生效。

`console.Registry` 由宿主提供名称到实现的映射。策略、缓存存储、版本源、计算字段和动作仍执行 Go 实现，凭据留在宿主。启用组合时，在调用 `console.Open` 前设置 `opts.Registry.Gateway = gateway.Config{Services: services}`，注册允许访问的下游服务、认证和传输。控制台据此选择服务、声明跨模块关系，组合结果随配置发布。每个 workspace 管理自己的模块；下游模块的私有配置在该模块自己的入口管理。网关对订阅的支持范围见[网关组合](gateway.md)。

## 验证

在仓库根目录运行 `./scripts/test.sh` 进行数据库集成、竞态、构建和基准测试。

首次克隆后，在 `extensions/console/ui/` 安装依赖并运行一次 `pnpm hooks:install` 启用提交前钩子。提交时自动用 Prettier 格式化已暂存的 Vue 源码，部分暂存文件中的其他修改保留在工作区。手动格式化全部 Vue 文件可运行 `pnpm format`。

本地生成的 `extensions/console/static/dist` 由 Git 忽略。发布内嵌页面时，先重新构建页面，再编译 Go 程序。配置存储字段和管理操作见[存储与 GraphQL 接口](config-storage.md)。

## 使用控制台图标

Nuxt UI 内置控件沿用默认主题。业务组件使用同一个 `UIcon` 按名称显示图标：

```vue
<UIcon name="i-lucide-key" />
<UIcon name="i-local-hidden-column" />
<UButton icon="i-local-hidden-column" label="隐藏列" />
```

构建时扫描 `src/` 下 Vue 和 TypeScript 源码中的完整 Lucide 名称，从本地 `@iconify-json/lucide` 提取所需图标。动态选择时把完整名称写在选项里。可以在 [Lucide 图库](https://lucide.dev/icons/) 查找图标。

自绘 SVG 放在 `extensions/console/ui/src/icons/`，去掉 `.svg` 的文件名即 `i-local-` 后的名称。`extensions/console/ui/src/icons/index.ts` 为这个集合注册本地加载器，首次显示时从本次构建的静态资源加载。新增 SVG 后重新构建即可，无需逐个注册。

### 用项目 Skill 补画

从仓库根目录打开项目，可以直接请求「用 `$lucide-icons` 为控制台补画……」。Skill 随源码提供，入口是 `.agents/skills/lucide-icons/SKILL.md`。其他工具也可以直接读取这个文件。按其中的流程选择 Lucide 参照图标、绘制静态 SVG、运行校验，并在实际控件中核对大小、对齐与辨识度。
