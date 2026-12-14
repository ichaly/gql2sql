<script setup lang="ts">
import { defineAsyncComponent, computed, ref, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { zh_cn, en } from '@nuxt/ui/locale'
import {
  accountsEnabled,
  recovery,
  factors,
  sessionTools,
  sessionWatch,
  watchRows,
  sessionExpired,
  discover,
  request,
  type Collection,
  type Row,
} from './api'
import { english, tr, label, message } from './locale'
const Workspace = defineAsyncComponent(() => import('./Workspace.vue'))
const ShareReader = defineAsyncComponent(() => import('./ShareReader.vue'))
const Session = defineAsyncComponent(() => import('./Session.vue'))
const Insights = defineAsyncComponent(() => import('./Insights.vue'))
const route = useRoute(),
  router = useRouter()
const resources = ref<Collection[]>([]),
  loading = ref(true),
  login = ref(false),
  error = ref(''),
  token = ref(''),
  kind = ref('token'),
  password = ref(''),
  otp = ref(''),
  notice = ref(''),
  submitting = ref(false),
  nav = ref(false)
const shareId = computed(() =>
  route.params.resource === '~share' ? String(route.params.id ?? '') : '',
)
const current = computed(() => resources.value.find((r) => r.name === route.params.resource))
const panels = computed(() =>
  resources.value.find((c) =>
    c.fields.some((f) => f.control === 'dashboard' && f.target === current.value?.name),
  ),
)
const collections = computed(() =>
  resources.value.filter((c) => !c.fields.some((f) => ['thread', 'dashboard'].includes(f.control))),
)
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
  if (c.fields.some((f) => f.control === 'file')) return 'i-lucide-images'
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
function method(next: string) {
  kind.value = next
  otp.value = notice.value = password.value = token.value = error.value = ''
}
async function signIn() {
  if (submitting.value) return
  submitting.value = true
  error.value = ''
  try {
    if (kind.value === 'request') {
      await request('mutation Recover($email:String!){passwordRequest(email:$email)}', {
        email: token.value,
      })
      method('reset')
      notice.value = tr(
        '若邮箱已注册，请在 15 分钟内使用邮件中的重置码。',
        'If registered, use the emailed code within 15 minutes.',
      )
      return
    }
    if (kind.value === 'reset') {
      await request(
        'mutation Reset($code:String!,$password:String!){passwordReset(code:$code,password:$password)}',
        { code: token.value, password: password.value },
      )
      method('email')
      notice.value = tr('密码已重置，请重新登录。', 'Password reset. Sign in again.')
      return
    }
    let credential = token.value
    if (kind.value !== 'token') {
      const doc =
        kind.value === 'invite'
          ? 'mutation Activate($value:String!,$password:String!){token:acceptInvite(code:$value,password:$password)}'
          : factors.value
            ? 'mutation Login($value:String!,$password:String!,$otp:String){token:login(email:$value,password:$password,otp:$otp)}'
            : 'mutation Login($value:String!,$password:String!){token:login(email:$value,password:$password)}'
      credential = (
        await request(doc, {
          value: token.value,
          password: password.value,
          otp: otp.value || undefined,
        })
      ).token
    }
    clearSession()
    sessionStorage.cmsToken = credential
    method('token')
    await init()
  } catch {
    notice.value = ''
    error.value =
      kind.value === 'reset'
        ? tr('重置失败，请检查重置码和新密码。', 'Check the reset code and password.')
        : kind.value === 'request'
          ? tr('请求未完成，请稍后重试。', 'Try again later.')
          : tr(
              '登录失败，请检查凭证或动态码。',
              'Sign-in failed. Check credentials or one-time code.',
            )
  } finally {
    submitting.value = false
    otp.value = password.value = ''
  }
}
async function signOut() {
  if (accountsEnabled.value && sessionStorage.cmsToken?.startsWith('gqs.')) {
    try {
      await request('mutation {logout}')
    } catch (e) {
      error.value = message(e)
      return
    }
  }
  logout()
}
function clearSession() {
  sessionStorage.removeItem('cmsToken')
  for (const key of Object.keys(sessionStorage))
    if (key.startsWith('cms:')) sessionStorage.removeItem(key)
}
function logout() {
  clearSession()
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
    if (shareId.value) return
    if (resources.value.length && sessionWatch.value && (!current.value?.live || panels.value)) {
      const stop = watchRows<string>(
        'subscription Identity{rows:currentAccount}',
        {},
        () => {},
        () => {
          error.value = message(Error('connection'))
        },
      )
      cleanup(stop)
    }
    if (route.params.resource !== '~overview') return
    const counted = collections.value.filter((c) => c.count)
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
  if (!shareId.value) await init()
})
</script>
<template>
  <UApp :toaster="{ position: 'top-center', duration: 1400 }" :locale="english ? en : zh_cn">
    <ShareReader v-if="shareId" :id="shareId" :key="shareId" />
    <div v-else-if="loading" class="center">
      <UIcon name="i-lucide-loader-circle" class="animate-spin size-6" />
    </div>
    <div v-else-if="login || !resources.length" class="center">
      <form class="login" @submit.prevent="signIn">
        <div class="logo"><UIcon name="i-lucide-layers-3" /></div>
        <h1>{{ tr('内容工作台', 'Content studio') }}</h1>
        <div class="line" v-if="accountsEnabled">
          <UButton
            v-for="option in ['token', 'email', 'invite']"
            :key="option"
            :variant="kind === option ? 'soft' : 'ghost'"
            :disabled="submitting"
            @click="method(option)">
            {{
              option === 'token'
                ? tr('令牌', 'Token')
                : option === 'email'
                  ? tr('邮箱登录', 'Email')
                  : tr('激活账号', 'Activate')
            }}
          </UButton>
        </div>
        <p v-if="notice" role="status">{{ notice }}</p>
        <p v-if="error" role="alert">{{ error }}</p>
        <input
          :disabled="submitting"
          v-model.trim="token"
          required
          :type="['email', 'request'].includes(kind) ? 'email' : 'password'"
          :autocomplete="kind === 'email' ? 'username' : 'off'"
          :placeholder="
            kind === 'reset'
              ? tr('重置码', 'Reset code')
              : ['email', 'request'].includes(kind)
                ? tr('邮箱', 'Email')
                : kind === 'invite'
                  ? tr('激活码', 'Invitation code')
                  : tr('访问令牌', 'Access token')
          " />
        <input
          v-if="kind !== 'token' && kind !== 'request'"
          :disabled="submitting"
          v-model="password"
          type="password"
          required
          :autocomplete="kind !== 'email' ? 'new-password' : 'current-password'"
          :placeholder="
            kind !== 'email'
              ? tr('设置密码（12 至 72 字节）', 'Password (12–72 bytes)')
              : tr('密码', 'Password')
          " />
        <input
          v-if="factors && kind === 'email'"
          :disabled="submitting"
          v-model.trim="otp"
          inputmode="numeric"
          autocomplete="one-time-code"
          maxlength="6"
          :placeholder="tr('动态码（已启用时填写）', 'One-time code if enabled')" />
        <UButton
          v-if="recovery && kind === 'email'"
          variant="link"
          :disabled="submitting"
          @click="method('request')">
          {{ tr('忘记密码', 'Forgot password') }}
        </UButton>
        <UButton v-if="kind === 'request'" variant="link" @click="method('reset')">
          {{ tr('已有重置码', 'I have a code') }}
        </UButton>
        <UButton type="submit" block size="xl" :loading="submitting">
          {{
            kind === 'request'
              ? tr('发送重置码', 'Send code')
              : kind === 'reset'
                ? tr('重置密码', 'Reset password')
                : tr('进入工作台', 'Sign in')
          }}
        </UButton>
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
            v-for="c in collections"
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
          <Session v-if="sessionTools" @renewed="init" />
          <button @click="signOut">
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
        <Insights
          v-if="current && panels"
          :boards="current"
          :panels="panels"
          :collections="collections" />
        <Workspace v-else-if="current" :key="current.name" :c="current" :all="resources" />
        <section v-else class="page">
          <h1>{{ tr('数据概览', 'Overview') }}</h1>
          <p v-if="error">{{ error }}</p>
          <div class="cards">
            <RouterLink v-for="c in collections" :key="c.name" :to="'/' + c.name" class="card">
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
