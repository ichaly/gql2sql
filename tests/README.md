# 测试目录

从仓库根目录执行以下命令。引擎、扩展和示例可以独立构建，运行时无需加载本目录。

| 目录 | 职责 |
|---|---|
| `client/` | Go 测试通过 `graphql_client` 构建标签启动临时 HTTP 服务，Node 用实际自省重建 schema 并执行文档 |
| `cms/` | Playwright 启动独立的 [CMS 宿主](../examples/cms/main.go)，校验真实界面和数据库结果 |
| `graphjin/` | 独立 Go 模块，保存上游基线、项目契约和组合测试。用例通过公开接口执行 |

## 纯 Go 构建

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go run ./examples
CGO_ENABLED=0 go -C examples/modules test ./...
CGO_ENABLED=0 go -C examples/cms test ./...
```

根模块用纯 Go 驱动运行 SQLite 测试，默认覆盖 FTS5。竞态检测需要 CGO 和本机 C 编译器，运行下方带 `-race` 的脚本时请使用默认构建环境。GraphJin 对照套件另有一项 `codesql` 测试使用 Tree-sitter，需要 CGO。GraphJin 夹具和 CMS 浏览器测试会调用 `sqlite3` 命令行工具。

## 标准客户端

```sh
sh scripts/test-client.sh
```

脚本安装测试依赖并校验根引擎和扩展。[多实例示例](../docs/modules.md)的三个入口分别用真实自省重建 Schema，校验并执行文档里的查询。无需安装 CMS 前端。未提供临时数据库时只验 SQLite。三库运行见下文。

## 写入钩子

`go -C extensions/dbhooks test -race ./...` 默认运行 SQLite。设置临时库环境变量后，同一组用例覆盖 PostgreSQL、MySQL 和 SQLite。`scripts/test-client.sh` 对照[写入指南](../docs/dbhooks.md)执行标准客户端验证。`scripts/test.sh` 还使用 `go list -deps` 检查核心与两个适配器的生产依赖方向。

[组合回归](../extensions/dbhooks/composition_test.go)覆盖单独填充、差异审计、恢复与清理、版本批改和 200 行 SQL 预算。独立跨进程测试 `go -C tests/graphjin test -race -run '^TestHookClock$' .` 使用同一个临时 SQLite 文件和两个进程。共享版本在三库执行 `TestManualClock`。

## CMS

[前端](../examples/cms/ui/src/App.vue)及搜索单元测试随示例维护。独立启动 CMS 的方法见[本机体验](../docs/cms.md#本机体验)。

```sh
sh scripts/test-cms.sh
```

脚本分别安装前端与测试依赖，构建前端，执行搜索、标准客户端和 SQLite 浏览器验收。已完成上述构建时可在 `tests/` 执行 `pnpm test --list` 查看用例，再用 `pnpm test --grep '自省示例'` 单独验证。构建的临时服务放在 `tests/.cache/`。

## 三库回归

```sh
GQL2SQL_CMS_E2E=1 sh scripts/test.sh
sh scripts/test-graphjin.sh --require-all
```

两条命令分别创建隔离数据库，要求本机可用 Docker。前者还会启动一次性 Redis，覆盖引擎、扩展、宿主、浏览器与基准。独立运行 `extensions/cache` 测试时，传入 `GQL2SQL_TEST_REDIS=127.0.0.1:端口` 指向专用临时实例才能执行 Redis 用例。后者运行 [GraphJin 固定基线与项目契约](../docs/graphjin-compatibility.md)。默认报告在 `tests/.cache/graphjin/`，AdventureWorks 夹具在 `tests/.cache/fixtures/`。目录可按需重新生成。
