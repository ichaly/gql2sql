<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { load, history, snapshot, preview, mutate, moduleName } from './api'
import type { Config, Lists, Resource, Table, State, Version } from './api'
import Relations from './Relations.vue'
import Settings from './Settings.vue'
import { useRouter, useRoute } from 'vue-router'
const router = useRouter(),
  route = useRoute()
const pages: Record<string, string> = {
  resources: '资源配置',
  settings: '引擎设置',
  history: '版本历史',
}
const tables = ref<Table[]>([]),
  state = ref<State>(),
  doc = ref<Config>({}),
  selected = ref(''),
  search = ref(''),
  section = ref('资源配置'),
  tab = ref('字段'),
  drawer = ref(false)
const busy = ref(false),
  error = ref(''),
  notice = ref(''),
  versions = ref<Version[]>([]),
  diff = ref<{ added: string[] | null; removed: string[] | null }>(),
  confirm = ref(false),
  restore = ref(''),
  historyEnd = ref(false)
const current = computed(() => tables.value.find((t) => t.name === selected.value)),
  resource = computed(() => doc.value.resources?.find((r) => r.table === selected.value))
const inspecting = ref<Version>()
const dirty = computed(
  () => !!state.value && JSON.stringify(doc.value) !== JSON.stringify(JSON.parse(state.value.document)),
)
const visible = computed(() =>
  tables.value.filter((t) => t.name.toLowerCase().includes(search.value.toLowerCase())),
)
const nav = [
  { name: '资源配置', icon: 'i-fluent-table-24-regular' },
  { name: '引擎设置', icon: 'i-fluent-settings-24-regular' },
  { name: '版本历史', icon: 'i-fluent-history-24-regular' },
]
const caps: Record<Lists, string> = {
  fields: '公开字段',
  writable: '可写字段',
  groups: '可分组字段',
  sums: '可求和字段',
  operations: '开放操作',
  loaders: '计算字段绑定',
}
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
  doc.value.resources = [...(doc.value.resources ?? []).filter((r) => r.table !== selected.value), next]
}
function hidden(key: string) {
  return doc.value.exclude?.includes(key) ?? false
}
function toggle(key: string) {
  const e = doc.value.exclude ?? []
  doc.value.exclude = hidden(key) ? e.filter((x) => x !== key) : [...e, key]
}
async function listHistory(more = false) {
  const page = (await history(more ? versions.value.at(-1)?.revision : undefined)).engineConfigHistory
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
    let rev = state.value!.revision
    if (!restore.value && (dirty.value || state.value!.kind !== 'draft'))
      rev = (await mutate('saveEngineConfigDraft', rev, { document: doc.value })).saveEngineConfigDraft
        .revision
    await mutate(restore.value ? 'restoreEngineConfig' : 'publishEngineConfig', rev, {
      sourceRevision: restore.value || rev,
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
  <div class="shell">
    <header>
      <div class="brand"><span class="logo">g</span> gql2sql</div>
      <span class="brand-caption">配置控制台</span><span class="module">{{ moduleName }}</span>
    </header>
    <div class="layout">
      <aside :class="{ open: drawer }">
        <nav>
          <button
            v-for="n in nav"
            :key="n.name"
            :class="{ active: section === n.name }"
            @click="navigate(n.name)"
          >
            <i :class="n.icon" />{{ n.name }}
          </button>
        </nav>
        <template v-if="section === '资源配置'"
          ><div class="rail-title">
            数据表 <span>{{ tables.length }}</span>
          </div>
          <input class="search" aria-label="筛选数据表" placeholder="筛选数据表" v-model="search" />
          <button
            v-for="t in visible"
            :key="t.name"
            class="table-link"
            :class="{ selected: selected === t.name }"
            @click="pick(t.name)"
          >
            <i class="i-fluent-table-simple-24-regular" />{{ t.name
            }}<small v-if="hidden(t.name)">隐藏</small>
          </button></template
        >
      </aside>
      <main>
        <div class="mobile-menu"><q-btn flat label="导航与数据表" @click="drawer = !drawer" /></div>
        <div class="heading">
          <div>
            <div class="crumb">{{ moduleName }} / {{ section }}</div>
            <h1>{{ section === '资源配置' ? selected || '数据表' : section }}</h1>
          </div>
          <div class="status" v-if="state">
            已加载 v{{ state.loadedRevision || '—' }} · 已发布 v{{ state.publishedRevision }}
          </div>
        </div>
        <div v-if="error" role="alert" class="alert">
          {{ error }} <button @click="run(reload)">重新载入</button>
        </div>
        <p class="notice" role="status" v-if="notice">{{ notice }}</p>
        <template v-if="section === '资源配置' && current">
          <div class="panel">
            <div class="tabs">
              <button
                v-for="s in ['字段', '关系', '资源规则']"
                :class="{ on: tab === s }"
                @click="tab = s"
              >
                {{ s }}
              </button>
            </div>
            <template v-if="tab === '字段'"
              ><div class="section-head">
                <h2>字段可见性</h2>
                <label class="check"
                  ><input
                    type="checkbox"
                    :disabled="locked(selected)"
                    :checked="hidden(selected) || locked(selected)"
                    @change="toggle(selected)"
                  />隐藏整表</label
                >
              </div>
              <table>
                <thead>
                  <tr>
                    <th>字段名</th>
                    <th>数据库类型</th>
                    <th>当前状态</th>
                    <th>隐藏</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="c in current.columns" :key="c.name">
                    <td>
                      <strong>{{ c.name }}</strong> <small v-if="c.primary">主键</small>
                    </td>
                    <td>{{ c.type }}</td>
                    <td>
                      <small>{{
                        locked(selected + '.' + c.name)
                          ? '宿主锁定'
                          : effective?.fields?.includes(c.name)
                            ? '已公开'
                            : '未公开'
                      }}</small>
                    </td>
                    <td>
                      <input
                        type="checkbox"
                        :aria-label="'隐藏 ' + c.name"
                        :checked="hidden(selected + '.' + c.name) || locked(selected + '.' + c.name)"
                        :disabled="hidden(selected) || locked(selected + '.' + c.name)"
                        @change="toggle(selected + '.' + c.name)"
                      />
                    </td>
                  </tr>
                </tbody></table
            ></template>
            <Relations
              v-if="tab === '关系'"
              :key="selected"
              :config="doc"
              :table="current"
              :tables="tables"
              :resource="resource"
              @resource="patch"
              @many="doc.many = $event"
            />
            <div class="form-grid" v-if="tab === '资源规则'">
              <label
                >资源名称<input
                  :value="resource?.name"
                  placeholder="自动命名"
                  @change="patch({ name: ($event.target as HTMLInputElement).value })"
              /></label>
              <label
                >租户列<select
                  :value="resource?.tenant ?? ''"
                  @change="patch({ tenant: ($event.target as HTMLSelectElement).value })"
                >
                  <option value="">跟随推断</option>
                  <option v-for="c in current.columns">{{ c.name }}</option>
                </select></label
              >
              <label v-for="(label, k) in caps" :key="k"
                >{{ label
                }}<select
                  :value="Array.isArray(resource?.[k]) ? 'custom' : 'auto'"
                  @change="
                    patch({
                      [k]: ($event.target as HTMLSelectElement).value === 'auto' ? undefined : [],
                    })
                  "
                >
                  <option value="auto">继承</option>
                  <option value="custom">指定范围</option>
                </select>
                <q-select
                  v-if="Array.isArray(resource?.[k])"
                  outlined
                  dense
                  multiple
                  use-chips
                  use-input
                  new-value-mode="add-unique"
                  :model-value="resource?.[k]"
                  :options="
                    k === 'operations'
                      ? ['get', 'list', 'count', 'stats', 'create', 'update', 'delete']
                      : k === 'loaders'
                        ? current.loaders
                        : current.columns.map((c) => c.name)
                  "
                  @update:model-value="patch({ [k]: $event })"
              /></label>
            </div></div
        ></template>
        <Settings
          v-if="section === '引擎设置' && state"
          :doc="doc"
          :tables="tables.map((t) => t.name)"
          :bindings="state.bindings"
          @patch="Object.assign(doc, $event)"
          @replace="doc = $event"
        />
        <section v-if="section === '版本历史'" class="panel">
          <h2>版本历史</h2>
          <p v-if="!versions.length">尚无保存记录。</p>
          <div class="entry" v-for="v in versions" :key="v.revision">
            <span
              ><b>v{{ v.revision }}</b> · {{ v.kind === 'publish' ? '发布' : '草稿' }}<br /><small
                >{{ v.actor }} · {{ v.createdAt }}</small
              ></span
            ><button @click="inspect(v.revision)">查看配置</button
            ><q-btn
              v-if="v.kind === 'publish'"
              flat
              color="primary"
              label="回滚到此版"
              @click="review(v.revision)"
            />
          </div>
          <q-btn v-if="!historyEnd" flat label="加载更多" @click="run(() => listHistory(true))" />
        </section>
        <footer v-if="state && section !== '版本历史'">
          <span>{{ dirty ? '有未保存的修改' : '编辑版本 v' + state.revision }}</span
          ><q-btn flat color="primary" label="保存草稿" :disable="busy || !dirty" @click="save" /><q-btn
            unelevated
            color="primary"
            label="预览发布"
            :disable="busy"
            @click="review()"
          />
        </footer>
      </main>
    </div>
  </div>
  <q-dialog :model-value="!!inspecting" @hide="inspecting = undefined"
    ><q-card class="dialog"
      ><h2>版本 v{{ inspecting?.revision }}</h2>
      <pre>{{ JSON.stringify(JSON.parse(inspecting?.document ?? '{}'), null, 2) }}</pre>
      <div class="actions"><q-btn flat label="关闭" v-close-popup /></div></q-card
  ></q-dialog>
  <q-dialog v-model="confirm"
    ><q-card class="dialog"
      ><h2>{{ restore ? '预览回滚' : '预览发布' }}</h2>
      <template v-for="k in ['added', 'removed'] as const"
        ><h3>{{ k === 'added' ? '新增字段' : '移除字段' }}</h3>
        <div class="changes">{{ diff?.[k]?.join('，') || '无' }}</div></template
      >
      <p v-if="error" role="alert" class="alert">{{ error }}</p>
      <div class="actions">
        <q-btn flat label="取消" v-close-popup /><q-btn
          unelevated
          color="primary"
          label="确认发布"
          :loading="busy"
          @click="publish"
        /></div></q-card
  ></q-dialog>
</template>
