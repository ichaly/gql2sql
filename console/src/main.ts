import { createApp } from 'vue'
import { Quasar } from 'quasar'
import 'quasar/dist/quasar.css'
import 'virtual:uno.css'
import './style.css'
import App from './App.vue'
import { createRouter, createWebHistory } from 'vue-router'
const router = createRouter({
  history: createWebHistory(new URL(document.baseURI).pathname),
  routes: [{ path: '/:page?/:table?', component: App }],
})
createApp(App)
  .use(router)
  .use(Quasar, { config: { brand: { primary: '#2457bf', negative: '#ac3636' } } })
  .mount('#app')
