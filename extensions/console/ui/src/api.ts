export const moduleName = import.meta.env.DEV
  ? 'catalog'
  : document.querySelector<HTMLMetaElement>('meta[name="engine-module"]')!.content
const endpoint = new URL('../graphql', document.baseURI)
export type Column = { name: string; comment: string; type: string; primary: boolean; required: boolean }
export type Table = {
  estimatedRows: string | null
  viewKey: string | null
  comment: string
  name: string
  locked: boolean
  lockedFields: string[] | null
  columns: Column[]
  foreignKeys: { column: string; table: string; target: string }[]
  loaders: string[]
  uniqueKeys: string[][]
}
export type Join = { name: string; column: string; table: string }
export type Ref = { name: string; column: string }
export type End = { table: string; column: string; field?: string }
export type Many = { table: string; from: End; to: End; set?: string; tenant?: string }
export type Lists = 'fields' | 'conditional' | 'search' | 'writable' | 'groups' | 'sums' | 'operations' | 'loaders'
export type Resource = {
  cacheSeconds?: number
  table: string
  name?: string
  tenant?: string
  joins?: Join[]
  relations?: Ref[]
  references?: Ref[]
} & Partial<Record<Lists, string[] | null>>
export type Bindings = {
  policies: string[]
  cacheStores: string[]
  revisionSources: string[]
  cacheTables: string[] | null
  errors: string[]
  actions: string[]
  services: string[]
}
export type Config = {
  readOnly?: boolean
  tables?: string[]
  errorSink?: string
  gateway?: { services?: string[]; relations?: { from: string; to: string }[] }
  exclude?: string[]
  resources?: Resource[]
  many?: Many[]
  refreshMs?: number
  policy?: string
  cacheStore?: string
  revisionSource?: string
  cacheTables?: string[]
  actions?: string[]
  documents?: string[] | null
}
export type State = {
  hostReadOnly: boolean
  locked: string[] | null
  bindings: Bindings
  resources: { table: string; name: string; tenant: string; fields: string[]; output: string[] }[]
  revision: string
  publishedRevision: string
  loadedRevision: string
  loadedSources: string[]
  loadedDocuments: {
    sourceHash: string
    operations: { name: string; operation: string; variables: string[] }[]
    fragments: { name: string; typeCondition: string }[]
  }[]
  document: string
  kind: string
  publishedDocument: string
}
export type Version = {
  revision: string
  kind: string
  actor: string
  createdAt: string
  sourceRevision?: string
  document: string
}
export async function request<T>(query: string, variables: Record<string, unknown>): Promise<T> {
  const response = await fetch(endpoint, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ query, variables }),
  })
  if (!response.ok) throw new Error('请求失败（' + response.status + '）')
  const { data, errors } = await response.json()
  if (errors?.[0]?.message === 'configuration preview expired or changed')
    throw new Error('预览已过期或配置已变化，请取消后重新预览。')
  if (errors?.length)
    throw new Error(
      errors[0].extensions?.code === 'CONFIG_CONFLICT'
        ? '配置已被其他管理员修改，请重新载入后合并。'
        : errors[0].message,
    )
  return data
}
const signatures = 'sourceHash operations{name operation variables} fragments{name typeCondition}'
export type Diff = {
  previewId: string
  expiresAt: string
  catalogRevision: string
  added: string[] | null
  removed: string[] | null
  addedDocuments: State['loadedDocuments']
  removedDocuments: State['loadedDocuments']
}
export const stateFields =
  'revision publishedRevision loadedRevision loadedSources loadedDocuments{' + signatures + '} document kind publishedDocument hostReadOnly locked resources{table name tenant fields output} bindings{policies cacheStores revisionSources cacheTables errors actions services}'
export const versionFields = 'revision kind actor createdAt sourceRevision document'
export const load = () =>
  request<{ engineConfig: State; engineCatalog: Table[] }>(
    'query($m:String!){engineConfig(module:$m){' +
      stateFields +
      '} engineCatalog(module:$m){name comment estimatedRows viewKey locked lockedFields columns{name comment type primary required} foreignKeys{column table target} loaders uniqueKeys}}',
    { m: moduleName },
  )
export type ConfigEvent = {
  operation: 'saveEngineConfigDraft' | 'publishEngineConfig' | 'restoreEngineConfig' | 'previewEngineConfig'
  createdAt: string
  revision: string | null
  changeCount: number
  errorCount: number
}
export const history = (after?: string) =>
  request<{ engineConfigHistory: Version[]; engineConfigEvents: ConfigEvent[] }>(
    'query($m:String!,$after:ID){engineConfigHistory(module:$m,first:20,after:$after){revision kind actor createdAt sourceRevision} engineConfigEvents(module:$m,first:20){operation revision createdAt changeCount errorCount}}',
    { m: moduleName, after },
  )
export const preview = (document: Config) =>
  request<{ previewEngineConfig: Diff }>(
    `query($input:EngineAdminPreviewInput!){previewEngineConfig(input:$input){previewId expiresAt catalogRevision added removed addedDocuments{${signatures}} removedDocuments{${signatures}}}}`,
    { input: { module: moduleName, document } },
  )
export function mutate(
  name: 'saveEngineConfigDraft' | 'publishEngineConfig' | 'restoreEngineConfig',
  revision: string,
  extra: Record<string, unknown>,
) {
  const type = name === 'saveEngineConfigDraft' ? 'Draft' : 'Publish'
  return request<Record<string, Version>>(
    'mutation($input:EngineAdmin' + type + 'Input!){' + name + '(input:$input){' + versionFields + '}}',
    { input: { module: moduleName, expectedRevision: revision, ...extra } },
  )
}

export async function snapshot(revision: string) {
  const data = await request<{ engineConfigHistory: Version[] }>(
    'query($m:String!,$r:ID!){engineConfigHistory(module:$m,revision:$r){' + versionFields + '}}',
    { m: moduleName, r: revision },
  )
  if (!data.engineConfigHistory.length) throw new Error('找不到这个版本')
  return data.engineConfigHistory[0]
}
