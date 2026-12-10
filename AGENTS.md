# 开发约定

项目说明使用简体中文。导出名优先使用清晰的常用单词，Go 方法接收器命名为 my。数据库差异集中在各自方言，公共执行路径通过标准连接与事务工作。

每次实现后回看变更，检查是否重复了 schema、权限、SQL 或缓存规则；优先复用已经验证的公共逻辑，避免为了行数压缩增加分支或抽象层。涉及查询形状的变更检查 SQL 次数，涉及缓存、权限和事务的变更补相应回归用例。

提交前运行根模块和 gateway 的测试、竞态检查、vet、build 以及 git diff --check。数据库语义变化运行 scripts/test.sh，经临时数据库验证三库行为。性能变更与现有基准对照。

## 控制台图标

Nuxt UI 内置控件使用默认主题图标。业务图标统一通过 `UIcon` 按名称引用，优先复用 Lucide。新绘或重绘图标时使用仓库内的 [lucide-icons Skill](.agents/skills/lucide-icons/SKILL.md)。将自绘 SVG 放入 `console/src/icons/`，使用 `<UIcon name="i-local-文件名" />`。具体接入方式见[控制台图标说明](docs/console.md#使用控制台图标)。
