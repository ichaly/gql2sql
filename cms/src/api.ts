import { reactive, ref as signalRef } from 'vue'
import { createClient } from 'graphql-sse'
export const themeFields = {
  lightPrimary: '--light-primary',
  darkPrimary: '--dark-primary',
  lightBackground: '--light-background',
  darkBackground: '--dark-background',
}
export const loginProjectFields = [
  'name', 'tagline', 'publicNote', 'defaultAppearance', 'projectColor',
  ...Object.keys(themeFields),
  'projectLogo', 'publicForeground', 'publicBackground', 'publicFavicon',
]
export type Row = Record<string, any>
export interface Field {
  language?: { key: string; primary: string; rows: Map<string, Row> }
  name: string
  zh: string
  en: string
  type: string
  control: string
  target: string
  targets: string[] | null
  relation: string
  reverse: string
  binding: string
  jsonColumn: string
  mergeField: string
  options: string[] | null
  required: boolean
  nullable: boolean
  readable: boolean
  creatable: boolean
  writable: boolean
  manualOrder: boolean
  sortable: boolean
  groupable: boolean
  zoned: boolean
  metrics: string[]
  searchKind?: string | null
  searchHeadline?: string | null
  operators: string[]
}
export interface MembershipEdit {
  id: string
  set: string
  expected: string[]
}
export interface Membership {
  name: string
  target: string
  set: string
}
export interface Collection {
  singleton: boolean
  groupRanks: { metric: string; field: string }[]
  typeName: string
  history: string
  historyKey: string
  historyFields: string[]
  memberships: Membership[]
  filterRelations: { name: string; target: string; maxDepth: number }[]
  name: string
  zh: string
  en: string
  key: string
  display: string
  transitions: {
    name: string
    from: string
    to: string
    zh: string
    en: string
  }[]
  stateField: string
  editableState: string
  publishedValue: string
  fields: Field[]
  createFields: Field[]
  refreshMetadata?: () => Promise<void>
  watchMetadata?: (lost: () => void) => () => void
  updateLists: string[]
  insertLists: string[]
  count: boolean
  live: boolean
  sortField: string
  maxLimit: number
  canRead: boolean
  canCreate: boolean
  canDelete: boolean
  calendar: Record<string, string[]>
  args: Record<string, string>
  defaultView: string | null
  activityChanges?: boolean
  flowTrace?: boolean
  chunkVersion?: string
  uploadId?: string
  fileImport: boolean
  currentAccount: boolean
  moveAction: string
  movePatch: boolean
  extensionManager: boolean
  marketplace: 'sandbox' | 'all' | undefined
  manualFlows?: string
  packageActions: boolean
  actions: string[]
  rankedSearch: boolean
  relationOrders: string[]
  listOrders: string[]
  queryActions: string[]
  deleteAction: string
  removeFolders: boolean
  archives: boolean
  variants: boolean
  bookmarks: boolean
  lookup: boolean
  directions: string[]
}
export const endpoint = import.meta.env.VITE_GRAPHQL_ENDPOINT || '/graphql'
const headers = (): Record<string, string> =>
  sessionStorage.cmsToken ? { Authorization: 'Bearer ' + sessionStorage.cmsToken } : {}
export const invitations = signalRef(false)
export const registration = signalRef<'' | 'verify' | 'direct'>('')
export async function registrationSettings(admin: boolean, signal?: AbortSignal) {
  const verify = registration.value === 'verify' ? 'verifyEmail' : ''
  const fields = admin ? 'emailFilter defaultRole' : ''
  const data = await request(
    `{registrationSettings(id:1){enabled ${verify} ${fields}}}`,
    {},
    signal,
  )
  return data.registrationSettings[0]
}

export const recovery = signalRef(false),
  factors = signalRef(false)
export const sessionTools = signalRef(false)
export const chatFiles = signalRef(false)
export const chatEnabled = signalRef(false)
export const generationEnabled = signalRef(false)
export const stockWatchEnabled = signalRef(false)
export const notificationPreference = signalRef(false)
export const accountPreferences = signalRef(false)
export const projectEnabled = signalRef(false)
export const healthEnabled = signalRef(false)
export const sessionWatch = signalRef(false)
export const accountsEnabled = signalRef(false)
export const sessionExpired = signalRef(0)
export const confirmSignOut = signalRef<() => boolean>()
// An old request must never sign out a newer session.
async function transport(url: string, init: RequestInit) {
  const sent = new Headers(init.headers).get('Authorization')
  const response = await fetch(url, init)
  if (response.status === 401 && sent && sent === headers().Authorization && !init.signal?.aborted)
    sessionExpired.value++
  return response
}
export type ResultColumn = {
  root: string
  path: string
  name: string
  role: 'key' | 'reference' | 'measure' | 'time' | 'text'
  type?: string
  aggregate?: string
}
export async function request(
  query: string,
  variables: Row = {},
  signal?: AbortSignal,
  sent = sessionStorage.cmsToken,
  onColumns?: (columns: ResultColumn[]) => void,
) {
  const res = await transport(endpoint, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      ...(sent ? { Authorization: 'Bearer ' + sent } : {}),
    },
    body: JSON.stringify({ query, variables }),
    signal,
  })
  if (res.status === 401) throw Error('401')
  if (!res.ok) throw Error('connection')
  const body = await res.json()
  if (
    body.errors?.some((e: Row) => e.message === 'session expired') &&
    sent === sessionStorage.cmsToken
  )
    sessionExpired.value++
  if (body.errors?.length) throw Error(body.errors[0].message, { cause: body.errors[0] })
  if (!signal?.aborted) onColumns?.(body.extensions?.columns ?? [])
  return body.data as Row
}
const client = (auth: typeof headers) =>
  createClient({
    url: endpoint,
    headers: auth,
    fetchFn: transport,
    retryAttempts: 4,
  })
const stream = client(headers)
export function watchRows<T = Row[]>(
  query: string,
  variables: Row,
  onRows: (rows: T) => void,
  lost: () => void,
  token?: string,
) {
  const sent = token ?? sessionStorage.cmsToken
  return (token ? client(() => ({ Authorization: 'Bearer ' + token })) : stream).subscribe<{
    rows: T
  }>(
    { query, variables },
    {
      next(result) {
        if (
          result.errors?.some((e) => e.message === 'session expired') &&
          sent === sessionStorage.cmsToken
        )
          sessionExpired.value++
        else if (result.data) onRows(result.data.rows)
        else lost()
      },
      error: lost,
      complete: lost,
    },
  )
}
const ref = 'name kind ofType{name kind ofType{name kind ofType{name kind}}}'
function typeName(t: Row): string {
  return t.name || (t.kind === 'LIST' ? '[' + typeName(t.ofType) + ']' : typeName(t.ofType) + '!')
}
export function chunkVersion(fields: Field[], schema: Row) {
  if (
    fields.some((f) => f.control === 'file') &&
    schema.queryType.fields.some((f: Row) => f.name === 'assetChunk')
  )
    return fields.find((f) => f.control === 'fileVersion')?.name
}
// Read one extra record to decide whether to offer the next page.
export async function revisionPage(c: Collection, fields: string[], where: Row, after?: string) {
  const limit = Math.max(1, Math.min(20, c.maxLimit - 1))
  const selection = [...new Set([c.key, c.display, ...fields, 'cursor'])].join(' ')
  const { rows } = await request(
    `query Revisions($where:${c.args.where}!,$after:ID){rows:${c.name}(where:$where,orderBy:{${c.key}:desc},after:$after,limit:${Math.min(limit + 1, c.maxLimit)}){${selection}}}`,
    { where, after },
  )
  return {
    rows: rows.slice(0, limit) as Row[],
    more: rows.length > limit || (c.maxLimit === 1 && rows.length === 1),
  }
}
export async function windowRows(
  c: Collection,
  fields: string,
  count = Infinity,
  signal?: AbortSignal,
  where?: Row,
) {
  const token = sessionStorage.cmsToken
  const rows: Row[] = []
  const order = c.sortField ? `,orderBy:{${c.sortField}:ascNullsLast}` : ''
  const query = `query ${c.typeName}Window($after:ID,$limit:Int!,$where:${c.args.where}){
    rows:${c.name}(after:$after,limit:$limit,where:$where${order}){${c.key} ${fields} ${order && count > c.maxLimit ? 'cursor' : ''}}
  }`
  while (rows.length < count) {
    const limit = Math.min(c.maxLimit, count - rows.length)
    const last = rows.at(-1)
    const page = await request(
      query,
      { after: last?.cursor ?? last?.[c.key], limit, where },
      signal,
      token,
    )
    rows.push(...page.rows)
    if (page.rows.length < limit) break
  }
  return rows
}
export function labelTargets(collections: Collection[]) {
  const labels = new Map<string, Collection | Field>()
  for (const c of collections) {
    labels.set('collection.' + c.name, c)
    for (const f of [...c.fields, ...c.createFields])
      labels.set('fields.' + c.name + '.' + f.name, f)
  }
  return labels
}

async function translateLabels(collections: Collection[], live: boolean) {
  const source = collections.find((c) => c.name === 'translationStrings' && c.canRead)
  if (
    !source ||
    !['translationKey', 'locale', 'textValue'].every((name) =>
      source.fields.some(
        (f) => f.name === name && (name === 'textValue' || f.operators.includes('in')),
      ),
    )
  )
    return
  const labels = labelTargets(collections)
  const keys = [...labels.keys()]
  const originals = new Map<Collection | Field, { zh: string; en: string }>()
  const load = async (current: () => boolean) => {
    const translations: Row[] = []
    // Apply a complete snapshot only. A failed later page must preserve existing labels.
    for (let i = 0; i < keys.length; i += 500) {
      const part = keys.slice(i, i + 500)
      const rows = await windowRows(
        source,
        'translationKey locale textValue',
        part.length * 2,
        undefined,
        {
          translationKey: { in: part },
          locale: { in: ['zh-CN', 'en-US'] },
        },
      )
      if (!current()) return
      translations.push(...rows)
    }
    for (const [target, original] of originals) Object.assign(target, original)
    originals.clear()
    for (const { translationKey, locale, textValue } of translations) {
      const item = labels.get(translationKey)
      if (!item || (locale !== 'zh-CN' && locale !== 'en-US')) continue
      const target = reactive(item)
      if (!originals.has(target)) originals.set(target, { zh: target.zh, en: target.en })
      target[locale === 'zh-CN' ? 'zh' : 'en'] = textValue
    }
  }
  await observeMetadata(source, live, 'translationRevision', load)
}

async function languageOptions(collections: Collection[], live: boolean) {
  const source = collections.find(
    (c) => c.name === 'languages' && c.canRead && c.fields.some((f) => f.name === 'code'),
  )
  if (!source) return
  const targets = collections.flatMap((c) => {
    const fields = new Set([...c.fields, ...c.createFields])
    const locale = Array.from(fields).find(
      (f) => f.control === 'locale' || f.control === 'defaultLanguage',
    )
    return locale ? [{ fields, locale }] : []
  })
  if (!targets.length) return
  const labels = collections
    .find((c) => c.name === 'translationSettings')
    ?.fields.find((f) => f.control === 'languageField')?.options
  const mapped = new Set(labels ?? ['code', 'direction', 'name', 'position'])
  mapped.delete(source.key)
  const columns = source.fields.map((f) => f.name).filter((key) => mapped.has(key))
  let codes: string[] = []
  const load = async (current: () => boolean) => {
    const rows = await windowRows(source, columns.join(' '))
    if (!current()) return
    const byCode = new Map(rows.map((r) => [String(r.code), r]))
    const next = Array.from(byCode.keys())
    if (codes.length !== next.length || next.some((code, i) => code !== codes[i])) codes = next
    for (const { fields, locale } of targets) {
      const language = { key: locale.name, primary: source.key, rows: byCode }
      for (const f of fields) {
        if (f.control === 'locale' || f.control === 'defaultLanguage') {
          reactive(f).options = codes
          reactive(f).language = language
        } else if (
          locale.control === 'locale' &&
          (f.control === 'text' || f.control === 'textarea')
        )
          reactive(f).language = language
      }
    }
  }
  await observeMetadata(source, live && columns.length === mapped.size, 'languageRevision', load)
}
async function observeMetadata(
  source: Collection,
  live: boolean,
  revisionField: string,
  load: (current: () => boolean) => Promise<void>,
) {
  let generation = 0
  source.refreshMetadata = () => {
    const current = ++generation
    const token = sessionStorage.cmsToken
    return load(() => generation === current && token === sessionStorage.cmsToken)
  }
  if (live && sessionStorage.cmsToken) {
    // Read the revision before the snapshot so changes during paging are replayed.
    let revision = (await request('{' + revisionField + '}'))[revisionField]
    source.watchMetadata = (lost) =>
      watchRows<string>(
        'subscription Metadata{rows:' + revisionField + '}',
        {},
        (next) => {
          if (next === revision) return
          revision = next
          source.refreshMetadata!().catch(lost)
        },
        () => {
          source.watchMetadata = undefined
          lost()
        },
      )
  }
  await source.refreshMetadata()
}

export async function discover() {
  const { cms, __schema, direction, eventType, runType, siteType, dates, times } = await request(`query Workspace {
 dates:__type(name:"DateUnit"){enumValues{name}}
 times:__type(name:"CalendarUnit"){enumValues{name}}
 runType:__type(name:"Runs"){fields{name}}
 siteType:__type(name:"LoginProjects"){fields{name}}
 eventType:__type(name:"Events"){fields{name}}
 direction:__type(name:"SortDirection"){enumValues{name}}
 cms {name singleton groupRanks{metric field} sortField maxLimit typeName defaultView zh en key display transitions{name from to zh en} stateField editableState publishedValue canRead canCreate canDelete deleteAction actions count live history historyKey historyFields filterRelations{name target maxDepth} memberships{name target set} fields{name zh en control type target targets relation reverse binding jsonColumn mergeField options required nullable readable writable creatable operators searchKind searchHeadline manualOrder sortable groupable zoned metrics}}
 __schema{subscriptionType{fields{name}} queryType{fields{name args{name type{${ref} inputFields{name type{name}} ofType{ofType{inputFields{name type{kind}}}}}}}} mutationType{fields{name args{name type{${ref} inputFields{name} ofType{ofType{inputFields{name type{kind}}}}}}}}}
 }`)
  const actions = (...names: string[]) =>
    names.every((name) => __schema.mutationType?.fields.some((f: Row) => f.name === name))
  const queryActions = (__schema.mutationType?.fields ?? [])
    .filter((field: Row) =>
      ['where', 'expectedCount'].every((key) => field.args.some((arg: Row) => arg.name === key)),
    )
    .map((field: Row) => field.name)
  accountsEnabled.value = actions('login', 'logout')
  invitations.value = actions('inviteUser', 'acceptInvite')
  registration.value = !actions('registerUser')
    ? ''
    : actions('registerUserVerify')
      ? 'verify'
      : 'direct'
  recovery.value = actions('passwordRequest', 'passwordReset')
  factors.value =
    actions('enableTwoFactor', 'disableTwoFactor', 'generateTwoFactorSecret') &&
    __schema.queryType.fields.some((f: Row) => f.name === 'twoFactorEnabled')
  sessionTools.value =
    sessionStorage.cmsToken?.startsWith('gqs.') && actions('refreshSession', 'changePassword')
  accountPreferences.value =
    sessionTools.value &&
    actions('setAccountLanguage', 'setAccountAppearance', 'setLastPage') &&
    __schema.queryType.fields.some((f: Row) => f.name === 'accountPreferences')
  notificationPreference.value = accountPreferences.value && actions('setEmailNotifications')
  const streams = actions('cancelAiRun') &&
    !!__schema.subscriptionType?.fields.some((f: Row) => f.name === 'aiEvents')
  generationEnabled.value = streams && actions('aiObject')
  chatEnabled.value = streams && actions('aiChat', 'deleteAiThread','reviewAiTool') &&
    ['aiThreads', 'aiMessages', 'aiPendingTools'].every(name => __schema.queryType.fields.some((f: Row) => f.name === name))
  chatFiles.value = chatEnabled.value && actions('aiFileUpload') &&
    __schema.mutationType.fields.find((f: Row) => f.name === 'aiChat').args.some((a: Row) => a.name === 'files')
  stockWatchEnabled.value =
    sessionTools.value && actions('createStockWatch', 'reviewStockFlow', 'reviewStockAction', 'restartStockWatch', 'pauseStockWatch', 'resumeStockWatch') &&
    __schema.queryType.fields.some((f: Row) => f.name === 'stockWatches')
  projectEnabled.value =
    __schema.queryType.fields.some((f: Row) => f.name === 'loginProjects') &&
    loginProjectFields.every((name) =>
      siteType?.fields?.some((f: Row) => f.name === name),
    )
  healthEnabled.value = ['serverHealth', 'serverInfo'].every((name) =>
    __schema.queryType.fields.some((f: Row) => f.name === name),
  )
  sessionWatch.value = !!__schema.subscriptionType?.fields.some(
    (f: Row) => f.name === 'currentAccount',
  )
  const units: Record<string, string[]> = {
    DateUnit: dates?.enumValues.map((item: Row) => item.name) ?? [],
    CalendarUnit: times?.enumValues.map((item: Row) => item.name) ?? [],
  }
  const directions = direction?.enumValues.map((item: Row) => item.name) ?? []
  const fileImport = actions('importFile')
  const registry = __schema.queryType.fields.find((f: Row) => f.name === 'registryExtensions')
  const currentAccount = __schema.queryType.fields.some((f: Row) => f.name === 'currentAccount')
  const removeFolders = actions('removeFolders')
  const archives = __schema.queryType.fields.some((f: Row) => f.name === 'assetArchive')
  const variants = __schema.queryType.fields.some((f: Row) => f.name === 'assetVariant')
  const bookmarks =
    __schema.queryType.fields.some((f: Row) => f.name === 'bookmarks') &&
    actions('saveBookmarks', 'deleteBookmarks')
  const collections: Collection[] = (cms as Collection[]).map((c) => {
    const move = 'move' + c.name.charAt(0).toUpperCase() + c.name.slice(1)
    const calendar: Record<string, string[]> = {}
    const args: Record<string, string> = {}
    let rankedSearch = false
    const relationOrders: string[] = []
    const listOrders: string[] = []
    const insertLists: string[] = []
    const updateLists: string[] = []
    for (const root of [__schema.queryType, __schema.mutationType]) {
      for (const a of root?.fields.find((f: Row) => f.name === c.name)?.args || []) {
        args[a.name] = typeName(a.type)
        if (root === __schema.mutationType && a.name === 'related')
          for (const field of a.type.inputFields) updateLists.push(field.name)
        if (root === __schema.mutationType && a.name === 'insert')
          for (const field of a.type.ofType?.ofType?.inputFields ?? [])
            if (field.type.kind === 'LIST') insertLists.push(field.name)
        if (root === __schema.queryType && a.name === 'orderBy')
          for (const f of a.type.ofType?.ofType?.inputFields ?? []) {
            if (f.type.kind === 'INPUT_OBJECT') relationOrders.push(f.name)
            if (f.name === 'searchRank') rankedSearch = true
            if (f.type.kind === 'LIST' && f.name.endsWith('List'))
              listOrders.push(f.name.slice(0, -4))
          }
        if (root === __schema.queryType && a.name === 'bucket')
          for (const f of a.type.inputFields) calendar[f.name] = units[f.type.name] ?? []
      }
      if (root === __schema.queryType) c.lookup = !!args.id
    }
    const uploadId = c.fields.find(
      (f) => f.control === 'uploadId' && f.creatable && f.operators.includes('eq'),
    )?.name
    const visible = c.fields.filter((f) => f.control !== 'uploadId')
    const fields = visible.filter((f) => f.readable)
    const createFields = visible.filter((f) => f.creatable)
    if (
      fields.some((f) => f.control === 'accountEmail') &&
      !fields.some((f) => f.name === 'role')
    ) {
      c.zh = '个人资料'
      c.en = 'My profile'
    }
    return {
      ...c,
      queryActions,
      rankedSearch,
      relationOrders,
      listOrders,
      fields,
      createFields,
      insertLists,
      updateLists,
      uploadId,
      flowTrace: c.name === 'runs' && runType?.fields.some((f: Row) => f.name === 'trace'),
      activityChanges:
        c.name === 'events' && eventType?.fields.some((f: Row) => f.name === 'changes'),
      chunkVersion: chunkVersion(fields, __schema),
      args,
      calendar,
      bookmarks: c.canRead && bookmarks,
      directions,
      variants,
      currentAccount,
      manualFlows: c.actions
        .find((name: string) => name.startsWith('triggerFlowOn') &&
          __schema.queryType.fields.some((f: Row) => f.name === name.replace('triggerFlow', 'manualFlows')))
        ?.slice('triggerFlowOn'.length),
      packageActions:
        c.name === 'extensions' &&
        actions(
          'installRegistryExtension',
          'reinstallRegistryExtension',
          'uninstallRegistryExtension',
        ),
      marketplace:
        c.name === 'extensions' && registry
          ? registry.args.some((a: Row) => a.name === 'sandbox')
            ? 'all'
            : 'sandbox'
          : undefined,
      extensionManager: c.name === 'extensions' && actions('updateExtension', 'deleteExtension'),
      moveAction: actions(move) ? move : '',
      movePatch: !!__schema.mutationType?.fields
        .find((field: Row) => field.name === move)
        ?.args.some((arg: Row) => arg.name === 'patch' && arg.type.name === args.update),
      removeFolders,
      archives,
      fileImport,
    }
  })
  const live = (name: string) =>
    !!__schema.subscriptionType?.fields.some((f: Row) => f.name === name)
  await Promise.all([
    translateLabels(collections, live('translationRevision')),
    languageOptions(collections, live('languageRevision')),
  ])
  return collections
}
export function coverThumbnail(field: Field, target: Collection) {
  return field.control === 'imageCover'
    ? target.fields.find((f) => f.control === 'thumbnail')?.name
    : undefined
}
// Only identifiers discovered from the active schema enter operation documents.
export function projection(
  c: Collection,
  all: Collection[],
  mode: 'list' | 'expanded' | 'editor',
  highlights = false,
  card?: { image: string; relations: Map<string, Set<string>> },
) {
  const fields = new Set([c.key, c.display])
  for (const f of c.fields) {
    if (f.control === 'file' || (mode === 'list' && f.control === 'textarea')) continue
    fields.add(f.name)
    if (f.control === 'commentAnchor') continue
    if (highlights && f.searchHeadline) fields.add(f.searchHeadline)
    if (f.targets?.length) {
      const fragments = all
        .filter((t) => f.targets!.includes(t.name))
        .map((t) => `... on ${t.typeName}{${t.key} ${t.display}}`)
      if (fragments.length) fields.add(f.relation + '{__typename ' + fragments.join(' ') + '}')
    }
    const target = all.find((r) => r.name === f.target)
    if (target) {
      const thumbnail = (mode === 'editor' || f.name === card?.image) && coverThumbnail(f, target)
      const selection = new Set([target.key, target.display])
      if (thumbnail) selection.add(thumbnail)
      card?.relations.get(f.name)?.forEach((name) => selection.add(name))
      fields.add(`${f.relation}{${[...selection].join(' ')}}`)
    }
  }
  return [...fields].join(' ')
}
type QueryFilters = { where?: Row; search?: string }
export type QueryBatch = QueryFilters & { expectedCount: number }
export function queryArguments(whereType: string, filters: QueryFilters) {
  const keys = [
    ...(filters.where || !filters.search ? [['where', whereType]] : []),
    ...(filters.search ? [['search', 'String!']] : []),
  ]
  return {
    defs: keys.map(([key, type]) => `$${key}:${type}`).join(','),
    args: keys.map(([key]) => `${key}:$${key}`).join(','),
  }
}
export function listOperations(c: Collection, selection: string, filters: QueryFilters) {
  const { defs, args } = queryArguments(c.args.where, filters)
  const total = `total:${c.name}(${args}){countRows}`
  return {
    page: `${c.live ? 'subscription' : 'query'} Page(${defs},$by:${c.args.orderBy},$limit:Int!,$offset:Int!){
 rows:${c.name}(${args},orderBy:$by,limit:$limit,offset:$offset){${selection}}${!c.live && c.count ? total : ''}}`,
    count: `query Count(${defs}){${total}}`,
  }
}
export function writeInput(c: Collection, op: 'insert' | 'update' | 'delete') {
  const links = (op === 'insert' ? c.createFields : c.fields).filter(
    (f) => f.binding || f.jsonColumn,
  )
  function input(row: Row) {
    if (!links.length) return row
    const data = { ...row }
    for (const f of links) {
      if (!Object.hasOwn(row, f.name)) continue
      const value = row[f.name]
      if (f.jsonColumn) {
        const key = op === 'insert' ? f.jsonColumn : f.mergeField
        ;(data[key] ??= {})[f.name] = value
      } else data[f.binding] = value == null ? null : { connect: value }
      delete data[f.name]
    }
    return data
  }
  return input
}

export interface GuardedEdit {
  id: string
  patch?: Row
  expected?: Row
  members?: { set: string; expected: string[]; ids: string[] }
}

export class ChangeError extends Error {
  readonly id: string
  readonly collection: Collection
  constructor(error: Error, id: string, collection: Collection) {
    super(error.message, { cause: error.cause })
    this.id = id
    this.collection = collection
  }
}

// Each batch and its membership checks share the same GraphQL transaction.
export type PrepareEdit = () => EditBatch | undefined
export interface EditBatch {
  c: Collection
  edits: GuardedEdit[]
  inserts?: Row[]
  onRejected?: (row: Row) => void
}
// Conflict responses deliberately omit row indices. Recheck the submitted
// guards using normal read permissions, selecting only matching keys.
async function unmatchedChange(c: Collection, changes: GuardedEdit[]) {
  if (changes.length === 1) return changes[0]
  const or = changes.map(({ id, expected }) => {
    const key = { [c.key]: { eq: id } }
    return expected ? { and: [key, expected] } : key
  })
  const rows = await windowRows(c, '', changes.length, undefined, { or })
  const matches = new Set(rows.map((row) => String(row[c.key])))
  return changes.find(({ id }) => !matches.has(id))
}
export function guardedEdit(...batches: EditBatch[]) {
  return executeEdits(batches, [], [], {})
}
async function executeEdits(batches: EditBatch[], defs: string[], fields: string[], vars: Row) {
  const token = sessionStorage.cmsToken
  const targets = new Map<string, EditBatch>()
  for (const [index, batch] of batches.entries()) {
    const { c, edits, inserts } = batch
    const input = writeInput(c, 'update')
    const changes = edits.flatMap(({ id, patch, expected }) =>
      patch ? [{ id, patch: input(patch), expected }] : [],
    )
    const suffix = index || ''
    if (changes.length) {
      const key = 'changes' + suffix
      defs.push(`$${key}:${c.args.changes}!`)
      fields.push(`${key}:${c.name}(changes:$${key}){${c.key}}`)
      vars[key] = changes
      targets.set(key, batch)
    }
    if (inserts?.length) {
      const key = 'inserts' + suffix
      defs.push(`$${key}:${c.args.insert}!`)
      fields.push(`${key}:${c.name}(insert:$${key}){${c.key}}`)
      vars[key] = inserts.map(writeInput(c, 'insert'))
      targets.set(key, batch)
    }
    const groups = new Map<string, Row[]>()
    for (const { id, members } of edits) {
      if (!members) continue
      let group = groups.get(members.set)
      if (!group) groups.set(members.set, (group = []))
      group.push({ id, ids: members.ids, expectedIds: members.expected })
    }
    for (const [set, rows] of groups) {
      for (const part of mutationGroups(rows)) {
        const i = fields.length
        defs.push(`$members${i}:[MembershipChangeInput!]!`)
        fields.push(`m${i}:${set}(changes:$members${i})`)
        vars['members' + i] = part
      }
    }
  }
  if (!fields.length) return {} as Row
  const operation = batches.length ? 'Edit' : 'Change'
  try {
    return await request(`mutation ${operation}(${defs.join(',')}){${fields.join(' ')}}`, vars)
  } catch (error) {
    if (error instanceof Error) {
      const issue = error.cause as Row | undefined
      const path = issue?.extensions?.inputPath
      const key = issue?.path?.[0]
      const target = targets.get(key)
      if (target && Array.isArray(path) && Number.isInteger(path[1])) {
        const row =
          path[0] === 'insert'
            ? target.inserts?.[path[1]]
            : path[0] === 'changes'
              ? vars[key][path[1]]
              : undefined
        if (row) {
          target.onRejected?.(row)
          if (path[0] === 'changes') throw new ChangeError(error, row.id, target.c)
        }
      } else if (
        target?.onRejected &&
        token === sessionStorage.cmsToken &&
        key.startsWith('changes') &&
        error.message === 'change target unavailable'
      ) {
        const stale = await unmatchedChange(target.c, vars[key]).catch(() => undefined)
        if (stale && token === sessionStorage.cmsToken) target.onRejected(stale)
      }
    }
    throw error
  }
}
// Query updates lock the entire matching set before writing in batches.
export function updateMatches(c: Collection, batch: QueryBatch, patch: Row) {
  if (!batch.where || batch.search) throw Error('stale')
  return request(
    `mutation UpdateMatches($where:${c.args.where}!,$expectedCount:Int!,$patch:${c.args.update}!){
      ${c.name}(where:$where,expectedCount:$expectedCount,update:$patch,returnRows:false){__typename}
    }`,
    { ...batch, patch: writeInput(c, 'update')(patch) },
  )
}

// Returning mutations and changes accept at most 200 rows per root.
export function mutationGroups<T>(rows: T[]) {
  const size = 200
  return Array.from({ length: Math.ceil(rows.length / size) }, (_, i) =>
    rows.slice(i * size, (i + 1) * size),
  )
}
export async function change(
  c: Collection,
  op: 'insert' | 'update' | 'delete',
  value: Row | Row[],
  where?: Row | [snapshots: Row[], scope?: Row],
  attach?: Row,
  related?: Row,
  batches: EditBatch[] = [],
) {
  const input = writeInput(c, op)
  const args: string[] = []
  const defs: string[] = []
  const vars: Row = {}
  const bind = (name: string, type: string, data: unknown) => {
    defs.push(`$${name}:${type}!`)
    vars[name] = data
    return '$' + name
  }
  if (op === 'delete') args.push('delete:true')
  else
    args.push(
      op + ':' + bind('data', c.args[op]!, Array.isArray(value) ? value.map(input) : input(value)),
    )
  if (attach) args.push('attach:' + bind('attach', c.args.attach!, attach))
  if (related) args.push('related:' + bind('related', c.args.related!, related))
  if (!c.canRead) args.push('returnRows:false')
  // A snapshot group contains at most 200 keys. Keep all roots in
  // the same transaction so a stale snapshot rolls back earlier groups.
  const [snapshots, scope] = Array.isArray(where) ? where : []
  if (snapshots && !snapshots.length) throw Error('stale')
  const fields: string[] = []
  const aliases: string[] = []
  for (const part of snapshots ? mutationGroups(snapshots) : [undefined]) {
    const filter = part ? (scope ? { and: [scope, { or: part }] } : { or: part }) : where
    const suffix = fields.length || ''
    const alias = 'rows' + suffix
    const params = [...args]
    if (filter) params.push('where:' + bind('where' + suffix, c.args.where!, filter))
    if (part) params.push('expectedCount:' + bind('expected' + suffix, 'Int', part.length))
    else if (related || batches.length) params.push('expectedCount:1')
    fields.push(`${alias}:${c.name}(${params.join(',')}){${c.canRead ? c.key : '__typename'}}`)
    aliases.push(alias)
  }
  const result = await executeEdits(batches, defs, fields, vars)
  const rows: Row[] = aliases.length === 1 ? result.rows : aliases.flatMap((key) => result[key])
  if (c.canRead && !rows.length) throw Error('stale')
  return rows
}
