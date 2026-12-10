import { markRaw, type Plugin } from 'vue'
import ui from '@nuxt/ui/vue-plugin'
import { useAppConfig } from '@nuxt/ui/runtime/vue/composables/useAppConfig.js'
import { themeIcons } from './icons'

export const consoleUI: Plugin = {
  install(app) {
    useAppConfig().ui.icons = markRaw(themeIcons)
    app.use(ui)
  },
}
