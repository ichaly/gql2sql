<script setup lang="ts">
import { useToast } from '@nuxt/ui/composables'
import { computed, ref, watch, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Papa from 'papaparse'
import {
  request,
  change,
  listOperation,
  projection,
  watchRows,
  type Collection,
  type Membership,
  type Row,
  type Field,
} from './api'
import { tr, label, display, message } from './locale'
import { convert, condition, options, csvRows, choiceLimit, type ChoicePage } from './data'
import HistoryPanel from './HistoryPanel.vue'
import RelationInput from './RelationInput.vue'
import FieldInput from './FieldInput.vue'
const { c, all } = defineProps<{ c: Collection; all: Collection[] }>()
const router = useRouter(),
  route = useRoute(),
  toast = useToast()
const items = ref<Row[]>([]),
  selected = ref<Row[]>([]),
  choices = ref<Record<string, ChoicePage>>({})
const total = ref(0),
  page = ref(1),
  size = ref(10),
  search = ref(''),
  term = ref('')
const sort = ref(c.key),
  direction = ref('desc'),
  loading = ref(false),
  saving = ref(false),
  error = ref(''),
  live = ref(false)
const dialog = ref(''),
  edit = ref<Row>({}),
  snapshot = ref<Row>({}),
  formError = ref(''),
  stale = ref(false)
const files = ref<HTMLInputElement>(),
  bulkField = ref(''),
  bulkValue = ref<any>(null),
  viewName = ref(''),
  filters = ref<Row[]>([]),
  combine = ref('and')
const storage = 'cms:' + c.name
const visible = ref<string[]>(
  JSON.parse(sessionStorage.getItem(storage + ':columns') || 'null') ||
    c.fields
      .filter((f) => !['textarea', 'image'].includes(f.control) && f.name !== c.key)
      .slice(0, 6)
      .map((f) => f.name),
)
const views = ref<Record<string, Row>>(
  JSON.parse(sessionStorage.getItem(storage + ':views') || '{}'),
)
const layout = ref(c.fields.some((f) => f.control === 'image') ? 'cards' : 'list')
const group =
  c.fields.find((f) => f.name === c.publishField) ?? c.fields.find((f) => f.options?.length)
const lanes = computed(() => {
  if (layout.value !== 'board' || !group) return [{ name: '', rows: items.value }]
  const buckets = new Map<string, Row[]>(group.options?.map((v) => [v, []]))
  for (const row of items.value) {
    const v = String(row[group.name] ?? '')
    if (!buckets.has(v)) buckets.set(v, [])
    buckets.get(v)!.push(row)
  }
  return Array.from(buckets, ([name, rows]) => ({ name, rows }))
})
const fields = computed(() => c.fields.filter((f) => visible.value.includes(f.name)))
const writable = c.fields.filter((f) => f.writable)
const history = all.find(
  (t) => t.name === c.history && t.fields.some((f) => f.name === c.historyKey),
)
const dirty = computed(() => writable.some((f) => edit.value[f.name] !== snapshot.value[f.name]))
const searchFields = c.fields.filter(
  (f) => f.operators.includes('contains') && !['image', 'textarea'].includes(f.control),
)
const bulk = computed(() => writable.find((f) => f.name === bulkField.value))
const pages = computed(() => Math.max(1, Math.ceil(total.value / size.value)))
const creating = computed(() => route.params.id === '~new')
const editing = computed(() => dialog.value === 'editor')
const inputFields = computed(() => c.fields.filter((f) => (creating.value ? f.creatable : true)))
const title = (row: Row) => row[c.display] ?? row[c.key]
const target = (f: Field) => all.find((r) => r.name === f.target)
function show(row: Row, f: Field) {
  const dest = target(f)
  const v = dest ? row[f.relation]?.[dest.display] : row[f.name]
  if (v == null) return '—'
  return typeof v === 'object'
    ? JSON.stringify(v)
    : f.options?.length || f.type === 'Boolean' || f.name === 'event'
      ? display(v)
      : String(v)
}
const getField = (name: string) => c.fields.find((f) => f.name === name)!
function operators(f: Field) {
  return f.operators.filter((op) => !['in', 'notIn'].includes(op))
}
function operatorLabel(op: string) {
  return (
    {
      eq: '=',
      neq: '≠',
      gt: '>',
      gte: '≥',
      lt: '<',
      lte: '≤',
      contains: tr('包含', 'Contains'),
      like: tr('匹配模式', 'Like'),
      isNull: tr('为空', 'Is null'),
    } as Row
  )[op]
}
const where = computed(() => {
  const list: Row[] = []
  if (term.value && searchFields.length)
    list.push({ or: searchFields.map((f) => ({ [f.name]: { contains: term.value } })) })
  const rules = filters.value
    .filter((f) => f.op === 'isNull' || (f.value != null && f.value !== ''))
    .map((f) => ({
      [f.key]: { [f.op]: f.op === 'isNull' ? true : convert(getField(f.key), f.value) },
    }))
  if (rules.length) list.push({ [combine.value]: rules })
  return list.length ? { and: list } : undefined
})
const by = computed(() => {
  const field = getField(sort.value)
  const related = target(field)
  if (related?.fields.some((f) => f.name === related.display && f.sortable)) {
    return [{ [field.relation]: { [related.display]: direction.value } }]
  }
  return [{ [sort.value]: direction.value }]
})
let seq = 0,
  stop: undefined | (() => void),
  timer: number,
  openSeq = 0
const listSelection = computed(() =>
  projection(
    {
      ...c,
      fields: c.fields.filter(
        (f) =>
          visible.value.includes(f.name) ||
          (layout.value !== 'list' && f.control === 'image') ||
          (layout.value === 'board' && group?.name === f.name),
      ),
    },
    all,
    layout.value !== 'list' || fields.value.some((f) => ['image', 'textarea'].includes(f.control)),
  ),
)
function fail(e: unknown) {
  if (dialog.value) formError.value = message(e)
  else error.value = message(e)
}
function setRows(rows: Row[]) {
  if (editing.value && !creating.value) {
    const row = rows.find((r) => r[c.key] === snapshot.value[c.key])
    if (
      row &&
      Object.keys(row).some(
        (k) => (row[k] === null || typeof row[k] !== 'object') && row[k] !== snapshot.value[k],
      )
    )
      stale.value = true
  }
  items.value = rows
  selected.value = []
}
async function refresh() {
  const n = ++seq
  stop?.()
  live.value = false
  loading.value = true
  error.value = ''
  const vars = {
    where: where.value,
    by: by.value,
    limit: size.value,
    offset: (page.value - 1) * size.value,
  }
  // A subscription includes the first page. Fetch only the missing count on full pages.
  const doc = listOperation(c, listSelection.value, c.live)
  let frame = 0
  async function accept(rows: Row[], count?: string) {
    if (n !== seq) return
    const current = ++frame
    if (!rows.length && vars.offset) {
      page.value--
      return
    }
    const full = rows.length === vars.limit
    try {
      if (full && c.count && count == null) {
        const data = await request(
          `query Count($where:${c.args.where}){total:${c.name}(where:$where){countRows}}`,
          { where: vars.where },
        )
        if (n !== seq || current !== frame) return
        count = data.total[0].countRows
      }
      total.value = Number(count ?? vars.offset + rows.length + Number(full))
      setRows(rows)
      loading.value = false
      live.value = c.live
    } catch (e) {
      if (current === frame) failed(e)
    }
  }
  function failed(e: unknown) {
    if (n !== seq) return
    frame++
    live.value = false
    loading.value = false
    fail(e)
  }
  if (c.live) {
    stop = watchRows(doc, vars, accept, () => failed(Error('connection')))
    return
  }
  try {
    const data = await request(doc, vars)
    await accept(data.rows, data.total?.[0]?.countRows)
  } catch (e) {
    failed(e)
  }
}
watch(search, (v) => {
  clearTimeout(timer)
  timer = window.setTimeout(() => (term.value = v.trim()), 230)
})
watch([where, size, by], () => (page.value = 1))
watch([where, size, by, page, listSelection], refresh, { immediate: true })
watch(visible, (v) => sessionStorage.setItem(storage + ':columns', JSON.stringify(v)), {
  deep: true,
})
onUnmounted(() => {
  ++seq
  ++openSeq
  stop?.()
  clearTimeout(timer)
})
function order(f: Field) {
  if (!f.sortable) return
  direction.value = sort.value === f.name && direction.value === 'asc' ? 'desc' : 'asc'
  sort.value = f.name
}
function open(id: string) {
  router.push('/' + c.name + '/' + encodeURIComponent(id))
}
function close() {
  if (saving.value) return
  if (route.params.id) router.replace('/' + c.name)
  dialog.value = ''
  formError.value = ''
}
async function loadEditor(id: string) {
  const n = ++openSeq
  if (!id) {
    dialog.value = ''
    return
  }
  stale.value = false
  formError.value = ''
  error.value = ''
  dialog.value = 'loading'
  try {
    const isNew = id === '~new'
    const detail = isNew
      ? null
      : await request(
          `query Detail($id:ID!){rows:${c.name}(${c.lookup ? 'id:$id' : 'where:{' + c.key + ':{eq:$id}}'}){${projection(c, all, true)}}}`,
          { id },
        )
    if (n !== openSeq) return
    if (!isNew && !detail?.rows?.length) {
      close()
      error.value = tr('记录不存在或不可访问。', 'Record not available.')
      return
    }
    snapshot.value = detail?.rows?.[0] || {}
    edit.value = { ...snapshot.value }
    for (const f of c.fields)
      if (f.type === 'JSON' && edit.value[f.name] != null)
        edit.value[f.name] = JSON.stringify(edit.value[f.name], null, 2)
    choices.value = await options(c, all)
    if (n === openSeq) dialog.value = 'editor'
  } catch (e) {
    if (n === openSeq) {
      close()
      fail(e)
    }
  }
}
watch(() => String(route.params.id || ''), loadEditor, { immediate: true })
async function perform(run: () => Promise<unknown>) {
  if (saving.value) return
  saving.value = true
  formError.value = ''
  try {
    await run()
    saving.value = false
    close()
    selected.value = []
    toast.add({ title: tr('操作成功', 'Done'), color: 'success' })
    await refresh()
  } catch (e) {
    fail(e)
  } finally {
    saving.value = false
  }
}
function save() {
  perform(async () => {
    const values: Row = {},
      before: Row = { [c.key]: { eq: snapshot.value[c.key] } }
    for (const f of inputFields.value) {
      if (!(creating.value ? f.creatable : f.writable)) continue
      const v = edit.value[f.name]
      if (creating.value && (v === undefined || (v === '' && !f.required))) continue
      const next = convert(f, v)
      if (!creating.value) {
        const prev = snapshot.value[f.name]
        if (JSON.stringify(next) === JSON.stringify(prev)) continue
        if (f.type !== 'JSON') before[f.name] = prev === null ? { isNull: true } : { eq: prev }
      }
      values[f.name] = next
    }
    if (creating.value) await change(c, 'insert', values)
    else if (Object.keys(values).length) await change(c, 'update', values, before)
  })
}
function remove() {
  perform(() => change(c, 'delete', {}, condition(c, selected.value)))
}
function publish() {
  perform(() =>
    request(`mutation Publish($id:ID!){${c.publish}(id:$id)}`, { id: snapshot.value[c.key] }),
  )
}
function update() {
  if (!bulk.value) return
  const f = bulk.value
  perform(() =>
    change(c, 'update', { [f.name]: convert(f, bulkValue.value) }, condition(c, selected.value)),
  )
}
async function openBulk() {
  bulkField.value = writable[0].name
  bulkValue.value = null
  try {
    choices.value = await options(c, all)
    dialog.value = 'bulk'
  } catch (e) {
    fail(e)
  }
}
const links = c.memberships.flatMap((link) => {
  const target = all.find((r) => r.name === link.target)
  return target ? [{ link, target }] : []
})
const relation = ref<Membership>(),
  members = ref<string[]>([]),
  candidates = ref<ChoicePage>(),
  pinned = ref<Row[]>([])
async function manage(link: Membership, target: Collection) {
  const id = selected.value[0][c.key]
  const n = ++openSeq
  dialog.value = 'loading'
  try {
    const { parents, list } = await request(
      `query Members($id:ID!){
 parents:${c.name}(where:{${c.key}:{eq:$id}}){${link.name}(limit:200){${target.key} ${target.display}}}
 list:${target.name}(limit:${choiceLimit}){${target.key} ${target.display}}}`,
      { id },
    )
    if (n !== openSeq) return
    if (!parents.length) throw Error('stale')
    const current: Row[] = parents[0][link.name]
    members.value = current.map((r) => r[target.key])
    candidates.value = { target, rows: list }
    pinned.value = current
    relation.value = link
    dialog.value = 'members'
  } catch (e) {
    if (n === openSeq) {
      close()
      fail(e)
    }
  }
}
function saveMembers() {
  perform(() =>
    request(`mutation Members($id:ID!,$ids:[ID!]!){${relation.value!.set}(id:$id,ids:$ids)}`, {
      id: selected.value[0][c.key],
      ids: members.value,
    }),
  )
}
async function openFilters() {
  try {
    choices.value = await options(c, all)
    dialog.value = 'filters'
  } catch (e) {
    fail(e)
  }
}
function saveView() {
  views.value[viewName.value] = {
    filters: JSON.parse(JSON.stringify(filters.value)),
    term: term.value,
    sort: sort.value,
    direction: direction.value,
    combine: combine.value,
    visible: [...visible.value],
    layout: layout.value,
  }
  viewName.value = ''
  persist()
  close()
}
function resetRule(rule: Row) {
  rule.op = operators(getField(rule.key))[0]
  rule.value = ''
}
function removeView(name: string) {
  delete views.value[name]
  persist()
}
function persist() {
  sessionStorage.setItem(storage + ':views', JSON.stringify(views.value))
}
function applyView(v: Row) {
  filters.value = v.filters.filter((f: Row) => getField(f.key)).map((f: Row) => ({ ...f }))
  search.value = term.value = v.term
  sort.value = getField(v.sort)?.sortable ? v.sort : c.key
  direction.value = v.direction
  combine.value = v.combine
  visible.value = v.visible.filter((name: string) => getField(name))
  layout.value = v.layout === 'cards' || (group && v.layout === 'board') ? v.layout : 'list'
  close()
}
async function importData(e: Event) {
  const el = e.target as HTMLInputElement,
    file = el.files?.[0]
  el.value = ''
  if (!file) return
  await perform(async () => {
    if (file.size > 800000) throw Error('csv')
    const parsed = Papa.parse<Row>(await file.text(), { header: true, skipEmptyLines: true })
    if (parsed.errors.length) throw Error('csv')
    await change(c, 'insert', csvRows(c, parsed.data))
  })
}
function exportData() {
  const rows = selected.value.length ? selected.value : items.value
  const data = rows.map((r) =>
    Object.fromEntries(
      [...new Set([c.key, ...fields.value.map((f) => f.name)])].map((k) => [k, r[k]]),
    ),
  )
  const path = URL.createObjectURL(
    new Blob(['\ufeff' + Papa.unparse(data, { escapeFormulae: true })], {
      type: 'text/csv;charset=utf-8',
    }),
  )
  const link = document.createElement('a')
  link.href = path
  link.download = c.name + '.csv'
  link.click()
  setTimeout(() => URL.revokeObjectURL(path), 1000)
}
function toggleAll() {
  selected.value = selected.value.length === items.value.length ? [] : [...items.value]
}
function reset() {
  filters.value = []
  term.value = search.value = ''
  combine.value = 'and'
}
const menus = computed(() => [
  {
    label: tr('保存与切换视图', 'Saved views'),
    icon: 'i-lucide-bookmark',
    onSelect: () => (dialog.value = 'views'),
  },
  {
    label: tr('导出所选或本页 CSV', 'Export selection or page'),
    icon: 'i-lucide-download',
    onSelect: exportData,
  },
  ...(c.canCreate
    ? [
        {
          label: tr('导入 CSV', 'Import CSV'),
          icon: 'i-lucide-upload',
          onSelect: () => files.value?.click(),
        },
      ]
    : []),
  { label: tr('刷新', 'Refresh'), icon: 'i-lucide-refresh-cw', onSelect: refresh },
])
</script>
<template>
  <section class="page">
    <div class="line">
      <h1>{{ label(c) }}</h1>
      <span v-if="c.count" class="count">{{ total }}</span>
      <span v-if="c.live" :class="['sync', { live }]">
        <i />
        {{
          live
            ? tr('实时同步', 'Live')
            : loading
              ? tr('正在连接', 'Connecting')
              : tr('连接中断', 'Disconnected')
        }}
      </span>
      <div class="ml-auto flex gap-2">
        <UDropdownMenu :items="menus">
          <UButton
            icon="i-lucide-ellipsis"
            color="neutral"
            variant="outline"
            :aria-label="tr('更多操作', 'More actions')" />
        </UDropdownMenu>
        <input ref="files" hidden type="file" accept=".csv" @change="importData" />
        <UButton v-if="c.canCreate" icon="i-lucide-plus" size="lg" @click="open('~new')">
          {{ tr('新增', 'Create') }}
        </UButton>
      </div>
    </div>
    <div class="line tools">
      <UInput
        v-if="searchFields.length"
        v-model="search"
        icon="i-lucide-search"
        :placeholder="tr('搜索', 'Search') + ' ' + label(c)"
        class="search"
        size="lg" />
      <UButton
        color="neutral"
        :variant="filters.length ? 'soft' : 'outline'"
        icon="i-lucide-list-filter"
        @click="openFilters">
        {{ tr('筛选', 'Filter') }} {{ filters.length || '' }}
      </UButton>
      <UButton v-if="filters.length || term" color="neutral" variant="ghost" @click="reset">
        {{ tr('重置', 'Reset') }}
      </UButton>
      <div class="ml-auto flex gap-2">
        <UButton
          icon="i-lucide-columns-3"
          color="neutral"
          variant="outline"
          @click="dialog = 'columns'">
          {{ tr('字段', 'Fields') }}
        </UButton>
        <div class="switch">
          <UButton
            icon="i-lucide-list"
            color="neutral"
            variant="ghost"
            :class="{ active: layout === 'list' }"
            :aria-label="tr('列表', 'List')"
            @click="layout = 'list'" />
          <UButton
            icon="i-lucide-layout-grid"
            color="neutral"
            variant="ghost"
            :class="{ active: layout === 'cards' }"
            :aria-label="tr('卡片', 'Cards')"
            @click="layout = 'cards'" />
          <UButton
            v-if="group"
            icon="i-lucide-columns-3"
            color="neutral"
            variant="ghost"
            :class="{ active: layout === 'board' }"
            :aria-label="tr('看板', 'Board')"
            @click="layout = 'board'" />
        </div>
      </div>
    </div>
    <div v-if="selected.length" class="line selection">
      <span>{{ tr('已选', 'Selected') }} {{ selected.length }}</span>
      <template v-if="selected.length === 1">
        <UButton
          v-for="{ link, target } in links"
          :key="link.name"
          variant="ghost"
          icon="i-lucide-link"
          @click="manage(link, target)">
          {{ label(target) }}
        </UButton>
      </template>
      <UButton v-if="writable.length" variant="ghost" icon="i-lucide-pencil" @click="openBulk">
        {{ tr('批量编辑', 'Bulk edit') }}
      </UButton>
      <UButton
        v-if="c.canDelete"
        color="error"
        variant="ghost"
        icon="i-lucide-trash-2"
        @click="dialog = 'delete'">
        {{ tr('删除', 'Delete') }}
      </UButton>
      <UButton color="neutral" variant="ghost" @click="selected = []">
        {{ tr('取消', 'Cancel') }}
      </UButton>
    </div>
    <div v-if="error" class="warning" role="alert">
      {{ error }}
      <UButton variant="ghost" @click="refresh">{{ tr('重试', 'Retry') }}</UButton>
    </div>
    <div v-if="!items.length" class="empty">
      <UIcon :name="loading ? 'i-lucide-loader-circle' : 'i-lucide-inbox'" class="size-10" />
      <p>{{ loading ? tr('加载中', 'Loading') : tr('没有记录', 'No records') }}</p>
      <UButton v-if="term || filters.length" variant="soft" @click="reset">
        {{ tr('清除筛选', 'Clear filters') }}
      </UButton>
    </div>
    <div v-else-if="layout !== 'list'" :class="{ board: layout === 'board' }">
      <section
        v-for="lane in lanes"
        :key="lane.name"
        :class="layout === 'board' ? 'lane' : 'cards'">
        <h2 v-if="layout === 'board'">
          {{ display(lane.name) || tr('未分组', 'Unassigned') }} · {{ lane.rows.length }}
        </h2>
        <article
          tabindex="0"
          @keydown.enter.self="open(row[c.key])"
          v-for="row in lane.rows"
          :key="row[c.key]"
          class="card"
          @click="open(row[c.key])">
          <input
            v-model="selected"
            type="checkbox"
            :value="row"
            :aria-label="String(title(row))"
            @click.stop />
          <img
            v-if="c.fields.some((f) => f.control === 'image')"
            class="preview"
            :src="row[c.fields.find((f) => f.control === 'image')!.name]"
            alt="" />
          <h2>{{ title(row) }}</h2>
          <template v-for="f in fields" :key="f.name">
            <p v-if="f.name !== c.display && f.control !== 'image'">
              {{ label(f) }} · {{ show(row, f) }}
            </p>
          </template>
        </article>
      </section>
    </div>
    <div v-else class="tablebox">
      <table>
        <thead>
          <tr>
            <th>
              <input
                type="checkbox"
                :aria-label="tr('全选', 'Select all')"
                :checked="selected.length === items.length"
                :indeterminate="selected.length > 0 && selected.length < items.length"
                @change="toggleAll" />
            </th>
            <th v-for="f in fields" :key="f.name">
              <button :disabled="!f.sortable" @click="order(f)">
                {{ label(f) }}
                <UIcon
                  v-if="f.sortable"
                  :name="
                    sort === f.name
                      ? direction === 'asc'
                        ? 'i-lucide-arrow-up'
                        : 'i-lucide-arrow-down'
                      : 'i-lucide-chevrons-up-down'
                  " />
              </button>
            </th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="row in items"
            :key="row[c.key]"
            :class="{ chosen: selected.includes(row) }"
            tabindex="0"
            @keydown.enter.self="open(row[c.key])"
            @click="open(row[c.key])">
            <td @click.stop>
              <input
                v-model="selected"
                type="checkbox"
                :value="row"
                :aria-label="String(title(row))" />
            </td>
            <td v-for="f in fields" :key="f.name">
              <img v-if="f.control === 'image'" :src="row[f.name]" class="thumb" alt="" />
              <span
                v-else-if="f.options?.length"
                :class="[
                  'pill',
                  { ok: f.name === c.publishField && row[f.name] === c.publishedValue },
                ]">
                <i />
                {{ show(row, f) }}
              </span>
              <span
                v-else
                :class="{
                  primary: f.name === c.display,
                  chip: f.target,
                  muted: row[f.name] == null,
                }">
                {{ show(row, f) }}
              </span>
            </td>
            <td><UIcon name="i-lucide-chevron-right" /></td>
          </tr>
        </tbody>
      </table>
    </div>
    <footer class="line">
      <span v-if="c.count">{{ tr('共', 'Total') }} {{ total }} {{ tr('条', 'records') }}</span>
      <select v-model.number="size" :aria-label="tr('每页条数', 'Page size')">
        <option v-for="n in [10, 20, 50, 100]" :key="n" :value="n">
          {{ n }} / {{ tr('页', 'page') }}
        </option>
      </select>
      <div class="ml-auto flex items-center gap-3">
        <UButton
          icon="i-lucide-chevron-left"
          :disabled="page <= 1"
          :aria-label="tr('上一页', 'Previous')"
          color="neutral"
          variant="outline"
          @click="page--" />
        {{ page }}
        <template v-if="c.count">/ {{ pages }}</template>
        <UButton
          icon="i-lucide-chevron-right"
          :disabled="page >= pages"
          :aria-label="tr('下一页', 'Next')"
          color="neutral"
          variant="outline"
          @click="page++" />
      </div>
    </footer>
  </section>
  <dialog :open="!!dialog" @keydown.esc="close" @click.self="close">
    <div v-if="dialog" class="panel" :class="{ editor: editing }">
      <div class="line heading">
        <h2 v-if="editing">
          {{ creating ? tr('新增', 'Create') + ' · ' + label(c) : title(snapshot) }}
        </h2>
        <h2 v-else>
          {{
            (
              {
                members: tr('管理关联', 'Manage relations'),
                loading: tr('加载中', 'Loading'),
                filters: tr('筛选条件', 'Filters'),
                columns: tr('显示字段', 'Visible fields'),
                bulk: tr('批量编辑', 'Bulk edit'),
                delete: tr('删除记录', 'Delete records'),
                views: tr('保存的视图', 'Saved views'),
              } as Row
            )[dialog]
          }}
        </h2>
        <UButton
          class="ml-auto"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          :aria-label="tr('关闭', 'Close')"
          @click="close" />
      </div>
      <div v-if="formError" class="warning" role="alert">{{ formError }}</div>
      <form v-if="editing" @submit.prevent="save">
        <div class="body">
          <div v-if="stale" class="warning">
            {{ tr('记录已更新，请重新加载。', 'This record has changed. Reload to continue.') }}
            <UButton variant="ghost" @click="loadEditor(String(route.params.id))">
              {{ tr('重新加载', 'Reload') }}
            </UButton>
          </div>
          <HistoryPanel
            v-if="history && !creating"
            :history="history"
            :source="c"
            :row="snapshot"
            :disabled="dirty || stale || saving"
            @restore="Object.assign(edit, $event)" />
          <template v-for="f in inputFields" :key="f.name">
            <FieldInput
              v-if="creating || f.writable"
              v-model="edit[f.name]"
              :field="f"
              :current="snapshot[f.relation]"
              :choices="choices[f.target]"
              :required="creating ? f.required : !f.nullable" />
            <div v-else class="control">
              <span>{{ label(f) }}</span>
              <img v-if="f.control === 'image'" :src="snapshot[f.name]" class="preview" alt="" />
              <p v-else>{{ show(snapshot, f) }}</p>
            </div>
          </template>
        </div>
        <div class="actions">
          <UButton
            v-if="!creating && c.publish && snapshot[c.publishField] !== c.publishedValue"
            icon="i-lucide-send"
            variant="outline"
            :disabled="saving || stale || dirty"
            @click="publish">
            {{ tr('发布', 'Publish') }}
          </UButton>
          <UButton color="neutral" variant="ghost" @click="close">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            v-if="creating || writable.length"
            type="submit"
            :disabled="stale"
            :loading="saving">
            {{ tr('保存', 'Save') }}
          </UButton>
        </div>
      </form>
      <form
        v-else-if="dialog === 'bulk' || dialog === 'delete'"
        @submit.prevent="dialog === 'bulk' ? update() : remove()">
        <div class="body">
          <p v-if="dialog === 'delete'">
            {{ tr('确认永久删除所选记录？', 'Permanently delete the selected records?') }} ({{
              selected.length
            }})
          </p>
          <template v-else>
            <select v-model="bulkField" @change="bulkValue = null">
              <option v-for="f in writable" :key="f.name" :value="f.name">{{ label(f) }}</option>
            </select>
            <FieldInput
              v-if="bulk"
              v-model="bulkValue"
              :field="bulk"
              :choices="choices[bulk.target]"
              :required="!bulk.nullable" />
          </template>
        </div>
        <div class="actions">
          <UButton color="neutral" variant="ghost" @click="close">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            type="submit"
            :color="dialog === 'delete' ? 'error' : 'primary'"
            :loading="saving"
            :disabled="!selected.length">
            {{ dialog === 'delete' ? tr('确认删除', 'Confirm delete') : tr('保存', 'Save') }}
          </UButton>
        </div>
      </form>
      <template v-else-if="dialog !== 'loading'">
        <div class="body">
          <template v-if="dialog === 'members'">
            <RelationInput
              v-if="candidates"
              v-model="members"
              :page="candidates"
              :pinned="pinned"
              :title="label(candidates.target)"
              multiple />
          </template>
          <template v-if="dialog === 'columns'">
            <label v-for="f in c.fields" :key="f.name" class="line">
              <input
                v-model="visible"
                type="checkbox"
                :value="f.name"
                :disabled="f.name === c.display" />
              {{ label(f) }}
            </label>
          </template>
          <template v-if="dialog === 'filters'">
            <select v-model="combine">
              <option value="and">{{ tr('满足所有条件', 'Match all') }}</option>
              <option value="or">{{ tr('满足任一条件', 'Match any') }}</option>
            </select>
            <div v-for="(rule, i) in filters" :key="i" class="rule">
              <select v-model="rule.key" @change="resetRule(rule)">
                <option v-for="f in c.fields" :key="f.name" :value="f.name">{{ label(f) }}</option>
              </select>
              <select v-model="rule.op">
                <option v-for="op in operators(getField(rule.key))" :key="op" :value="op">
                  {{ operatorLabel(op) }}
                </option>
              </select>
              <select
                v-if="rule.op !== 'isNull' && getField(rule.key).options?.length"
                v-model="rule.value">
                <option v-for="v in getField(rule.key).options" :key="v" :value="v">
                  {{ display(v) }}
                </option>
              </select>
              <RelationInput
                v-else-if="rule.op !== 'isNull' && choices[getField(rule.key).target]"
                :key="rule.key"
                :page="choices[getField(rule.key).target]"
                :title="label(getField(rule.key))"
                v-model="rule.value" />
              <input
                v-else-if="rule.op !== 'isNull'"
                v-model="rule.value"
                :placeholder="tr('输入值', 'Value')" />
              <span v-else />
              <UButton
                color="neutral"
                variant="ghost"
                icon="i-lucide-x"
                @click="filters.splice(i, 1)" />
            </div>
            <UButton
              icon="i-lucide-plus"
              variant="soft"
              @click="filters.push({ key: c.display, op: 'eq', value: '' })">
              {{ tr('添加条件', 'Add rule') }}
            </UButton>
          </template>
          <template v-if="dialog === 'views'">
            <div v-for="(v, name) in views" :key="name" class="line">
              <button @click="applyView(v)">{{ name }}</button>
              <UButton
                color="error"
                variant="ghost"
                icon="i-lucide-trash"
                @click="removeView(name)" />
            </div>
            <input v-model.trim="viewName" :placeholder="tr('视图名称', 'View name')" />
          </template>
        </div>
        <div class="actions">
          <UButton
            v-if="dialog === 'members' || dialog === 'views'"
            color="neutral"
            variant="ghost"
            @click="close">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            v-if="dialog === 'members'"
            :disabled="!selected.length || members.length > 200"
            :loading="saving"
            @click="saveMembers">
            {{ tr('保存', 'Save') }}
          </UButton>
          <UButton v-else-if="dialog === 'views'" :disabled="!viewName" @click="saveView">
            {{ tr('保存当前视图', 'Save current view') }}
          </UButton>
          <UButton v-else @click="close">{{ tr('完成', 'Done') }}</UButton>
        </div>
      </template>
    </div>
  </dialog>
</template>
