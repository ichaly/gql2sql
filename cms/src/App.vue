<script setup lang="ts">
import { computed, ref, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { zh_cn, en } from '@nuxt/ui/locale'
import { sessionExpired, discover, request, type Collection, type Row } from './api'
import { english, tr, label, message } from './locale'
import Workspace from './Workspace.vue'
const route = useRoute(),
  router = useRouter()
const resources = ref<Collection[]>([]),
  loading = ref(true),
  login = ref(false),
  error = ref(''),
  token = ref(''),
  nav = ref(false)
const current = computed(() => resources.value.find((r) => r.name === route.params.resource))
const totals = ref<Row>({})
const icons = [
  'i-lucide-file-text',
  'i-lucide-library',
  'i-lucide-users',
  'i-lucide-folders',
  'i-lucide-package',
  'i-lucide-folder-open',
]
function icon(c: Collection) {
  if (c.fields.some((f) => f.control === 'image')) return 'i-lucide-images'
  if (!c.canCreate && !c.canDelete && !c.fields.some((f) => f.writable)) return 'i-lucide-table-2'
  return icons[resources.value.indexOf(c) % icons.length]
}
async function init() {
  loading.value = true
  error.value = ''
  try {
    resources.value = await discover()
    login.value = false
    if (!route.params.resource && resources.value[0])
      await router.replace('/' + resources.value[0].name)
  } catch (e) {
    login.value = e instanceof Error && e.message === '401'
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
async function signIn() {
  sessionStorage.cmsToken = token.value
  token.value = ''
  await init()
}
function logout() {
  sessionStorage.removeItem('cmsToken')
  for (const key of Object.keys(sessionStorage))
    if (key.startsWith('cms:')) sessionStorage.removeItem(key)
  resources.value = []
  totals.value = {}
  error.value = ''
  login.value = true
  nav.value = false
  router.replace('/')
}
watch(sessionExpired, () => {
  logout()
  error.value = message(Error('401'))
})
watch(
  [() => route.params.resource, resources],
  async (_, __, cleanup) => {
    nav.value = false
    if (route.params.resource !== '~overview') return
    const counted = resources.value.filter((c) => c.count)
    if (!counted.length) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const result = await request(
        '{' + counted.map((c) => c.name + '{countRows}').join(' ') + '}',
        {},
        controller.signal,
      )
      if (!controller.signal.aborted) totals.value = result
    } catch (e) {
      if (!controller.signal.aborted) error.value = message(e)
    }
  },
  { immediate: true },
)
onMounted(async () => {
  await router.isReady()
  await init()
})
</script>
<template>
  <UApp :toaster="{ position: 'top-center', duration: 1400 }" :locale="english ? en : zh_cn">
    <div v-if="loading" class="center">
      <UIcon name="i-lucide-loader-circle" class="animate-spin size-6" />
    </div>
    <div v-else-if="login || !resources.length" class="center">
      <form class="login" @submit.prevent="signIn">
        <div class="logo"><UIcon name="i-lucide-layers-3" /></div>
        <h1>{{ tr('内容工作台', 'Content studio') }}</h1>
        <p>
          {{ error || tr('请使用宿主签发的访问令牌。', 'Use the access token from your host.') }}
        </p>
        <input
          v-model="token"
          type="password"
          autocomplete="current-password"
          :placeholder="tr('访问令牌', 'Access token')" />
        <UButton type="submit" block size="xl">{{ tr('进入工作台', 'Sign in') }}</UButton>
        <UButton color="neutral" variant="ghost" block @click="english = !english">
          {{ english ? '简体中文' : 'English' }}
        </UButton>
      </form>
    </div>
    <div v-else class="shell">
      <button v-if="nav" class="shade" :aria-label="tr('关闭', 'Close')" @click="nav = false" />
      <aside :class="{ open: nav }">
        <div class="brand">
          <span class="logo"><UIcon name="i-lucide-layers-3" /></span>
          gql2sql
          <small>CMS</small>
        </div>
        <nav>
          <RouterLink to="/~overview">
            <UIcon name="i-lucide-layout-dashboard" />
            {{ tr('数据概览', 'Overview') }}
          </RouterLink>
          <h3>{{ tr('内容集合', 'Collections') }}</h3>
          <RouterLink
            v-for="c in resources"
            :key="c.name"
            :to="'/' + c.name"
            :class="{ active: current === c }"
            @click="nav = false">
            <UIcon :name="icon(c)" />
            {{ label(c) }}
            <UIcon v-if="current === c" name="i-lucide-chevron-right" class="ml-auto size-4" />
          </RouterLink>
        </nav>
        <div class="sidefooter">
          <button @click="english = !english">
            <UIcon name="i-lucide-languages" />
            {{ english ? '简体中文' : 'English' }}
          </button>
          <button @click="logout">
            <UIcon name="i-lucide-log-out" />
            {{ tr('切换账号', 'Switch account') }}
          </button>
        </div>
      </aside>
      <main>
        <header>
          <UButton
            class="mobile"
            icon="i-lucide-menu"
            color="neutral"
            variant="ghost"
            :aria-label="tr('菜单', 'Menu')"
            @click="nav = true" />
          <span>{{ tr('工作空间', 'Workspace') }}</span>
          <UIcon name="i-lucide-chevron-right" />
          <strong>{{ current ? label(current) : tr('数据概览', 'Overview') }}</strong>
          <div class="ml-auto flex items-center gap-3">
            <span class="badge">
              {{
                resources.some((r) => r.canCreate)
                  ? tr('编辑模式', 'Editing')
                  : tr('只读模式', 'Read only')
              }}
            </span>
            <UButton
              icon="i-lucide-globe"
              variant="ghost"
              color="neutral"
              @click="english = !english">
              {{ english ? '中文' : 'EN' }}
            </UButton>
          </div>
        </header>
        <Workspace v-if="current" :key="current.name" :c="current" :all="resources" />
        <section v-else class="page">
          <h1>{{ tr('数据概览', 'Overview') }}</h1>
          <p v-if="error">{{ error }}</p>
          <div class="cards">
            <RouterLink v-for="c in resources" :key="c.name" :to="'/' + c.name" class="card">
              <UIcon :name="icon(c)" class="text-primary size-6" />
              <h2>{{ label(c) }}</h2>
              <strong class="text-3xl">{{ totals[c.name]?.[0].countRows ?? '—' }}</strong>
            </RouterLink>
          </div>
        </section>
      </main>
    </div>
  </UApp>
</template>
