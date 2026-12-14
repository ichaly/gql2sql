import { type Collection, type Field, type Row, request } from './api'
export function convert(f: Field, v: any) {
  if (v == null || (v === '' && f.nullable)) return null
  if (f.control === 'file' && v instanceof Blob) return v
  const array = f.type.startsWith('[')
  if ((array || f.type === 'JSON') && typeof v === 'string') {
    try {
      v = JSON.parse(v)
    } catch {
      throw Error('json')
    }
  }
  if (f.type === 'JSON') return v
  if (array) {
    if (!Array.isArray(v)) throw Error('json')
    return v.map((item) => {
      if (f.type === '[String!]' && typeof item === 'string') return item
      if (
        f.type === '[Int!]' &&
        (typeof item === 'number' || (typeof item === 'string' && /^-?\d+$/.test(item))) &&
        Number(item) === (Number(item) | 0)
      )
        return Number(item)
      throw Error('json')
    })
  }
  if (['Int', 'Float'].includes(f.type)) return Number(v)
  if (f.type === 'Boolean') return v === true || v === 'true'
  return String(v)
}
export function criterion(f: Field, test: Row, into: Row = {}) {
  const target = f.jsonColumn ? (into[f.jsonColumn] ??= {}) : into
  target[f.name] = test
  return into
}
export function condition(c: Collection, rows: Row[]) {
  return { [c.key]: { in: rows.map((r) => r[c.key]) } }
}
export const choiceLimit = 50
export async function listChoices(t: Collection, where?: Row, after?: string): Promise<Row[]> {
  const data = await request(
    `query Choices($where:${t.args.where},$after:ID){rows:${t.name}(where:$where,after:$after,limit:${choiceLimit}){${t.key} ${t.display}}}`,
    { where, after },
  )
  return data.rows
}
export interface ChoicePage {
  where?: Row
  target: Collection
  rows: Row[]
}
export async function options(c: Collection, all: Collection[]) {
  const pages = new Map<string, ChoicePage>()
  const choices: Record<string, ChoicePage> = {}
  const fields: string[] = [],
    args: string[] = []
  const vars: Row = {}
  for (const f of c.fields) {
    if (!f.target) continue
    const target = all.find((t) => t.name === f.target)
    if (!target) continue
    const cover = f.control === 'imageCover'
    const key = target.name + ':' + cover
    let page = pages.get(key)
    if (!page) {
      const name = 'p' + pages.size
      const where = cover ? { width: { isNull: false } } : undefined
      page = { target, where, rows: [] }
      pages.set(key, page)
      if (where) {
        args.push('$' + name + ':' + target.args.where)
        vars[name] = where
      }
      fields.push(
        `${name}:${target.name}(limit:${choiceLimit}${where ? ',where:$' + name : ''}){${target.key} ${target.display}}`,
      )
    }
    choices[f.name] = page
  }
  if (fields.length) {
    const data = await request(
      `query Choices${args.length ? '(' + args.join(',') + ')' : ''}{${fields.join(' ')}}`,
      vars,
    )
    let i = 0
    for (const page of pages.values()) page.rows = data['p' + i++]
  }
  return choices
}
export function csvRows(c: Collection, rows: Row[]) {
  const fields = c.fields.filter((f) => f.creatable)
  const allowed = new Set(fields.map((f) => f.name))
  if (
    !rows.length ||
    rows.length > 200 ||
    rows.some(
      (r) =>
        Object.keys(r).some((k) => !allowed.has(k)) ||
        fields.some((f) => (f.required || (rows.length > 1 && f.name === c.key)) && !r[f.name]),
    )
  )
    throw Error('csv')
  return rows.map((row) =>
    Object.fromEntries(
      fields
        .filter((f) => Object.hasOwn(row, f.name))
        .map((f) => [f.name, convert(f, row[f.name])]),
    ),
  )
}

export function groupRows(rows: Row[], field: Field) {
  const buckets = new Map<string, Row[]>(field.options?.map((v) => [v, []]))
  for (const row of rows) {
    const value = String(row[field.name] ?? '')
    if (!buckets.has(value)) buckets.set(value, [])
    buckets.get(value)!.push(row)
  }
  return buckets
}
