<script setup lang="ts">
import { minCardWidth, maxCardWidth, templateLimit, cardIcons, useCards } from './useCards'
import ColumnResize from './ColumnResize.vue'
import { heights, useColumns } from './useColumns'
import StockWatch from './StockWatch.vue'
import AiDraft from './AiDraft.vue'
import NotificationPreference from './NotificationPreference.vue'
import { useMentions } from './mentions'
import { useToast } from '@nuxt/ui/composables'
import {
  defineAsyncComponent,
  shallowReactive,
  shallowRef,
  computed,
  ref,
  watch,
  onUnmounted,
  useTemplateRef,
} from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Papa from 'papaparse'
import {
  invitations,
  notificationPreference,
  chatEnabled,
  stockWatchEnabled,
  generationEnabled,
  registration,
  request,
  change,
  guardedEdit,
  updateMatches,
  listOperations,
  queryArguments,
  type EditBatch,
  type PrepareEdit,
  type QueryBatch,
  projection,
  watchRows,
  type Collection,
  type Membership,
  type MembershipEdit,
  type Row,
  type Field,
} from './api'
import { useOperations } from './useOperations'
import { useRoles, roleField } from './useRoles'
import { tr, childLabel, label, display, roleLabel, message, metadataFailure } from './locale'
import {
  childForm,
  relatedInput,
  type RelatedDraft,
  createValues,
  type ChildDraft,
  filterCondition,
  permissionField,
  permissionFields,
  membershipLinks,
  validFilters,
  groupRows,
  convert,
  condition,
  criterion,
  searchCondition,
  options,
  relationChoices,
  csvRows,
  loadMemberships,
  membershipState,
  membershipEdits,
  listChoices,
  moveNodes,
  removeFolders,
  ancestorSelection,
  folderLabels,
  referenceSelection,
  type ChoicePage,
} from './data'
import { getLocalTimeZone, today, parseDate } from '@internationalized/date'
import FilterRules from './FilterRules.vue'
import RelationInput from './RelationInput.vue'
import FieldInput from './FieldInput.vue'
import RelatedConflict from './RelatedConflict.vue'
import RelatedRows from './RelatedRows.vue'
import NestedRows from './NestedRows.vue'
import OriginalFile from './OriginalFile.vue'
import ItemPermissions from './ItemPermissions.vue'
import { download, isImage, useUpload, fileTitle, useImageURL } from './upload'
const AccessRuleForm = defineAsyncComponent(() => import('./AccessRuleForm.vue'))
const UploadQueue = defineAsyncComponent(() => import('./UploadQueue.vue'))
const ImageVariant = defineAsyncComponent(() => import('./ImageVariant.vue'))
const ImageEditor = defineAsyncComponent(() => import('./ImageEditor.vue'))
const ReferenceEditor = defineAsyncComponent(() => import('./ReferenceEditor.vue'))
const References = defineAsyncComponent(() => import('./References.vue'))
const FolderSection = defineAsyncComponent(() => import('./FolderSection.vue'))
const MediaFolders = defineAsyncComponent(() => import('./MediaFolders.vue'))
const FolderRemoval = defineAsyncComponent(() => import('./FolderRemoval.vue'))
const FolderPath = defineAsyncComponent(() => import('./FolderPath.vue'))
const inviteForm = useTemplateRef<InstanceType<typeof Invite>>('inviteForm')
const RegistrationSettings = defineAsyncComponent(() => import('./RegistrationSettings.vue'))
const Invite = defineAsyncComponent(() => import('./Invite.vue'))
const MonthView = defineAsyncComponent(() => import('./MonthView.vue'))
const Versions = defineAsyncComponent(() => import('./Versions.vue'))
const Discussion = defineAsyncComponent(() => import('./Discussion.vue'))
const Translations = defineAsyncComponent(() => import('./Translations.vue'))
const Shares = defineAsyncComponent(() => import('./Shares.vue'))
const SavedViews = defineAsyncComponent(() => import('./SavedViews.vue'))
const NotificationComposer = defineAsyncComponent(() => import('./NotificationComposer.vue'))
const ManualFlows = defineAsyncComponent(() => import('./ManualFlows.vue'))
const FlowTrace = defineAsyncComponent(() => import('./FlowTrace.vue'))
const ActivityChanges = defineAsyncComponent(() => import('./ActivityChanges.vue'))
const HistoryPanel = defineAsyncComponent(() => import('./HistoryPanel.vue'))
const emit = defineEmits<{ saved: [resource: string]; review: [run: string] }>()
const { c, all } = defineProps<{ c: Collection; all: Collection[] }>()
const createRules = c.actions.includes('createAccessRules')
const editRules = c.actions.includes('updateAccessRules')
const ruleChoices = (row?: Row) =>
  relationChoices(
    [
      { name: 'accountId', target: 'accounts' },
      { name: 'roleId', target: 'roles' },
      { name: 'policyId', target: 'policies' },
    ],
    all,
    row,
  )
const sizes = [10, 20, 50, 100].filter((n) => n <= c.maxLimit)
if (!sizes.length) sizes.push(c.maxLimit)
const parentFolder = c.fields.find((f) => f.control === 'folderParent' && f.target === c.name)
const parentLink =
  parentFolder ?? c.fields.find((f) => f.control === 'roleParent' && f.target === c.name)
const treeFields = parentLink
  ? ' ' +
    ancestorSelection(c, parentLink) +
    (parentLink.reverse ? ' subfolders:' + referenceSelection(c, parentLink) : '')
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
  size = ref(sizes[0]),
  search = ref(''),
  term = ref('')
type Sort = { field: string; direction: string; values?: string[] }
const defaultSort = () => ({ field: c.key, direction: 'desc' })
const sorts = ref<Sort[]>([defaultSort()]),
  loading = ref(false),
  saving = ref(false),
  error = ref(''),
  live = ref(false)
const refreshing = computed(() => loading.value || search.value.trim() !== term.value)
const dialog = ref(''),
  edit = ref<Row>({}),
  snapshot = ref<Row>({}),
  revision = ref<Row>(),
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
      .filter((f) => !['textarea', 'file', 'fileVersion', 'commentAnchor', 'reviewAnchor'].includes(f.control) && f.name !== c.key)
      .slice(0, role ? undefined : 6)
      .map((f) => f.name),
)
const { create, stage, progress, cancelUpload, receipt, recover, dismiss } = useUpload(c)
void recover()
watch(useTemplateRef<HTMLElement>('panelHeading'), (heading, _, cleanup) => {
  if (!heading) return
  const previous = document.activeElement
  heading.focus({ preventScroll: true })
  cleanup(() => {
    if (previous instanceof HTMLElement && previous.isConnected)
      previous.focus({ preventScroll: true })
  })
})
const recursive = ref(false)
const queryBatch = ref<QueryBatch>()
watch(dialog, (value) => {
  if (!value) queryBatch.value = undefined
  if (value === 'delete') recursive.value = false
  if (value === 'folder' || value === 'rename' || value === 'bulk') folderName.value = ''
  if (!value && !receipt.value) void recover()
})
const cropping = ref<Blob | string>()
const originalFile = ref<InstanceType<typeof OriginalFile>>()
const fileSize = c.fields.find((f) => f.control === 'fileSize')
const original = c.fields.find((f) => f.control === 'file')
const preview = c.fields.find((f) => f.control === 'thumbnail')
const imageURL = useImageURL(() =>
  original && dialog.value
    ? (cropping.value ?? edit.value[original.name] ?? (preview && snapshot.value[preview.name]))
    : undefined,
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
const layout = ref(preview ? 'cards' : 'list')
const dateField = c.fields.find(
  (f) => f.control === 'date' && f.operators.includes('gte') && f.operators.includes('lt'),
)
const month = ref(today(getLocalTimeZone()).toString().slice(0, 7))
const calendar = computed(() => layout.value === 'calendar' && !!dateField)
const limit = computed(() => (calendar.value ? c.maxLimit : size.value))
const group =
  c.fields.find((f) => f.name === c.stateField) ?? c.fields.find((f) => f.options?.length)
const lanes = computed(() => {
  if (layout.value !== 'board' || !group) return [{ name: '', rows: items.value }]
  const buckets = groupRows(items.value, group)
  return Array.from(buckets, ([name, rows]) => ({ name, rows }))
})
const anchor = c.fields.find((f) => f.control === 'commentAnchor')
const columns = c.fields.filter((f) => f !== original && f !== version && f !== anchor)
const {
  fields, columnOptions, widths, align, rowHeight, styles: columnStyles, menus: columnMenus,
  move: moveColumn, startDrag, endDrag, resize: resizeColumn, validColumns, applyColumns,
} = useColumns(columns, visible, c.display)
const cards = computed(() => layout.value === 'cards')
const {
  card, draft: cardDraft, validDraft: validCardDraft, covers, options: cardOptions,
  template: cardTemplate, render: renderCard, picture, validCard, applyCard,
} = useCards(columns, all, c.display)
function openColumns() {
  if (cards.value) cardDraft.value = { ...card.value }
  dialog.value = 'columns'
}
function appendField(key: 'title' | 'subtitle', event: Event) {
  const select = event.target as HTMLSelectElement
  if (select.value) cardDraft.value[key] += '{{' + select.value + '}}'
  select.value = ''
}
function finishOptions() {
  if (dialog.value === 'columns' && cards.value) {
    if (!validCardDraft.value) return
    applyCard(cardDraft.value)
  }
  close()
}
const writable = c.fields.filter((f) => f.writable)
const media =
  original &&
  all.flatMap((target) => {
    const parent = target.fields.find(
      (p) => p.control === 'folderParent' && p.target === target.name,
    )
    const field = parent && c.fields.find((f) => f.target === target.name)
    return parent && field ? [{ target, parent, field }] : []
  })[0]
const folder = media?.field
const browse =
  media &&
  media.parent.reverse &&
  [media.parent, media.field].every(
    (f) => f.operators.includes('eq') && f.operators.includes('isNull'),
  )
const mine = !!(
  c.currentAccount && c.fields.some((f) => f.name === 'uploadedBy' && f.operators.includes('eq'))
)
const recent = c.fields.some((f) => f.name === 'uploadedAt' && f.operators.includes('gt'))
const owner = ref('')
const mediaView = computed(() =>
  browse && typeof route.query.folder === 'string' ? route.query.folder : undefined,
)
const directory = computed(() => (mediaView.value?.startsWith('~') ? undefined : mediaView.value))
const folderQuery = computed(() => (mediaView.value == null ? {} : { folder: mediaView.value }))
const uploadDefaults = computed<Row>(() =>
  folder?.creatable && directory.value ? { [folder.name]: directory.value } : {},
)
const folderChanges = ref(new Map<string, string>())
const folderSection = useTemplateRef<InstanceType<typeof FolderSection>>('folderSection')
const pickedFolders = ref<Row[]>([])
const pickedCount = computed(() => selected.value.length + pickedFolders.value.length)
const canSelectFolders = !!(
  media?.target.canDelete &&
  media.target.removeFolders &&
  c.canDelete &&
  c.args.expectedCount
)
const showFolders = computed(
  () =>
    browse && directory.value != null && !term.value && !filters.value.length && !calendar.value,
)
const sectionVersion = ref(0)
function clearSelection() {
  pickedFolders.value = []
  selected.value = []
}
watch([directory, showFolders], () => {
  clearSelection()
  if (dialog.value === 'delete') close()
})
function foldersChanged() {
  sectionVersion.value++
  folderChanges.value.clear()
  refresh()
}
const folderName = ref('')
const canMove = computed(
  () =>
    media?.target.canCreate &&
    media.target.args.attach &&
    folder?.writable &&
    folder.reverse &&
    selected.value.every((row) => Object.hasOwn(row, folder.name)),
)
const children = (...controls: string[]) =>
  all.flatMap((t) =>
    t.fields
      .filter((f) => controls.includes(f.control) && f.target === c.name)
      .map((f) => ({ t, f })),
  )
const moving = ref<{ t: Collection; f: Field }>()
const references = children('text', 'imageCover').filter(({ f }) => f.reverse)
const shares = children('share'),
  versions = children('versions'),
  threads = children('thread'),
  translations = children('translations')
const history = all.find(
  (t) => t.name === c.history && t.fields.some((f) => f.name === c.historyKey),
)
const revisions = ref<RelatedDraft[]>([])
const settings = all.find((t) => t.name === 'translationSettings')
const staged = shallowReactive(new Map<string, PrepareEdit>())
function stageTranslations(name: string, prepare?: PrepareEdit) {
  if (prepare) staged.set(name, prepare)
  else staged.delete(name)
}
const dirty = computed(
  () =>
    staged.size > 0 ||
    revisions.value.length > 0 ||
    writable.some((f) => edit.value[f.name] !== snapshot.value[f.name]),
)
const searchFields = c.fields.filter((f) => f.searchKind)
const bulkFields = c.fields.filter((f) =>
  f === parentLink ? c.moveAction && f.creatable : f.writable,
)
const rowText = parentFolder ? c.display : c.name === 'translationStrings' ? 'textValue' : ''
const rowKeys = parentFolder
  ? [c.display, parentFolder.name]
  : ['translationKey', 'locale', 'textValue']
const canEditRows =
  !!c.args.changes &&
  !!rowText &&
  bulkFields.some((f) => f.name === rowText) &&
  rowKeys.every((name) => c.fields.some((f) => f.name === name))
const editRowsLabel = computed(() =>
  parentFolder ? tr('逐项改名', 'Rename individually') : tr('批改译文', 'Edit translations'),
)
const rowDrafts = ref<{ row: Row; text: string }[]>([])
const changedRows = computed(() => rowDrafts.value.filter(({ row, text }) => text !== row[rowText]))
function expectedRow(row: Row) {
  return Object.fromEntries(
    rowKeys.map((name) => [name, row[name] === null ? { isNull: true } : { eq: row[name] }]),
  )
}
function editRows() {
  rowDrafts.value = selected.value.map((row) => ({ row, text: row[rowText] }))
  dialog.value = 'editRows'
}
const bulk = computed(() => bulkFields.find((f) => f.name === bulkField.value))
const pages = computed(() => Math.max(1, Math.ceil(total.value / limit.value)))
const nested = ref(childForm(all))
const drafts = ref<ChildDraft[]>([])
const creating = computed(() =>
  c.singleton ? c.canCreate && snapshot.value[c.key] == null : route.params.id === '~new',
)
const editable = computed(
  () => creating.value || !c.stateField || snapshot.value[c.stateField] === c.editableState,
)
const permittedSteps = ref<string[]>([])
const transitions = computed(() =>
  creating.value
    ? []
    : c.transitions.filter(
        (t) => t.from === snapshot.value[c.stateField] && permittedSteps.value.includes(t.name),
      ),
)
const editing = computed(() => dialog.value === 'editor')
const inputFields = computed(() =>
  (creating.value ? c.createFields : c.fields).filter(
    (f) => f.control !== 'thumbnail' && f !== version && f !== anchor,
  ),
)
const formFields = computed(() =>
  variants ? inputFields.value.filter((f) => f !== focalX && f !== focalY) : inputFields.value,
)
const title = computed(() => folderLabels(c, items.value))
const target = (f: Field) => all.find((r) => r.name === f.target)
function itemLink(row: Row, f: Field) {
  if (!f.targets?.length && (!f.target || f.writable)) return null
  const item = row[f.relation]
  if (!item) return null
  const t = f.target ? target(f) : all.find((t) => t.typeName === item.__typename)
  if (!t || item[t.key] == null) return null
  const path = '/' + t.name + '/' + encodeURIComponent(item[t.key])
  const comment = anchor && row[anchor.name]
  return { to: comment ? { path, query: { comment } } : path, text: item[t.display] ?? item[t.key] }
}
function highlighted(row: Row, f: Field) {
  const text = show(row, f)
  const marked = row[f.searchHeadline!]
  if (typeof marked === 'string') {
    const parts = marked.split(/<b>(.*?)<\/b>/gs)
    // Native snippets can omit words. Keep the original cell value intact.
    if (parts.join('') === text) return parts
  }
  return [text]
}
function show(row: Row, f: Field, child?: Field) {
  if (child) return fieldText(row[f.relation]?.[child.name], child)
  if (parentFolder && f.name === c.display) return title.value(row)
  if (f.targets?.length) return itemLink(row, f)?.text ?? tr('记录不可用', 'Item unavailable')
  if (permissionField(f)) {
    if (row[f.name] === '*') return tr('全部字段', 'All fields')
    const field = permissionFields(all, f, row).find((v) => v.name === row[f.name])
    if (field) return label(field)
  }
  if (f.control === 'collection') {
    const t = all.find((t) => t.name === row[f.name])
    if (t) return label(t)
  }
  const dest = target(f)
  const v = dest ? row[f.relation]?.[dest.display] : row[f.name]
  if (f.control === 'notificationSubject' && row.reviewRun)
    return tr('AI 操作待确认', 'AI approval requested')
  if (f.control === 'notificationSubject' && row.articleId != null && v != null)
    return display(v, f.control)
  return fieldText(v, f)
}
function fieldText(v: unknown, f: Field) {
  if (v == null) return '—'
  if (roleField(f)) return roleLabel(String(v))
  if (Array.isArray(v)) return v.join(' · ') || '[]'
  return typeof v === 'object'
    ? JSON.stringify(v)
    : f.options?.length || f.type === 'Boolean' || f.name === 'event'
      ? display(v, f.control)
      : String(v)
}
const getField = (name: string) => c.fields.find((f) => f.name === name)!
const inbox = c.fields.find((f) => f.control === 'inboxStatus')
const recipients = all.find((t) => t.canRead && t.fields.some((f) => f.control === 'dashboardReader'))
const mentioned = computed(() => {
  const row = snapshot.value
  return inbox && editing.value && row.articleId != null && row.subject === 'mention'
    ? row.message
    : null
})
const renderMention = useMentions(recipients, () => mentioned.value ? [mentioned.value] : [])
const mailbox = ref('inbox')
watch(mailbox, clearSelection)
function moveNotifications() {
  if (!inbox?.writable || !selected.value.length) return
  const where = { ...condition(c, selected.value), [inbox.name]: { eq: mailbox.value } }
  const patch = { [inbox.name]: mailbox.value === 'inbox' ? 'archived' : 'inbox' }
  perform(() => updateMatches(c, { where, expectedCount: selected.value.length }, patch))
}
const where = computed(() => {
  const list: Row[] = []
  if (inbox) list.push({ [inbox.name]: { eq: mailbox.value } })
  if (mediaView.value === '~mine' && mine) list.push({ uploadedBy: { eq: owner.value } })
  if (mediaView.value === '~recent' && recent) {
    const cutoff = new Date()
    cutoff.setDate(cutoff.getDate() - 5)
    list.push({ uploadedAt: { gt: cutoff.toISOString().slice(0, -1).replace('T', ' ') } })
  }
  if (folder && directory.value != null)
    list.push(criterion(folder, directory.value ? { eq: directory.value } : { isNull: true }))
  if (calendar.value && dateField) {
    const first = month.value + '-01'
    list.push({
      [dateField.name]: { gte: first, lt: parseDate(first).add({ months: 1 }).toString() },
    })
  }
  if (!c.args.search && term.value && searchFields.length)
    list.push(searchCondition(searchFields, term.value))
  const rule = filterCondition(c, filters.value, combine.value, all)
  if (rule) list.push(rule)
  return list.length ? { and: list } : undefined
})
const queryFilters = computed(() => ({
  where: where.value,
  search: (c.args.search && term.value) || undefined,
}))
const canRank = (text: string) => c.rankedSearch && !!text.trim()
const canEditQuery = editRules && c.queryActions.includes('updateAccessRules')
const canRenameQuery =
  parentFolder &&
  c.args.expectedCount &&
  c.args.update &&
  c.args.returnRows &&
  bulkFields.some((f) => f.name === c.display)
const canMoveQuery = parentLink?.creatable && c.moveAction && c.queryActions.includes(c.moveAction)
const deleteQuery = parentFolder ? 'removeFolders' : c.deleteAction
const canDeleteQuery = c.canDelete && deleteQuery && c.queryActions.includes(deleteQuery)
const targets = computed(() =>
  c.count &&
  !refreshing.value &&
  !error.value &&
  (queryFilters.value.where || queryFilters.value.search) &&
  total.value > 0
    ? { ...queryFilters.value, expectedCount: total.value }
    : undefined,
)
const sortFields = columns.filter((f) => f.sortable)
const orderColumns = new Map<string, { field: Field; child?: Field }>()
for (const field of sortFields) {
  orderColumns.set(field.name, { field })
  if (!c.relationOrders.includes(field.relation)) continue
  const related = target(field)
  if (!related?.canRead) continue
  for (const child of related.fields) {
    if (!child.sortable) continue
    // The table header and sort picker share the display column.
    const key = child.name === related.display ? field.name : field.relation + '.' + child.name
    orderColumns.set(key, { field, child })
  }
}
const manualField = c.args.moveTo && sortFields.find((f) => f.manualOrder && f.writable)
const manual = computed(
  () =>
    manualField &&
    sorts.value.length === 1 &&
    sorts.value[0]?.field === manualField.name &&
    sorts.value[0]?.direction === 'ascNullsLast',
)
const dragged = ref<string>()
function toggleManual() {
  if (manualField)
    sorts.value = [
      manual.value ? defaultSort() : { field: manualField.name, direction: 'ascNullsLast' },
    ]
}
function moveRow(id: string | undefined, to: string | undefined) {
  dragged.value = undefined
  if (!manual.value || !id || !to || id === to || refreshing.value || saving.value) return
  perform(() =>
    request(
      `mutation Move($id:ID!,$to:ID!){${c.name}(id:$id,moveTo:$to,returnRows:false){${c.key}}}`,
      { id, to },
    ),
  )
}
const directionLabels = computed<Record<string, string>>(() => ({
  asc: tr('升序', 'Ascending'),
  desc: tr('降序', 'Descending'),
  ascNullsFirst: tr('升序，空值在前', 'Ascending, nulls first'),
  ascNullsLast: tr('升序，空值在后', 'Ascending, nulls last'),
  descNullsFirst: tr('降序，空值在前', 'Descending, nulls first'),
  descNullsLast: tr('降序，空值在后', 'Descending, nulls last'),
}))
const priorities = computed(
  () => new Map(sorts.value.map((s, i) => [s.field, { priority: i + 1, direction: s.direction }])),
)
const sortOptions = computed(() => [
  ...(canRank(term.value) ? [{ name: 'searchRank', text: tr('相关度', 'Relevance') }] : []),
  ...Array.from(orderColumns, ([name, { field, child }]) => ({
    name,
    text: child && name !== field.name ? label(field) + ' › ' + label(child) : label(field),
  })),
])
const availableSort = computed(() => sortOptions.value.find((f) => !priorities.value.has(f.name)))
function addSort() {
  if (availableSort.value) sorts.value.push({ field: availableSort.value.name, direction: 'asc' })
}
function listOptions(field: string) {
  const f = getField(field)
  const values = f?.options
  if (
    f?.type === 'String' &&
    values &&
    values.length > 1 &&
    values.length <= 200 &&
    c.listOrders.includes(field)
  )
    return values
}
function setList(item: Sort) {
  const values = listOptions(item.field)
  if (item.direction === 'list' && values) item.values = [...values]
  else {
    delete item.values
    if (item.direction === 'list') item.direction = 'asc'
  }
}
function validSort(item: Sort, text: string) {
  if (item?.direction === 'list') {
    const values = listOptions(item.field)
    return (
      !!values &&
      Array.isArray(item.values) &&
      item.values.length === values.length &&
      new Set(item.values).size === values.length &&
      item.values.every((v) => values.includes(v))
    )
  }
  return (
    c.directions.includes(item?.direction) &&
    (orderColumns.has(item.field) || (item.field === 'searchRank' && canRank(text)))
  )
}
function promote<T>(rows: T[], i: number) {
  rows.splice(i - 1, 2, rows[i]!, rows[i - 1]!)
}
const by = computed(() => {
  if (calendar.value && dateField) return [{ [dateField.name]: 'asc' }]
  return sorts.value.map(({ field, direction, values }) => {
    if (direction === 'list') return { [field + 'List']: values?.slice() }
    const column = orderColumns.get(field)
    if (column?.child) return { [column.field.relation]: { [column.child.name]: direction } }
    return { [field]: direction }
  })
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
              (canEditRows && rowKeys.includes(f.name)) ||
              f === version ||
              f === folder ||
              f === parentLink ||
              (inbox && ['reviewRun', 'state'].includes(f.name)) ||
              (role &&
                invitations.value &&
                layout.value === 'list' &&
                ['email', 'role', 'status'].includes(f.name)) ||
              visible.value.includes(f.name) ||
              (cards.value && (f.name === card.value.image || cardTemplate.value.fields.has(f.name))) ||
              (layout.value === 'board' && f === preview) ||
              (layout.value === 'board' && group?.name === f.name),
          ),
        },
        all,
        layout.value !== 'list' ||
          fields.value.some((f) => ['file', 'textarea'].includes(f.control))
          ? 'expanded'
          : 'list',
        layout.value === 'list' && canRank(term.value),
        cards.value ? { image: card.value.image, relations: cardTemplate.value.relations } : undefined,
      ),
)
function clearDraftError() {
  if (!nested.value.invalid) return
  nested.value.invalid = undefined
  formError.value = ''
}
function invalidDraft(event: Event) {
  const field = event.target as HTMLInputElement
  if (field !== field.form?.querySelector('input:invalid,select:invalid,textarea:invalid')) return
  const path: unknown[] = []
  for (
    let row = field.closest<HTMLElement>('[data-relation]');
    row;
    row = row.parentElement?.closest<HTMLElement>('[data-relation]') ?? null
  ) {
    path.unshift(row.dataset.relation, Number(row.dataset.index))
  }
  if (path.length)
    formError.value =
      draftLocation(['insert', 0, ...path]) +
      (field.validity.valueMissing
        ? tr('请填写必填项。', 'Complete the required field.')
        : field.validationMessage)
}
let submittedRelated: Row | undefined
const conflict = shallowRef<{
  group: RelatedDraft
  ids: string[]
  attached: () => boolean
}>()
watch(
  () => conflict.value?.attached(),
  (attached) => {
    if (attached === false) formError.value = ''
  },
)
watch(
  formError,
  (value) => {
    if (!value) conflict.value = undefined
  },
  { flush: 'sync' },
)
function draftLocation(path: unknown) {
  if (!Array.isArray(path)) return ''
  const parts: string[] = []
  if (path[0] === 'related') {
    let sent = submittedRelated
    const chain: RelatedDraft[] = []
    let active = revisions.value
    for (let i = 0; path[i] === 'related'; i += 2) {
      const link = active.find((g) => g.back.reverse === path[i + 1])
      if (!link) break
      const input: Row | undefined = sent?.[link.back.reverse]
      const id: string | undefined =
        path[i + 2] === 'changes' ? input?.changes[path[i + 3]]?.id : undefined
      sent = input?.related
      chain.push(link)
      if (id !== undefined && path[i + 4] === 'expected') {
        const ids: string[] = input!.changes.map((c: Row) => c.id)
        conflict.value = {
          group: link,
          ids,
          attached: () =>
            ids.every((key) => link.selected.has(key)) &&
            chain.every((g, i) => (i ? chain[i - 1].children : revisions.value).includes(g)),
        }
      }
      parts.push(label(link.target) + (id === undefined ? '' : ' #' + id))
      active = link.children
    }
    return parts.length ? parts.join(' → ') + ' · ' : ''
  }
  if (path[0] !== 'insert' || path[1] !== 0) return ''
  let groups = drafts.value
  for (let i = 2; i < path.length; i += 2) {
    const group = groups.find((g) => g.relation.name === path[i])
    const index = path[i + 1]
    if (!group || !Number.isInteger(index)) break
    const item = group.rows[index]
    if (!item) break
    parts.push(childLabel(group.relation) + ' ' + (index + 1))
    nested.value.invalid = item.values
    groups = item.children
  }
  return parts.length ? parts.join(' → ') + ' · ' : ''
}
function fail(e: unknown) {
  if (dialog.value)
    formError.value =
      (editing.value
        ? draftLocation(e instanceof Error && (e.cause as Row)?.extensions?.inputPath)
        : '') +
      (conflict.value
        ? tr(
            '记录已变更或不可用，请核对最新值。',
            'Record changed or unavailable. Check current values.',
          )
        : message(e))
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
  clearSelection()
}
async function refresh() {
  if (!c.canRead) return
  if (c.singleton) return loadEditor('')
  const n = ++seq
  stop?.()
  live.value = false
  loading.value = true
  error.value = ''
  if (mediaView.value === '~mine' && mine && !owner.value) return
  const filters = queryFilters.value
  const vars = {
    ...filters,
    by: by.value,
    limit: limit.value,
    offset: (page.value - 1) * limit.value,
  }
  // A subscription includes the first page. Fetch only the missing count on full pages.
  const docs = listOperations(c, listSelection.value, filters)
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
if (!c.singleton && c.defaultView) {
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
watch(
  term,
  (value) => {
    if (!value && sorts.value.some((s) => s.field === 'searchRank')) {
      sorts.value = sorts.value.filter((s) => s.field !== 'searchRank')
      if (!sorts.value.length) sorts.value.push(defaultSort())
    }
  },
  { flush: 'sync' },
)
watch(search, (v) => {
  clearTimeout(timer)
  timer = window.setTimeout(() => (term.value = v.trim()), 230)
})
const outputKeyError = useOperations(c, all, () => (editing.value ? edit.value : undefined), error)
const roleFields = c.fields.filter(roleField)
watch(
  useRoles(() => !!roleFields.length, error),
  (names) => {
    for (const field of roleFields) field.options = names
  },
  { immediate: true },
)
watch([where, term, limit, by], () => (page.value = 1))
if (!c.singleton) watch([where, term, size, by, page, listSelection], refresh, { immediate: true })
watch(visible, (v) => sessionStorage.setItem(storage + ':columns', JSON.stringify(v)), {
  deep: true,
})
onUnmounted(() => {
  ++seq
  ++openSeq
  membershipRequest?.abort()
  stop?.()
  clearTimeout(timer)
})
function order(f: Field) {
  if (!f.sortable) return
  const first = sorts.value[0]!
  if (first.field === f.name && first.direction === 'list') {
    first.direction = 'asc'
    delete first.values
  } else if (first.field === f.name)
    first.direction = first.direction.replace(/^(asc|desc)/, (v) => (v === 'asc' ? 'desc' : 'asc'))
  else sorts.value = [{ field: f.name, direction: 'asc' }]
}
function viewReceipt(row: Row) {
  dismiss()
  open(row[c.key])
}
function open(id: string) {
  router.push({ path: '/' + c.name + '/' + encodeURIComponent(id), query: folderQuery.value })
}
let membershipRequest: AbortController | undefined
function close() {
  if (saving.value) return
  ++openSeq
  membershipRequest?.abort()
  if (route.params.id) router.replace({ path: '/' + c.name, query: folderQuery.value })
  dialog.value = ''
  formError.value = ''
}
async function reloadEditor() {
  if (!c.singleton) await loadEditor(snapshot.value[c.key])
  await refresh()
}
async function loadEditor(id: string) {
  if (!c.canRead && id && id !== '~new') return close()
  const n = ++openSeq
  cropping.value = undefined
  moving.value = undefined
  if (c.singleton && route.params.id) {
    await router.replace('/' + c.name)
    return
  }
  if (!id && !c.singleton) {
    dialog.value = ''
    return
  }
  stale.value = false
  revision.value = undefined
  formError.value = ''
  error.value = ''
  dialog.value = 'loading'
  try {
    let isNew = !c.singleton && id === '~new'
    const rights = c.transitions.length
      ? `rights:cmsItemPermissions(collection:${c.name},id:$id){transitions}`
      : ''
    let detail
    if (!isNew) {
      const args = c.singleton ? '' : c.lookup ? '(id:$id)' : '(where:{' + c.key + ':{eq:$id}})'
      const fields = projection(c, all, 'editor') + treeFields
      detail = await request(
        `query Detail${c.singleton ? '' : '($id:ID!)'}{rows:${c.name}${args}{${fields}}${c.singleton ? '' : rights}}`,
        c.singleton ? undefined : { id },
      )
      if (c.singleton && c.canCreate && detail.rows.length === 0) isNew = true
      if (c.singleton && rights && detail.rows.length === 1 && n === openSeq)
        detail.rights = (await request(`query($id:ID!){${rights}}`, { id: detail.rows[0][c.key] })).rights
    }
    if (n !== openSeq) return
    if (!isNew && detail?.rows?.length !== 1) {
      close()
      error.value = tr('记录不存在或不可访问。', 'Record not available.')
      return
    }
    permittedSteps.value = detail?.rights?.transitions ?? []
    snapshot.value = detail?.rows?.[0] || {}
    edit.value = { ...snapshot.value }
    revisions.value = []
    staged.clear()
    nested.value = childForm(all)
    drafts.value = isNew ? nested.value.groups(c) : []
    if (isNew && folder) Object.assign(edit.value, uploadDefaults.value)
    if (isNew && parentLink?.creatable && typeof route.query.parent === 'string')
      edit.value[parentLink.name] = route.query.parent
    if (
      isNew &&
      dateField?.creatable &&
      typeof route.query.date === 'string' &&
      /^\d{4}-\d{2}-\d{2}$/.test(route.query.date)
    )
      edit.value[dateField.name] = route.query.date
    if (isNew)
      for (const f of c.createFields) {
        if (f.control === 'translations' && typeof route.query.source === 'string')
          edit.value[f.name] = route.query.source
        if (
          f.control === 'locale' &&
          typeof route.query.locale === 'string' &&
          f.options?.includes(route.query.locale)
        )
          edit.value[f.name] = route.query.locale
      }
    for (const f of inputFields.value)
      if (f.type === 'JSON' && edit.value[f.name] != null)
        edit.value[f.name] = JSON.stringify(edit.value[f.name], null, 2)
    choices.value = (isNew ? createRules : editRules)
      ? await ruleChoices(snapshot.value)
      : await options(c, all, isNew ? edit.value : undefined)
    if (n === openSeq) dialog.value = 'editor'
  } catch (e) {
    if (n === openSeq) {
      close()
      fail(e)
    }
  }
}
const recovering = !!receipt.value && route.params.id === '~new'
if (recovering) router.replace({ path: '/' + c.name, query: folderQuery.value })
watch(() => String(route.params.id || ''), loadEditor, { immediate: !recovering })
function refreshMetadata() {
  c.refreshMetadata?.().catch(() => {
    toast.add({
      title: metadataFailure(c.name),
      color: 'warning',
    })
  })
}
async function perform(run: () => Promise<unknown>) {
  if (saving.value) return
  saving.value = true
  formError.value = ''
  try {
    await run()
    emit('saved', c.name)
    if (!c.watchMetadata) refreshMetadata()
    saving.value = false
    close()
    clearSelection()
    toast.add({ title: tr('操作成功', 'Done'), color: 'success' })
    await refresh()
  } catch (e) {
    fail(e)
  } finally {
    submittedRelated = undefined
    saving.value = false
  }
}
async function startEdit() {
  if (!original) return
  const current = edit.value
  const local = current[original.name]
  const source = local ?? (await originalFile.value?.read())
  if (
    source &&
    current === edit.value &&
    !stale.value &&
    editing.value &&
    current[original.name] === local
  )
    cropping.value = source
}
function applyImage(blob: Blob) {
  if (original) edit.value[original.name] = blob
  cropping.value = undefined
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
function previewRevision(values: Row, input: Row) {
  Object.assign(edit.value, values)
  revision.value = input
}
function save() {
  if ((!editable.value && !staged.size) || stale.value || nested.value.pending || outputKeyError.value) return
  nested.value.invalid = undefined
  if (revision.value) {
    return perform(() =>
      request(`mutation Restore($input:${c.args.restore}!){${c.name}(restore:$input){${c.key}}}`, {
        input: revision.value,
      }),
    )
  }
  const batches: EditBatch[] = []
  if (staged.size) {
    formError.value = ''
    try {
      for (const prepare of staged.values()) {
        const batch = prepare()
        if (!batch) return
        batches.push(batch)
      }
    } catch (e) {
      fail(e)
      return
    }
  }
  perform(async () => {
    if (creating.value) {
      const values = createValues(inputFields.value, edit.value, drafts.value)
      if (original && values[original.name]) return create(edit.value, values, original.name)
      return change(c, 'insert', values)
    }
    const values: Row = {},
      before: Row = { [c.key]: { eq: snapshot.value[c.key] } }
    for (const f of inputFields.value) {
      if (!f.writable || edit.value[f.name] === undefined) continue
      const next = convert(f, edit.value[f.name])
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
      values[f.name] = next
    }
    if (original && values[original.name]) {
      values[original.name] = await stage(
        values[original.name],
        fileSize ? Number(snapshot.value[fileSize.name]) : null,
      )
    }
    if (revisions.value.length && !Object.keys(values).length) throw Error('parentPatch')
    if (Object.keys(values).length) {
      submittedRelated = relatedInput(revisions.value)
      await change(c, 'update', values, before, undefined, submittedRelated, batches)
    } else if (batches.length) await guardedEdit(...batches)
  })
}
function confirmMatches(mode: 'delete' | 'rename') {
  if (!targets.value) return
  queryBatch.value = targets.value
  dialog.value = mode
}
function applyMatches(
  action: string,
  batch: QueryBatch,
  option?: 'parent' | 'recursive',
  value?: unknown,
  patch?: Row,
) {
  const { defs, args } = queryArguments(c.args.where + '!', batch)
  const extra = option ? ', $value:' + (option === 'parent' ? 'ID' : 'Boolean!') : ''
  return request(
    `mutation ${option === 'parent' ? 'Move' : 'ApplyMatches'}(${defs},$expectedCount:Int!${extra}${patch ? ',$patch:' + c.args.update + '!' : ''}){
      ${action}(${args},expectedCount:$expectedCount${option ? ',' + option + ':$value' : ''}${patch ? ',patch:$patch' : ''})
    }`,
    { ...batch, value, patch },
  )
}
function remove() {
  perform(async () => {
    if (pickedFolders.value.length && media && directory.value != null) {
      const { target, field } = media
      const items = pickedFolders.value.map((row) => ({
        id: row[target.key],
        name: row[target.display],
        previous: directory.value || null,
      }))
      const files = selected.value.length
        ? { c, rows: selected.value, folder: field, directory: directory.value }
        : undefined
      await removeFolders(items, recursive.value, files)
      folderChanges.value.set('', '~' + ++sectionVersion.value)
    } else if (queryBatch.value && canDeleteQuery) {
      await applyMatches(
        deleteQuery,
        queryBatch.value,
        parentFolder ? 'recursive' : undefined,
        recursive.value,
      )
    } else if (parentFolder) {
      await removeFolders(
        selected.value.map((row) => ({
          id: row[c.key],
          name: row[c.display],
          previous: row[parentFolder.name],
        })),
        recursive.value,
      )
    } else if (c.deleteAction) {
      await request(`mutation Delete($ids:[ID!]!){${c.deleteAction}(ids:$ids)}`, {
        ids: selected.value.map((row) => row[c.key]),
      })
    } else await change(c, 'delete', {}, condition(c, selected.value))
  })
}
function transition(action: string) {
  perform(() =>
    request(`mutation Transition($id:ID!){${action}(id:$id)}`, { id: snapshot.value[c.key] }),
  )
}
function saveSelection() {
  if (dialog.value === 'delete') return remove()
  if (dialog.value === 'bulk') return update()
  if (dialog.value === 'rename') {
    const batch = queryBatch.value
    const name = folderName.value.trim()
    if (!batch || !name) return
    return perform(() => updateMatches(c, batch, { [c.display]: name }))
  }
  if (dialog.value === 'editRows') {
    return perform(() =>
      guardedEdit({
        c,
        edits: changedRows.value.map(({ row, text }) => ({
          id: row[c.key],
          patch: { [rowText]: text },
          expected: expectedRow(row),
        })),
      }),
    )
  }
  if (!media || !folder || !folderName.value.trim() || !selected.value.length) return
  const { target, parent } = media
  const rows = selected.value
  const expected = {
    or: rows.map((row) => ({
      [c.key]: { eq: row[c.key] },
      [folder.name]: row[folder.name] == null ? { isNull: true } : { eq: row[folder.name] },
    })),
  }
  const parentId = parent.creatable && directory.value ? directory.value : ''
  perform(async () => {
    const [created] = await change(
      target,
      'insert',
      {
        [target.display]: folderName.value.trim(),
        ...(parentId ? { [parent.name]: parentId } : {}),
      },
      undefined,
      {
        [folder.reverse]: { ids: rows.map((row) => row[c.key]), expected },
      },
    )
    folderChanges.value.set(parentId, created[target.key])
  })
}
function update() {
  if (!bulk.value) return
  const f = bulk.value
  perform(async () => {
    const value = convert(f, bulkValue.value)
    if (f.name === parentLink?.name) {
      const name = canRenameQuery && c.movePatch && folderName.value.trim()
      const rows = selected.value
      if (queryBatch.value || name) {
        const batch = queryBatch.value ?? {
          expectedCount: rows.length,
          where: {
            or: rows.map((row) => ({
              [c.key]: { eq: row[c.key] },
              ...expectedRow(row),
            })),
          },
        }
        await applyMatches(
          c.moveAction,
          batch,
          'parent',
          value,
          name ? { [c.display]: name } : undefined,
        )
      } else {
        await moveNodes(
          c,
          rows.map((row) => ({ id: row[c.key], previous: row[f.name] })),
          value,
        )
      }
      return
    }
    await change(
      c,
      'update',
      { [f.name]: f.control === 'file' && value ? await stage(value, null) : value },
      condition(c, selected.value),
    )
  })
}
async function openBulk(mode: 'bulk' | 'upload', batch?: typeof queryBatch.value) {
  bulkField.value = batch && canMoveQuery ? parentLink!.name : bulkFields[0]?.name
  bulkValue.value = null
  try {
    choices.value = editRules
      ? await ruleChoices()
      : await options(c, all, mode === 'upload' ? uploadDefaults.value : undefined)
    queryBatch.value = batch
    dialog.value = mode
  } catch (e) {
    fail(e)
  }
}
const links = membershipLinks(c, all)
const members = ref<string[]>([]),
  candidates = ref<ChoicePage>(),
  pinned = ref<Row[]>([])
const mixed = ref(new Set<string>())
const memberships = ref<MembershipEdit[]>([])
const relatedSources = computed(() =>
  all.flatMap((source) =>
    source.name === c.name || !source.canRead
      ? []
      : source.memberships
          .filter((link) => link.target === candidates.value?.target.name)
          .map((link) => ({ source, link })),
  ),
)
const picker = ref<{ page: ChoicePage; link: Membership }>()
const extraIds = ref<string[]>([])
const touched = new Map<string, boolean>()
const retainedRows = new Map<string, Map<string, Row>>()
function remember(set: string, id: string, row: Row) {
  if (!retainedRows.has(set)) retainedRows.set(set, new Map())
  retainedRows.get(set)!.set(id, row)
}
function toggleMember(id: string, row: Row) {
  mixed.value.delete(id)
  touched.set(id, members.value.includes(id))
  remember('', id, row)
}
async function loadDialog<T>(
  load: (signal: AbortSignal) => Promise<T>,
  apply: (result: T) => void,
) {
  const n = ++openSeq
  dialog.value = 'loading'
  membershipRequest = new AbortController()
  try {
    const result = await load(membershipRequest.signal)
    if (n !== openSeq) return
    apply(result)
    dialog.value = 'members'
  } catch (e) {
    if (n === openSeq) {
      close()
      fail(e)
    }
  }
}
function manage(link: Membership, target: Collection, source = c) {
  const initial = source.name === c.name
  const ids = new Set<string>(initial ? selected.value.map((row) => row[c.key]) : extraIds.value)
  // Preserve the original snapshot for retained parents, including after re-opening the picker.
  const retained = initial
    ? []
    : memberships.value.filter((m) => m.set !== link.set || ids.delete(m.id))
  return loadDialog(
    (signal) => loadMemberships(source, [...ids], link, target, signal, initial),
    (result) => {
      if (initial) {
        touched.clear()
        retainedRows.clear()
        candidates.value = result.candidates
      }
      picker.value = undefined
      memberships.value = [...retained, ...result.memberships].sort((a, b) => {
        const left = a.set === b.set ? a.id : a.set,
          right = a.set === b.set ? b.id : b.set
        return left < right ? -1 : left > right ? 1 : 0
      })
      for (const row of result.pinned) remember('', row[target.key], row)
      pinned.value = [...(retainedRows.get('')?.values() ?? [])]
      const state = membershipState(memberships.value, touched)
      members.value = state.members
      mixed.value = state.mixed
    },
  )
}
function pickSource(source: Collection, link: Membership) {
  return loadDialog(
    (signal) => listChoices(source, undefined, undefined, signal),
    (rows) => {
      extraIds.value = memberships.value.filter((m) => m.set === link.set).map((m) => m.id)
      picker.value = {
        page: { target: source, rows, selected: [...(retainedRows.get(link.set)?.values() ?? [])] },
        link,
      }
    },
  )
}
function saveMembers() {
  perform(() =>
    guardedEdit({
      c,
      edits: membershipEdits(memberships.value, members.value, mixed.value),
    }),
  )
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
function applyView(v: Row, initial = false) {
  if (
    !validFilters(c, v, all) ||
    typeof v.term !== 'string' ||
    !Array.isArray(v.sorts) ||
    !v.sorts.length ||
    !v.sorts.every((s: Sort) => validSort(s, v.term)) ||
    v.sorts.filter((s: Sort) => s.direction === 'list').length > 1 ||
    new Set(v.sorts.map((s: Sort) => s.field)).size !== v.sorts.length ||
    !validColumns(v) ||
    !validCard(v.card) ||
    (v.size !== undefined && !sizes.includes(v.size))
  ) {
    formError.value = tr('视图与当前字段不匹配。', 'This view is unavailable for your fields.')
    return
  }
  filters.value = v.filters
  search.value = term.value = v.term
  sorts.value = v.sorts
  combine.value = v.combine
  applyColumns(v)
  applyCard(v.card)
  size.value = v.size ?? sizes[0]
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
async function downloadArchive(folderId?: string) {
  if (packing.value) return
  packing.value = true
  const ids = selected.value.map((row) => row[c.key])
  try {
    const { assetArchive } = await request(
      'query Archive($ids:[ID!],$folder:ID){assetArchive(ids:$ids,folder:$folder)}',
      folderId ? { folder: folderId } : parentFolder ? { folder: ids[0] } : { ids },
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
  download(
    new Blob(['\ufeff' + Papa.unparse(data, { escapeFormulae: true })], {
      type: 'text/csv;charset=utf-8',
    }),
    c.name + '.csv',
  )
}
const visibleFolders = computed(() => (canSelectFolders ? (folderSection.value?.rows ?? []) : []))
const allSelected = computed(
  () =>
    pickedCount.value > 0 && pickedCount.value === items.value.length + visibleFolders.value.length,
)
function toggleAll() {
  if (allSelected.value) return clearSelection()
  selected.value = [...items.value]
  pickedFolders.value = [...visibleFolders.value]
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
    disabled: !!pickedFolders.value.length,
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
  {
    label: tr('刷新', 'Refresh'),
    icon: 'i-lucide-refresh-cw',
    onSelect: () => {
      if (browse) sectionVersion.value++
      refreshMetadata()
      refresh()
    },
  },
])
</script>
<template>
  <section v-if="!c.canRead" class="page">
    <h1>{{ label(c) }}</h1>
    <p>
      {{
        tr(
          '仅可新增记录，提交后无法查看。',
          'You can create items here but cannot view them after submission.',
        )
      }}
    </p>
    <UButton icon="i-lucide-plus" size="lg" @click="open('~new')">
      {{ tr('新增', 'Create') }}
    </UButton>
    <p v-if="error" role="alert">{{ error }}</p>
  </section>
  <section v-else-if="c.singleton" class="page">
    <h1>{{ label(c) }}</h1>
    <p v-if="error" role="alert">{{ error }}</p>
    <UButton v-if="!dialog" @click="refresh">{{ tr('重新加载', 'Reload') }}</UButton>
  </section>
  <section v-else class="page">
    <Teleport v-if="browse && media" to="#collection-navigation">
      <section :aria-label="tr('媒体目录', 'Media folders')">
        <MediaFolders
          :key="folderChanges.get('')"
          :changes="folderChanges"
          :directory="directory"
          @archive="downloadArchive"
          @changed="foldersChanged"
          :mine="mine"
          :recent="recent"
          @identity="owner = $event"
          :c="media.target"
          :parent="media.parent" />
      </section>
    </Teleport>
    <div class="line">
      <h1>{{ label(c) }}</h1>
      <template v-if="inbox">
        <StockWatch v-if="stockWatchEnabled" />
        <NotificationPreference v-if="notificationPreference" />
        <NotificationComposer v-if="recipients && c.actions.includes('sendNotification')" :directory="recipients" @done="refresh" />
        <UButton
          v-for="box in inbox.options"
          :key="box"
          :aria-pressed="mailbox === box"
          :variant="mailbox === box ? 'soft' : 'ghost'"
          :disabled="saving"
          @click="mailbox = box">
          {{ display(box, inbox.control) }}
        </UButton>
      </template>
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
        <RegistrationSettings v-if="role && registration" :role="role" />
        <Invite ref="inviteForm" v-if="role && invitations" :role="role" @done="refresh" />
        <UDropdownMenu :items="menus">
          <UButton
            icon="i-lucide-ellipsis"
            color="neutral"
            variant="outline"
            :aria-label="tr('更多操作', 'More actions')" />
        </UDropdownMenu>
        <input ref="files" hidden type="file" accept=".csv" @change="importData" />
        <UButton
          v-if="c.canCreate || createRules"
          icon="i-lucide-plus"
          size="lg"
          @click="open('~new')">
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
          (c.rankedSearch ? tr('全文搜索', 'Full-text search') : tr('搜索', 'Search')) +
          ' ' +
          label(c)
        "
        class="search"
        size="lg" />
      <UButton
        color="neutral"
        :variant="filters.length ? 'soft' : 'outline'"
        icon="i-lucide-list-filter"
        @click="dialog = 'filters'">
        {{ tr('筛选', 'Filter') }} {{ filters.length || '' }}
      </UButton>
      <UButton
        v-if="manualField && layout === 'list'"
        color="neutral"
        :variant="manual ? 'soft' : 'outline'"
        icon="i-lucide-list-ordered"
        :aria-pressed="!!manual"
        @click="toggleManual">
        {{ tr('手动排序', 'Manual order') }}
      </UButton>
      <UButton v-if="filters.length || term" color="neutral" variant="ghost" @click="reset">
        {{ tr('重置', 'Reset') }}
      </UButton>
      <div class="ml-auto flex gap-2">
        <UButton
          icon="i-lucide-columns-3"
          color="neutral"
          variant="outline"
          @click="openColumns">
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
    <div
      v-if="
        targets &&
        !pickedCount &&
        (canEditQuery || canDeleteQuery || canMoveQuery || canRenameQuery)
      "
      class="line selection">
      <span>{{ tr('全部筛选结果', 'All matches') }} ({{ targets.expectedCount }})</span>
      <UButton
        v-if="canRenameQuery && targets.where && !targets.search"
        variant="ghost"
        icon="i-lucide-pencil"
        @click="confirmMatches('rename')">
        {{ tr('重命名筛选结果', 'Rename matches') }}
      </UButton>
      <UButton
        v-if="canMoveQuery"
        variant="ghost"
        icon="i-lucide-folder-input"
        @click="openBulk('bulk', targets)">
        {{ tr('移动筛选结果', 'Move matches') }}
      </UButton>
      <UButton
        v-if="canEditQuery"
        variant="ghost"
        icon="i-lucide-pencil"
        @click="openBulk('bulk', targets)">
        {{ tr('编辑筛选结果', 'Edit matches') }}
      </UButton>
      <UButton
        v-if="canDeleteQuery"
        variant="ghost"
        color="error"
        icon="i-lucide-trash-2"
        @click="confirmMatches('delete')">
        {{ tr('删除筛选结果', 'Delete matches') }}
      </UButton>
    </div>
    <ManualFlows v-if="c.manualFlows && !dialog && !pickedCount" :target="c.manualFlows" :ids="[]" @done="refresh" />
    <div v-if="pickedCount" class="line selection">
      <span>{{ tr('已选', 'Selected') }} {{ pickedCount }}</span>
      <template v-if="!pickedFolders.length">
        <UButton
          v-if="inbox?.writable && c.args.expectedCount && !dialog"
          variant="ghost"
          :disabled="saving || refreshing"
          :icon="mailbox === 'inbox' ? 'i-lucide-archive' : 'i-lucide-inbox'"
          @click="moveNotifications">
          {{ mailbox === 'inbox' ? tr('归档', 'Archive') : tr('移回收件箱', 'Move to inbox') }}
        </UButton>
        <ManualFlows v-if="c.manualFlows && !dialog" :target="c.manualFlows" :ids="selected.map((row) => row[c.key])" @done="clearSelection(); refresh()" />
        <UButton
          v-if="c.archives && (original || (parentFolder && selected.length === 1))"
          variant="ghost"
          icon="i-lucide-file-archive"
          :loading="packing"
          @click="downloadArchive()">
          {{ parentFolder ? tr('下载文件夹', 'Download folder') : tr('打包下载', 'Download ZIP') }}
        </UButton>
        <UButton
          v-if="canMove"
          variant="ghost"
          icon="i-lucide-folder-plus"
          @click="dialog = 'folder'">
          {{ tr('移入新文件夹', 'Move to new folder') }}
        </UButton>
        <UButton
          v-for="{ link, target } in links"
          :key="link.name"
          variant="ghost"
          icon="i-lucide-link"
          @click="manage(link, target)">
          {{ label(target) }}
        </UButton>
        <UButton
          v-if="canEditRows"
          variant="ghost"
          :icon="parentFolder ? 'i-lucide-pencil-line' : 'i-lucide-languages'"
          @click="editRows">
          {{ editRowsLabel }}
        </UButton>
        <UButton
          v-if="bulkFields.length || editRules"
          variant="ghost"
          icon="i-lucide-pencil"
          @click="openBulk('bulk')">
          {{ tr('批量编辑', 'Bulk edit') }}
        </UButton>
      </template>
      <UButton
        v-if="c.canDelete && (!parentFolder || c.removeFolders)"
        color="error"
        variant="ghost"
        icon="i-lucide-trash-2"
        @click="dialog = 'delete'">
        {{ tr('删除', 'Delete') }}
      </UButton>
      <UButton color="neutral" variant="ghost" @click="clearSelection">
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
    <small v-if="visibleFolders.length > 200">
      {{ tr('一次最多选择 200 个文件夹', 'Select up to 200 folders at a time') }}
    </small>
    <label
      v-else-if="visibleFolders.length && (layout !== 'list' || !items.length)"
      class="flex items-center gap-2 text-sm">
      <input
        type="checkbox"
        :disabled="refreshing"
        :checked="allSelected"
        :indeterminate="pickedCount > 0 && !allSelected"
        @change="toggleAll" />
      {{ tr('全选本页和已加载的文件夹', 'Select this page and loaded folders') }}
    </label>
    <FolderSection
      v-if="showFolders && media && directory != null"
      ref="folderSection"
      :key="JSON.stringify([directory, sectionVersion, folderChanges.get(directory)])"
      v-model="pickedFolders"
      :c="media.target"
      :parent="media.parent"
      :directory="directory"
      :selectable="canSelectFolders"
      :picking="!!pickedCount"
      :disabled="refreshing" />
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
      <p>
        {{
          loading
            ? tr('加载中', 'Loading')
            : folderSection?.rows.length
              ? tr('当前目录没有文件', 'No files in this folder')
              : tr('没有记录', 'No records')
        }}
      </p>
      <UButton v-if="term || filters.length" variant="soft" @click="reset">
        {{ tr('清除筛选', 'Clear filters') }}
      </UButton>
    </div>
    <div v-else-if="layout !== 'list'" :class="{ board: layout === 'board' }">
      <section
        v-for="lane in lanes"
        :key="lane.name"
        :style="cards ? { '--card-width': card.width + 'px' } : undefined"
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
            :disabled="refreshing"
            type="checkbox"
            :value="row"
            :aria-label="String(title(row))"
            @click.stop />
          <template v-if="cards && picture">
            <img v-if="isImage(picture(row))" loading="lazy" class="preview aspect-video"
              :style="{ objectFit: card.fit }" :src="picture(row)" alt="" />
            <UIcon v-else :name="card.icon" class="size-12 text-muted" />
          </template>
          <template v-else-if="!cards && preview">
            <img v-if="row[preview.name]" loading="lazy" class="preview" :src="row[preview.name]" alt="" />
            <UIcon v-else name="i-lucide-file" class="size-12 text-muted" />
          </template>
          <h2>{{ cards && card.title ? renderCard(cardTemplate.title, row, show) : title(row) }}</h2>
          <small v-if="cards && card.subtitle">{{ renderCard(cardTemplate.subtitle, row, show) }}</small>
          <template v-for="f in fields" :key="f.name">
            <p v-if="(cards ? !cardTemplate.fields.has(f.name) : f.name !== c.display) && !['thumbnail', 'file'].includes(f.control)">
              {{ label(f) }} · {{ show(row, f) }}
            </p>
          </template>
        </article>
      </section>
    </div>
    <div v-else class="tablebox">
      <table :style="{ '--row-height': rowHeight + 'px' }">
        <thead>
          <tr>
            <th>
              <input
                type="checkbox"
                :aria-label="tr('全选', 'Select all')"
                :disabled="refreshing || visibleFolders.length > 200"
                :checked="allSelected"
                :indeterminate="pickedCount > 0 && !allSelected"
                @change="toggleAll" />
            </th>
            <th v-if="manual">{{ tr('移动', 'Move') }}</th>
            <th
              v-for="(f, i) in fields"
              :key="f.name"
              class="relative"
              :style="columnStyles[i]"
              draggable="true"
              @dragstart="startDrag(i)"
              @dragover.prevent
              @drop.prevent="endDrag(i)"
              @dragend="endDrag()">
              <UContextMenu :items="columnMenus[i]">
                <UTooltip :text="tr('拖动换列，右键设置对齐或隐藏', 'Drag to move, right-click to align or hide')">
                  <div>
                    <button
                      class="w-full overflow-hidden"
                      :style="{ justifyContent: columnStyles[i].textAlign }"
                      :disabled="!f.sortable"
                      @click="order(f)">
                      {{ label(f) }}
                      <sup v-if="sorts.length > 1 && priorities.has(f.name)" aria-hidden="true">
                        {{ priorities.get(f.name)?.priority }}
                      </sup>
                      <UIcon
                        v-if="f.sortable"
                        :name="
                          priorities.get(f.name)?.direction === 'list'
                            ? 'i-lucide-list-ordered'
                            : priorities.has(f.name)
                              ? priorities.get(f.name)?.direction.startsWith('asc')
                                ? 'i-lucide-arrow-up'
                                : 'i-lucide-arrow-down'
                              : 'i-lucide-chevrons-up-down'
                        " />
                    </button>
                  </div>
                </UTooltip>
              </UContextMenu>
              <ColumnResize
                v-if="!dialog && !inviteForm?.open"
                :label="label(f)"
                :index="i"
                :width="columnStyles[i].width ? widths[f.name] : undefined"
                @resize="resizeColumn(f.name, $event)" />
            </th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="(row, index) in items"
            @dragover="dragged && $event.preventDefault()"
            @drop.prevent="moveRow(dragged, row[c.key])"
            :key="row[c.key]"
            :class="{ chosen: selected.includes(row) }"
            tabindex="0"
            @keydown.enter.self="open(row[c.key])"
            @click="open(row[c.key])">
            <td @click.stop>
              <input
                v-model="selected"
                :disabled="refreshing"
                type="checkbox"
                :value="row"
                :aria-label="String(title(row))" />
            </td>
            <td v-if="manual" @click.stop>
              <div class="flex items-center">
                <UButton
                  size="xs"
                  variant="ghost"
                  color="neutral"
                  icon="i-lucide-chevron-up"
                  :disabled="!index || saving || refreshing"
                  :aria-label="tr('上移', 'Move up') + ' · ' + title(row)"
                  @click="moveRow(row[c.key], items[index - 1]?.[c.key])" />
                <UTooltip :text="tr('拖到目标位置', 'Drag to position')">
                  <span role="img" :aria-label="tr('拖到目标位置', 'Drag to position')"
                    class="cursor-grab inline-flex text-muted"
                    draggable="true"
                    @dragstart="dragged = row[c.key]"
                    @dragend="dragged = undefined">
                    <UIcon name="i-lucide-grip-vertical" />
                  </span>
                </UTooltip>
                <UButton
                  size="xs"
                  variant="ghost"
                  color="neutral"
                  icon="i-lucide-chevron-down"
                  :disabled="index === items.length - 1 || saving || refreshing"
                  :aria-label="tr('下移', 'Move down') + ' · ' + title(row)"
                  @click="moveRow(row[c.key], items[index + 1]?.[c.key])" />
              </div>
            </td>
            <td v-for="(f, i) in fields" :key="f.name" :style="columnStyles[i]">
              <img
                v-if="['file', 'thumbnail'].includes(f.control) && isImage(row[f.name])"
                :src="row[f.name]"
                class="thumb"
                alt="" />
              <UIcon v-else-if="['file', 'thumbnail'].includes(f.control)" name="i-lucide-file" />
              <UButton
                v-else-if="chatEnabled && f.control === 'notificationSubject' && row.reviewRun && row.state === 'unread'"
                variant="link"
                color="warning"
                icon="i-lucide-clock"
                @click.stop="emit('review', row.reviewRun)">
                {{ show(row, f) }}
              </UButton>
              <RouterLink
                v-else-if="itemLink(row, f)"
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
                <template v-if="f.searchHeadline && row[f.searchHeadline]">
                  <template v-for="(part, i) in highlighted(row, f)" :key="i">
                    <mark v-if="i % 2">{{ part }}</mark>
                    <template v-else>{{ part }}</template>
                  </template>
                </template>
                <template v-else>{{ show(row, f) }}</template>
              </span>
            </td>
            <td>
              <UButton
                v-if="role && invitations && row.status === 'invited' && row.email && row.role"
                variant="ghost"
                @click.stop="inviteForm?.resend(row.email, row.role)">
                {{ tr('重发邀请', 'Resend invitation') }}
              </UButton>
              <UIcon v-else name="i-lucide-chevron-right" />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <footer class="line">
      <span v-if="c.count">{{ tr('共', 'Total') }} {{ total }} {{ tr('条', 'records') }}</span>
      <select v-if="!calendar" v-model.number="size" :aria-label="tr('每页条数', 'Page size')">
        <option v-for="n in sizes" :key="n" :value="n">{{ n }} / {{ tr('页', 'page') }}</option>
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
  <component :is="c.singleton ? 'section' : 'dialog'" :class="{ 'singleton-page': c.singleton }"
    :open="!!dialog" @keydown.esc="!c.singleton && close()" @click.self="!c.singleton && close()">
    <div v-if="dialog" class="panel" :class="{ editor: editing }">
      <div ref="panelHeading" class="line heading" tabindex="-1">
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
                editRows: editRowsLabel,
                bulk: tr('批量编辑', 'Bulk edit'),
                rename: tr('重命名筛选结果', 'Rename matches'),
                folder: tr('移入新文件夹', 'Move to new folder'),
                delete: tr('删除记录', 'Delete records'),
                views: tr('保存的视图', 'Saved views'),
              } as Row
            )[dialog]
          }}
        </h2>
        <UButton
          v-if="!c.singleton"
          class="ml-auto"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          :aria-label="tr('关闭', 'Close')"
          @click="close" />
      </div>
      <div v-if="formError" class="warning" role="alert">{{ formError }}</div>
      <RelatedConflict
        v-if="conflict"
        :group="conflict.group"
        :ids="conflict.ids"
        :disabled="saving || stale"
        @resolve="formError = ''" />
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
        :original="cropping"
        @cancel="cropping = undefined"
        @apply="applyImage" />
      <UploadQueue
        v-else-if="dialog === 'upload' && original"
        :collection="c"
        :defaults="uploadDefaults"
        :original="original"
        :filename="filename"
        :choices="choices"
        :busy="saving"
        :create="create"
        :perform="perform"
        @close="close" />
      <AccessRuleForm
        v-else-if="
          (editing && (creating ? createRules : editRules)) || (dialog === 'bulk' && editRules)
        "
        :batch="queryBatch"
        :rows="editing ? (creating ? [] : [snapshot]) : selected"
        :choices="choices"
        :busy="saving"
        :perform="perform"
        @close="close" />
      <ReferenceEditor
        v-else-if="editing && moving"
        :c="moving.t"
        :field="moving.f"
        :id="snapshot[c.key]"
        :busy="saving"
        :perform="perform"
        @cancel="reloadEditor" />
      <form v-else-if="editing" @submit.prevent="save">
        <div class="body">
          <p v-if="outputKeyError" role="alert" class="text-error">{{ outputKeyError }}</p>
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
              imageURL &&
              (edit[original.name] || c.chunkVersion)
            "
            class="self-start"
            icon="i-lucide-crop"
            variant="soft"
            :disabled="saving || stale"
            @click="startEdit">
            {{ tr('编辑图片', 'Edit image') }}
          </UButton>
          <template v-if="!creating">
            <ItemPermissions
              v-if="!stale"
              :key="snapshot[c.key]"
              :c="c"
              :links="links"
              :id="snapshot[c.key]" />
            <FlowTrace
              v-if="c.flowTrace && !stale"
              :key="snapshot[c.key]"
              :id="snapshot[c.key]"
              :limit="c.maxLimit" />
            <ActivityChanges
              v-if="c.activityChanges"
              :key="snapshot[c.key]"
              :event="snapshot"
              :events="c"
              :source="all.find((t) => t.name === snapshot.collection)"
              :disabled="saving || stale"
              @restore="perform" />
            <OriginalFile v-if="c.chunkVersion" ref="originalFile" :c="c" :row="snapshot" />
            <References
              v-for="{ t, f } in references"
              :parent="c"
              :key="t.name + ':' + f.name + ':' + snapshot[c.key]"
              :c="t"
              :field="f"
              :id="snapshot[c.key]"
              :disabled="dirty || saving || stale"
              @manage="moving = { t, f }" />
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
              :source="c"
              :current="edit"
              :disabled="saving || !!revision"
              :dirty="dirty"
              :settings="settings"
              :staged="staged.has(t.name)"
              @stage="(prepare) => stageTranslations(t.name, prepare)" />
            <Discussion
              :directory="recipients"
              v-for="{ t, f } in threads"
              :key="t.name + snapshot[c.key]"
              :c="t"
              :parent="f"
              :focus="typeof route.query.comment === 'string' ? route.query.comment : undefined"
              :id="snapshot[c.key]" />
          </template>
          <HistoryPanel
            v-if="history && !creating"
            :key="snapshot[c.key]"
            :history="history"
            :source="c"
            :row="snapshot"
            :disabled="!editable || dirty || stale || saving"
            @restore="previewRevision" />
          <ImageVariant
            v-if="variants && original && focalX && focalY && imageURL"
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
          <p v-if="revision" class="warning">
            {{ tr('正在预览版本', 'Previewing revision') }} #{{ revision.revision }}
            {{
              tr(
                '保存后恢复该版本，审核状态保持不变。',
                'Save to restore this revision without changing review status.',
              )
            }}
          </p>
          <AiDraft
            v-if="generationEnabled && editable && !revision && !stale && !saving"
            :key="snapshot[c.key]"
            :fields="formFields"
            :creating="creating"
            @apply="Object.assign(edit, $event)" />
          <div class="contents" :inert="!!revision">
            <template v-for="f in formFields" :key="f.name">
              <FolderPath
                v-if="!creating && f === parentLink"
                :key="snapshot[c.key] + '-' + snapshot[f.name]"
                :row="snapshot"
                :c="c"
                :parent="f"
                :choices="choices[f.name]"
                :disabled="dirty || stale || saving"
                @moved="reloadEditor" />
              <FieldInput
                :collections="all"
                v-else-if="creating || (editable && f.writable)"
                v-model="edit[f.name]"
                :row="edit"
                :field="f"
                :invalid="f.control === 'operationOutputKey' && !!outputKeyError"
                :current="snapshot[f.relation]"
                :file-import="c.fileImport"
                :file-preview="f === original && preview ? snapshot[preview.name] : undefined"
                @file="picked"
                :choices="choices[f.name]"
                :required="
                  creating
                    ? f.required || f.control === 'roleParent'
                    : !f.nullable && f !== original
                " />
              <div v-else class="control">
                <span>{{ label(f) }}</span>
                <template v-if="f.control === 'file'">
                  <img v-if="imageURL" :src="imageURL" class="preview" alt="" />
                  <UIcon v-else name="i-lucide-file" />
                </template>
                <RouterLink
                  v-else-if="itemLink(snapshot, f)"
                  :to="itemLink(snapshot, f)!.to"
                  class="text-primary hover:underline">
                  {{ show(snapshot, f) }}
                </RouterLink>
                <p v-else-if="mentioned && f.name === 'message'" class="whitespace-pre-wrap break-words">
                  {{ renderMention(mentioned) }}
                </p>
                <p v-else>{{ show(snapshot, f) }}</p>
              </div>
            </template>
            <RelatedRows
              v-if="!creating && editable && !revision && writable.length && c.updateLists.length"
              :key="snapshot[c.key]"
              v-model="revisions"
              :parent="c"
              :all="all"
              :ids="[snapshot[c.key]]"
              :depth="1"
              :disabled="saving || stale" />
            <NestedRows
              v-if="creating && drafts.length"
              :form="nested"
              :groups="drafts"
              :all="all"
              :depth="1"
              @invalid.capture="invalidDraft"
              @input="clearDraftError"
              @click="
                ($event: MouseEvent) =>
                  ($event.target as Element).closest('button') && clearDraftError()
              "
              :disabled="saving" />
          </div>
        </div>
        <div class="actions">
          <ManualFlows
            v-if="c.manualFlows && !creating && snapshot[c.key] != null"
            :target="c.manualFlows"
            :ids="[snapshot[c.key]]"
            item
            :disabled="saving || stale || dirty"
            @done="reloadEditor" />
          <UButton
            v-for="step in transitions"
            :key="step.name"
            icon="i-lucide-send"
            variant="outline"
            :disabled="saving || stale || dirty"
            @click="transition(step.name)">
            {{ label(step) }}
          </UButton>
          <UButton v-if="!c.singleton || creating || writable.length" color="neutral" variant="ghost"
            @click="c.singleton ? reloadEditor() : close()">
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
            v-if="staged.size || (editable && (creating || writable.length))"
            type="submit"
            :disabled="stale || !!nested.pending || !!outputKeyError"
            :loading="saving">
            {{ tr('保存', 'Save') }}
          </UButton>
        </div>
      </form>
      <form
        v-else-if="
          dialog === 'editRows' ||
          dialog === 'bulk' ||
          dialog === 'delete' ||
          dialog === 'rename' ||
          dialog === 'folder'
        "
        @submit.prevent="saveSelection">
        <div class="body">
          <template v-if="dialog === 'editRows'">
            <label v-for="item in rowDrafts" :key="item.row[c.key]" class="control">
              <template v-if="parentFolder">
                {{ item.row[c.display] }} · #{{ item.row[c.key] }}
                <input v-model="item.text" required maxlength="255" :disabled="saving" />
              </template>
              <template v-else>
                {{ item.row.translationKey }} · {{ item.row.locale }}
                <textarea v-model="item.text" required :disabled="saving" />
              </template>
            </label>
          </template>
          <template v-else-if="dialog === 'delete'">
            <p v-if="queryBatch">
              {{ tr('确认永久删除全部筛选结果？', 'Permanently delete all matches?') }} ({{
                queryBatch.expectedCount
              }})
            </p>
            <p v-else>
              {{ tr('确认永久删除所选记录？', 'Permanently delete the selected records?') }} ({{
                pickedCount
              }})
            </p>
            <FolderRemoval v-if="parentFolder || pickedFolders.length" v-model="recursive" />
          </template>
          <template v-else-if="dialog === 'folder' || dialog === 'rename'">
            <p v-if="queryBatch">
              {{ tr('以下名称将用于全部匹配的文件夹', 'Use this name for all matching folders') }}
              ({{ queryBatch.expectedCount }})
            </p>
            <label class="control">
              {{ tr('文件夹名称', 'Folder name') }}
              <input v-model="folderName" required maxlength="255" :disabled="saving" />
            </label>
          </template>
          <template v-else>
            <p v-if="queryBatch">
              {{ tr('将移动全部筛选结果', 'Move all matches') }} ({{ queryBatch.expectedCount }})
            </p>
            <select v-else v-model="bulkField" @change="bulkValue = null">
              <option v-for="f in bulkFields" :key="f.name" :value="f.name">{{ label(f) }}</option>
            </select>
            <FieldInput
              :collections="all"
              v-if="bulk"
              v-model="bulkValue"
              :field="bulk"
              :file-import="c.fileImport"
              :choices="choices[bulk.name]"
              :required="!bulk.nullable" />
            <label v-if="c.movePatch && canRenameQuery && bulk === parentFolder" class="control">
              {{ tr('同时重命名为（可选）', 'Also rename to (optional)') }}
              <input v-model="folderName" maxlength="255" :disabled="saving" />
            </label>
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
            :disabled="
              dialog === 'editRows'
                ? !changedRows.length || changedRows.some((item) => !item.text.trim())
                : (!pickedCount && !queryBatch) ||
                  ((dialog === 'folder' || dialog === 'rename') && !folderName.trim())
            ">
            {{
              dialog === 'delete'
                ? tr('确认删除', 'Confirm delete')
                : dialog === 'folder'
                  ? tr('创建并移入', 'Create and move')
                  : tr('保存', 'Save')
            }}
          </UButton>
        </div>
      </form>
      <SavedViews
        v-else-if="dialog === 'views'"
        :collection="c"
        :all="all"
        :settings="{ filters, term, sorts, combine, visible, layout, size, rowHeight, widths, align, card: cards ? card : undefined }"
        @defaults="defaults"
        @apply="applyView"
        @close="close" />
      <template v-else-if="dialog !== 'loading'">
        <div class="body">
          <RelationInput
            v-if="dialog === 'members' && picker"
            :key="picker.link.set"
            v-model="extraIds"
            @toggle="(id, row) => remember(picker!.link.set, id, row)"
            :page="picker.page"
            :title="label(picker.page.target)"
            multiple />
          <template v-else-if="dialog === 'members'">
            <UButton
              v-for="{ source, link } in relatedSources"
              :key="link.set"
              variant="ghost"
              @click="pickSource(source, link)">
              {{ tr('同时编辑', 'Edit together') }} · {{ label(source) }} ({{
                memberships.filter((m) => m.set === link.set).length
              }})
            </UButton>
            <p v-if="memberships.length > 1">
              {{ tr('已选', 'Selected') }} {{ memberships.length }} ·
              {{
                tr(
                  '半选项仅关联部分记录，保持半选即可保留原关联。',
                  'Mixed items apply to some records. Leave them mixed to keep existing links.',
                )
              }}
            </p>
            <RelationInput
              v-if="candidates"
              v-model="members"
              :mixed="mixed"
              @toggle="toggleMember"
              :page="candidates"
              :pinned="pinned"
              :title="label(candidates.target)"
              multiple />
          </template>
          <template v-if="dialog === 'columns'">
            <template v-if="cards">
              <label class="control">
                {{ tr('卡片宽度', 'Card width') }} · {{ cardDraft.width }} px
                <input v-model.number="cardDraft.width" type="range"
                  :min="minCardWidth" :max="maxCardWidth" :aria-label="tr('卡片宽度', 'Card width')" />
              </label>
              <div v-for="key in (['title', 'subtitle'] as const)" :key="key" class="control">
                <label>
                  {{ key === 'title' ? tr('卡片标题', 'Card title') : tr('卡片副标题', 'Card subtitle') }}
                  <input v-model="cardDraft[key]" :maxlength="templateLimit" />
                </label>
                <select :aria-label="key === 'title' ? tr('插入标题字段', 'Insert title field') : tr('插入副标题字段', 'Insert subtitle field')"
                  @change="appendField(key, $event)">
                  <option value="">{{ tr('插入字段', 'Insert field') }}</option>
                  <option v-for="item in cardOptions" :key="item.name" :value="item.name">{{ item.label }}</option>
                </select>
              </div>
              <p v-if="!validCardDraft" role="alert">
                {{ tr('模板无效，请从列表插入可用字段。', 'Invalid template. Insert an available field from the list.') }}
              </p>
              <label v-if="covers.length" class="control">
                {{ tr('卡片图片', 'Card image') }}
                <select v-model="cardDraft.image">
                  <option value="">{{ tr('无', 'None') }}</option>
                  <option v-for="f in covers" :key="f.name" :value="f.name">{{ label(f) }}</option>
                </select>
              </label>
              <template v-if="cardDraft.image">
                <label class="control">
                  {{ tr('图片适配', 'Image fit') }}
                  <select v-model="cardDraft.fit">
                    <option value="contain">{{ tr('完整显示', 'Contain') }}</option>
                    <option value="cover">{{ tr('裁剪填充', 'Cover') }}</option>
                  </select>
                </label>
                <div class="line">
                  {{ tr('缺图图标', 'Fallback icon') }}
                  <UButton v-for="(icon, i) in cardIcons" :key="icon" :icon="icon"
                    :aria-label="[tr('文件', 'File'), tr('图片', 'Image'), tr('商品', 'Product'), tr('用户', 'User')][i]"
                    :aria-pressed="cardDraft.icon === icon" :variant="cardDraft.icon === icon ? 'solid' : 'ghost'"
                    @click="cardDraft.icon = icon" />
                </div>
              </template>
            </template>
            <label v-else class="control">
              {{ tr('表格行高', 'Row height') }}
              <select v-model.number="rowHeight">
                <option v-for="h in heights" :key="h" :value="h">{{ h }} px</option>
              </select>
            </label>
            <div v-for="(f, i) in columnOptions" :key="f.name" class="flex items-center gap-1">
              <label class="line flex-1">
                <input v-model="visible" type="checkbox" :value="f.name" :disabled="f.name === c.display" />
                {{ label(f) }}
              </label>
              <template v-if="i < fields.length">
                <UButton
                  variant="ghost"
                  icon="i-lucide-arrow-up"
                  :aria-label="tr('前移 ', 'Move up ') + label(f)"
                  :disabled="i === 0"
                  @click="moveColumn(i, i - 1)" />
                <UButton
                  variant="ghost"
                  icon="i-lucide-arrow-down"
                  :aria-label="tr('后移 ', 'Move down ') + label(f)"
                  :disabled="i === fields.length - 1"
                  @click="moveColumn(i, i + 1)" />
              </template>
            </div>
          </template>
          <template v-if="dialog === 'filters'">
            <template v-if="!calendar && sortFields.length && c.directions.length">
              <template v-for="(item, i) in sorts" :key="i">
                <div class="flex items-end gap-2">
                  <label class="control min-w-0 flex-1">
                    {{ tr('排序字段', 'Sort field') }}
                    <select v-model="item.field" @change="setList(item)">
                      <option
                        v-for="f in sortOptions"
                        :key="f.name"
                        :value="f.name"
                        :disabled="item.field !== f.name && priorities.has(f.name)">
                        {{ f.text }}
                      </option>
                    </select>
                  </label>
                  <label class="control min-w-0 flex-1">
                    {{ tr('排序方式', 'Sort direction') }}
                    <select v-model="item.direction" @change="setList(item)">
                      <option v-for="dir in c.directions" :key="dir" :value="dir">
                        {{ directionLabels[dir] }}
                      </option>
                      <option
                        v-if="listOptions(item.field)"
                        value="list"
                        :disabled="sorts.some((s) => s !== item && s.direction === 'list')">
                        {{ tr('自定义选项顺序', 'Custom option order') }}
                      </option>
                    </select>
                  </label>
                  <UButton
                    v-if="i"
                    variant="ghost"
                    icon="i-lucide-arrow-up"
                    :aria-label="tr('上移排序', 'Move sort up')"
                    @click="promote(sorts, i)" />
                  <UButton
                    v-if="sorts.length > 1"
                    variant="ghost"
                    color="neutral"
                    icon="i-lucide-x"
                    :aria-label="tr('移除排序', 'Remove sort')"
                    @click="sorts.splice(i, 1)" />
                </div>
                <ol
                  v-if="item.direction === 'list' && item.values"
                  class="grid max-h-52 gap-1 overflow-auto">
                  <li
                    v-for="(v, n) in item.values"
                    :key="v"
                    class="line rounded bg-muted px-2 py-1">
                    <span class="text-muted">{{ n + 1 }}</span>
                    <span class="mr-auto">{{ display(v, getField(item.field).control) }}</span>
                    <UButton
                      v-if="n"
                      size="xs"
                      variant="ghost"
                      icon="i-lucide-arrow-up"
                      :aria-label="
                        tr('上移选项', 'Move option up') +
                        ' · ' +
                        display(v, getField(item.field).control)
                      "
                      @click="promote(item.values, n)" />
                  </li>
                </ol>
              </template>
              <UButton v-if="availableSort" variant="ghost" icon="i-lucide-plus" @click="addSort">
                {{ tr('添加排序', 'Add sort') }}
              </UButton>
            </template>
            <FilterRules :c="c" :all="all" v-model:filters="filters" v-model:combine="combine" />
          </template>
        </div>
        <div class="actions">
          <template v-if="dialog === 'members' && picker && candidates">
            <UButton color="neutral" variant="ghost" @click="picker = undefined">
              {{ tr('取消', 'Cancel') }}
            </UButton>
            <UButton
              :disabled="extraIds.length > picker.page.target.maxLimit"
              @click="manage(picker.link, candidates.target, picker.page.target)">
              {{ tr('应用', 'Apply') }}
            </UButton>
          </template>
          <UButton v-else-if="dialog === 'members'" color="neutral" variant="ghost" @click="close">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            v-if="dialog === 'members' && !picker"
            :disabled="members.length > 200"
            :loading="saving"
            @click="saveMembers">
            {{ tr('保存', 'Save') }}
          </UButton>
          <UButton v-else-if="dialog !== 'members'"
            :disabled="dialog === 'columns' && cards && !validCardDraft" @click="finishOptions">
            {{ tr('完成', 'Done') }}
          </UButton>
        </div>
      </template>
    </div>
  </component>
</template>
