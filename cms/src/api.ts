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
  relation: string
  binding: string
  options: string[] | null
  required: boolean
  nullable: boolean
  creatable: boolean
  writable: boolean
  sortable: boolean
  operators: string[]
}
export interface Membership {
  name: string
  target: string
  set: string
}
export interface Collection {
  history: string
  historyKey: string
  memberships: Membership[]
  name: string
  zh: string
  en: string
  key: string
  display: string
  publish: string
  publishField: string
  publishedValue: string
  fields: Field[]
  count: boolean
  live: boolean
  canCreate: boolean
  canDelete: boolean
  args: Record<string, string>
  lookup: boolean
}
export const endpoint = import.meta.env.VITE_GRAPHQL_ENDPOINT || '/graphql'
const headers = (): Record<string, string> =>
  sessionStorage.cmsToken ? { Authorization: 'Bearer ' + sessionStorage.cmsToken } : {}
export const sessionExpired = signalRef(0)
// An old request must never sign out a newer session.
async function transport(url: string, init: RequestInit) {
  const sent = new Headers(init.headers).get('Authorization')
  const response = await fetch(url, init)
  if (response.status === 401 && sent && sent === headers().Authorization && !init.signal?.aborted)
    sessionExpired.value++
  return response
}
export async function request(query: string, variables: Row = {}, signal?: AbortSignal) {
  const res = await transport(endpoint, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...headers() },
    body: JSON.stringify({ query, variables }),
    signal,
  })
  if (res.status === 401) throw Error('401')
  if (!res.ok) throw Error('connection')
  const body = await res.json()
  if (body.errors?.length) throw Error(body.errors[0].message)
  return body.data as Row
}
const stream = createClient({ url: endpoint, headers, fetchFn: transport, retryAttempts: 4 })
export function watchRows(
  query: string,
  variables: Row,
  onRows: (rows: Row[]) => void,
  lost: () => void,
) {
  return stream.subscribe<{ rows: Row[] }>(
    { query, variables },
    {
      next(result) {
        if (result.data) onRows(result.data.rows)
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
 cms {name zh en key display publish publishField publishedValue canCreate canDelete count live history historyKey memberships{name target set} fields{name zh en control type target relation binding options required nullable writable creatable operators sortable}}
 __schema{queryType{fields{name args{name type{${ref}}}}} mutationType{fields{name args{name type{${ref}}}}}}
 }`)
  return (cms as Collection[]).map((c) => {
    const args: Record<string, string> = {}
    for (const root of [__schema.queryType, __schema.mutationType]) {
      for (const a of root?.fields.find((f: Row) => f.name === c.name)?.args || [])
        args[a.name] = typeName(a.type)
      if (root === __schema.queryType) c.lookup = !!args.id
    }
    return { ...c, args }
  })
}
// Only identifiers discovered from the active schema enter operation documents.
export function projection(c: Collection, all: Collection[], detail = false) {
  const fields = new Set([c.key, c.display])
  for (const f of c.fields) {
    if (!detail && ['textarea', 'image'].includes(f.control)) continue
    fields.add(f.name)
    const target = all.find((r) => r.name === f.target)
    if (target) fields.add(f.relation + '{' + target.key + ' ' + target.display + '}')
  }
  return [...fields].join(' ')
}
export function listOperation(c: Collection, selection: string, subscription = false) {
  const count = !subscription && c.count ? ` total:${c.name}(where:$where){countRows}` : ''
  return `${subscription ? 'subscription' : 'query'} Page($where:${c.args.where},$by:${c.args.orderBy},$limit:Int!,$offset:Int!){
 rows:${c.name}(where:$where,orderBy:$by,limit:$limit,offset:$offset){${selection}}${count}}`
}
export async function change(
  c: Collection,
  op: 'insert' | 'update' | 'delete',
  value: Row | Row[],
  where?: Row,
) {
  const links = c.fields.filter((f) => f.binding)
  function input(row: Row) {
    if (!links.length) return row
    const data = { ...row }
    for (const f of links) {
      if (!Object.hasOwn(row, f.name)) continue
      const id = row[f.name]
      data[f.binding] = id == null ? null : { connect: id }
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
