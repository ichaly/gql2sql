import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { quasar, transformAssetUrls } from '@quasar/vite-plugin'
import UnoCSS from 'unocss/vite'
import { presetIcons, presetWind3 } from 'unocss'
export default defineConfig({
  base: './',
  plugins: [
    vue({ template: { transformAssetUrls } }),
    quasar(),
    UnoCSS({ presets: [presetWind3(), presetIcons()] }),
  ],
  build: { target: 'es2022', outDir: 'dist', emptyOutDir: true },
})
