# 接入配置控制台

控制台用于管理一个模块的 GraphQL 能力。同一份页面可以部署在根路径或应用子目录，桌面和手机都可以编辑。控制台采用 Vue 3、Nuxt UI 和 Tailwind CSS，图标随页面打包。桌面使用常驻资源导航，手机通过侧边抽屉选择页面和数据表。前端随 Go 包内嵌，宿主部署时只需要 Go 二进制。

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

1. 打开资源页选择物理表。隐藏表或字段，或指定公开字段、可写字段、操作、分组、求和、资源名与租户列。继承模式跟随宿主配置和自动发现。切换为自定义列表后可明确选空。
2. 在关系页查看物理外键。没有外键时，选择本表关联列和目标表添加对象关系。多对多选择中间表、两端关联列与关系名，按需暴露集合写操作。实际键和唯一约束要求见[多对多](many.md)。
3. 在设置页绑定宿主已注册的策略、缓存修订源、动作、错误处理器，设置订阅刷新和 GraphQL 文档白名单。资源级批量加载器在资源页绑定。可以导入旧关系文件，或导出当前编辑文档。
4. 保存草稿，预览候选 schema 增删的字段，再发布。保存草稿允许暂未完成的关联。发布以真实数据库、已注册扩展和下游 schema 重新校验。若有人已更新配置，重新载入并核对自己的改动。
5. 在历史页按版本查看操作者和完整快照。恢复历史发布版同样经过校验，生成下一版。已加载版本是处理当前请求的实例状态；多副本采用数据库存储并设置 Poll，按轮询间隔收敛。

## 扩展与网关

`admin.Registry` 由宿主提供名称到实现的映射。策略、修订源、计算字段和动作仍执行 Go 实现，凭据留在宿主。启用组合时，在打开 workspace 之前调用 `gateway.Register(&opts.Registry, gateway.Config{...})`，注册允许访问的下游服务、认证和传输。控制台据此选择服务、声明跨模块关系，组合结果随配置发布。每个 workspace 管理自己的模块；下游模块的私有配置在该模块自己的入口管理。网关对订阅的支持范围见[网关组合](gateway.md)。

## 验证

在仓库根目录运行 `./scripts/test.sh` 进行数据库集成、竞态、构建和基准测试。控制台端到端测试启动真实 Go 服务和临时 SQLite 库：

```sh
cd console
pnpm install --frozen-lockfile
pnpm exec playwright install chromium
pnpm build
pnpm test
```

本地生成的 `console/dist` 由 Git 忽略。修改前端源码后，重新构建页面并编译 Go 程序。配置存储字段和管理操作见[存储与 GraphQL 接口](config-storage.md)。

## 使用控制台图标

控制台图标统一使用 `console/src/style.css` 中的 `--console-icon-stroke`（1.5px）。构建插件为 Kubai 与自绘 SVG 添加公共样式类，描边在不同显示尺寸下保持相同宽度。

业务组件从 `console/src/icons.ts` 具名导入图标，直接使用对应的 Vue 组件，例如 `<PrimaryKey />`。可在 [Kubai Icons](https://icons.kubai.design/zh/) 查找图案。

| 来源 | 构建时导入 | 使用约定 |
| --- | --- | --- |
| Kubai Line | `~icons/kubai/database` | 导航、表单和字段约束统一选自 `kubai-icons-static/svg-line`，颜色跟随文字。主键用钥匙，非空用星号，可为空用一对开放的方括号。 |
| 项目自绘 | `~icons/custom/hidden-column` | 静态 SVG 放入 `console/src/icons/`，文件名使用小写短横线。 |

在 `console/src/icons.ts` 按用途导出组件，例如 `export { default as PrimaryKey } from '~icons/kubai/key'`。同一文件的 `themeIcons` 统一映射 Nuxt UI 主题槽位，`console/src/ui.ts` 在应用启动时注册一次。页面直接使用 Nuxt UI 组件即可。现用控件复用已导入的组件，其他槽位按首次使用异步加载；升级 Nuxt UI 后，缺少槽位映射会在类型检查时提示。

例如，要统一替换所有下拉箭头，将自绘 SVG 放在 `console/src/icons/chevron-down.svg`，然后在 `console/src/icons.ts` 中把 `DropdownIcon` 的导入改为 `import DropdownIcon from '~icons/custom/chevron-down'`。`themeIcons.chevronDown` 已指向它，单选和多选下拉框会同时生效。关闭按钮、选中标记分别对应 `close`、`check`。

### 用 Kubai Skill 补画

AI 接到单独绘制、补画或重绘控制台图标的任务时，必须按 `kubai-line` Skill 执行。该 Skill 可独立使用，也随 `kubai-icons` 提供。本机缺少时，获取官方仓库并检出项目采用的版本 `3dc0263c3b179b67c679c5617d9163064d28c8d7`，从 [styles/line/SKILL.md](https://github.com/kubai087/kubai-icons/blob/3dc0263c3b179b67c679c5617d9163064d28c8d7/styles/line/SKILL.md) 开始，按其说明读取绘制规则、运行配套工具。

从 Kubai Line 图库选一个相近图标作为参照。下面的描述用于向 Skill 传达本项目的视觉要求。

> 绘制「[业务含义]」的单色静态线性 SVG。使用 24×24 网格、常规 2px 圆角描边和 currentColor。请同 [参考图标] 在 16px 和 24px 下并排检查轮廓、视觉重量和居中，再导出 outline 版本。

在 Skill 的线性创作目录中运行 `node check.mjs --only 图标名`，再用 `node export.mjs --only 图标名 --stroke 2 --variant outline --out 输出目录` 导出。将导出的 SVG 放入 `console/src/icons/`；在 `icons.ts` 中从 `~icons/custom/文件名` 导出，在实际使用的控件中检查尺寸和对齐。字段约束另外检查深浅状态和无障碍名称。业务构建只需要 pnpm 锁定的依赖和 SVG，绘制工具独立使用。

上游静态图标包采用 MIT 许可，自绘工具适用独立的 Kubai Icons License。项目使用发布包保留其许可文件。若单独分发上游素材，随附相应版权和许可声明。见[上游许可说明](https://github.com/kubai087/kubai-icons/blob/3dc0263c3b179b67c679c5617d9163064d28c8d7/LICENSING.md)。
