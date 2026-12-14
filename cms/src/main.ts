import { createApp } from 'vue'
import ui from '@nuxt/ui/vue-plugin'
import { createRouter, createWebHashHistory } from 'vue-router'
import App from './App.vue'
import './style.css'
const router = createRouter({
  history: createWebHashHistory(),
  routes: [{ path: '/:resource?/:id?', component: App }],
})
createApp(App).use(router).use(ui).mount('#app')
