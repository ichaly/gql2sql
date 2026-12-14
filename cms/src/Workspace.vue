<script setup lang="ts">
import { useToast } from '@nuxt/ui/composables'
import { defineAsyncComponent, computed, ref, watch, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Papa from 'papaparse'
import {
  request,
  change,
  listOperations,
  projection,
  watchRows,
  type Collection,
  type Membership,
  type Row,
  type Field,
} from './api'
import { tr, label, display, message } from './locale'
import {
  groupRows,
  convert,
  condition,
  criterion,
  options,
  csvRows,
  choiceLimit,
  type ChoicePage,
} from './data'
import { getLocalTimeZone, today, parseDate } from '@internationalized/date'
import ArrayInput from './ArrayInput.vue'
import RelationInput from './RelationInput.vue'
import FieldInput from './FieldInput.vue'
import { isImage, useUpload, fileTitle, useImageURL } from './upload'
const UploadQueue = defineAsyncComponent(() => import('./UploadQueue.vue'))
const ImageVariant = defineAsyncComponent(() => import('./ImageVariant.vue'))
const ImageEditor = defineAsyncComponent(() => import('./ImageEditor.vue'))
const References = defineAsyncComponent(() => import('./References.vue'))
const FolderPath = defineAsyncComponent(() => import('./FolderPath.vue'))
const Invite = defineAsyncComponent(() => import('./Invite.vue'))
const MonthView = defineAsyncComponent(() => import('./MonthView.vue'))
const Versions = defineAsyncComponent(() => import('./Versions.vue'))
const Discussion = defineAsyncComponent(() => import('./Discussion.vue'))
const Translations = defineAsyncComponent(() => import('./Translations.vue'))
const Shares = defineAsyncComponent(() => import('./Shares.vue'))
const SavedViews = defineAsyncComponent(() => import('./SavedViews.vue'))
const HistoryPanel = defineAsyncComponent(() => import('./HistoryPanel.vue'))
const { c, all } = defineProps<{ c: Collection; all: Collection[] }>()
const parentFolder = c.fields.find((f) => f.control === 'folderParent' && f.target === c.name)
const treeFields = parentFolder
  ? ' ancestors:walk(direction:parents,depth:16,limit:16){' +
    c.key +
    ' ' +
    c.display +
    ' ' +
    parentFolder.name +
    '} subfolders:walk(direction:children,depth:1,limit:200){' +
    c.key +
    ' ' +
    c.display +
    '}'
  : ''
const role = c.fields.some((f) => f.control === 'accountEmail')
  ? c.fields.find((f) => f.name === 'role' && f.writable)
  : undefined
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
  filters = ref<Row[]>([]),
  combine = ref('and')
const storage = 'cms:' + c.name
const visible = ref<string[]>(
  JSON.parse(sessionStorage.getItem(storage + ':columns') || 'null') ||
    c.fields
      .filter((f) => !['textarea', 'file', 'fileVersion'].includes(f.control) && f.name !== c.key)
      .slice(0, 6)
      .map((f) => f.name),
)
const { create, stage, progress, cancelUpload, receipt, recover, dismiss } = useUpload(c)
void recover()
watch(dialog, (value) => {
  if (!value && !receipt.value) void recover()
})
const cropping = ref(false)
const original = c.fields.find((f) => f.control === 'file')
const imageURL = useImageURL(() =>
  original && dialog.value ? edit.value[original.name] : undefined,
)
const version = c.fields.find((f) => f.control === 'fileVersion')
const focalX = c.fields.find((f) => f.control === 'focalX')
const focalY = c.fields.find((f) => f.control === 'focalY')
const presets = all.find((t) => t.fields.some((f) => f.control === 'presetName'))
const variants = c.variants && original && focalX && focalY
const filename = c.fields.find((f) => f.control === 'downloadName')
function picked(name: string) {
  if (filename && (creating.value ? filename.creatable : filename.writable))
    edit.value[filename.name] = name
  if (creating.value && !edit.value[c.display]) edit.value[c.display] = fileTitle(name)
}
const preview = c.fields.find((f) => f.control === 'thumbnail') ?? original
const layout = ref(preview ? 'cards' : 'list')
const dateField = c.fields.find(
  (f) => f.control === 'date' && f.operators.includes('gte') && f.operators.includes('lt'),
)
const month = ref(today(getLocalTimeZone()).toString().slice(0, 7))
const calendar = computed(() => layout.value === 'calendar' && !!dateField)
const limit = computed(() => (calendar.value ? 200 : size.value))
const group =
  c.fields.find((f) => f.name === c.stateField) ?? c.fields.find((f) => f.options?.length)
const lanes = computed(() => {
  if (layout.value !== 'board' || !group) return [{ name: '', rows: items.value }]
  const buckets = groupRows(items.value, group)
  return Array.from(buckets, ([name, rows]) => ({ name, rows }))
})
const fields = computed(() => c.fields.filter((f) => visible.value.includes(f.name)))
const filterable = c.fields.filter((f) => operators(f).length)
const writable = c.fields.filter((f) => f.writable)
const children = (...controls: string[]) =>
  all.flatMap((t) =>
    t.fields
      .filter((f) => controls.includes(f.control) && f.target === c.name)
      .map((f) => ({ t, f })),
  )
const references = original
  ? children('text', 'imageCover').filter(({ f }) => f.operators.includes('eq'))
  : []
const shares = children('share'),
  versions = children('versions'),
  threads = children('thread'),
  translations = children('translations')
const history = all.find(
  (t) => t.name === c.history && t.fields.some((f) => f.name === c.historyKey),
)
const dirty = computed(() => writable.some((f) => edit.value[f.name] !== snapshot.value[f.name]))
const searchFields = c.fields.filter(
  (f) =>
    f.operators.includes('contains') &&
    !['file', 'thumbnail', 'fileVersion', 'textarea'].includes(f.control),
)
const bulk = computed(() => writable.find((f) => f.name === bulkField.value))
const pages = computed(() => Math.max(1, Math.ceil(total.value / limit.value)))
const creating = computed(() => route.params.id === '~new')
const editable = computed(
  () => creating.value || !c.stateField || snapshot.value[c.stateField] === c.editableState,
)
const transitions = computed(() =>
  creating.value ? [] : c.transitions.filter((t) => t.from === snapshot.value[c.stateField]),
)
const editing = computed(() => dialog.value === 'editor')
const inputFields = computed(() =>
  c.fields.filter(
    (f) => f.control !== 'thumbnail' && f !== version && (!creating.value || f.creatable),
  ),
)
const formFields = computed(() =>
  variants ? inputFields.value.filter((f) => f !== focalX && f !== focalY) : inputFields.value,
)
const title = (row: Row) => row[c.display] ?? row[c.key]
const target = (f: Field) => all.find((r) => r.name === f.target)
function itemLink(row: Row, f: Field) {
  const item = row[f.relation]
  const t = all.find((t) => t.typeName === item?.__typename)
  return t && item[t.key] != null
    ? {
        to: '/' + t.name + '/' + encodeURIComponent(item[t.key]),
        text: item[t.display] ?? item[t.key],
      }
    : null
}
function show(row: Row, f: Field) {
  if (f.targets?.length) return itemLink(row, f)?.text ?? tr('记录不可用', 'Item unavailable')
  if (f.control === 'collection') {
    const t = all.find((t) => t.name === row[f.name])
    if (t) return label(t)
  }
  const dest = target(f)
  const v = dest ? row[f.relation]?.[dest.display] : row[f.name]
  if (v == null) return '—'
  if (Array.isArray(v)) return v.join(' · ') || '[]'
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
      overlaps: tr('包含任一项', 'Contains any'),
      contains: tr('包含', 'Contains'),
      like: tr('匹配模式', 'Like'),
      isNull: tr('为空', 'Is null'),
    } as Row
  )[op]
}
const where = computed(() => {
  const list: Row[] = []
  if (calendar.value && dateField) {
    const first = month.value + '-01'
    list.push({
      [dateField.name]: { gte: first, lt: parseDate(first).add({ months: 1 }).toString() },
    })
  }
  if (!c.args.search && term.value && searchFields.length)
    list.push({ or: searchFields.map((f) => criterion(f, { contains: term.value })) })
  const rules = filters.value
    .filter((f) => f.op === 'isNull' || (f.value != null && f.value !== ''))
    .map((f) => {
      const field = getField(f.key)
      return criterion(field, { [f.op]: f.op === 'isNull' ? true : convert(field, f.value) })
    })
  if (rules.length) list.push({ [combine.value]: rules })
  return list.length ? { and: list } : undefined
})
const by = computed(() => {
  if (calendar.value && dateField) return [{ [dateField.name]: 'asc' }]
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
  calendar.value && dateField
    ? [...new Set([c.key, c.display, dateField.name])].join(' ')
    : projection(
        {
          ...c,
          fields: c.fields.filter(
            (f) =>
              visible.value.includes(f.name) ||
              (layout.value !== 'list' && f === preview) ||
              (layout.value === 'board' && group?.name === f.name),
          ),
        },
        all,
        layout.value !== 'list' ||
          fields.value.some((f) => ['file', 'textarea'].includes(f.control)),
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
  const filters = { where: where.value, search: (c.args.search && term.value) || undefined }
  const vars = {
    ...filters,
    by: by.value,
    limit: limit.value,
    offset: (page.value - 1) * limit.value,
  }
  // A subscription includes the first page. Fetch only the missing count on full pages.
  const docs = listOperations(c, listSelection.value, !!filters.search)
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
        const data = await request(docs.count, filters)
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
    stop = watchRows(docs.page, vars, accept, () => failed(Error('connection')))
    return
  }
  try {
    const data = await request(docs.page, vars)
    await accept(data.rows, data.total?.[0]?.countRows)
  } catch (e) {
    failed(e)
  }
}
if (c.defaultView) {
  try {
    applyView(JSON.parse(c.defaultView), true)
  } catch {
    formError.value = tr('默认视图不可用。', 'Default view unavailable.')
  }
  if (formError.value) {
    toast.add({ title: formError.value, color: 'warning' })
    formError.value = ''
  }
}
watch(search, (v) => {
  clearTimeout(timer)
  timer = window.setTimeout(() => (term.value = v.trim()), 230)
})
watch([where, term, limit, by], () => (page.value = 1))
watch([where, term, size, by, page, listSelection], refresh, { immediate: true })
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
function viewReceipt(row: Row) {
  dismiss()
  open(row[c.key])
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
async function reloadEditor() {
  await loadEditor(snapshot.value[c.key])
  await refresh()
}
async function loadEditor(id: string) {
  const n = ++openSeq
  cropping.value = false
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
          `query Detail($id:ID!){rows:${c.name}(${c.lookup ? 'id:$id' : 'where:{' + c.key + ':{eq:$id}}'}){${projection(c, all, true)}${treeFields}}}`,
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
    if (isNew && parentFolder?.creatable && typeof route.query.parent === 'string')
      edit.value[parentFolder.name] = route.query.parent
    if (
      isNew &&
      dateField?.creatable &&
      typeof route.query.date === 'string' &&
      /^\d{4}-\d{2}-\d{2}$/.test(route.query.date)
    )
      edit.value[dateField.name] = route.query.date
    if (isNew)
      for (const f of c.fields) {
        if (f.control === 'translations' && typeof route.query.source === 'string')
          edit.value[f.name] = route.query.source
        if (
          f.control === 'locale' &&
          typeof route.query.locale === 'string' &&
          f.options?.includes(route.query.locale)
        )
          edit.value[f.name] = route.query.locale
      }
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
const recovering = !!receipt.value && route.params.id === '~new'
if (recovering) router.replace('/' + c.name)
watch(() => String(route.params.id || ''), loadEditor, { immediate: !recovering })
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
function applyImage(blob: Blob) {
  if (original) edit.value[original.name] = blob
  cropping.value = false
}
function saveCopy() {
  if (!original || !c.canCreate || !original.creatable) return
  perform(async () => {
    const values: Row = {
      [c.display]: edit.value[c.display],
      [original.name]: edit.value[original.name],
    }
    for (const f of c.fields)
      if ((f.target || f === filename) && f.creatable) values[f.name] = edit.value[f.name]
    await create(edit.value, values, original.name)
  })
}
function save() {
  if (!editable.value) return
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
        if (
          next === prev ||
          (typeof next === 'object' && JSON.stringify(next) === JSON.stringify(prev))
        )
          continue
        if (f === original && version?.operators.includes('eq'))
          criterion(version, { eq: snapshot.value[version.name] }, before)
        else if (f.operators.includes('eq'))
          criterion(f, prev === null ? { isNull: true } : { eq: prev }, before)
      }
      values[f.name] = next
    }
    if (original && values[original.name]) {
      if (creating.value) return create(edit.value, values, original.name)
      values[original.name] = await stage(values[original.name], snapshot.value[original.name])
    }
    if (creating.value) await change(c, 'insert', values)
    else if (Object.keys(values).length) await change(c, 'update', values, before)
  })
}
function remove() {
  perform(() => change(c, 'delete', {}, condition(c, selected.value)))
}
function transition(action: string) {
  perform(() =>
    request(`mutation Transition($id:ID!){${action}(id:$id)}`, { id: snapshot.value[c.key] }),
  )
}
function update() {
  if (!bulk.value) return
  const f = bulk.value
  perform(async () => {
    const value = convert(f, bulkValue.value)
    await change(
      c,
      'update',
      { [f.name]: f.control === 'file' && value ? await stage(value, null) : value },
      condition(c, selected.value),
    )
  })
}
async function openBulk(mode: 'bulk' | 'upload') {
  bulkField.value = writable[0]?.name
  bulkValue.value = null
  try {
    choices.value = await options(c, all)
    dialog.value = mode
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
function resetRule(rule: Row) {
  const field = getField(rule.key)
  rule.op = field.operators.includes('overlaps') ? 'overlaps' : operators(field)[0]
  rule.value = rule.op === 'overlaps' ? null : ''
}
async function defaults() {
  try {
    const data = await request('{cms{name defaultView}}')
    const views = new Map<string, string | null>(
      data.cms.map((entry: Row) => [entry.name, entry.defaultView]),
    )
    for (const item of all) item.defaultView = views.get(item.name) ?? null
  } catch (e) {
    fail(e)
  }
}
function validRule(f: Row) {
  const field = f && getField(f.key)
  if (!field || !operators(field).includes(f.op)) return false
  if (f.value == null || f.value === '') return true
  if (field.type.startsWith('[') !== Array.isArray(f.value)) return false
  if (!Array.isArray(f.value) && !['number', 'boolean', 'string'].includes(typeof f.value))
    return false
  try {
    const val = convert(field, f.value)
    return typeof val !== 'number' || Number.isFinite(val)
  } catch {
    return false
  }
}
function applyView(v: Row, initial = false) {
  if (
    !Array.isArray(v.filters) ||
    !v.filters.every(validRule) ||
    !['and', 'or'].includes(v.combine) ||
    !['asc', 'desc'].includes(v.direction) ||
    typeof v.term !== 'string' ||
    !getField(v.sort)?.sortable ||
    !Array.isArray(v.visible) ||
    !v.visible.every((name: string) => getField(name))
  ) {
    formError.value = tr('视图与当前字段不匹配。', 'This view is unavailable for your fields.')
    return
  }
  filters.value = v.filters
  search.value = term.value = v.term
  sort.value = v.sort
  direction.value = v.direction
  combine.value = v.combine
  visible.value = v.visible
  layout.value =
    (dateField && v.layout === 'calendar') ||
    v.layout === 'cards' ||
    (group && v.layout === 'board')
      ? v.layout
      : 'list'
  if (!initial) close()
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
const packing = ref(false)
const archiveController = new AbortController()
onUnmounted(() => archiveController.abort())
async function downloadArchive() {
  if (packing.value) return
  packing.value = true
  const ids = selected.value.map((row) => row[c.key])
  try {
    const { assetArchive } = await request(
      'query Archive($ids:[ID!],$folder:ID){assetArchive(ids:$ids,folder:$folder)}',
      parentFolder ? { folder: ids[0] } : { ids },
      archiveController.signal,
    )
    if (!archiveController.signal.aborted) download(assetArchive, c.name + '.zip')
  } catch {
    if (!archiveController.signal.aborted)
      error.value = tr(
        '打包失败，请检查访问权限或减少所选文件。',
        'Archive failed. Check access or select fewer files.',
      )
  } finally {
    packing.value = false
  }
}
function download(url: string, filename: string) {
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.click()
}
function exportData() {
  const rows = selected.value.length ? selected.value : items.value
  const data = rows.map((r) =>
    Object.fromEntries(
      [...new Set([c.key, ...fields.value.map((f) => f.name)])].map((k) => [
        k,
        Array.isArray(r[k]) ? JSON.stringify(r[k]) : r[k],
      ]),
    ),
  )
  const path = URL.createObjectURL(
    new Blob(['\ufeff' + Papa.unparse(data, { escapeFormulae: true })], {
      type: 'text/csv;charset=utf-8',
    }),
  )
  download(path, c.name + '.csv')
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
  ...(c.bookmarks
    ? [
        {
          label: tr('保存与切换视图', 'Saved views'),
          icon: 'i-lucide-bookmark',
          onSelect: () => (dialog.value = 'views'),
        },
      ]
    : []),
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
        <UButton
          v-if="c.canCreate && original?.creatable"
          color="neutral"
          variant="outline"
          icon="i-lucide-upload"
          @click="openBulk('upload')">
          {{ tr('批量上传', 'Upload files') }}
        </UButton>
        <Invite v-if="role" :role="role" @done="refresh" />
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
        v-if="c.args.search || searchFields.length"
        v-model="search"
        icon="i-lucide-search"
        :placeholder="
          (c.args.search ? tr('全文搜索', 'Full-text search') : tr('搜索', 'Search')) +
          ' ' +
          label(c)
        "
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
            v-if="dateField"
            icon="i-lucide-calendar-days"
            color="neutral"
            variant="ghost"
            :class="{ active: calendar }"
            :aria-label="tr('日历', 'Calendar')"
            @click="layout = 'calendar'" />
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
      <UButton
        v-if="c.archives && (original || (parentFolder && selected.length === 1))"
        variant="ghost"
        icon="i-lucide-file-archive"
        :loading="packing"
        @click="downloadArchive">
        {{ parentFolder ? tr('下载文件夹', 'Download folder') : tr('打包下载', 'Download ZIP') }}
      </UButton>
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
      <UButton
        v-if="writable.length"
        variant="ghost"
        icon="i-lucide-pencil"
        @click="openBulk('bulk')">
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
    <div v-if="receipt" class="line tools" role="status" data-receipt>
      <template v-if="receipt.row">
        <UIcon name="i-lucide-circle-check" class="text-success" />
        <span>{{ tr('已确认保存', 'Save confirmed') }} · {{ receipt.row[c.display] }}</span>
        <UButton size="sm" @click="viewReceipt(receipt.row)">
          {{ tr('查看文件', 'View file') }}
        </UButton>
      </template>
      <span v-else-if="receipt.checking">{{ tr('正在核对上传结果…', 'Checking upload…') }}</span>
      <template v-else>
        <span>
          {{
            receipt.failed
              ? tr('暂时无法核对上传结果。', 'Cannot check upload right now.')
              : tr('尚未查到已保存的文件。', 'No saved file found yet.')
          }}
        </span>
        <UButton size="sm" @click="recover">{{ tr('重新核对', 'Check again') }}</UButton>
      </template>
      <UButton v-if="!receipt.checking" size="sm" color="neutral" variant="ghost" @click="dismiss">
        {{ tr('关闭提示', 'Dismiss') }}
      </UButton>
    </div>
    <div v-if="error" class="warning" role="alert">
      {{ error }}
      <UButton variant="ghost" @click="refresh">{{ tr('重试', 'Retry') }}</UButton>
    </div>
    <MonthView
      v-if="calendar && dateField"
      v-model="month"
      :field="dateField"
      :c="c"
      :rows="items"
      @open="open"
      @create="(date) => router.push({ path: '/' + c.name + '/~new', query: { date } })" />
    <div v-else-if="!items.length" class="empty">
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
            v-if="preview && row[preview.name]"
            loading="lazy"
            class="preview"
            :src="row[preview.name]"
            alt="" />
          <UIcon v-else-if="preview" name="i-lucide-file" class="size-12 text-muted" />
          <h2>{{ title(row) }}</h2>
          <template v-for="f in fields" :key="f.name">
            <p v-if="f.name !== c.display && !['thumbnail', 'file'].includes(f.control)">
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
              <img
                v-if="['file', 'thumbnail'].includes(f.control) && isImage(row[f.name])"
                :src="row[f.name]"
                class="thumb"
                alt="" />
              <UIcon v-else-if="['file', 'thumbnail'].includes(f.control)" name="i-lucide-file" />
              <RouterLink
                v-else-if="f.targets?.length && itemLink(row, f)"
                :to="itemLink(row, f)!.to"
                class="text-primary hover:underline"
                @click.stop>
                {{ show(row, f) }}
              </RouterLink>
              <span
                v-else-if="f.options?.length"
                :class="[
                  'pill',
                  { ok: f.name === c.stateField && row[f.name] === c.publishedValue },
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
      <select v-if="!calendar" v-model.number="size" :aria-label="tr('每页条数', 'Page size')">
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
                upload: tr('批量上传', 'Upload files'),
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
      <div v-if="progress != null" class="flex items-center gap-3 px-4" role="status">
        <progress
          class="grow accent-primary"
          :value="progress"
          max="100"
          :aria-label="tr('上传进度', 'Upload progress')" />
        <span>{{ progress }}%</span>
        <UButton color="neutral" variant="ghost" @click="cancelUpload">
          {{ tr('取消上传', 'Cancel upload') }}
        </UButton>
      </div>
      <ImageEditor
        v-if="editing && cropping && original"
        :src="imageURL"
        :original="edit[original.name]"
        @cancel="cropping = false"
        @apply="applyImage" />
      <UploadQueue
        v-else-if="dialog === 'upload' && original"
        :collection="c"
        :original="original"
        :filename="filename"
        :choices="choices"
        :busy="saving"
        :create="create"
        :perform="perform"
        @close="close" />
      <form v-else-if="editing" @submit.prevent="save">
        <div class="body">
          <div v-if="stale" class="warning">
            {{ tr('记录已更新，请重新加载。', 'This record has changed. Reload to continue.') }}
            <UButton variant="ghost" @click="loadEditor(String(route.params.id))">
              {{ tr('重新加载', 'Reload') }}
            </UButton>
          </div>
          <UButton
            v-if="
              original &&
              editable &&
              (creating ? original.creatable : original.writable) &&
              isImage(edit[original.name])
            "
            class="self-start"
            icon="i-lucide-crop"
            variant="soft"
            :disabled="saving || stale"
            @click="cropping = true">
            {{ tr('编辑图片', 'Edit image') }}
          </UButton>
          <template v-if="!creating">
            <a
              v-if="original && snapshot[original.name]?.startsWith('data:')"
              class="text-primary"
              :href="snapshot[original.name]"
              :download="(filename && snapshot[filename.name]) || String(title(snapshot))">
              {{
                isImage(snapshot[original.name])
                  ? tr('下载原图', 'Download original')
                  : tr('下载文件', 'Download file')
              }}
            </a>
            <References
              v-for="{ t, f } in references"
              :key="t.name + ':' + f.name + ':' + snapshot[c.key]"
              :c="t"
              :field="f"
              :id="snapshot[c.key]"
              :disabled="dirty || saving" />
            <Shares
              v-for="{ t, f } in shares"
              :key="t.name + snapshot[c.key]"
              :c="t"
              :parent="f"
              :id="snapshot[c.key]" />
            <Versions
              v-for="{ t, f } in versions"
              :key="t.name + snapshot[c.key]"
              :c="t"
              :parent="f"
              :id="snapshot[c.key]"
              :current="snapshot"
              :editable="editable"
              :disabled="dirty || stale || saving"
              @promoted="reloadEditor" />
            <Translations
              v-for="{ t, f } in translations"
              :key="t.name + snapshot[c.key]"
              :c="t"
              :parent="f"
              :id="snapshot[c.key]"
              :disabled="dirty || saving" />
            <Discussion
              v-for="{ t, f } in threads"
              :key="t.name + snapshot[c.key]"
              :c="t"
              :parent="f"
              :id="snapshot[c.key]" />
          </template>
          <HistoryPanel
            v-if="history && !creating"
            :history="history"
            :source="c"
            :row="snapshot"
            :disabled="!editable || dirty || stale || saving"
            @restore="Object.assign(edit, $event)" />
          <ImageVariant
            v-if="variants && original && focalX && focalY && isImage(edit[original.name])"
            :key="snapshot[c.key]"
            :src="imageURL"
            :presets="presets"
            :id="snapshot[c.key]"
            v-model:x="edit[focalX.name]"
            v-model:y="edit[focalY.name]"
            :writable="
              editable &&
              !saving &&
              !stale &&
              (creating ? focalX.creatable && focalY.creatable : focalX.writable && focalY.writable)
            "
            :disabled="dirty || saving || stale" />
          <template v-for="f in formFields" :key="f.name">
            <FolderPath
              v-if="!creating && f === parentFolder"
              :key="snapshot[c.key] + '-' + snapshot[f.name]"
              :row="snapshot"
              :c="c"
              :parent="f"
              :choices="choices[f.name]"
              :disabled="dirty || stale || saving"
              @moved="reloadEditor" />
            <FieldInput
              v-else-if="creating || (editable && f.writable)"
              v-model="edit[f.name]"
              :field="f"
              :current="snapshot[f.relation]"
              :file-import="c.fileImport"
              @file="picked"
              :choices="choices[f.name]"
              :required="creating ? f.required : !f.nullable" />
            <div v-else class="control">
              <span>{{ label(f) }}</span>
              <template v-if="f.control === 'file'">
                <img
                  v-if="isImage(snapshot[f.name])"
                  :src="snapshot[f.name]"
                  class="preview"
                  alt="" />
                <UIcon v-else name="i-lucide-file" />
              </template>
              <RouterLink
                v-else-if="f.targets?.length && itemLink(snapshot, f)"
                :to="itemLink(snapshot, f)!.to"
                class="text-primary hover:underline">
                {{ show(snapshot, f) }}
              </RouterLink>
              <p v-else>{{ show(snapshot, f) }}</p>
            </div>
          </template>
        </div>
        <div class="actions">
          <UButton
            v-for="step in transitions"
            :key="step.name"
            icon="i-lucide-send"
            variant="outline"
            :disabled="saving || stale || dirty"
            @click="transition(step.name)">
            {{ label(step) }}
          </UButton>
          <UButton color="neutral" variant="ghost" @click="close">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            v-if="
              !creating &&
              original?.creatable &&
              c.canCreate &&
              edit[original.name] !== snapshot[original.name]
            "
            variant="outline"
            :disabled="saving || stale"
            @click="saveCopy">
            {{
              isImage(edit[original.name])
                ? tr('另存为新图片', 'Save as new image')
                : tr('另存为新文件', 'Save as new file')
            }}
          </UButton>
          <UButton
            v-if="editable && (creating || writable.length)"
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
              :file-import="c.fileImport"
              :choices="choices[bulk.name]"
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
      <SavedViews
        v-else-if="dialog === 'views'"
        :collection="c.name"
        :settings="{ filters, term, sort, direction, combine, visible, layout }"
        @defaults="defaults"
        @apply="applyView"
        @close="close" />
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
                <option v-for="f in filterable" :key="f.name" :value="f.name">
                  {{ label(f) }}
                </option>
              </select>
              <select v-model="rule.op">
                <option v-for="op in operators(getField(rule.key))" :key="op" :value="op">
                  {{ operatorLabel(op) }}
                </option>
              </select>
              <ArrayInput
                v-if="rule.op === 'overlaps'"
                :key="rule.key"
                :field="getField(rule.key)"
                v-model="rule.value" />
              <select
                v-else-if="rule.op !== 'isNull' && getField(rule.key).options?.length"
                v-model="rule.value">
                <option v-for="v in getField(rule.key).options" :key="v" :value="v">
                  {{ display(v) }}
                </option>
              </select>
              <RelationInput
                v-else-if="rule.op !== 'isNull' && choices[rule.key]"
                :key="rule.key"
                :page="choices[rule.key]"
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
        </div>
        <div class="actions">
          <UButton v-if="dialog === 'members'" color="neutral" variant="ghost" @click="close">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            v-if="dialog === 'members'"
            :disabled="!selected.length || members.length > 200"
            :loading="saving"
            @click="saveMembers">
            {{ tr('保存', 'Save') }}
          </UButton>
          <UButton v-else @click="close">{{ tr('完成', 'Done') }}</UButton>
        </div>
      </template>
    </div>
  </dialog>
</template>
