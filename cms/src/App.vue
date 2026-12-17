<script setup lang="ts">
import { useToast } from '@nuxt/ui/composables'
import { defineAsyncComponent, computed, ref, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { zh_cn, en } from '@nuxt/ui/locale'
import {
  accountsEnabled,
  chatEnabled,
  accountPreferences,
  recovery,
  registration,
  registrationSettings,
  invitations,
  factors,
  sessionTools,
  sessionWatch,
  healthEnabled,
  projectEnabled,
  loginProjectFields,
  themeFields,
  watchRows,
  sessionExpired,
  confirmSignOut,
  discover,
  request,
  type Collection,
  type Row,
} from './api'
import { english, tr, label, display, message, metadataFailure } from './locale'
const AiChat = defineAsyncComponent(() => import('./AiChat.vue'))
const chat = ref<InstanceType<typeof AiChat>>()
const ServiceHealth = defineAsyncComponent(() => import('./ServiceHealth.vue'))
const AccessOverview = defineAsyncComponent(() => import('./AccessOverview.vue'))
const Workspace = defineAsyncComponent(() => import('./Workspace.vue'))
const ShareReader = defineAsyncComponent(() => import('./ShareReader.vue'))
const Session = defineAsyncComponent(() => import('./Session.vue'))
const ExtensionManager = defineAsyncComponent(() => import('./ExtensionManager.vue'))
const Insights = defineAsyncComponent(() => import('./Insights.vue'))
const route = useRoute(),
  router = useRouter()
const access = computed(() => route.params.resource === '~permissions')
const resources = ref<Collection[]>([]),
  loading = ref(true),
  login = ref(false),
  error = ref(''),
  token = ref(''),
  kind = ref('token'),
  password = ref(''),
  otp = ref(''),
  lastName = ref(''),
  firstName = ref(''),
  notice = ref(''),
  submitting = ref(false),
  nav = ref(false)
const shareId = computed(() =>
  route.params.resource === '~share' ? String(route.params.id ?? '') : '',
)
const current = computed(() => resources.value.find((r) => r.name === route.params.resource))
const readable = computed(() => resources.value.filter((c) => c.canRead))
const panels = computed(() =>
  readable.value.find((c) =>
    c.fields.some((f) => f.control === 'dashboard' && f.target === current.value?.name),
  ),
)
const collections = computed(() =>
  resources.value.filter(
    (c) =>
      !c.canRead ||
      !c.fields.some((f) => ['thread', 'dashboard', 'dashboardReader', 'dashboardRole'].includes(f.control)),
  ),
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
const appearance = ref('inherit')
const siteAppearance = ref('auto')
const savingAppearance = ref(false)
const workspaceTheme = ref<Row>()
const activeTheme = computed(() => !login.value && resources.value.length && accountPreferences.value)
const colors = (theme?: Row) => Object.fromEntries(
  Object.entries(themeFields).map(([key, variable]) => [variable, theme?.[key] || undefined]),
)
const preferenceQuery = `{accountPreferences{language lastPage appearance defaultAppearance ${Object.keys(themeFields).join(' ')}}}`
async function refreshTheme(resource: string) {
  if (!activeTheme.value || !['accounts', 'siteSettings'].includes(resource)) return
  const token = sessionStorage.cmsToken
  try {
    const { accountPreferences: prefs } = await request(preferenceQuery)
    if (token !== sessionStorage.cmsToken) return
    siteAppearance.value = prefs.defaultAppearance
    workspaceTheme.value = prefs
  } catch {
    if (token === sessionStorage.cmsToken)
      toast.add({ title: tr('外观刷新失败，请重新加载。', 'Could not refresh appearance. Reload the page.'), color: 'warning' })
  }
}
watch(
  [() => appearance.value === 'inherit' ? siteAppearance.value : appearance.value, workspaceTheme, activeTheme],
  ([mode, theme, active], _, cleanup) => {
    if (!active) return
    const root = document.documentElement
    for (const [key, value] of Object.entries(colors(theme))) root.style.setProperty(key, value ?? null)
    const media = matchMedia('(prefers-color-scheme: dark)')
    const apply = () => root.classList.toggle('dark', mode === 'dark' || (mode === 'auto' && media.matches))
    apply()
    if (mode === 'auto') media.addEventListener('change', apply)
    cleanup(() => {
      media.removeEventListener('change', apply)
      root.classList.remove('dark')
      for (const key of Object.values(themeFields)) root.style.removeProperty(key)
    })
  },
)
async function setAppearance(select: HTMLSelectElement) {
  const token = sessionStorage.cmsToken
  savingAppearance.value = true
  try {
    const result = await request(
      'mutation Appearance($mode:AccountAppearance!){setAccountAppearance(appearance:$mode)}',
      { mode: select.value },
    )
    if (token === sessionStorage.cmsToken) appearance.value = result.setAccountAppearance
  } catch {
    if (token === sessionStorage.cmsToken) {
      select.value = appearance.value
      toast.add({ title: tr('外观保存失败，请重试。', 'Could not save appearance. Try again.'), color: 'error' })
    }
  } finally {
    savingAppearance.value = false
  }
}
const switching = ref(false)
const languageError = ref(false)
async function switchLanguage() {
  if (switching.value) return
  const next = !english.value
  const token = sessionStorage.cmsToken
  if (!accountPreferences.value || login.value) {
    localStorage.cmsLanguage = next ? 'en' : 'zh'
    english.value = next
    return
  }
  switching.value = true
  languageError.value = false
  try {
    const result = await request(
      'mutation Language($language:AccountLanguage!){setAccountLanguage(language:$language)}',
      { language: next ? 'enUS' : 'zhCN' },
    )
    if (sessionStorage.cmsToken === token) english.value = result.setAccountLanguage === 'enUS'
  } catch {
    if (sessionStorage.cmsToken === token) languageError.value = true
  } finally {
    switching.value = false
  }
}
function usablePage(path: string) {
  if (path === '/~overview' || path === '/~permissions') return true
  const match = /^\/(\w+)(?:\/[\w-]+)?$/.exec(path)
  return !!match && resources.value.some((c) => c.name === match[1])
}
let savedPage = ''
let savingPage = Promise.resolve()
watch([() => route.path, loading], ([path, busy], _, cleanup) => {
  if (busy || !accountPreferences.value || !usablePage(path)) return
  const token = sessionStorage.cmsToken
  const timer = window.setTimeout(() => {
    // Keep writes ordered when the previous page is still being saved.
    savingPage = savingPage.then(async () => {
      if (sessionStorage.cmsToken !== token || path !== route.path || path === savedPage) return
      try {
        await request('mutation TrackPage($page:String!){setLastPage(lastPage:$page)}', {
          page: path,
        })
        if (sessionStorage.cmsToken === token) savedPage = path
      } catch {
        // Navigation remains available during a failed preference write.
      }
    })
  }, 250)
  cleanup(() => clearTimeout(timer))
})
async function init() {
  loading.value = true
  error.value = ''
  try {
    const token = sessionStorage.cmsToken
    const collections = await discover()
    if (token !== sessionStorage.cmsToken) return
    const preference = accountPreferences.value
      ? (await request(preferenceQuery)).accountPreferences
      : null
    if (token !== sessionStorage.cmsToken) return
    if (preference) english.value = preference.language === 'enUS'
    appearance.value = preference?.appearance ?? 'inherit'
    workspaceTheme.value = preference
    siteAppearance.value = preference?.defaultAppearance ?? 'auto'
    savedPage = preference?.lastPage ?? ''
    resources.value = collections
    login.value = false
    if (!route.params.resource && resources.value[0])
      await router.replace(usablePage(savedPage) ? savedPage : '/' + resources.value[0].name)
  } catch (e) {
    login.value = e instanceof Error && e.message === '401'
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
const project = ref<Row>()
watch(
  () => projectEnabled.value && !loading.value && !resources.value.length && !shareId.value,
  async (visible, _, cleanup) => {
    project.value = undefined
    if (!visible) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const data = await request(
        `query LoginProject { loginProjects { ${loginProjectFields.join(' ')} } }`,
        {},
        controller.signal,
        '',
      )
      if (!controller.signal.aborted) project.value = data.loginProjects[0]
    } catch {
      // The login form remains available without project settings.
    }
  },
)
const registrationOpen = ref(false)
const verifyEmail = ref(false)
watch([kind, registration], async ([mode, supported], _, cleanup) => {
  registrationOpen.value = false
  if (mode !== 'email' || !supported) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  try {
    const settings = await registrationSettings(false, controller.signal)
    if (controller.signal.aborted) return
    registrationOpen.value = settings?.enabled === 1
    verifyEmail.value = settings?.verifyEmail === 1
  } catch {
    // Registration settings must not block ordinary sign-in.
  }
})
function method(next: string) {
  kind.value = next
  for (const field of [lastName, firstName, otp, notice, password, token, error]) field.value = ''
}
async function signIn() {
  if (submitting.value) return
  submitting.value = true
  error.value = ''
  try {
    if (kind.value === 'register') {
      await request(
        'mutation SignUp($email:String!,$password:String!,$first:String,$last:String){registerUser(email:$email,password:$password,firstName:$first,lastName:$last)}',
        {
          email: token.value,
          password: password.value,
          first: firstName.value.trim() || undefined,
          last: lastName.value.trim() || undefined,
        },
      )
      method('email')
      notice.value = !verifyEmail.value
        ? tr(
            '若邮箱可注册，请使用刚设置的密码登录。',
            'If eligible, sign in with the password you just set.',
          )
        : tr(
            '若邮箱可注册，请在 15 分钟内打开邮件中的验证链接。',
            'If eligible, open the verification link in your email within 15 minutes.',
          )
      return
    }
    if (kind.value === 'verify') {
      await request(
        'mutation Verify($code:String!){registerUserVerify(code:$code)}',
        {
          code: token.value,
        },
        undefined,
        '',
      )
      method('email')
      notice.value = tr('邮箱已验证，请登录。', 'Email verified. Sign in.')
      return
    }
    if (kind.value === 'invite') {
      await request(
        'mutation Activate($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}',
        { code: token.value, password: password.value },
        undefined,
        '',
      )
      method('email')
      notice.value = tr('账号已激活，请登录。', 'Account activated. Sign in.')
      return
    }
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
      const doc = factors.value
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
    if (kind.value === 'invite') {
      error.value = tr('激活失败，请检查链接和密码。', 'Check the invitation link and password.')
      return
    }
    if (kind.value === 'verify') {
      method('email')
      error.value = tr(
        '验证链接无效或已过期，请重新注册。',
        'Invalid or expired link. Register again.',
      )
      return
    }
    if (kind.value === 'register') {
      error.value = tr('注册失败，请检查邮箱、姓名和密码。', 'Check your email, name and password.')
      return
    }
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
  if (confirmSignOut.value?.() === false) return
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
  workspaceTheme.value = undefined
  accountPreferences.value = languageError.value = false
  english.value = localStorage.cmsLanguage === 'en'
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
watch(
  () => route.query.folder,
  () => {
    nav.value = false
  },
)
const toast = useToast()
watch(resources, (items, _, cleanup) => {
  for (const source of items) {
    if (!source.watchMetadata) continue
    const stop = source.watchMetadata(() => {
      if (resources.value === items)
        toast.add({
          title: metadataFailure(source.name),
          color: 'warning',
        })
    })
    cleanup(stop)
  }
})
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
  if (shareId.value) return
  await init()
})
watch([() => route.path, loading], async ([, busy]) => {
  const target = route.params.resource
  if (busy || (target !== '~verify' && target !== '~invite')) return
  const code = route.params.id
  await router.replace('/')
  if (!code || !(target === '~invite' ? invitations.value : registration.value === 'verify')) return
  method(target === '~invite' ? 'invite' : 'verify')
  token.value = String(code)
  login.value = true
})
</script>
<template>
  <UApp :toaster="{ position: 'top-center', duration: 1400 }" :locale="english ? en : zh_cn">
    <ShareReader v-if="shareId" :id="shareId" :key="shareId" />
    <div v-else-if="loading" class="center">
      <UIcon name="i-lucide-loader-circle" class="animate-spin size-6" />
    </div>
    <div v-else-if="!login && !error && !resources.length && sessionTools" class="center">
      <div class="login">
        <p role="status">
          {{
            tr(
              '暂未分配内容权限，请联系管理员。',
              'No content access is assigned. Contact an administrator.',
            )
          }}
        </p>
        <UButton :disabled="switching" @click="switchLanguage">
          {{ english ? '简体中文' : 'English' }}
        </UButton>
        <UButton @click="signOut">{{ tr('切换账号', 'Switch account') }}</UButton>
      </div>
    </div>
    <div
      v-else-if="login || !resources.length"
      class="center login-page"
      :data-appearance="project?.defaultAppearance"
      :style="colors(project)"
      :class="{ 'login-split': project?.publicForeground || project?.publicBackground }">
      <Teleport v-if="project?.publicFavicon" to="head">
        <link rel="icon" :href="project.publicFavicon" />
      </Teleport>
      <form class="login" @submit.prevent="signIn">
        <div
          class="logo"
          :style="project?.projectColor ? { backgroundImage: 'none', backgroundColor: project.projectColor } : undefined">
          <img v-if="project?.projectLogo" :src="project.projectLogo" alt="" class="size-full rounded-[inherit] object-contain" />
          <UIcon v-else name="i-lucide-layers-3" />
        </div>
        <h1>{{ project?.name || tr('内容工作台', 'Content studio') }}</h1>
        <p v-if="project?.tagline" class="text-muted">{{ project.tagline }}</p>
        <p v-if="project?.publicNote" class="whitespace-pre-wrap">{{ project.publicNote }}</p>
        <div class="line" v-if="accountsEnabled">
          <UButton
            v-for="option in ['token', 'email']"
            :key="option"
            :variant="kind === option ? 'soft' : 'ghost'"
            :disabled="submitting"
            @click="method(option)">
            {{ option === 'token' ? tr('令牌', 'Token') : tr('邮箱登录', 'Email') }}
          </UButton>
        </div>
        <p v-if="notice" role="status">{{ notice }}</p>
        <p v-if="error" role="alert">{{ error }}</p>
        <p v-if="kind === 'verify'">
          {{ tr('仅在你本人发起注册时确认邮箱。', 'Confirm only if you requested this account.') }}
        </p>
        <p v-else-if="kind === 'invite'">
          {{ tr('设置密码以激活账号。', 'Set a password to activate your account.') }}
        </p>
        <input
          v-else
          :disabled="submitting"
          v-model.trim="token"
          required
          :type="['email', 'request', 'register'].includes(kind) ? 'email' : 'password'"
          :autocomplete="kind === 'email' ? 'username' : 'off'"
          :placeholder="
            kind === 'reset'
              ? tr('重置码', 'Reset code')
              : ['email', 'request', 'register'].includes(kind)
                ? tr('邮箱', 'Email')
                : tr('访问令牌', 'Access token')
          " />
        <div v-if="kind === 'register'" class="grid grid-cols-2 gap-2">
          <input
            v-model="lastName"
            class="min-w-0"
            :disabled="submitting"
            autocomplete="family-name"
            :placeholder="tr('姓（选填）', 'Last name (optional)')" />
          <input
            v-model="firstName"
            class="min-w-0"
            :disabled="submitting"
            autocomplete="given-name"
            :placeholder="tr('名（选填）', 'First name (optional)')" />
        </div>
        <input
          v-if="!['token', 'request', 'verify'].includes(kind)"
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
          v-if="registrationOpen && kind === 'email'"
          variant="link"
          :disabled="submitting"
          @click="method('register')">
          {{ tr('注册账号', 'Register') }}
        </UButton>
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
          <template v-if="kind === 'register'">
            {{
              !verifyEmail
                ? tr('创建账号', 'Create account')
                : tr('发送验证邮件', 'Send verification email')
            }}
          </template>
          <template v-else-if="kind === 'invite'">
            {{ tr('激活账号', 'Activate account') }}
          </template>
          <template v-else-if="kind === 'verify'">
            {{ tr('确认注册', 'Confirm registration') }}
          </template>
          <template v-else-if="kind === 'request'">{{ tr('发送重置码', 'Send code') }}</template>
          <template v-else-if="kind === 'reset'">{{ tr('重置密码', 'Reset password') }}</template>
          <template v-else>{{ tr('进入工作台', 'Sign in') }}</template>
        </UButton>
        <UButton
          color="neutral"
          variant="ghost"
          block
          :disabled="switching"
          @click="switchLanguage">
          {{ english ? '简体中文' : 'English' }}
        </UButton>
      </form>
      <div v-if="project?.publicForeground || project?.publicBackground" class="login-art" aria-hidden="true">
        <img v-if="project.publicBackground" class="absolute inset-0 size-full object-cover" :src="project.publicBackground" alt="" />
        <img v-if="project.publicForeground" class="relative max-h-3/4 max-w-3/4 object-contain" :src="project.publicForeground" alt="" />
      </div>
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
          <RouterLink to="/~permissions">
            <UIcon name="i-lucide-shield-check" />
            {{ tr('权限概览', 'Permissions') }}
          </RouterLink>
          <h3>{{ tr('内容集合', 'Collections') }}</h3>
          <template v-for="c in collections" :key="c.name">
            <RouterLink :to="'/' + c.name" :class="{ active: current === c }" @click="nav = false">
              <UIcon :name="icon(c)" />
              {{ label(c) }}
              <UIcon v-if="current === c" name="i-lucide-chevron-right" class="ml-auto size-4" />
            </RouterLink>
            <div v-if="current === c" id="collection-navigation" />
          </template>
        </nav>
        <div class="sidefooter">
          <label v-if="accountPreferences" class="flex items-center gap-3 px-3 py-2">
            <UIcon name="i-lucide-palette" />
            <select
              class="min-w-0 grow bg-transparent"
              :aria-label="tr('工作台外观', 'Workspace appearance')"
              :value="appearance"
              :disabled="savingAppearance"
              @change="setAppearance($event.target as HTMLSelectElement)">
              <option value="inherit">{{ tr('站点默认', 'Site default') }}</option>
              <option v-for="mode in ['auto', 'light', 'dark']" :key="mode" :value="mode">
                {{ display(mode, 'appearance') }}
              </option>
            </select>
          </label>
          <button :disabled="switching" @click="switchLanguage">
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
        <p v-if="languageError" role="alert" class="warning">
          {{ tr('语言保存失败，请重试。', 'Could not save language. Try again.') }}
        </p>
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
          <strong>
            {{
              current
                ? label(current)
                : access
                  ? tr('权限概览', 'Permissions')
                  : tr('数据概览', 'Overview')
            }}
          </strong>
          <div class="ml-auto flex items-center gap-3">
            <AiChat v-if="chatEnabled" ref="chat" :collections="readable" />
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
              :disabled="switching"
              @click="switchLanguage">
              {{ english ? '中文' : 'EN' }}
            </UButton>
          </div>
        </header>
        <AccessOverview v-if="access" :collections="resources" @refresh="init" />
        <ExtensionManager v-else-if="current?.canRead && current.extensionManager" :c="current" />
        <Insights
          v-else-if="current?.canRead && panels"
          :boards="current"
          :panels="panels"
          :collections="readable" />
        <Workspace
          v-else-if="current"
          @saved="refreshTheme"
          @review="chat?.review($event)"
          :key="current.name + current.canRead"
          :c="current"
          :all="readable" />
        <section v-else class="page">
          <h1>{{ tr('数据概览', 'Overview') }}</h1>
          <ServiceHealth v-if="healthEnabled" />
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
