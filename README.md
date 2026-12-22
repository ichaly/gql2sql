# <img src="./public/gql2sql.svg" width="48" height="48" style="display: inline-block; vertical-align: middle" alt=""> gql2sql

gql2sql 从已有数据库生成 GraphQL schema。对于有单列主键的普通业务表，建表并重新构建引擎后即可查询、修改、分页和统计。Query、Mutation 和 Subscription 以表为入口，GraphiQL 自省可查看字段、比较操作、排序和聚合的说明。同库查询中的多个根字段及其嵌套关联共用一条数据 SQL。每次订阅刷新也只执行一条数据 SQL。物理外键可自动生成双向关联；没有外键时，可以只配置业务关系。所有用户共享一份可自省的 schema，宿主在每次请求中决定操作、字段和行权限。

**[在线文档](https://ichaly.github.io/gql2sql/)**　·　**[接入引擎](docs/guide/connect.md)**　·　**[API 速查](docs/reference.md)**　·　**[理解源码](docs/source.md)**　·　**[运行样例](examples/README.md)**

[v1.0 验收报告](docs/spec/v1.md#release) · [性能基准与复现方法](docs/spec/v1-performance.md#schema-recheck) · [开发计划与用例规格](docs/spec/README.md)

核心包可以单独使用。可选扩展包括[写入钩子](docs/dbhooks.md)、[缓存适配器](docs/cache.md#外接存储)、[版本触发器](docs/change.md)、[配置控制台](docs/console.md)、[网关](docs/gateway.md)、[结构迁移](docs/extensions.md#结构迁移)和 [OpenAPI](docs/extensions.md#openapi-查询)。CMS、文件读写和健康检查见[示例](examples/README.md)，业务角色、流程和表结构由宿主定义。

## 快速开始

第一次使用可以跟着[入门教程](index.md)运行商品查询，继续练习[筛选](docs/guide/read.md)、[分页](docs/guide/page.md)和[写入](docs/guide/write.md)。

安装 Go 1.27.4 或更新版本。商品示例使用纯 Go SQLite 驱动，无需 C 编译器。运行时会创建临时 SQLite 库，查询租户 A 的商品、分类、标签和价格合计。

```sh
go run ./examples
```

接入已有项目时先完成迁移，再传入标准连接池和权限策略。例如，宿主使用 PostgreSQL 时：

```go
engine, err := gql2sql.New(ctx, pool, postgres.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
mux.Handle("/graphql", authenticate(engine))
```

`pool` 为宿主管理的 `*sql.DB`，GORM 可通过 `db.DB()` 取得。默认发现会公开支持的普通列，新模块上线前应配置敏感字段和可写范围。结果缓存默认关闭，可接入可靠版本源，或为允许短暂旧值的普通数据明确设置有效期。订阅需单独启用。

## 模块文档

| 模块 | 阅读内容 |
|---|---|
| [表发现与配置](docs/discovery.md) | 从表生成资源、屏蔽敏感字段、覆盖默认行为、更新 schema |
| [数据库元数据](docs/catalog.md) | 方言接口、主键、标量映射与精度 |
| [PostgreSQL](docs/postgres.md) · [MySQL](docs/mysql.md) · [SQLite](docs/sqlite.md) | 各数据库的连接、发现范围、类型及触发器差异 |
| [CRUD、分页与自省](docs/operations.md) | 根操作、输入与返回值、游标、按键批量取数 |
| [统计](docs/stats.md) | 分组、计数、平均值、求和与指标排序 |
| [无头 CMS 示例](docs/cms.md) | 中文优先的独立内容工作台、GraphQL 元数据和三库浏览器测试 |
| [可视化配置控制台](docs/console.md) | Go 挂载、桌面与移动端配置、预览发布、版本恢复及 [AI 图标补画约定](docs/console.md#用项目-skill-补画) |
| [配置存储与 GraphQL 管理接口](docs/config-storage.md) | 单表版本历史、草稿发布、自动迁移和管理操作契约 |
| [关系配置管理接口](docs/admin.md) | 通过 GraphQL 读取物理目录、预览关系变化、发布和恢复配置 |
| [本地对象关联](docs/relations.md) · [中间表多对多](docs/many.md) | 有无外键的配置、双向字段、单条 SQL 嵌套读取与分页 |
| [身份与租户](docs/policy.md) · [Casbin](docs/auth.md) | 单租户、多租户、行列授权、各模块策略 |
| [GORM 与事务](docs/transactions.md) | 共享连接和事务、回滚、ORM 行为边界 |
| [写入钩子](docs/dbhooks.md) | 让 GORM 和 GraphQL 共享自动填充、版本检查、软删除、审计及缓存失效 |
| [自定义扩展](docs/extensions.md) | 批量计算字段、业务 mutation、事务内使用授权条件 |
| [查询缓存](docs/cache.md) · [数据修订时钟](docs/change.md) | 启用条件、内存与 Redis、外部写入失效、多实例及无 DDL 权限时的行为 |
| [HTTP](docs/http.md) · [订阅](docs/subscriptions.md) | 请求与错误、SSE、快照刷新、容量与取消 |
| [网关组合](docs/gateway.md) | 单例、纯网关、根服务、跨模块关系与下游鉴权 |
| [可运行样例](examples/README.md) | 商品查询、租户切换与配置控制台 |
| [验证记录](docs/verification.md) | 三库回归、SQL 次数、并发、基准环境与复现命令 |
| [GraphJin 三库对照](docs/graphjin-compatibility.md) · [AdventureWorks 的 22 个业务查询](docs/adventureworks.md) | 逐条业务问题、可执行查询、覆盖率和后续开发顺序 |

## 验证

在仓库根目录执行 `./scripts/test.sh`。脚本使用 Docker 临时启动 PostgreSQL 和 MySQL，并运行 SQLite、网关、竞态检查、静态检查、构建和性能基准。手动测试时，核心和其他扩展可以直接运行 Go 测试。控制台测试需先构建内嵌页面。

```sh
(cd extensions/console/ui && pnpm install --frozen-lockfile && pnpm build)
go test -race ./...
for mod in cache console dbhooks gateway migrate openapi trigger; do (cd extensions/$mod && go test -race ./...) || exit 1; done
```

CMS 示例的前端在 `examples/cms/ui/`。标准客户端、浏览器和 GraphJin 对照的运行方法见[测试说明](tests/README.md)。

## 本地预览文档

文档站（`.vitepress/`）和控制台（`extensions/console/ui/`）分别维护 pnpm 锁文件。两个目录各自通过 `.npmrc` 将默认源和 `@types` 源指定为 npmmirror。

使用 Node.js 22 和 pnpm 12.25.1，从仓库根目录执行：

```sh
cd .vitepress
pnpm install --frozen-lockfile
pnpm docs:dev
```

在 `.vitepress/` 下运行 `pnpm docs:build` 生成静态站点，运行 `pnpm docs:preview` 预览产物。
