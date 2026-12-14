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
      icon: { clientBundle: { scan: { globInclude: ['src/**/*.vue', 'src/**/*.ts'] } } },
      ui: { colors: { primary: 'indigo', neutral: 'slate' } },
    }),
  ],
  server: { proxy: { '/graphql': 'http://127.0.0.1:18670' } },
  build: { target: 'es2022' },
})
