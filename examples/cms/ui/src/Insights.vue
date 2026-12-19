<script setup lang="ts">
import {
  computed,
  ref,
  shallowReactive,
  shallowRef,
  watch,
  onMounted,
  onUnmounted,
  toRaw,
} from 'vue'
import { parseDate, today } from '@internationalized/date'
import {
  change,
  guardedEdit,
  mutationGroups,
  request,
  watchRows,
  windowRows,
  type Collection,
  type Row,
} from './api'
import {
  condition,
  membershipLinks,
  loadMemberships,
  membershipEdits,
  membershipState,
  filterCondition,
  validFilters,
} from './data'
import RelationInput from './RelationInput.vue'
import PanelGrid from './PanelGrid.vue'
import { periodIndex, periodLabel } from './period'
import TimeSeries, { chartDefaults } from './TimeSeries.vue'
import FilterRules from './FilterRules.vue'
import { display, label, message, tr } from './locale'
const { boards, panels, collections } = defineProps<{
  boards: Collection
  panels: Collection
  collections: Collection[]
}>()
const chart = ref({ ...chartDefaults })
const parent = panels.fields.find((f) => f.control === 'dashboard')!
const audience = boards.fields.find((f) => f.control === 'dashboardAudience')
const destination = ref('')
const editing = ref(false),
  complete = ref(false)
const list = shallowRef<Row[]>([]),
  active = ref(''),
  cards = ref<Row[]>([]),
  values = ref<Row>({}),
  aggregates = shallowRef<Record<string, string>>({}),
  error = ref(''),
  busy = ref(false)
const current = computed(() => list.value.find((r) => r[boards.key] === active.value))
const isReader = (c: Collection) => c.fields.some((f) => ['dashboardReader', 'dashboardRole'].includes(f.control))
const sharing = membershipLinks(boards, collections).filter(({ target }) => isReader(target))
const sources = collections.filter((c) => c.count && !isReader(c))
const form = ref<Row>({}),
  action = ref(''),
  entry = ref<Row>(),
  deleting = ref(false)
const source = computed(() => sources.find((c) => c.name === form.value.source))
const writable = (c: Collection) => c.fields.some((f) => f.writable)
function groups(c: Collection) {
  const units = {
    minute: tr('分钟', 'Minute'),
    hour: tr('小时', 'Hour'),
    day: tr('日', 'Day'),
    week: tr('周', 'Week'),
    month: tr('月', 'Month'),
    quarter: tr('季度', 'Quarter'),
    year: tr('年', 'Year'),
  }
  return c.fields
    .filter((f) => f.groupable && !['file', 'textarea'].includes(f.control))
    .flatMap((f) => {
      const item = { key: f.name, name: f.name, label: label(f), unit: '' }
      if (!c.calendar[f.name] || !f.sortable || !f.operators.includes('isNull')) return [item]
      return [
        item,
        ...Object.entries(units)
          .filter(([unit]) => c.calendar[f.name]!.includes(unit))
          .map(([unit, title]) => ({
            name: f.name,
            key: f.name + ':' + unit,
            label: item.label + ' · ' + title,
            unit,
          })),
      ]
    })
}
const zoned = computed(
  () =>
    form.value.dimension?.includes(':') &&
    source.value?.fields.some((f) => f.name === form.value.dimension.split(':')[0] && f.zoned),
)
const factors = ref(['', ''])
function numbers(c: Collection) {
  return c.fields.filter((f) => f.metrics.some((metric) => metric.startsWith('sum')))
}
function validProduct(c: Collection, pair: string[]) {
  const fields = numbers(c)
  return pair.length === 2 && pair.every((name) => fields.some((f) => f.name === name))
}
const periodLimit = 20
const canFill = (metric: string, dimension?: string) =>
  dimension?.includes(':') && /^(count|sum|mul)/.test(metric)
// Input is newest first. Stop at the display limit even for multi-year gaps.
function fillPeriods(rows: Row[], unit: string) {
  if (rows.length < 2) return rows
  const last = periodIndex(unit, rows[0]!.bucket)
  if (!Number.isFinite(last)) return rows
  const result: Row[] = []
  let index = 0
  for (let offset = 0; offset < periodLimit && index < rows.length; offset++) {
    const bucket = periodLabel(unit, last - offset)
    result.push(rows[index]!.bucket === bucket ? rows[index++]! : { bucket, value: 0 })
  }
  return result
}
// Bind dates to the original column so the database can use a range index.
const dayRanges = [7, 30, 90, 365]
const zones = ['UTC', ...Intl.supportedValuesOf('timeZone')]
function dateBounds({ start, end, days, zone = 'UTC' }: Row) {
  if (!zones.includes(zone)) return null
  try {
    if (days != null) {
      if (start || end || !dayRanges.includes(days)) return null
      const now = today(zone)
      start = now.subtract({ days: days - 1 }).toString()
      end = now.toString()
    }
    if (start && parseDate(start).toString() !== start) return null
    if (end && (parseDate(end).toString() !== end || end === '9999-12-31')) return null
    if (start && end && start > end) return null
    const midnight = (date: ReturnType<typeof parseDate>) =>
      zone === 'UTC'
        ? date.toString()
        : date.toDate(zone).toISOString().slice(0, 19).replace('T', ' ')
    const bounds: Row = {}
    if (start) bounds.gte = midnight(parseDate(start))
    if (end) bounds.lt = midnight(parseDate(end).add({ days: 1 }))
    return bounds
  } catch {
    return null
  }
}
const emptyFilter = () => ({ filters: [], combine: 'and' })
function resetMetric() {
  chart.value = { ...chartDefaults }
  form.value.criteria = emptyFilter()
  Object.assign(form.value, { metric: 'countRows', dimension: '' })
  factors.value = ['', '']
}
function metricLabels(): Record<string, string> {
  return {
    countRows: tr('记录数', 'Rows'),
    expression: tr('乘积总和', 'Sum of products'),
    count: tr('非空数', 'Count'),
    countDistinct: tr('去重计数', 'Distinct count'),
    sum: tr('总和', 'Sum'),
    sumDistinct: tr('去重求和', 'Distinct sum'),
    avgDistinct: tr('去重平均值', 'Distinct average'),
    avg: tr('平均值', 'Average'),
    stddevPop: tr('总体标准差', 'Population standard deviation'),
    stddevSamp: tr('样本标准差', 'Sample standard deviation'),
    varPop: tr('总体方差', 'Population variance'),
    varSamp: tr('样本方差', 'Sample variance'),
    min: tr('最小值', 'Minimum'),
    max: tr('最大值', 'Maximum'),
  }
}
function metrics(c: Collection) {
  const names = metricLabels()
  return [
    { key: 'countRows', text: names.countRows },
    ...(numbers(c).length ? [{ key: 'mul', text: names.expression }] : []),
    ...c.fields.flatMap((f) =>
      f.metrics.map((key) => ({
        key,
        text: label(f) + ' · ' + names[key.slice(0, -f.name.length)],
      })),
    ),
  ]
}
let loading: AbortController | undefined
onUnmounted(() => loading?.abort())
const panelLimit = 50
const copyLimit = 200 // Maximum nested inserts per relation.
const panelFields = 'title source metric dimension criteria positionX positionY width height'
const copying = ref(false)
const panelScope = computed(() => ({ [parent.name]: { eq: active.value } }))
function panelWindow(fields: string, signal: AbortSignal) {
  return windowRows(panels, fields, panelLimit + 1, signal, panelScope.value)
}
async function readLayout(signal: AbortSignal) {
  const rows = await panelWindow('title positionX positionY width height', signal)
  if (rows.length > panelLimit) throw Error('panelWindow')
  return rows
}
// Watch the page containing the open dashboard. Keep one SSE connection
// even when the directory spans more pages than the browser can stream.
function observeAccess(signal: AbortSignal) {
  if (!boards.live || writable(boards)) return
  const { key, display, maxLimit } = boards
  const directory = list.value
  const index = directory.findIndex((row) => row[key] === active.value)
  const start = Math.floor(Math.max(0, index) / maxLimit) * maxLimit
  const page = directory.slice(start, start + maxLimit)
  function reconcile(rows: Row[], expected: Row[], full: boolean) {
    if (
      signal.aborted ||
      (rows.length === expected.length &&
        rows.every((r, i) => r[key] === expected[i][key] && r[display] === expected[i][display]))
    )
      return
    if (!full) {
      list.value = []
      void load(true)
      return
    }
    list.value = rows
    // A complete single-page snapshot can update the picker in place.
    if (current.value && directory.length < maxLimit && rows.length < maxLimit) return
    if (!current.value) active.value = rows[0]?.[key] ?? ''
    void load()
  }
  function lost() {
    if (signal.aborted) return
    loading?.abort()
    list.value = []
    active.value = ''
    cards.value = []
    values.value = {}
    complete.value = false
    error.value = message(Error('connection'))
  }
  const stop = watchRows(
    `subscription DashboardAccess($after:ID){
      rows:${boards.name}(after:$after,limit:${maxLimit}){${key} ${display}}
    }`,
    { after: directory[start - 1]?.[key] },
    (rows) =>
      reconcile(
        rows,
        directory.length < maxLimit ? list.value : page,
        !start && rows.length < maxLimit,
      ),
    lost,
  )
  // A full page cannot report grants beyond its last key. Recheck the
  // compact directory without overlapping requests or reloading metrics.
  let timer: ReturnType<typeof setTimeout>
  async function checkDirectory() {
    try {
      reconcile(await windowRows(boards, display, Infinity, signal), directory, true)
      if (!signal.aborted) timer = setTimeout(checkDirectory, 3000)
    } catch {
      lost()
    }
  }
  if (directory.length >= maxLimit) timer = setTimeout(checkDirectory, 3000)
  signal.addEventListener(
    'abort',
    () => {
      stop()
      clearTimeout(timer)
    },
    { once: true },
  )
}
const boardFields = boards.display + (audience ? ' ' + audience.name : '')
async function load(refresh = false) {
  loading?.abort()
  loading = new AbortController()
  const { signal } = loading
  error.value = ''
  complete.value = false
  cards.value = []
  values.value = {}
  aggregates.value = {}
  try {
    if (refresh) {
      const rows = await windowRows(boards, boardFields, Infinity, signal)
      if (signal.aborted) return
      list.value = rows
      if (!current.value) active.value = rows[0]?.[boards.key] ?? ''
    }
    observeAccess(signal)
    if (!active.value) return
    const rows = await panelWindow(panelFields, signal)
    if (signal.aborted) return
    complete.value = rows.length <= panelLimit
    cards.value = rows.slice(0, panelLimit)
    const queries: string[] = [],
      definitions: string[] = []
    const variables: Row = {}
    for (const [i, p] of cards.value.entries()) {
      const c = sources.find((t) => t.name === p.source)
      if (!c) continue
      const [metric, ...pair] = p.metric.split(':') as string[]
      if (!metrics(c).some((m) => m.key === metric)) continue
      const field = groups(c).find((f) => f.key === p.dimension)
      if (p.dimension && !field) continue
      if (metric === 'mul' ? !validProduct(c, pair) : pair.length !== 0) continue
      const params: string[] = []
      let where: Row | undefined
      if (p.criteria != null) {
        if (!validFilters(c, p.criteria, collections)) continue
        where = filterCondition(c, p.criteria.filters, p.criteria.combine, collections)
        const ranged = p.criteria.start || p.criteria.end || p.criteria.days != null
        if ((ranged || p.criteria.zone) && !field?.unit) continue
        if (
          !where &&
          !ranged &&
          !p.criteria.zone &&
          !(field?.unit && p.criteria.chart) &&
          !(p.criteria.fill === true && canFill(p.metric, p.dimension))
        )
          continue
      }
      if (field?.unit) {
        params.push('bucket:{' + field.name + ':' + field.unit + '}')
        const bounds = dateBounds(p.criteria ?? {})
        if (!bounds) continue
        const dated = { [field.name]: { isNull: false, ...bounds } }
        if (p.criteria?.zone) {
          if (!c.fields.some((f) => f.name === field.name && f.zoned)) continue
          definitions.push('$zone' + i + ':String!')
          variables['zone' + i] = p.criteria.zone
          params.push('timeZone:$zone' + i)
        }
        where = where ? { ...dated, and: [where] } : dated
      }
      if (where) {
        const key = 'where' + i
        definitions.push('$' + key + ':' + c.args.where + '!')
        variables[key] = where
        params.push('where:$' + key)
      }
      let order = metric,
        selection = metric
      if (metric === 'mul') {
        const key = 'expr' + i
        definitions.push('$' + key + ':' + c.typeName + 'Expression!')
        variables[key] = { sum: { mul: pair.map((column) => ({ column })) } }
        order = 'aggregate'
        selection = 'aggregate(expr:$' + key + ')'
      }
      if (field) {
        const rank = !field.unit && c.groupRanks.find((r) => r.metric === metric)
        if (rank) selection += ' position:' + rank.field
        const sort = (field.unit ? field.name : order) + (rank ? ':descNullsLast' : ':desc')
        params.push('orderBy:{' + sort + '},limit:' + periodLimit)
      }
      const args = params.length ? '(' + params.join(',') + ')' : ''
      queries.push(
        'p' +
          i +
          ':' +
          c.name +
          args +
          '{' +
          (field ? 'bucket:' + field.name : '') +
          ' value:' +
          selection +
          '}',
      )
    }
    if (!queries.length) return
    const args = definitions.length ? '(' + definitions.join(',') + ')' : ''
    const result = await request(
      'query Indicators' + args + ' @columns {' + queries.join(' ') + '}',
      variables,
      signal,
      undefined,
      (columns) => {
        const labels = metricLabels()
        const titles: Record<string, string> = {}
        for (const col of columns) {
          if (col.name !== 'value' || !col.aggregate) continue
          const key = col.aggregate === 'count' && !col.type ? 'countRows' : col.aggregate
          titles[col.root] = labels[key]
        }
        aggregates.value = titles
      },
    )
    if (signal.aborted) return
    for (const [key, rows] of Object.entries(result) as [string, Row[]][]) {
      const card = cards.value[Number(key.slice(1))]
      if (card.dimension?.includes(':')) {
        result[key] = (
          card.criteria?.fill === true && canFill(card.metric, card.dimension)
            ? fillPeriods(rows, card.dimension.split(':')[1])
            : rows
        ).reverse()
        continue
      }
      const max = Math.max(1, ...rows.map((r) => Math.abs(Number(r.value))))
      for (const row of rows) row.width = (Math.abs(Number(row.value)) / max) * 100
    }
    values.value = result
  } catch (e) {
    if (!signal.aborted) error.value = message(e)
  }
}
onMounted(() => load(true))
function copyName(title: string) {
  return tr('副本 · ', 'Copy of ') + Array.from(title).slice(0, 92).join('')
}
const batchMode = ref<'insert' | 'update' | 'edit' | 'delete'>('insert')
const selected = shallowRef(new Set<Row>())
const page = ref(0)
const search = ref('')
const pageSize = 50
const matches = computed(() => {
  const term = search.value.trim().toLowerCase()
  return term
    ? list.value.filter((row) => row[boards.display].toLowerCase().includes(term))
    : list.value
})
const pageRows = computed(() =>
  matches.value.slice(page.value * pageSize, (page.value + 1) * pageSize),
)
const pageSelected = computed(() => pageRows.value.every((row) => selected.value.has(row)))
function togglePage() {
  const selection = new Set(selected.value)
  const remove = pageSelected.value
  for (const row of pageRows.value) {
    if (remove) selection.delete(row)
    else selection.add(row)
  }
  selected.value = selection
}
const byFilter = ref(false)
const batchCriteria = ref<{ filters: Row[]; combine: string }>(emptyFilter())
const preview = shallowRef<Row[]>([])
const batchScope = computed(() => {
  const rules = batchCriteria.value
  if (action.value !== 'batch' || !byFilter.value || !validFilters(boards, rules, collections))
    return
  return filterCondition(boards, rules.filters, rules.combine, collections)
})
watch(batchScope, (where, _, cleanup) => {
  preview.value = []
  if (!where) return
  const ctrl = new AbortController()
  const timer = setTimeout(async () => {
    try {
      const rows = await windowRows(boards, boardFields, Infinity, ctrl.signal, where)
      if (!ctrl.signal.aborted) preview.value = rows
    } catch (e) {
      if (!ctrl.signal.aborted) error.value = message(e)
    }
  }, 250)
  cleanup(() => {
    clearTimeout(timer)
    ctrl.abort()
  })
})
const names = ref('')
const batchNames = computed(() =>
  names.value
    .split(/\r?\n/)
    .map((name) => name.trim())
    .filter(Boolean),
)
const canShare = computed(
  () => list.value.length && audience?.writable && boards.args.expectedCount,
)
const canEditEach = computed(
  () =>
    list.value.length &&
    boards.args.changes &&
    boards.fields.some((f) => f.name === boards.display && f.writable),
)
const patches = shallowReactive(new Map<Row, Row>())
function editField(row: Row, key: string, event: Event) {
  const patch = { ...patches.get(row) }
  const value = (event.target as HTMLInputElement).value
  if (row[key] === value) delete patch[key]
  else patch[key] = value
  if (Object.keys(patch).length) patches.set(row, patch)
  else patches.delete(row)
}
function audienceLabel(option: string) {
  return option === 'selected'
    ? tr('编辑团队、指定读者和角色', 'Editors, selected readers and roles')
    : option === 'editors'
      ? tr('仅编辑、发布者和管理员', 'Editors, publishers and admins')
      : tr('全团队', 'Whole team')
}
const canRemove = computed(() => list.value.length && boards.canDelete && boards.args.expectedCount)
function resetSelection() {
  patches.clear()
  byFilter.value = false
  batchCriteria.value = emptyFilter()
  selected.value = new Set()
  page.value = 0
  search.value = ''
  error.value = ''
}
function openBatch() {
  open('board')
  action.value = 'batch'
  batchMode.value = boards.canCreate
    ? 'insert'
    : canShare.value
      ? 'update'
      : canEditEach.value
        ? 'edit'
        : 'delete'
  resetSelection()
  names.value = ''
  if (audience) form.value[audience.name] = ''
}
const batchShare = computed(() => action.value === 'batch' && batchMode.value === 'update')
const audienceOptions = computed(() =>
  audience?.options?.filter(
    (v) =>
      v !== 'selected' ||
      (batchShare.value && sharing.length) ||
      (action.value === 'board' &&
        entry.value &&
        (sharing.length || entry.value[audience.name] === v)),
  ),
)
const choosing = computed(() => {
  if (!audience || !sharing.length || form.value[audience.name] !== 'selected') return
  if (batchShare.value) {
    const rows = byFilter.value ? preview.value : selected.value
    return Array.from(rows, (row) => row[boards.key] as string).sort()
  }
  if (action.value === 'board' && !deleting.value && entry.value)
    return [entry.value[boards.key] as string]
})
type Recipients = Awaited<ReturnType<typeof loadMemberships>> & ReturnType<typeof membershipState>
const readerData = shallowRef<Recipients[]>()
watch(choosing, (ids, _, cleanup) => {
  readerData.value = undefined
  if (!ids?.length) return
  const ctrl = new AbortController()
  cleanup(() => ctrl.abort())
  Promise.all(
    sharing.map(async ({ link, target }) => {
      const result = await loadMemberships(boards, ids, link, target, ctrl.signal, true)
      return shallowReactive({ ...result, ...membershipState(result.memberships) })
    }),
  )
    .then((result) => {
      if (!ctrl.signal.aborted) readerData.value = result
    })
    .catch((e) => {
      if (!ctrl.signal.aborted) error.value = message(e)
    })
})
function sharingEdits() {
  const ids = choosing.value
  if (!ids) return []
  if (!ids.length || !readerData.value) throw Error('stale')
  const edits = readerData.value.flatMap(({ memberships, members, mixed }) => {
    if (memberships.length !== ids.length || memberships.some((m, i) => m.id !== ids[i]))
      throw Error('stale')
    return membershipEdits(memberships, members, mixed)
  })
  return [{ c: boards, edits }]
}
function snapshot(row: Row) {
  return Object.fromEntries(
    [boards.key, boards.display, ...(audience ? [audience.name] : [])].map((key) => [
      key,
      { eq: row[key] },
    ]),
  )
}
async function saveBatch() {
  const op = batchMode.value
  if (op === 'insert') {
    const titles = batchNames.value
    if (!titles.length || titles.some((name) => Array.from(name).length > 100))
      throw Error('boardNames')
    if (new Set(titles).size !== titles.length) throw Error('duplicateBoards')
    const result = await change(
      boards,
      op,
      titles.map((name) => ({ [boards.display]: name })),
    )
    active.value = result[0][boards.key]
  } else if (op === 'edit') {
    const edits = Array.from(patches, ([row, patch]) => {
      if (boards.display in patch) {
        const name = patch[boards.display].trim()
        if (!name || Array.from(name).length > 100) throw Error('boardNames')
        patch = { ...patch, [boards.display]: name }
      }
      return { id: row[boards.key], expected: snapshot(row), patch }
    })
    if (!edits.length) return
    await guardedEdit(...mutationGroups(edits).map((edits) => ({ c: boards, edits })))
  } else {
    const scope = batchScope.value
    if (byFilter.value && (!scope || !preview.value.length)) throw Error('stale')
    const snapshots = byFilter.value
      ? preview.value.map(snapshot)
      : Array.from(selected.value, snapshot)
    const patch = op === 'update' ? { [audience!.name]: form.value[audience!.name] } : {}
    await change(boards, op, patch, [snapshots, scope], undefined, undefined, sharingEdits())
  }
  action.value = ''
  await load(true)
}
async function duplicateBoard() {
  let rows = cards.value
  if (!complete.value) {
    const { signal } = loading!
    copying.value = true
    try {
      rows = await windowRows(panels, panelFields, copyLimit + 1, signal, panelScope.value)
      if (signal.aborted || action.value || editing.value) return
      if (rows.length > copyLimit) {
        error.value = tr(
          '一次最多复制 200 个面板，请减少面板数量后重试。',
          'Reduce the dashboard to 200 panels or fewer and try again.',
        )
        return
      }
    } catch (e) {
      if (!signal.aborted) error.value = message(e)
      return
    } finally {
      copying.value = false
    }
  }
  open('board')
  if (audience?.creatable) {
    const value = current.value![audience.name]
    form.value[audience.name] = value === 'selected' ? 'editors' : value
  }
  form.value[boards.display] = copyName(current.value![boards.display])
  form.value[parent.reverse] = rows.map((card) => {
    const { [panels.key]: _id, ...fields } = card
    return fields
  })
}
function open(kind: 'board' | 'panel' | 'copy', row?: Row, remove = false) {
  error.value = ''
  destination.value = active.value
  action.value = kind
  entry.value = kind === 'copy' ? undefined : row
  deleting.value = remove
  chart.value = { ...chartDefaults, ...row?.criteria?.chart }
  const [metric, ...pair] = (row?.metric ?? 'countRows').split(':')
  factors.value = pair.length === 2 ? pair : ['', '']
  form.value =
    kind === 'board'
      ? { [boards.display]: row?.[boards.display] ?? '' }
      : {
          title: kind === 'copy' ? copyName(row!.title) : (row?.title ?? ''),
          source: row?.source ?? sources[0]?.name,
          metric,
          dimension: row?.dimension ?? '',
          criteria: row?.criteria == null ? emptyFilter() : structuredClone(toRaw(row.criteria)),
        }
  if (kind === 'board' && audience && (row ? audience.writable : audience.creatable))
    form.value[audience.name] = row?.[audience.name] ?? audience.options?.[0]
  if (
    kind !== 'board' &&
    source.value &&
    !validFilters(source.value, form.value.criteria, collections)
  )
    form.value.criteria = null
}
async function save() {
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    if (action.value === 'batch') return await saveBatch()
    const board = action.value === 'board',
      c = board ? boards : panels
    const row = entry.value,
      patch = { ...form.value }
    if (!board) {
      if (!deleting.value && patch.metric === 'mul') {
        patch.metric = ['mul', ...factors.value].join(':')
        if (
          !source.value ||
          !validProduct(source.value, factors.value) ||
          patch.metric.length > 120
        ) {
          error.value = tr('请选择两个有效的数值字段。', 'Choose two valid numeric fields.')
          return
        }
      }
      if (!deleting.value) {
        if (!source.value || !validFilters(source.value, patch.criteria, collections)) {
          error.value = tr('请补全或移除无效的筛选条件。', 'Complete or remove invalid filters.')
          return
        }
        if (
          patch.dimension &&
          (patch.dimension.length > 120 ||
            !groups(source.value).some((f) => f.key === patch.dimension))
        ) {
          error.value = tr('请重新选择分组。', 'Choose a valid group.')
          return
        }
        if (patch.dimension?.includes(':') && Object.entries(chartDefaults).some(
          ([key, value]) => chart.value[key as keyof typeof chartDefaults] !== value,
        )) patch.criteria.chart = { ...chart.value }
        else delete patch.criteria.chart
        if (!canFill(patch.metric, patch.dimension) || !patch.criteria.fill)
          delete patch.criteria.fill
        if (!patch.dimension?.includes(':') || !patch.criteria.days) delete patch.criteria.days
        for (const key of ['start', 'end'])
          if (patch.criteria.days || !patch.dimension?.includes(':') || !patch.criteria[key])
            delete patch.criteria[key]
        if (!zoned.value || patch.criteria.zone === 'UTC') delete patch.criteria.zone
        if (!dateBounds(patch.criteria)) {
          error.value = tr(
            '请选择有效日期，开始日期不能晚于结束日期。',
            'Choose valid dates with the start on or before the end.',
          )
          return
        }
        if (
          !patch.criteria.filters.length &&
          !patch.criteria.chart &&
          !patch.criteria.fill &&
          !patch.criteria.start &&
          !patch.criteria.end &&
          !patch.criteria.days &&
          !patch.criteria.zone
        )
          patch.criteria = null
      }
      if (!deleting.value && destination.value !== active.value) {
        const where = { [parent.name]: { eq: destination.value } }
        const { rows } = await request(
          `query Capacity($where:${panels.args.where}!){rows:${panels.name}(where:$where,offset:${panelLimit - 1},limit:1){${panels.key}}}`,
          { where },
        )
        if (rows.length) {
          error.value = tr(
            '目标仪表盘已有 50 个面板，请选择其他仪表盘。',
            'This dashboard has 50 panels. Choose another dashboard.',
          )
          return
        }
        if (row)
          Object.assign(patch, { positionX: null, positionY: null, width: null, height: null })
      }
      if (!row || destination.value !== active.value) patch[parent.name] = destination.value
      if (!patch.dimension) patch.dimension = null
    }
    const result = await change(
      c,
      deleting.value ? 'delete' : row ? 'update' : 'insert',
      patch,
      row
        ? board && boards.args.expectedCount
          ? [[snapshot(row)]]
          : condition(c, [row])
        : undefined,
      undefined,
      undefined,
      sharingEdits(),
    )
    if (!deleting.value) active.value = board ? result[0][c.key] : destination.value
    action.value = ''
    await load(board)
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <section class="page">
    <div class="line flex-wrap" :inert="editing">
      <h1>{{ label(boards) }}</h1>
      <select
        v-if="list.length"
        v-model="active"
        :aria-label="tr('选择仪表盘', 'Select dashboard')"
        @change="load()">
        <option v-for="r in list" :key="r[boards.key]" :value="r[boards.key]">
          {{ r[boards.display] }}
        </option>
      </select>
      <UButton
        v-if="current && writable(boards)"
        variant="ghost"
        icon="i-lucide-pencil"
        :aria-label="tr('编辑仪表盘', 'Edit dashboard')"
        @click="open('board', current)" />
      <UButton
        v-if="
          current &&
          (complete || cards.length) &&
          parent.reverse &&
          boards.canCreate &&
          panels.canCreate
        "
        variant="ghost"
        icon="i-lucide-copy"
        :aria-label="tr('复制仪表盘', 'Duplicate dashboard')"
        :loading="copying"
        @click="duplicateBoard" />
      <UButton
        v-if="current && boards.canDelete"
        variant="ghost"
        icon="i-lucide-trash"
        color="error"
        :aria-label="tr('删除仪表盘', 'Delete dashboard')"
        @click="open('board', current, true)" />
      <UButton
        class="ml-auto"
        variant="ghost"
        icon="i-lucide-refresh-cw"
        :aria-label="tr('刷新', 'Refresh')"
        @click="load(true)" />
      <UButton
        v-if="boards.canCreate || canShare || canEditEach || canRemove"
        variant="outline"
        @click="openBatch">
        {{ tr('批量管理', 'Manage dashboards') }}
      </UButton>
      <UButton v-if="boards.canCreate" variant="outline" @click="open('board')">
        {{ tr('新建仪表盘', 'New dashboard') }}
      </UButton>
      <UButton
        v-if="current && complete && panels.canCreate && cards.length < panelLimit"
        @click="open('panel')">
        {{ tr('添加面板', 'Add panel') }}
      </UButton>
    </div>
    <p v-if="error && !action" role="alert" class="warning">{{ error }}</p>
    <div v-if="!cards.length" class="empty">{{ tr('暂无面板', 'No panels') }}</div>
    <PanelGrid
      v-if="cards.length"
      v-model:editing="editing"
      :panels="panels"
      :cards="cards"
      :scope="panelScope"
      :read-layout="readLayout"
      v-slot="{ card, index: i }">
      <div v-if="!editing" class="line mb-3">
        <h2>{{ card.title }}</h2>
        <small class="text-muted">{{ aggregates['p' + i] }}</small>
        <UButton
          v-if="writable(panels)"
          class="ml-auto"
          variant="ghost"
          icon="i-lucide-pencil"
          :aria-label="tr('编辑面板', 'Edit panel')"
          @click="open('panel', card)" />
        <UButton
          v-if="panels.canCreate && cards.length < panelLimit"
          variant="ghost"
          icon="i-lucide-copy"
          :aria-label="tr('复制面板', 'Duplicate panel')"
          @click="open('copy', card)" />
        <UButton
          v-if="panels.canDelete"
          variant="ghost"
          icon="i-lucide-trash"
          :aria-label="tr('删除面板', 'Delete panel')"
          @click="open('panel', card, true)" />
      </div>
      <p v-if="!values['p' + i]?.length">{{ tr('暂无可用数据', 'No data available') }}</p>
      <TimeSeries
        v-else-if="card.dimension?.includes(':')"
        :chart="card.criteria?.chart ?? undefined"
        :unit="card.dimension.split(':')[1]"
        :rows="values['p' + i]" />
      <div v-for="(row, j) in values['p' + i]" :key="j">
        <template v-if="card.dimension">
          <div class="line my-2">
            <span
              v-if="row.position != null"
              class="text-muted tabular-nums"
              :aria-label="tr('排名', 'Rank') + ' ' + row.position">
              #{{ row.position }}
            </span>
            <span class="truncate">{{ display(row.bucket) || '—' }}</span>
            <strong class="ml-auto">{{ row.value ?? '—' }}</strong>
          </div>
          <div v-if="row.width != null" class="rounded bg-muted h-2">
            <div class="bg-primary rounded h-full" :style="{ width: row.width + '%' }" />
          </div>
        </template>
        <strong v-else class="text-3xl">{{ row.value ?? '—' }}</strong>
      </div>
    </PanelGrid>
    <dialog :open="!!action" @keydown.esc="action = ''">
      <form v-if="action" class="panel" @submit.prevent="save">
        <div class="body">
          <h2 v-if="action === 'batch'">{{ tr('批量管理仪表盘', 'Manage dashboards') }}</h2>
          <h2 v-else>
            {{
              deleting
                ? tr('确认删除？', 'Confirm deletion?')
                : action === 'board'
                  ? form[parent.reverse]
                    ? tr('复制仪表盘', 'Duplicate dashboard')
                    : label(boards)
                  : action === 'copy'
                    ? tr('复制面板', 'Duplicate panel')
                    : label(panels)
            }}
          </h2>
          <p v-if="error" role="alert" class="warning">{{ error }}</p>
          <p v-if="deleting">{{ entry?.[action === 'board' ? boards.display : panels.display] }}</p>
          <template v-else-if="action === 'board' || action === 'batch'">
            <template v-if="action === 'batch'">
              <label class="control">
                {{ tr('批量操作', 'Batch action') }}
                <select v-model="batchMode" @change="resetSelection">
                  <option v-if="boards.canCreate" value="insert">
                    {{ tr('新建仪表盘', 'Create dashboards') }}
                  </option>
                  <option v-if="canShare" value="update">
                    {{ tr('修改共享范围', 'Change access') }}
                  </option>
                  <option v-if="canEditEach" value="edit">
                    {{ tr('逐项编辑', 'Edit individually') }}
                  </option>
                  <option v-if="canRemove" value="delete">
                    {{ tr('删除仪表盘', 'Delete dashboards') }}
                  </option>
                </select>
              </label>
              <label v-if="batchMode === 'insert'" class="control">
                {{ tr('仪表盘名称（每行一个）', 'Dashboard names (one per line)') }}
                <textarea v-model="names" rows="6" required />
              </label>
              <template v-else>
                <label v-if="batchMode !== 'edit'" class="line">
                  <input v-model="byFilter" type="checkbox" />
                  {{ tr('按条件选择', 'Select by filter') }}
                </label>
                <template v-if="byFilter">
                  <FilterRules
                    :c="boards"
                    :all="collections"
                    v-model:filters="batchCriteria.filters"
                    v-model:combine="batchCriteria.combine" />
                  <p>{{ tr('匹配的仪表盘', 'Matching dashboards') }} · {{ preview.length }}</p>
                  <p class="text-muted">
                    {{
                      tr(
                        '仅处理预览中的记录。记录已更改或不再匹配时，整批取消。',
                        'Only previewed dashboards are affected. Changes or lost matches cancel the batch.',
                      )
                    }}
                  </p>
                  <ul class="max-h-40 overflow-auto">
                    <li v-for="r in preview.slice(0, pageSize)" :key="r[boards.key]">
                      {{ r[boards.display] }}
                    </li>
                  </ul>
                  <p v-if="preview.length > pageSize">
                    {{ tr('仅显示前 50 项', 'Showing the first 50 items') }}
                  </p>
                </template>
                <template v-else>
                  <template v-if="list.length > pageSize">
                    <input
                      v-model="search"
                      type="search"
                      :aria-label="tr('搜索仪表盘', 'Search dashboards')"
                      :placeholder="tr('搜索仪表盘', 'Search dashboards')"
                      @input="page = 0" />
                    <div class="line">
                      <UButton
                        type="button"
                        variant="ghost"
                        v-if="batchMode !== 'edit'"
                        :disabled="!pageRows.length"
                        @click="togglePage">
                        {{
                          pageSelected && pageRows.length
                            ? tr('取消选择本页', 'Deselect page')
                            : tr('选择本页', 'Select page')
                        }}
                      </UButton>
                      <UButton type="button" variant="ghost" :disabled="!page" @click="page--">
                        {{ tr('上一页', 'Previous') }}
                      </UButton>
                      {{ matches.length ? page + 1 : 0 }} /
                      {{ Math.ceil(matches.length / pageSize) }}
                      <UButton
                        type="button"
                        variant="ghost"
                        :disabled="(page + 1) * pageSize >= matches.length"
                        @click="page++">
                        {{ tr('下一页', 'Next') }}
                      </UButton>
                    </div>
                  </template>
                  <fieldset v-if="batchMode === 'edit'" class="grid gap-2 max-h-96 overflow-auto">
                    <legend>{{ tr('已修改', 'Changed') }} · {{ patches.size }}</legend>
                    <div v-for="r in pageRows" :key="r[boards.key]" class="grid gap-1">
                      <label class="control">
                        {{ r[boards.display] }}
                        <input
                          :value="patches.get(r)?.[boards.display] ?? r[boards.display]"
                          required
                          maxlength="100"
                          @input="editField(r, boards.display, $event)" />
                      </label>
                      <select
                        v-if="audience?.writable"
                        :aria-label="label(audience) + ' · ' + r[boards.display]"
                        :value="patches.get(r)?.[audience.name] ?? r[audience.name]"
                        @change="editField(r, audience.name, $event)">
                        <option
                          v-for="option in audience.options"
                          :key="option"
                          :value="option"
                          :disabled="option === 'selected' && r[audience.name] !== 'selected'">
                          {{ audienceLabel(option) }}
                        </option>
                      </select>
                    </div>
                  </fieldset>
                  <fieldset v-else class="grid gap-2 max-h-60 overflow-auto">
                    <legend>
                      {{ tr('选择仪表盘', 'Choose dashboards') }} · {{ selected.size }} /
                      {{ list.length }}
                    </legend>
                    <label v-for="r in pageRows" :key="r[boards.key]" class="line">
                      <input type="checkbox" v-model="selected" :value="r" />
                      {{ r[boards.display] }}
                    </label>
                  </fieldset>
                </template>
                <p v-if="batchMode === 'delete'" class="warning">
                  {{
                    tr(
                      '所选仪表盘及其中的面板将永久删除。',
                      'Selected dashboards and their panels will be permanently deleted.',
                    )
                  }}
                </p>
              </template>
            </template>
            <label v-else class="control">
              {{ tr('仪表盘名称', 'Dashboard name') }}
              <input v-model.trim="form[boards.display]" required maxlength="100" />
            </label>
            <label
              v-if="
                audience && audience.name in form && (action === 'board' || batchMode === 'update')
              "
              class="control">
              {{ label(audience) }}
              <select v-model="form[audience.name]" required>
                <option v-if="action === 'batch'" disabled value="">
                  {{ tr('请选择共享范围', 'Choose access') }}
                </option>
                <option v-for="option in audienceOptions" :key="option" :value="option">
                  {{ audienceLabel(option) }}
                </option>
              </select>
            </label>
            <p v-if="batchShare && choosing" class="text-muted">
              {{
                tr(
                  '半选项保留各仪表盘的原设置。更改所选仪表盘会重新加载名单。',
                  'Mixed items keep their original settings. Changing dashboards reloads the lists.',
                )
              }}
            </p>
            <RelationInput
              v-for="group in readerData"
              :key="group.candidates.target.name"
              v-model="group.members"
              :mixed="group.mixed"
              @toggle="group.mixed.delete($event)"
              :page="group.candidates"
              :pinned="group.pinned"
              :title="label(group.candidates.target)"
              multiple />
          </template>
          <template v-else>
            <label v-if="list.length > 1 && parent.writable" class="control">
              {{ tr('目标仪表盘', 'Destination dashboard') }}
              <select v-model="destination" :disabled="busy">
                <option v-for="r in list" :key="r[boards.key]" :value="r[boards.key]">
                  {{ r[boards.display] }}
                </option>
              </select>
            </label>
            <label class="control">
              {{ tr('面板标题', 'Panel title') }}
              <input v-model.trim="form.title" maxlength="100" required />
            </label>
            <label class="control">
              {{ tr('数据源', 'Source') }}
              <select v-model="form.source" @change="resetMetric">
                <option v-for="c in sources" :key="c.name" :value="c.name">{{ label(c) }}</option>
              </select>
            </label>
            <template v-if="source">
              <label class="control">
                {{ tr('指标', 'Metric') }}
                <select v-model="form.metric">
                  <option v-for="m in metrics(source)" :key="m.key" :value="m.key">
                    {{ m.text }}
                  </option>
                </select>
              </label>
              <template v-if="form.metric === 'mul'">
                <label
                  v-for="(title, i) in [
                    tr('第一个因子', 'First factor'),
                    tr('第二个因子', 'Second factor'),
                  ]"
                  :key="i"
                  class="control">
                  {{ title }}
                  <select required v-model="factors[i]">
                    <option disabled value="">{{ tr('选择字段', 'Select field') }}</option>
                    <option v-for="f in numbers(source)" :key="f.name" :value="f.name">
                      {{ label(f) }}
                    </option>
                  </select>
                </label>
              </template>
              <label class="control">
                {{ tr('分组', 'Group by') }}
                <select v-model="form.dimension">
                  <option value="">{{ tr('不分组', 'None') }}</option>
                  <option v-for="f in groups(source)" :key="f.key" :value="f.key">
                    {{ f.label }}
                  </option>
                </select>
              </label>
              <template v-if="form.criteria && form.dimension?.includes(':')">
                <label class="control">
                  {{ tr('曲线类型', 'Curve type') }}
                  <select v-model="chart.curveType">
                    <option value="smooth">{{ tr('平滑', 'Smooth') }}</option>
                    <option value="straight">{{ tr('直线', 'Straight') }}</option>
                    <option value="stepline">{{ tr('阶梯', 'Stepline') }}</option>
                  </select>
                </label>
                <label class="control">
                  {{ tr('区域填充', 'Area fill') }}
                  <select v-model="chart.fillType">
                    <option value="gradient">{{ tr('渐变', 'Gradient') }}</option>
                    <option value="solid">{{ tr('纯色', 'Solid') }}</option>
                    <option value="disabled">{{ tr('无填充', 'None') }}</option>
                  </select>
                </label>
                <UCheckbox v-model="chart.showXAxis" :label="tr('显示横轴', 'Show X axis')" />
                <UCheckbox v-model="chart.showYAxis" :label="tr('显示纵轴', 'Show Y axis')" />
                <label v-if="zoned" class="control">
                  {{ tr('报表时区', 'Report time zone') }}
                  <select
                    :value="form.criteria.zone ?? 'UTC'"
                    @change="form.criteria.zone = ($event.target as HTMLSelectElement).value">
                    <option v-for="zone in zones" :key="zone" :value="zone">{{ zone }}</option>
                  </select>
                </label>
                <label class="control">
                  {{ tr('日期范围', 'Date range') }}
                  <select
                    :value="form.criteria.days ?? 0"
                    @change="
                      form.criteria.days = Number(($event.target as HTMLSelectElement).value)
                    ">
                    <option :value="0">{{ tr('自定义或不限', 'Custom or all dates') }}</option>
                    <option v-for="days in dayRanges" :key="days" :value="days">
                      {{
                        tr(
                          '最近 ' + days + ' 天（含今天）',
                          'Last ' + days + ' days (including today)',
                        )
                      }}
                    </option>
                  </select>
                </label>
                <template v-if="!form.criteria.days">
                  <label class="control">
                    {{ tr('开始日期', 'Start date') }}
                    <input type="date" v-model="form.criteria.start" />
                  </label>
                  <label class="control">
                    {{ tr('结束日期（含当天）', 'End date (inclusive)') }}
                    <input type="date" max="9999-12-30" v-model="form.criteria.end" />
                  </label>
                </template>
              </template>
              <UCheckbox
                v-if="form.criteria && canFill(form.metric, form.dimension)"
                v-model="form.criteria.fill"
                :label="
                  tr('空缺时段补零（最近 20 期）', 'Fill missing periods with zero (latest 20)')
                " />
              <FilterRules
                v-if="form.criteria"
                :key="source.name"
                :c="source"
                :all="collections"
                v-model:filters="form.criteria.filters"
                v-model:combine="form.criteria.combine" />
              <UButton v-else variant="soft" @click="form.criteria = emptyFilter()">
                {{ tr('清除失效筛选', 'Clear invalid filters') }}
              </UButton>
            </template>
          </template>
        </div>
        <div class="actions">
          <UButton variant="ghost" color="neutral" @click="action = ''">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            v-if="action === 'batch'"
            type="submit"
            :loading="busy"
            :disabled="
              !!choosing
                ? !readerData
                : batchMode === 'insert'
                  ? !batchNames.length
                  : batchMode === 'edit'
                    ? !patches.size
                    : byFilter
                      ? !preview.length
                      : !selected.size
            "
            :color="batchMode === 'delete' ? 'error' : 'primary'">
            {{ batchMode === 'delete' ? tr('确认删除', 'Delete') : tr('保存', 'Save') }}
          </UButton>
          <UButton
            v-else
            type="submit"
            :disabled="!!choosing && !readerData"
            :loading="busy"
            :color="deleting ? 'error' : 'primary'">
            {{ deleting ? tr('确认删除', 'Delete') : tr('保存', 'Save') }}
          </UButton>
        </div>
      </form>
    </dialog>
  </section>
</template>
