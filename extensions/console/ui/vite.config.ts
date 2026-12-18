import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'

const selectTheme = {
  slots: {
    base: 'select-trigger',
  },
}

export default defineConfig({
  base: './',
  plugins: [
    vue(),
    ui({
      colorMode: false,
      icon: { clientBundle: { scan: { globInclude: ['src/**/*.vue', 'src/**/*.ts'] } } },
      autoImport: { dts: false },
      ui: {
        colors: { primary: 'teal', neutral: 'slate' },
        select: selectTheme,
        selectMenu: selectTheme,
      },
    }),
  ],
  server: {
    proxy: {
      '/graphql': {
        target: 'http://127.0.0.1:18474',
        headers: { 'X-Test-Actor': 'editor' },
      },
    },
  },
  build: { target: 'es2022', outDir: '../static/dist', emptyOutDir: true },
})
