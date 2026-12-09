import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'

export default defineConfig({
  base: './',
  plugins: [
    vue(),
    ui({
      colorMode: false,
      autoImport: { dts: false },
      icon: { clientBundle: { scan: { globInclude: ['src/**/*.{vue,ts}'] } } },
      ui: { colors: { primary: 'teal', neutral: 'slate' } },
    }),
  ],
  build: { target: 'es2022' },
})
