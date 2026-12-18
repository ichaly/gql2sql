import { createApp } from 'vue'
import ui from '@nuxt/ui/vue-plugin'
import './icons'
import './style.css'
import App from './App.vue'
import { createRouter, createWebHistory } from 'vue-router'
const router = createRouter({
  history: createWebHistory(new URL(document.baseURI).pathname),
  routes: [{ path: '/:page?/:table?', component: App }],
})
createApp(App).use(router).use(ui).mount('#app')
