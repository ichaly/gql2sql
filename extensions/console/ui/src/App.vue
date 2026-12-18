<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, ref, watch } from 'vue'
import { load, history, snapshot, preview, mutate, moduleName } from './api'
import DocumentSignatures from './components/DocumentSignatures.vue'
import type { Config, ConfigEvent, Diff, Resource, Table, State, Version } from './api'
import { tableScope } from './tableScope'
import FieldIcon from './components/FieldIcon.vue'
import ConsoleNav from './components/ConsoleNav.vue'
import { zh_cn } from '@nuxt/ui/locale'
import logo from '../../../../public/gql2sql.svg?no-inline'

import { useRouter, useRoute } from 'vue-router'
const favicon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
if (favicon) favicon.href = logo

const Relations = defineAsyncComponent(() => import('./components/Relations.vue'))
const Settings = defineAsyncComponent(() => import('./components/Settings.vue'))
const ResourceRules = defineAsyncComponent(() => import('./components/ResourceRules.vue'))
const router = useRouter(),
  route = useRoute()
const resourceTabs = [
  { icon: 'i-lucide-columns-3', label: '字段', value: '字段', slot: 'fields' },
  { icon: 'i-lucide-workflow', label: '关系', value: '关系', slot: 'relations' },
  { icon: 'i-lucide-list-filter', label: '规则', value: '规则', slot: 'rules' },
]
const pages: Record<string, string> = {
  resources: '资源配置',
  settings: '引擎设置',
  history: '版本历史',
}
const tables = ref<Table[]>([]),
  state = ref<State>(),
  doc = ref<Config>({}),
  selected = ref(''),
  section = ref('资源配置'),
  tab = ref('字段'),
  drawer = ref(false)
const busy = ref(false),
  error = ref(''),
  notice = ref(''),
  versions = ref<Version[]>([]),
  events = ref<ConfigEvent[]>([]),
  diff = ref<Diff>(),
  confirm = ref(false),
  restore = ref(''),
  historyEnd = ref(false)
const current = computed(() => tables.value.find((t) => t.name === selected.value)),
  resource = computed(() => doc.value.resources?.find((r) => r.table === selected.value))
const inspecting = ref<Version>()
const dirty = computed(
  () =>
    !!state.value && JSON.stringify(doc.value) !== JSON.stringify(JSON.parse(state.value.document)),
)
const selectableTables = computed(() =>
  tables.value
    .filter((t) => !t.locked && !state.value?.locked?.includes(t.name))
    .map((t) => t.name),
)
const scope = computed(() => tableScope(doc.value, selectableTables.value))
const navigation = computed(() => ({
  tables: tables.value,
  selected: selected.value,
  section: section.value,
  exclude: scope.value.hidden,
}))
const fieldColumns = [
  { accessorKey: 'name', header: '字段名' },
  { accessorKey: 'type', header: '数据库类型' },
  { id: 'status', header: '当前状态' },
  { id: 'hidden', header: '隐藏', meta: { class: { th: 'text-center px-2', td: 'px-2' } } },
]
async function run(work: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await work()
  } catch (e) {
    error.value = String((e as Error).message)
  } finally {
    busy.value = false
  }
}
async function reload() {
  const data = await load()
  state.value = data.engineConfig
  doc.value = JSON.parse(data.engineConfig.document)
  tables.value = data.engineCatalog
  selected.value ||= tables.value[0]?.name ?? ''
  applyRoute()
}
function applyRoute() {
  section.value = pages[String(route.params.page || 'resources')] ?? '资源配置'
  if (tables.value.some((t) => t.name === route.params.table))
    selected.value = String(route.params.table)
}
watch(
  () => route.fullPath,
  () => {
    applyRoute()
    if (section.value === '版本历史') void run(() => listHistory())
  },
)
async function inspect(v: string) {
  await run(async () => {
    inspecting.value = await snapshot(v)
  })
}
function pick(name: string) {
  selected.value = name
  drawer.value = false
  tab.value = '字段'
  void router.push('/resources/' + encodeURIComponent(name))
}
const effective = computed(() => state.value?.resources?.find((r) => r.table === selected.value))
function locked(key: string) {
  return (
    current.value?.locked ||
    state.value?.locked?.includes(key) ||
    state.value?.locked?.includes(selected.value) ||
    current.value?.lockedFields?.some((f) => key === selected.value + '.' + f)
  )
}

function patch(value: Partial<Resource>) {
  const next = { ...resource.value, table: selected.value, ...value }
  doc.value.resources = [
    ...(doc.value.resources ?? []).filter((r) => r.table !== selected.value),
    next,
  ]
}
function hidden(key: string) {
  return doc.value.exclude?.includes(key) ?? false
}
function toggle(key: string) {
  const e = doc.value.exclude ?? []
  doc.value.exclude = hidden(key) ? e.filter((x) => x !== key) : [...e, key]
}
const eventLabels = {
  previewEngineConfig: '预览',
  saveEngineConfigDraft: '保存草稿',
  publishEngineConfig: '发布',
  restoreEngineConfig: '回滚',
}
async function listHistory(more = false) {
  const { engineConfigHistory: page, engineConfigEvents } = await history(
    more ? versions.value.at(-1)?.revision : undefined,
  )
  events.value = engineConfigEvents
  versions.value = more ? [...versions.value, ...page] : page
  historyEnd.value = page.length < 20
}
async function navigate(name: string) {
  drawer.value = false
  await router.push('/' + Object.keys(pages).find((k) => pages[k] === name))
}
async function save() {
  await run(async () => {
    await mutate('saveEngineConfigDraft', state.value!.revision, { document: doc.value })
    await reload()
    notice.value = '草稿已保存'
  })
}
async function review(revision = '') {
  await run(async () => {
    restore.value = revision
    const candidate = revision ? JSON.parse((await snapshot(revision)).document) : doc.value
    diff.value = (await preview(candidate)).previewEngineConfig
    confirm.value = true
  })
}
async function publish() {
  await run(async () => {
    const review = diff.value
    if (!review || Date.parse(review.expiresAt) <= Date.now())
      throw new Error('预览已过期，请取消后重新预览。')
    let rev = state.value!.revision
    if (!restore.value && (dirty.value || state.value!.kind !== 'draft')) {
      const { saveEngineConfigDraft: draft } = await mutate('saveEngineConfigDraft', rev, {
        document: doc.value,
      })
      rev = draft.revision
      Object.assign(state.value!, { revision: rev, kind: draft.kind, document: draft.document })
      doc.value = JSON.parse(draft.document)
    }
    await mutate(restore.value ? 'restoreEngineConfig' : 'publishEngineConfig', rev, {
      sourceRevision: restore.value || rev,
      previewId: review.previewId,
    })
    confirm.value = false
    await reload()
    if (section.value === '版本历史') await listHistory()
    notice.value = '配置已发布'
  })
}
onMounted(() =>
  run(async () => {
    await router.isReady()
    await reload()
    if (section.value === '版本历史') await listHistory()
  }),
)
</script>
<template>
  <UApp :locale="zh_cn" :toaster="null">
    <div class="shell">
      <header>
        <UButton
          class="mobile-menu"
          color="neutral"
          variant="ghost"
          aria-label="导航与数据表"
          icon="i-lucide-menu"
          @click="drawer = true" />
        <div class="brand">
          <img class="brand-icon" :src="logo" alt="" />
          GQL2SQL
        </div>
        <span class="brand-caption">配置控制台</span>
        <span class="module">
          <UIcon name="i-lucide-database" class="size-4 shrink-0" />
          {{ moduleName }}
        </span>
      </header>
      <UDashboardGroup
        class="layout static inset-auto overflow-visible"
        unit="px"
        storage="local"
        storage-key="gql2sql-console">
        <UDashboardSidebar
          id="tables"
          class="rail min-h-0 max-w-[50%]"
          :default-size="240"
          :min-size="180"
          :max-size="720"
          resizable
          :ui="{ body: 'px-3 py-5 scroll-py-2', handle: 'rail-handle' }">
          <ConsoleNav v-bind="navigation" @pick="pick" @navigate="navigate" />
        </UDashboardSidebar>
        <USlideover
          v-model:open="drawer"
          side="left"
          title="导航与数据表"
          :ui="{ content: 'max-w-80' }">
          <template #body>
            <ConsoleNav v-bind="navigation" @pick="pick" @navigate="navigate" />
          </template>
        </USlideover>
        <main>
          <div class="heading">
            <div class="min-w-0">
              <div class="crumb" v-if="section === '资源配置'">
                资源配置
                <UIcon name="i-lucide-chevron-right" />
                数据表
                <UBadge v-if="current?.viewKey != null" variant="subtle" color="neutral">
                  只读视图 · {{ current.viewKey || '无唯一键' }}
                </UBadge>
              </div>
              <h1>{{ section === '资源配置' ? selected || '数据表' : section }}</h1>
              <p
                v-if="section === '资源配置' && current?.estimatedRows != null"
                class="catalog-comment">
                约 {{ current.estimatedRows }} 行
              </p>
              <p v-if="section === '资源配置' && scope.hidden.includes(selected)" class="muted">
                此表已隐藏，请在引擎设置中调整。
              </p>
              <p v-if="section === '资源配置' && current?.comment" class="catalog-comment">
                {{ current.comment }}
              </p>
            </div>
            <div class="status" v-if="state">
              <span>已加载 {{ state.loadedRevision ? 'v' + state.loadedRevision : '—' }}</span>
              <span>已发布 v{{ state.publishedRevision }}</span>
            </div>
          </div>
          <div v-if="error" role="alert" class="alert">
            {{ error }}
            <UButton variant="ghost" label="重新载入" @click="run(reload)" />
          </div>
          <div role="status">
            <p v-if="notice" class="notice">{{ notice }}</p>
            <p v-else-if="busy && !state" class="muted">正在加载配置…</p>
          </div>
          <p v-if="state && !current && section === '资源配置'" class="panel">
            未发现数据表，请检查引擎设置中的表发现模式。
          </p>
          <template v-if="section === '资源配置' && current">
            <div class="panel">
              <UTabs
                v-model="tab"
                variant="link"
                :items="resourceTabs"
                :ui="{ trigger: 'flex-none', content: 'pt-3' }">
                <template #fields>
                  <UTable
                    class="fields rounded-t-md"
                    :data="current.columns"
                    :columns="fieldColumns">
                    <template #name-cell="{ row }">
                      <span class="flex items-center gap-2">
                        <FieldIcon :column="row.original" />
                        <span class="min-w-0">
                          <code class="field-name">{{ row.original.name }}</code>
                          <code class="compact-type muted">{{ row.original.type }}</code>
                          <span v-if="row.original.comment" class="catalog-comment">
                            {{ row.original.comment }}
                          </span>
                        </span>
                      </span>
                    </template>
                    <template #type-cell="{ row }">
                      <code class="field-type">{{ row.original.type }}</code>
                    </template>
                    <template #status-cell="{ row }">
                      <span v-if="locked(selected + '.' + row.original.name)" class="field-status">
                        <UIcon name="i-lucide-lock-keyhole" aria-hidden="true" class="size-3.5" />
                        宿主锁定
                      </span>
                      <span
                        v-else-if="effective?.fields?.includes(row.original.name)"
                        class="field-status public">
                        已公开
                      </span>
                      <span v-else class="field-status private">未公开</span>
                    </template>
                    <template #hidden-cell="{ row }">
                      <USwitch
                        class="justify-center"
                        size="sm"
                        :aria-label="'隐藏 ' + row.original.name"
                        :model-value="
                          !!(
                            hidden(selected + '.' + row.original.name) ||
                            locked(selected + '.' + row.original.name)
                          )
                        "
                        :disabled="
                          !!(
                            scope.hidden.includes(selected) ||
                            current.viewKey === row.original.name ||
                            locked(selected + '.' + row.original.name)
                          )
                        "
                        @update:model-value="toggle(selected + '.' + row.original.name)" />
                    </template>
                  </UTable>
                </template>
                <template #relations>
                  <Relations
                    :key="selected"
                    :config="doc"
                    :table="current"
                    :tables="tables"
                    :resource="resource"
                    @resource="patch"
                    @many="doc.many = $event" />
                </template>
                <template #rules>
                  <ResourceRules :current="current" :resource="resource" @patch="patch" />
                </template>
              </UTabs>
            </div>
          </template>
          <Settings
            v-if="section === '引擎设置' && state"
            :doc="doc"
            :tables="selectableTables"
            :scope="scope"
            :bindings="state.bindings"
            :loaded-sources="state.loadedSources"
            :loaded-documents="state.loadedDocuments"
            :host-read-only="state.hostReadOnly"
            @patch="Object.assign(doc, $event)"
            @replace="doc = $event" />
          <section v-if="section === '版本历史'" class="panel">
            <div class="flex items-center justify-between">
              <h2>版本历史</h2>
              <UButton
                variant="ghost"
                label="刷新记录"
                :loading="busy"
                @click="run(() => listHistory())" />
            </div>
            <details class="mb-4">
              <summary class="cursor-pointer">本实例最近操作 · {{ events.length }}</summary>
              <p v-if="!events.length">暂无操作记录。</p>
              <div v-for="(event, i) in events" :key="i" class="entry">
                <span>
                  <b>{{ eventLabels[event.operation] }}</b>
                  <template v-if="event.revision">· v{{ event.revision }}</template>
                  <br />
                  <small>{{ event.createdAt }}</small>
                </span>
                <span v-if="event.errorCount" class="text-error">
                  失败 · {{ event.errorCount }} 个错误
                </span>
                <span v-else>成功 · {{ event.changeCount }} 项配置变化</span>
              </div>
            </details>
            <div v-if="!versions.length && !error" class="empty" role="status">
              <UIcon name="i-lucide-history" class="size-8 text-muted" />
              <h2>{{ busy ? '正在加载版本…' : '暂无版本记录' }}</h2>
              <p v-if="!busy">保存草稿或发布配置后，可在这里查看记录。</p>
            </div>
            <div class="entry" v-for="v in versions" :key="v.revision">
              <span>
                <b>v{{ v.revision }}</b>
                · {{ v.kind === 'publish' ? '发布' : '草稿' }}
                <br />
                <small>{{ v.actor }} · {{ v.createdAt }}</small>
              </span>
              <div class="action-bar ms-auto">
                <UButton
                  variant="outline"
                  color="neutral"
                  icon="i-lucide-file-code-2"
                  label="查看配置"
                  @click="inspect(v.revision)" />
                <UButton
                  v-if="v.kind === 'publish'"
                  variant="outline"
                  color="neutral"
                  icon="i-lucide-history"
                  label="回滚到此版"
                  @click="review(v.revision)" />
              </div>
            </div>
            <div v-if="!historyEnd" class="action-bar mt-4">
              <UButton
                variant="outline"
                color="neutral"
                label="加载更多"
                @click="run(() => listHistory(true))" />
            </div>
          </section>
          <footer v-if="state && section !== '版本历史'">
            <span role="status" :class="{ dirty }">
              <UIcon :name="dirty ? 'i-lucide-pencil-line' : 'i-lucide-git-branch'" />
              {{ dirty ? '有未保存的修改' : '编辑版本 v' + state.revision }}
            </span>
            <UButton
              variant="outline"
              color="neutral"
              icon="i-lucide-save"
              label="保存草稿"
              :disabled="busy || !dirty"
              @click="save" />
            <UButton
              variant="solid"
              color="primary"
              icon="i-lucide-eye"
              label="预览发布"
              :disabled="busy"
              @click="review()" />
          </footer>
        </main>
      </UDashboardGroup>
    </div>
    <UModal
      :open="!!inspecting"
      :title="'版本 v' + inspecting?.revision"
      @update:open="$event || (inspecting = undefined)">
      <template #body>
        <pre class="snapshot">{{
          JSON.stringify(JSON.parse(inspecting?.document ?? '{}'), null, 2)
        }}</pre>
      </template>
      <template #footer>
        <div class="action-bar ms-auto">
          <UButton color="neutral" variant="ghost" label="关闭" @click="inspecting = undefined" />
        </div>
      </template>
    </UModal>
    <UModal v-model:open="confirm" :title="restore ? '预览回滚' : '预览发布'">
      <template #body>
        <UTooltip v-if="diff" :text="diff.catalogRevision">
          <p class="text-sm text-muted">
            目录 {{ diff.catalogRevision.slice(0, 12) }} · 预览有效至
            {{ new Date(diff.expiresAt).toLocaleTimeString() }}
          </p>
        </UTooltip>
        <section v-for="k in ['added', 'removed'] as const" :key="k" class="diff-section">
          <h3>{{ k === 'added' ? '新增字段和参数' : '移除字段和参数' }}</h3>
          <ul v-if="diff?.[k]?.length" class="changes">
            <li v-for="field in diff[k]" :key="field">{{ field }}</li>
          </ul>
          <p v-else>无</p>
        </section>
        <section v-for="k in ['addedDocuments', 'removedDocuments'] as const" :key="k">
          <template v-if="diff?.[k].length">
            <h3>{{ k === 'addedDocuments' ? '白名单新增条目' : '白名单移除条目' }}</h3>
            <DocumentSignatures :documents="diff[k]" />
          </template>
        </section>
        <p v-if="error" role="alert" class="alert">{{ error }}</p>
      </template>
      <template #footer>
        <div class="action-bar ms-auto">
          <UButton variant="ghost" color="neutral" label="取消" @click="confirm = false" />
          <UButton :label="restore ? '确认回滚' : '确认发布'" :loading="busy" @click="publish" />
        </div>
      </template>
    </UModal>
  </UApp>
</template>
