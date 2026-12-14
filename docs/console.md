# 接入配置控制台

控制台用于管理一个模块的 GraphQL 能力。同一份页面可以部署在根路径或应用子目录，桌面和手机都可以编辑。控制台采用 Vue 3、Nuxt UI 和 Tailwind CSS，图标随页面打包。桌面使用常驻资源导航，手机通过侧边抽屉选择页面和数据表。前端随 Go 包内嵌，宿主部署时只需要 Go 二进制。

## 本地开发

首次在仓库根目录运行以下命令。

```sh
cd console
pnpm install --frozen-lockfile
pnpm dev
```

日常开发在 IDEA 的 `console/package.json` 里运行 `dev`，或在 `console/` 运行 `pnpm dev`。打开[本地控制台](http://127.0.0.1:5173/console/)即可编辑 Vue 和 CSS 并查看热更新。演示数据来自内存 SQLite，停止开发服务后清空。

## 挂载到已有应用

在 gql2sql 源码根目录运行 `(cd console && pnpm install --frozen-lockfile && pnpm build)` 生成本地页面。宿主通过 Go workspace 或 `replace` 引用这份已构建的源码后，再编译宿主。

导入 `gitee.com/ichaly/gql2sql/admin` 和 `gitee.com/ichaly/gql2sql/console`。下例中，`pool` 是宿主的标准连接池，`ctx` 随服务关闭而取消。GORM 可通过 `db.DB()` 取得连接池。

```go
const module = "catalog"
const base = "/tools/gql/"
opts := admin.Options{
    Module: module,
    Base:   gql2sql.Config{Policy: authorize},
    Identify: identifyCatalogAdmin,
    Poll: 5 * time.Second,
}
workspace, err := admin.OpenWorkspace(ctx, pool, postgres.Dialect{}, opts)
if err != nil { return err }
ui, err := console.UI(base, module)
if err != nil { return err }
mux.Handle(base+"graphql", authenticate(workspace))
mux.Handle(base+"console/", authenticate(ui))
```

`identifyCatalogAdmin(ctx) (string, error)` 必须从已验证会话检查当前用户是否可以管理整个 catalog 模块，成功时返回用于审计的用户标识。业务行、字段和租户权限由 `Base.Policy` 执行。模块的所有业务租户共享已发布的配置，租户管理员身份本身不授予模块配置权。

浏览器访问 `/tools/gql/console/`，通过同源相对地址请求 `/tools/gql/graphql`。若代理已剥离前缀，仍把外部路径传给 `console.UI`，在内部 mux 挂载 `/console/` 和 `/graphql`。独立部署前端时，页面需要等价的 HTML base 和 engine-module 元信息，以及同源 GraphQL 转发。

## 配置与发布

1. 打开资源页选择物理表或[宿主登记的只读 SQL 视图](operations.md#只读-sql-视图)。只读视图标出唯一键，禁止隐藏该键，不提供写入操作。无键视图不提供按键查询。侧栏及资源标题显示表注释，字段名下方显示字段注释。PostgreSQL 和 MySQL 读取当前库表的原生注释。SQLite 直接显示表名和字段名。隐藏表或字段，或指定公开字段、可写字段、操作、分组、求和、资源名与租户列。继承模式跟随宿主配置和自动发现。切换为自定义列表后可明确选空。
2. 在关系页查看物理外键。没有外键时，选择本表关联列和目标表添加对象关系。多对多选择中间表、两端关联列与关系名，按需暴露集合写操作。实际键和唯一约束要求见[多对多](many.md)。
3. 在设置页绑定宿主已注册的策略、缓存修订源、动作、错误处理器，设置订阅刷新和 GraphQL 文档白名单。资源级批量加载器在资源页绑定。可以导入旧关系文件，或导出当前编辑文档。
4. 保存草稿，预览候选 schema 增删的字段，再发布。保存草稿允许暂未完成的关联。发布以真实数据库、已注册扩展和下游 schema 重新校验。若有人已更新配置，重新载入并核对自己的改动。
5. 在历史页按版本查看操作者和完整快照。恢复历史发布版同样经过校验，生成下一版。已加载版本是处理当前请求的实例状态；多副本采用数据库存储并设置 Poll，按轮询间隔收敛。

## 扩展与网关

`admin.Registry` 由宿主提供名称到实现的映射。策略、修订源、计算字段和动作仍执行 Go 实现，凭据留在宿主。启用组合时，在打开 workspace 之前调用 `gateway.Register(&opts.Registry, gateway.Config{...})`，注册允许访问的下游服务、认证和传输。控制台据此选择服务、声明跨模块关系，组合结果随配置发布。每个 workspace 管理自己的模块；下游模块的私有配置在该模块自己的入口管理。网关对订阅的支持范围见[网关组合](gateway.md)。

## 验证

在仓库根目录运行 `./scripts/test.sh` 进行数据库集成、竞态、构建和基准测试。

首次克隆后，在 `console/` 安装依赖并运行一次 `pnpm hooks:install` 启用提交前钩子。提交时自动用 Prettier 格式化已暂存的 Vue 源码，部分暂存文件中的其他修改保留在工作区。手动格式化全部 Vue 文件可运行 `pnpm format`。

本地生成的 `console/dist` 由 Git 忽略。发布内嵌页面时，先重新构建页面，再编译 Go 程序。配置存储字段和管理操作见[存储与 GraphQL 接口](config-storage.md)。

## 使用控制台图标

Nuxt UI 内置控件沿用默认主题。业务组件使用同一个 `UIcon` 按名称显示图标：

```vue
<UIcon name="i-lucide-key" />
<UIcon name="i-local-hidden-column" />
<UButton icon="i-local-hidden-column" label="隐藏列" />
```

构建时扫描 `src/` 下 Vue 和 TypeScript 源码中的完整 Lucide 名称，从本地 `@iconify-json/lucide` 提取所需图标。动态选择时把完整名称写在选项里。可以在 [Lucide 图库](https://lucide.dev/icons/) 查找图标。

自绘 SVG 放在 `console/src/icons/`，去掉 `.svg` 的文件名即 `i-local-` 后的名称。`console/src/icons/index.ts` 为这个集合注册本地加载器，首次显示时从本次构建的静态资源加载。新增 SVG 后重新构建即可，无需逐个注册。

### 用项目 Skill 补画

从仓库根目录打开项目，可以直接请求「用 `$lucide-icons` 为控制台补画……」。Skill 随源码提供，入口是 `.agents/skills/lucide-icons/SKILL.md`。其他工具也可以直接读取这个文件。按其中的流程选择 Lucide 参照图标、绘制静态 SVG、运行校验，并在实际控件中核对大小、对齐与辨识度。
