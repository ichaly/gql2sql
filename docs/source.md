# 源码导读

第一次读这个项目，可以先运行 `go run ./examples/catalog`，再打开[商品样例](../examples/catalog/main.go)。其中的建表语句是输入，`engine.New` 生成 GraphQL schema，`e.Execute` 执行商品查询。沿着这两个调用，便能分别看到引擎如何理解一张表，以及它如何读取一页数据。

## 跟读一次带关联的查询

以下操作可以直接传给商品样例。样例从 Go 调用引擎，跳过 HTTP 层，适合在下面的函数上设断点。

```sh
go run ./examples/catalog -query '{ listProduct(first: 2) { name category { name } tags { name } } }'
```

![启动时从表生成 schema；请求时检查各层权限，将商品页、分类和标签编译为一条 SQL。](assets/query.png)

[查看可编辑的 SVG 图源](assets/query.svg)

### 启动时识别商品表

`New` 调用 `resourcesFor` 选表，通过方言读取列。自动发现模式的 `infer` 推断公开字段和写入范围，`describe` 把列与资源配置整理为内部 model。

[engine.go](../engine.go) · [discovery.go](../discovery.go)

### 生成可自省的字段

`model.link` 识别商品到分类的外键，`connectMany` 绑定样例显式声明的商品标签中间表。`model.output` 定义对象字段，`register` 注册 listProduct 等根操作。到这一步，客户端已经可以通过自省看到 category 和 tags。

[relation.go](../relation.go) · [many.go](../many.go) · [schema.go](../schema.go)

### 校验请求并确定所需列

`Execute → run → prepare` 取得通过 schema 校验的文档；`run` 选择要执行的操作。GraphQL 执行到 listProduct 时调用 `resolve`。它通过 `selectedFields` 和 `model.project` 提取投影，除 name 外还会读出装配关联所需的键。

[engine.go](../engine.go) · [selection.go](../selection.go) · [schema.go](../schema.go)

### 在读取前应用权限

`resolve` 把动作、投影、过滤等信息交给 `authorize`。宿主策略返回 Grant，引擎把当前租户并入行条件。`read` 将条件与分页参数绑定到 SQL，为关联编译保留根表分页范围。

[policy.go](../policy.go) · [sql.go](../sql.go)

### 递归编译关联

`readNested` 把商品页放入根 CTE。`nestedQuery.edges` 为分类生成相关子查询，为标签编译中间表成员条件、逐父分页和有序 JSON 聚合；每个目标资源和中间表都先经过授权。数据库一次返回整页及关联，`projection.complete` 用字段投影还原 GraphQL 的对象与集合，并执行宿主计算字段。

[nested.go](../nested.go) · [relation.go](../relation.go) · [many.go](../many.go)

想验证是否出现 N+1，可以运行 `go test -run '^(TestSQLCountBound|TestManyQueryCount)$' -v .`。这两个用例直接统计访问数据库的次数，分别覆盖多对一和多对多。

## 代码树

仓库有两个 Go 模块。根模块提供单库引擎，`gateway/` 有自己的 go.mod，负责组合多个服务。根目录的生产 Go 文件属于同一个包，按执行职责分文件。

```text
gql2sql/
├── go.mod、go.sum                  根模块依赖和校验和
├── engine.go                       引擎构建与 Go 调用入口
├── discovery.go、schema.go          发现资源、生成 GraphQL 操作
├── filter.go、membership.go         搜索与排序参数、整组关联写入
├── admin/                          管理端配置读取、校验、持久化与发布
├── operation.go、selection.go       文档检查、取出本次实际选择的字段
├── policy.go、sql.go、stats.go       检查授权、执行 CRUD 与统计
├── nested.go                       单库嵌套 SQL 编译与解码
├── relation.go、many.go             本地对象关联与中间表集合
├── action.go                       自定义业务 mutation
├── http.go、subscription.go         HTTP 接入与快照订阅
├── catalog/                        各数据库共用的元数据接口
├── dialect/
│   ├── postgres/                   PostgreSQL 实现
│   ├── mysql/                      MySQL 实现
│   └── sqlite/                     SQLite 实现
├── auth/                           Casbin 适配器与内置策略模型
├── change/                         数据修订时钟及迁移生成器
├── internal/journal/               MySQL 与 SQLite 共用的触发器 SQL 生成函数
├── examples/
│   ├── catalog/                    从建表到查询商品和标签
│   └── cache/                      外部 SQL 写入后的跨实例缓存失效
├── gateway/
│   ├── go.mod、go.sum              网关模块依赖和校验和
│   ├── gateway.go、relation.go      服务组合和跨服务关联
│   ├── examples/composition/       订单与客户两个模块的联查
│   └── *_test.go                   组合、授权和批量读取测试
├── *_test.go                       根引擎的行为、性能与集成测试
├── scripts/test.sh                 临时数据库与双模块验证入口
├── docs/                           按功能拆分的使用文档和验证记录
├── README.md                       接入示例和文档导航
├── AGENTS.md                       仓库开发与验证约定
└── .gitignore                      文件跟踪规则
```

## 按职责定位实现

| 想了解的问题 | 先看哪里 | 从哪个符号读起 |
|---|---|---|
| 宿主传入哪些配置？事务归谁管理？ | [engine.go](../engine.go) | `Config`、`Resource` 描述公开配置。`Execute` 管理独立 mutation 的事务；`ExecuteOn` 复用调用方传入的 Runner。 |
| PostgreSQL、MySQL、SQLite 的差异放在哪里？ | [catalog.go](../catalog/catalog.go) · [postgres.go](../dialect/postgres/postgres.go) · [mysql.go](../dialect/mysql/mysql.go) · [sqlite.go](../dialect/sqlite/sqlite.go) | 先看 `catalog.Column` 和 `catalog.Dialect`，再对照方言的 `Columns`、`Relations`、`UniqueKeys`。前者约定引擎需要的数据，后者用各自的系统目录或 PRAGMA 取得数据。 |
| 为什么某个字段或操作没出现在自省里？ | [discovery.go](../discovery.go) · [schema.go](../schema.go) · [engine.go](../engine.go) | `infer` 决定字段范围，`register` 根据主键、默认值和可写列生成读写操作，`New` 再应用 Operations 白名单。 |
| 别名、片段、条件指令与请求大小由谁处理？ | [operation.go](../operation.go) · [selection.go](../selection.go) | `operation` 按名称选操作，`checkTokens`、`budget` 限制复杂度。`selectedFields` 展开片段并考虑 include/skip，为按需读取列提供依据。 |
| 新增、更新、删除与统计走哪条路径？ | [schema.go](../schema.go) · [sql.go](../sql.go) · [stats.go](../stats.go) | `resolve` 按操作分派。`write` 执行参数化写入；`read` 处理列表及计数；`statsField` 定义统计的 GraphQL 形状，`stats` 生成分组与求和 SQL。 |
| 自定义字段和业务动作如何扩展？ | [engine.go](../engine.go) · [sql.go](../sql.go) · [action.go](../action.go) | 计算字段从 `Loader` 读到 `loadFields`，看一批键如何一次传给业务函数。写操作从 `Action` 读到 `Engine.action`，看授权后的 Grant 和事务 Runner 如何交给业务回调。 |
| 数据权限与 Casbin 如何衔接？ | [policy.go](../policy.go) · [auth.go](../auth/auth.go) · [model.conf](../auth/model.conf) | 引擎通过 `authorize` 调宿主策略并校验行条件。`auth.Config.Policy` 把当前模块、身份和字段用途转换为 Casbin 检查。内置模型定义域、角色和规则匹配方式。 |
| 外部写入后为何能读到新值？ | [sql.go](../sql.go) · [change.go](../change/change.go) · [triggers.go](../internal/journal/triggers.go) | 从读端 `fetch` 看缓存命中条件，再看 `Clock.Revision` 如何取得已提交版本。`Clock.Migration` 生成版本表和触发器 DDL；MySQL、SQLite 复用 `journal.Rows`，PostgreSQL 在自己的方言内生成触发器。 |
| 网络请求与订阅从哪里进入？ | [http.go](../http.go) · [subscription.go](../subscription.go) | `ServeHTTP` 解码 JSON 后调用 Execute，SSE 请求转到 `serveStream`。`Subscribe` 执行快照查询，比较结果、发送变化并在 context 取消时释放资源。 |
| 单库关系与跨服务关系如何区分？ | [relation.go](../relation.go) · [many.go](../many.go) · [gateway.go](../gateway/gateway.go) · [网关 relation.go](../gateway/relation.go) | 根包的 [nested.go](../nested.go) 递归编译同库关联。网关的 `Compose` 读取服务 schema 并生成组合入口；网关 `connect` 校验跨模块关系声明，`join.fill` 收集引用键、从目标服务批量取数并回填。 |

## 用样例和测试对照行为

| 阅读目标 | 代码入口 |
|---|---|
| 最小可运行应用 | [商品与标签](../examples/catalog/main.go) · [两个实例共享修订号](../examples/cache/main.go) · [两个模块组合并鉴权](../gateway/examples/composition/main.go)。运行方法和预期输出见[样例手册](../examples/README.md)。 |
| 验证自动生成的接口 | [discovery_test.go](../discovery_test.go) 覆盖自动发现和排除配置；[engine_test.go](../engine_test.go) 对照三库 CRUD、授权与缓存；[operation_test.go](../operation_test.go) 验证文档限制与操作选择。 |
| 验证本地关联、事务及 HTTP | [many_test.go](../many_test.go) 覆盖中间表、自关联和 SQL 次数；[gorm_test.go](../gorm_test.go) 演示 GORM 与引擎共享事务并回滚；[transport_test.go](../transport_test.go) 覆盖 HTTP、SSE、事务原子性和时钟恢复。 |
| 验证权限与网关 | [适配器测试](../auth/auth_test.go) 验证 Casbin 接口行为；[网关授权测试](../gateway/auth_test.go)、[组合测试](../gateway/gateway_test.go)、[跨服务关系测试](../gateway/relation_test.go) 分别展示模块策略、两个服务的组合以及关联回填和批量请求次数。 |
| 复现性能与回归验证 | [performance_test.go](../performance_test.go) 比较不同数据库的并发分页；[soak_test.go](../soak_test.go) 测量 PostgreSQL 持续 HTTP 负载。[test.sh](../scripts/test.sh) 准备临时数据库并验证两个模块，测量环境见[验证记录](verification.md)。 |

[返回项目首页与功能文档](../README.md)

## 配置控制台的调用路径

| 入口 | 职责 |
|---|---|
| console/src | Vue 资源编辑、关系配置、版本历史和 GraphQL 客户端 |
| [console/ui.go](../console/ui.go) | 嵌入生产资源并注入部署路径和模块名 |
| [admin/schema.go](../admin/schema.go) | 管理 GraphQL 的输入、输出和根字段 |
| [admin/workspace.go](../admin/workspace.go) | 鉴权、预览、发布、回滚和多实例刷新 |
| [admin/document.go](../admin/document.go) | 将管理员声明与宿主配置合并为引擎 Config |
| [admin/store.go](../admin/store.go) | 初始化配置存储、条件写入版本及分页读取 |
| [gateway/workspace.go](../gateway/workspace.go) | 把宿主允许的服务接入可视化组合 |
