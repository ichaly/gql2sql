import { ref as signalRef } from 'vue'
import { createClient } from 'graphql-sse'
export type Row = Record<string, any>
export interface Field {
  name: string
  zh: string
  en: string
  type: string
  control: string
  target: string
  targets: string[] | null
  relation: string
  binding: string
  jsonColumn: string
  mergeField: string
  options: string[] | null
  required: boolean
  nullable: boolean
  creatable: boolean
  writable: boolean
  sortable: boolean
  groupable: boolean
  metrics: string[]
  operators: string[]
}
export interface Membership {
  name: string
  target: string
  set: string
}
export interface Collection {
  typeName: string
  history: string
  historyKey: string
  memberships: Membership[]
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
  count: boolean
  live: boolean
  canCreate: boolean
  canDelete: boolean
  args: Record<string, string>
  defaultView: string | null
  uploadId?: string
  fileImport: boolean
  archives: boolean
  variants: boolean
  bookmarks: boolean
  lookup: boolean
}
export const endpoint = import.meta.env.VITE_GRAPHQL_ENDPOINT || '/graphql'
const headers = (): Record<string, string> =>
  sessionStorage.cmsToken ? { Authorization: 'Bearer ' + sessionStorage.cmsToken } : {}
export const recovery = signalRef(false),
  factors = signalRef(false)
export const sessionTools = signalRef(false)
export const sessionWatch = signalRef(false)
export const accountsEnabled = signalRef(false)
export const sessionExpired = signalRef(0)
// An old request must never sign out a newer session.
async function transport(url: string, init: RequestInit) {
  const sent = new Headers(init.headers).get('Authorization')
  const response = await fetch(url, init)
  if (response.status === 401 && sent && sent === headers().Authorization && !init.signal?.aborted)
    sessionExpired.value++
  return response
}
export async function request(
  query: string,
  variables: Row = {},
  signal?: AbortSignal,
  sent = sessionStorage.cmsToken,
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
  if (body.errors?.length) throw Error(body.errors[0].message)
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
export async function discover() {
  const { cms, __schema } = await request(`query Workspace {
 cms {name typeName defaultView zh en key display transitions{name from to zh en} stateField editableState publishedValue canCreate canDelete count live history historyKey memberships{name target set} fields{name zh en control type target targets relation binding jsonColumn mergeField options required nullable writable creatable operators sortable groupable metrics}}
 __schema{subscriptionType{fields{name}} queryType{fields{name args{name type{${ref}}}}} mutationType{fields{name args{name type{${ref}}}}}}
 }`)
  const actions = (...names: string[]) =>
    names.every((name) => __schema.mutationType?.fields.some((f: Row) => f.name === name))
  accountsEnabled.value = actions('login', 'acceptInvite', 'logout')
  recovery.value = actions('passwordRequest', 'passwordReset')
  factors.value =
    actions('enableTwoFactor', 'disableTwoFactor', 'generateTwoFactorSecret') &&
    __schema.queryType.fields.some((f: Row) => f.name === 'twoFactorEnabled')
  sessionTools.value =
    sessionStorage.cmsToken?.startsWith('gqs.') && actions('refreshSession', 'changePassword')
  sessionWatch.value = !!__schema.subscriptionType?.fields.some(
    (f: Row) => f.name === 'currentAccount',
  )
  const fileImport = actions('importFile')
  const archives = __schema.queryType.fields.some((f: Row) => f.name === 'assetArchive')
  const variants = __schema.queryType.fields.some((f: Row) => f.name === 'assetVariant')
  const bookmarks =
    __schema.queryType.fields.some((f: Row) => f.name === 'bookmarks') &&
    actions('saveBookmark', 'deleteBookmark')
  return (cms as Collection[]).map((c) => {
    const args: Record<string, string> = {}
    for (const root of [__schema.queryType, __schema.mutationType]) {
      for (const a of root?.fields.find((f: Row) => f.name === c.name)?.args || [])
        args[a.name] = typeName(a.type)
      if (root === __schema.queryType) c.lookup = !!args.id
    }
    const uploadId = c.fields.find(
      (f) => f.control === 'uploadId' && f.creatable && f.operators.includes('eq'),
    )?.name
    const fields = c.fields.filter((f) => f.control !== 'uploadId')
    return {
      ...c,
      fields,
      uploadId,
      args,
      bookmarks,
      variants,
      archives,
      fileImport,
    }
  })
}
// Only identifiers discovered from the active schema enter operation documents.
export function projection(c: Collection, all: Collection[], detail = false) {
  const fields = new Set([c.key, c.display])
  for (const f of c.fields) {
    if (!detail && ['textarea', 'file'].includes(f.control)) continue
    fields.add(f.name)
    if (f.targets?.length) {
      const fragments = all
        .filter((t) => f.targets!.includes(t.name))
        .map((t) => `... on ${t.typeName}{${t.key} ${t.display}}`)
      if (fragments.length) fields.add(f.relation + '{__typename ' + fragments.join(' ') + '}')
    }
    const target = all.find((r) => r.name === f.target)
    if (target) fields.add(f.relation + '{' + target.key + ' ' + target.display + '}')
  }
  return [...fields].join(' ')
}
export function listOperations(c: Collection, selection: string, search: boolean) {
  const defs = `$where:${c.args.where}` + (search ? ',$search:String!' : '')
  const args = 'where:$where' + (search ? ',search:$search' : '')
  const total = `total:${c.name}(${args}){countRows}`
  return {
    page: `${c.live ? 'subscription' : 'query'} Page(${defs},$by:${c.args.orderBy},$limit:Int!,$offset:Int!){
 rows:${c.name}(${args},orderBy:$by,limit:$limit,offset:$offset){${selection}}${!c.live && c.count ? total : ''}}`,
    count: `query Count(${defs}){${total}}`,
  }
}
export async function change(
  c: Collection,
  op: 'insert' | 'update' | 'delete',
  value: Row | Row[],
  where?: Row,
) {
  const links = c.fields.filter((f) => f.binding || f.jsonColumn)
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
  const body = op === 'delete' ? 'delete:true' : op + ':$data'
  const defs = [
    op !== 'delete' ? '$data:' + c.args[op] + '!' : '',
    where ? '$where:' + c.args.where + '!' : '',
  ].filter(Boolean)
  const result = await request(
    `mutation Change(${defs.join(',')}){rows:${c.name}(${body}${where ? ',where:$where' : ''}){${c.key}}}`,
    { data: Array.isArray(value) ? value.map(input) : input(value), where },
  )
  if (!result.rows.length) throw Error('stale')
  return result.rows as Row[]
}
