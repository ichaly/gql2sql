import { defineConfig } from 'vite'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'
import { FileSystemIconLoader } from 'unplugin-icons/loaders'
import Icons from 'unplugin-icons/vite'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'

const selectTheme = {
  slots: {
    base: 'select-trigger',
    trailingIcon: 'select-chevron',
    itemTrailingIcon: 'select-check',
  },
}

export default defineConfig({
  base: './',
  plugins: [
    vue(),
    Icons({
      compiler: 'vue3',
      defaultClass: 'console-icon',
      customCollections: {
        kubai: FileSystemIconLoader(join(dirname(fileURLToPath(import.meta.resolve('kubai-icons-static/package.json'))), 'svg-line')),
        custom: FileSystemIconLoader(fileURLToPath(new URL('./src/icons/', import.meta.url))),
      },
    }),
    ui({
      colorMode: false,
      autoImport: { dts: false },
      icon: { clientBundle: false },
      ui: {
        colors: { primary: 'teal', neutral: 'slate' },
        select: selectTheme,
        selectMenu: selectTheme,
      },
    }),
  ],
  build: { target: 'es2022' },
})
