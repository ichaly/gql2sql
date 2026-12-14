import { type Collection, type Field, type Row, request } from './api'
export function convert(f: Field, v: any) {
  if (v == null || (v === '' && f.nullable)) return null
  if (f.type === 'JSON' && typeof v === 'string') {
    try {
      return JSON.parse(v)
    } catch {
      throw Error('json')
    }
  }
  if (['Int', 'Float'].includes(f.type)) return Number(v)
  if (f.type === 'Boolean') return v === true || v === 'true'
  return String(v)
}
export function condition(c: Collection, rows: Row[]) {
  return { [c.key]: { in: rows.map((r) => r[c.key]) } }
}
export const choiceLimit = 50
export interface ChoicePage {
  target: Collection
  rows: Row[]
}
export async function options(c: Collection, all: Collection[]) {
  const targets = all.filter((t) => c.fields.some((f) => f.target === t.name))
  if (!targets.length) return {}
  const data = await request(
    '{' +
      targets
        .map((t) => t.name + '(limit:' + choiceLimit + '){' + t.key + ' ' + t.display + '}')
        .join(' ') +
      '}',
  )
  return Object.fromEntries(
    targets.map((target) => [target.name, { target, rows: data[target.name] }]),
  )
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
