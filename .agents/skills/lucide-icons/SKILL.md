---
name: lucide-icons
description: 为 gql2sql 控制台补画或重绘 Lucide 风格的静态 SVG，或审核自定义图标是否与 Lucide 一致。用于内置图库缺少业务语义、需要扩展图标的任务。仅替换现成图标时直接从项目入口选用。
---

# 绘制 Lucide 风格图标

## 先找参照

明确图标表达的动作或状态、使用位置和显示尺寸。从控制台现有用法及项目安装的 `extensions/console/ui/node_modules/@iconify-json/lucide/icons.json` 查找近义名称，同时检查 `icons` 和 `aliases`。已有合适图标就直接用 `<UIcon name="i-lucide-名称" />`。例如隐藏内容通常可用 `eye-off`，只有必须区分“隐藏列”和“隐藏整表”时才需要专用轮廓。

补画前选择一个最接近的 Lucide 基础形状和一个相同修饰符的参照。例如隐藏列可对照 `columns-2` 的列轮廓和 `eye-off` 的斜线与断口。从安装版本读取其 SVG body，保留同族图形的朝向、比例和修饰符位置。优先简化难以在小尺寸下辨认的细节。完整规范见 [Lucide 设计规范](https://lucide.dev/contribute/icons/specification)。

## 画静态 SVG

- 使用 `viewBox="0 0 24 24"`，根元素统一设置 `fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"`。线条以路径为中心，颜色及显示尺寸交给组件。
- 描边外缘离画布边缘至少 1 单位。平行笔画之间尽量保留 2 单位净空。直线尽量对齐整数网格；检查斜线和小缺口在 16px 下是否仍然分得开。
- 较大的直角轮廓通常取 2 单位圆角，小于 8 单位的细节通常取 1。与同族参照比对视觉重心和留白，曲线使用尽可能少的控制点。
- 使用基础几何元素与路径直接表达轮廓，关闭状态的斜杠两侧留出与 Lucide 参照一致的断口。源稿保留标准 2 单位线宽，在组件中按比例缩放。

## 校验并接入

将小写短横线命名的 SVG 放在 `extensions/console/ui/src/icons/`。从仓库根目录执行，例如：

```sh
python3 .agents/skills/lucide-icons/scripts/check_svg.py extensions/console/ui/src/icons/hidden-column.svg
```

脚本检查文件名、静态几何和描边属性。另将图标和参照在 16px、24px 下并排查看，再按实际控件的颜色、线宽和尺寸检查视觉重量、间距及居中。需要修正时优先调整几何。给独立状态标记提供中文无障碍名称，已有文字的装饰图标使用 `aria-hidden`。

在业务组件使用 `<UIcon name="i-local-文件名" />`，本地加载器按文件名自动发现 SVG。Nuxt UI 控件沿用其默认主题图标。在 `extensions/console/ui/` 执行 `pnpm build`，交付时说明采用的 Lucide 参照和实际检查过的尺寸。
