import { inBrowser, useData } from 'vitepress'
import DefaultTheme from 'vitepress/theme'
import { nextTick } from 'vue'
import './style.css'

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    if (!inBrowser) return
    const { isDark } = app.runWithContext(useData)
    // 静态 HTML 默认标记为浅色，挂载前同步已保存的主题。
    for (const button of document.querySelectorAll('.VPSwitchAppearance')) {
      button.setAttribute('aria-checked', String(isDark.value))
    }

    const toggle = () => {
      isDark.value = !isDark.value
      return nextTick()
    }

    app.provide('toggle-appearance', async event => {
      if (!document.startViewTransition || matchMedia('(prefers-reduced-motion: reduce)').matches) {
        return toggle()
      }

      let { clientX: x, clientY: y } = event
      if (!event.detail) {
        const rect = event.currentTarget.getBoundingClientRect()
        x = rect.left + rect.width / 2
        y = rect.top + rect.height / 2
      }
      const radius = Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y))
      const transition = document.startViewTransition(toggle)
      try {
        await transition.ready
      } catch {
        // 连续切换时浏览器可能跳过上一次动画，切换回调仍会执行。
        return
      }
      document.documentElement.animate(
        { clipPath: [0, radius].map(r => `circle(${r}px at ${x}px ${y}px)`) },
        { pseudoElement: '::view-transition-new(root)', duration: 450, easing: 'ease-out' }
      )
    })
  }
}
