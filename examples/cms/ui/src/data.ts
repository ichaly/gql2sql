import {
  type Collection,
  type Field,
  type Membership,
  type MembershipEdit,
  type Row,
  request,
  writeInput,
} from './api'

export function membershipLinks(c: Collection, all: Collection[]) {
  return c.memberships.flatMap((link) => {
    const target = all.find((item) => item.name === link.target)
    return target ? [{ link, target }] : []
  })
}

export async function loadMemberships(
  c: Collection,
  selection: string[],
  link: Membership,
  target: Collection,
  signal: AbortSignal,
  withChoices: boolean,
) {
  const query = `query Members($ids:[ID!]!,$offset:Int!,$first:Boolean!){
    parents:${c.name}(where:{${c.key}:{in:$ids}},limit:${c.maxLimit}){
      ${c.key}
      items:${link.name}(limit:${target.maxLimit},offset:$offset){${target.key} ${target.display}}
    }
    list:${target.name}(limit:${choiceLimit(target)}) @include(if:$first){${target.key} ${target.display}}
  }`
  const ids = [...selection].sort()
  const existing = new Map(ids.map((id) => [id, new Set<string>()]))
  const rows = new Map<string, Row>()
  let choices: Row[] = []
  for (let start = 0; start < ids.length; start += c.maxLimit) {
    let pending = ids.slice(start, start + c.maxLimit)
    for (let offset = 0; pending.length; offset += target.maxLimit) {
      const { parents, list } = await request(
        query,
        { ids: pending, offset, first: withChoices && !start && !offset },
        signal,
      )
      if (parents.length !== pending.length) throw Error('stale')
      if (list) choices = list
      pending = []
      for (const parent of parents) {
        const id = parent[c.key]
        const current = existing.get(id)!
        for (const row of parent.items) {
          const key = row[target.key]
          if (current.has(key)) throw Error('stale')
          current.add(key)
          rows.set(key, row)
        }
        if (current.size > 200) throw Error('partialMembership')
        if (parent.items.length === target.maxLimit) pending.push(id)
      }
    }
  }
  const memberships = ids.map((id) => ({
    id,
    set: link.set,
    expected: [...existing.get(id)!],
  }))
  return {
    memberships,
    pinned: [...rows.values()],
    candidates: { target, rows: choices },
  }
}

export function membershipEdits(edits: MembershipEdit[], members: string[], mixed: Set<string>) {
  return edits.map(({ id, set, expected }) => {
    const ids = [...members, ...expected.filter((key) => mixed.has(key))]
    if (ids.length > 200) throw Error('partialMembership')
    return { id, members: { set, expected, ids } }
  })
}

export function membershipState(edits: MembershipEdit[], touched = new Map<string, boolean>()) {
  const counts = new Map<string, number>()
  for (const { expected } of edits)
    for (const key of expected) counts.set(key, (counts.get(key) ?? 0) + 1)
  for (const [id, checked] of touched) {
    if (checked) counts.set(id, edits.length)
    else counts.delete(id)
  }
  const members: string[] = []
  const mixed = new Set<string>()
  for (const [key, count] of counts) {
    if (count === edits.length) members.push(key)
    else mixed.add(key)
  }
  return { members, mixed }
}

export function permissionField(field: Field) {
  return (
    field.control === 'permissionField' ||
    field.control === 'grantField' ||
    field.control === 'validationField' ||
    field.control === 'defaultField'
  )
}

export function permissionFields(collections: Collection[], field: Field, row: Row) {
  const c = collections.find((item) => item.name === row.collection)
  if (!c) return []
  const source =
    row.operation === 'create' || field.control === 'defaultField' ? c.createFields : c.fields
  const fields: Pick<Field, 'name' | 'zh' | 'en'>[] = source.filter((f) => {
    if (!field.options?.includes(f.name)) return false
    if (field.control === 'defaultField') return !f.required
    switch (row.operation) {
      case 'access':
      case 'read':
      case 'create':
        return true
      case 'update':
        return f.writable || (field.control === 'permissionField' && f.name === c.stateField)
      case 'aggregate':
        return f.groupable || f.metrics.length > 0
      default:
        return false
    }
  })
  if (row.operation === 'access') {
    for (const { link, target } of membershipLinks(c, collections)) {
      if (field.options?.includes(link.name))
        fields.push({ name: link.name, zh: target.zh, en: target.en })
    }
  }
  return fields
}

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
      if (['[String!]', '[ID!]'].includes(f.type) && typeof item === 'string') return item
      if (f.type === '[Boolean!]' && typeof item === 'boolean') return item
      if (
        f.type === '[Float!]' &&
        (typeof item === 'number' || (typeof item === 'string' && item.trim())) &&
        Number.isFinite(Number(item))
      )
        return Number(item)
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
export function searchCondition(fields: Field[], term: string) {
  const number = Number(term)
  const whole = /^(?:0|-?[1-9]\d*)$/.test(term)
  const integer = whole && term.length <= 20 ? BigInt(term) : null
  const numeric =
    Number.isFinite(number) &&
    (Math.abs(number) > Number.MAX_SAFE_INTEGER ? whole : String(number) === term)
  const or: Row[] = []
  for (const f of fields) {
    const kind = f.searchKind
    if (!kind) continue
    if (kind === 'text') {
      or.push(criterion(f, { iContains: term }))
      continue
    }
    if (kind.startsWith('int')) {
      if (integer === null || BigInt.asIntN(Number(kind.slice(3)), integer) !== integer) continue
    } else if (kind === 'uuid') {
      if (!/^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$/i.test(term)) continue
    } else if (kind !== 'exact') {
      if (!numeric || (kind === 'float32' && !Number.isFinite(Math.fround(number)))) continue
    }
    or.push(criterion(f, { eq: convert(f, term) }))
  }
  // An incompatible term on a numeric-only collection must never remove the filter.
  return or.length ? { or } : criterion(fields[0], { in: [] })
}
export function condition(c: Collection, rows: Row[]) {
  return { [c.key]: { in: rows.map((r) => r[c.key]) } }
}
export const choiceLimit = (target: Collection) => Math.min(50, target.maxLimit)
export function folderLabels(c: Collection, rows: Row[]) {
  const counts = new Map<string, number>()
  if (c.fields.some((f) => f.control === 'folderParent' && f.target === c.name)) {
    for (const row of rows) {
      const name = row[c.display]
      counts.set(name, (counts.get(name) ?? 0) + 1)
    }
  }
  return (row: Row) =>
    (counts.get(row[c.display]) ?? 0) > 1
      ? row[c.display] + ' · #' + row[c.key]
      : (row[c.display] ?? row[c.key])
}
export function moveNodes(
  c: Collection,
  items: { id: string; previous: string | null }[],
  parent: string | null,
) {
  return request(
    `mutation Move($items:[ParentChange!]!,$parent:ID){${c.moveAction}(items:$items,parent:$parent)}`,
    { items, parent },
  )
}
export function removeFolders(
  items: { id: string; name: string; previous: string | null }[],
  recursive: boolean,
  files?: { c: Collection; rows: Row[]; folder: Field; directory: string },
) {
  const c = files?.c
  const where =
    files &&
    criterion(
      files.folder,
      files.directory ? { eq: files.directory } : { isNull: true },
      condition(files.c, files.rows),
    )
  return request(
    `mutation RemoveFolders($items:[FolderRemovalInput!]!,$recursive:Boolean!${c ? ', $where:' + c.args.where + '!, $count:Int!' : ''}){
      ${c ? 'rows:' + c.name + '(where:$where,expectedCount:$count,delete:true){' + c.key + '}' : ''}
      removeFolders(items:$items,recursive:$recursive)
    }`,
    { items, recursive, where, count: files?.rows.length },
  )
}
const ancestorDepth = 16
export function ancestorSelection(c: Collection, parent: Field) {
  return `ancestors:walk(direction:parents,depth:${ancestorDepth},limit:${ancestorDepth}){${c.key} ${c.display} ${parent.name}}`
}
// Fetch one ancestor segment, then follow parent keys independently of SQL row order.
export async function folderRoute(c: Collection, parent: Field, id: string, signal: AbortSignal) {
  const path = new Map<string, Row>()
  let next: string | undefined = id
  while (next != null) {
    const data = await request(
      `query FolderRoute($id:ID!){rows:${c.name}(where:{${c.key}:{eq:$id}}){
        ${c.key} ${c.display} ${parent.name} ${ancestorSelection(c, parent)}
        children:${parent.reverse}(limit:1){${c.key}}
      }}`,
      { id: next },
      signal,
    )
    const node: Row = data.rows[0]
    if (!node && !path.size) return path
    if (!node) throw Error('stale')
    const segment = new Map<string, Row>(node.ancestors.map((a: Row) => [a[c.key], a]))
    let current: Row | undefined = node
    while (current) {
      next = current[parent.name] ?? undefined
      const key = next ?? ''
      if (path.has(key)) throw Error('stale')
      path.set(key, current)
      current = segment.get(key)
    }
    if (next != null && segment.size < ancestorDepth) throw Error('stale')
  }
  return path
}
export const referenceLimit = (c: Collection) =>
  Math.max(1, Math.min(choiceLimit(c), c.maxLimit - 1))
export function referenceSelection(c: Collection, field: Field, paging = false) {
  const args = paging ? ',after:$after,before:$before' : ''
  return `${field.reverse}(limit:${Math.min(referenceLimit(c) + 1, c.maxLimit)}${args}){${c.key} ${c.display} cursor}`
}
function choiceProjection(t: Collection, owner?: Field) {
  return [t.key, t.display, owner?.name].filter(Boolean).join(' ')
}

export async function referenceChoices(
  c: Collection,
  field: Field,
  id: string,
  signal: AbortSignal,
) {
  const add = criterion(
    field,
    field.nullable ? { or: [{ neq: id }, { isNull: true }] } : { neq: id },
  )
  const remove = criterion(field, { eq: id })
  const select = (arg: string) =>
    `${c.name}(where:$${arg},limit:${choiceLimit(c)}){${choiceProjection(c, field)}}`
  const type = c.args.where
  const data = await request(
    `query ReferenceChoices($add:${type}!${field.nullable ? ', $remove:' + type + '!' : ''}){
       add:${select('add')} ${field.nullable ? 'remove:' + select('remove') : ''}
    }`,
    field.nullable ? { add, remove } : { add },
    signal,
  )
  return {
    add: { target: c, owner: field, rows: data.add, where: add },
    remove: field.nullable ? { target: c, rows: data.remove, where: remove } : undefined,
  }
}

export async function listChoices(
  t: Collection,
  where?: Row,
  after?: string,
  signal?: AbortSignal,
  owner?: Field,
): Promise<Row[]> {
  const data = await request(
    `query Choices($where:${t.args.where},$after:ID){rows:${t.name}(where:$where,after:$after,limit:${choiceLimit(t)}){${choiceProjection(t, owner)}}}`,
    { where, after },
    signal,
  )
  return data.rows
}
export interface ChoicePage {
  owner?: Field
  selected?: Row[]
  where?: Row
  target: Collection
  rows: Row[]
}
export function options(c: Collection, all: Collection[], defaults?: Row) {
  return relationChoices(defaults ? c.createFields : c.fields, all, defaults)
}
export async function relationChoices(
  links: { name: string; target: string; control?: string }[],
  all: Collection[],
  defaults?: Row,
) {
  const pages = new Map<string, ChoicePage>()
  const choices: Record<string, ChoicePage> = {}
  const fields: string[] = [],
    args: string[] = []
  const vars: Row = {}
  const selections = new Map<string, ChoicePage>()
  for (const f of links) {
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
        `${name}:${target.name}(limit:${choiceLimit(target)}${where ? ',where:$' + name : ''}){${target.key} ${target.display}}`,
      )
    }
    const id = defaults?.[f.name]
    if (id != null) {
      const alias = 'selected' + fields.length
      args.push('$' + alias + ':ID!')
      vars[alias] = id
      selections.set(alias, page)
      fields.push(
        `${alias}:${target.name}(where:{${target.key}:{eq:$${alias}}}){${target.key} ${target.display}}`,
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
    for (const [alias, page] of selections) {
      if (!data[alias].length) throw Error('stale')
      ;(page.selected ??= []).push(...data[alias])
    }
  }
  return choices
}
export interface ChildRelation {
  via?: Field
  name: string
  target: Collection
  fields: Field[]
  choices?: Record<string, ChoicePage>
}
export interface ChildDraft {
  relation: ChildRelation
  rows: { key: number; values: Row; children: ChildDraft[] }[]
}

// Cache relationship metadata and choices for this editor only. Every
// parent has independent rows, including when a path revisits a collection.
export function childForm(all: Collection[]) {
  const relations = new Map<string, ChildRelation[]>()
  function groups(parent: Collection): ChildDraft[] {
    if (!parent.insertLists.length) return []
    let links = relations.get(parent.name)
    if (!links) {
      links = []
      for (const target of all) {
        if (!target.canCreate || target.createFields.some((f) => f.control === 'file')) continue
        for (const back of target.createFields) {
          if (
            back.target !== parent.name ||
            !back.binding ||
            !parent.insertLists.includes(back.reverse)
          )
            continue
          const fields = target.createFields.filter((f) => f !== back)
          if (fields.length) {
            const multiple =
              fields.some((f) => f.target === parent.name) ||
              target.fields.some((f) => f.name !== back.name && f.target === parent.name)
            links.push({
              name: back.reverse,
              target,
              fields,
              via: multiple ? back : undefined,
            })
          }
        }
      }
      relations.set(parent.name, links)
    }
    return links.map((relation) => ({ relation, rows: [] }))
  }
  return {
    groups,
    pending: undefined as ChildDraft | undefined,
    invalid: undefined as Row | undefined,
  }
}

export function createValues(fields: Field[], row: Row, children: ChildDraft[]) {
  const values: Row = {}
  for (const f of fields) {
    const value = row[f.name]
    if (value !== undefined && (value !== '' || f.required)) values[f.name] = convert(f, value)
  }
  for (const { relation, rows } of children) {
    if (!rows.length) continue
    const input = writeInput(relation.target, 'insert')
    values[relation.name] = rows.map((item) =>
      input(createValues(relation.fields, item.values, item.children)),
    )
  }
  return values
}

export function csvRows(c: Collection, rows: Row[]) {
  const fields = c.createFields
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

// Reserve space for outer list/JSON predicates and for toggling negation on any group.
export const maxFilterDepth = 20
export const groupDepth = (relation = false) => (relation ? 3 : 2)
function filterTarget(c: Collection, rule: Row, all: Collection[]) {
  const { relation: name, depth, direction } = rule
  if (name === undefined) return depth === undefined && direction === undefined ? c : undefined
  const link = c.filterRelations.find((link) => link.name === name)
  if (!link) return
  if (link.maxDepth) {
    if (
      !['parents', 'children'].includes(direction) ||
      !Number.isInteger(depth) ||
      depth < 1 ||
      depth > link.maxDepth
    )
      return
  } else if (depth !== undefined || direction !== undefined) return
  return all.find((t) => t.name === link.target)
}
export function membership(op: string) {
  return op === 'in' || op === 'notIn'
}
export function filterInput(f: Field, op: string): Field {
  return membership(op) ? { ...f, type: `[${f.type}!]` } : f
}
export function filterOperators(field: Field) {
  const ops = field.operators
  if (field.target || field.options?.length) return ops
  if (
    (field.control === 'date' || !ops.includes('contains')) &&
    ops.includes('gte') &&
    ops.includes('lte')
  )
    return [...ops, 'between']
  if (ops.includes('contains') && ops.includes('eq') && ops.includes('isNull'))
    return [...ops, 'isEmpty']
  return ops
}
function filterTest(field: Field, rule: Row): Row | undefined {
  if (rule.op === 'isNull') return { isNull: rule.value !== false }
  if (rule.op === 'isEmpty') {
    const empty = { or: [{ isNull: true }, { eq: '' }] }
    return rule.value === false ? { not: empty } : empty
  }
  if (rule.op === 'between') {
    if (!Array.isArray(rule.value) || rule.value.length !== 2) return
    const bounds: Row = {}
    for (const [i, k] of ['gte', 'lte'].entries()) {
      const raw = rule.value[i]
      if ((typeof raw !== 'string' && typeof raw !== 'number') || String(raw).trim() === '') return
      const n = convert(field, raw)
      if (typeof n === 'number' && !Number.isFinite(n)) return
      bounds[k] = n
    }
    return bounds
  }
  if (rule.value == null || rule.value === '') return undefined
  const input = filterInput(field, rule.op)
  if (input.type.startsWith('[') !== Array.isArray(rule.value)) return undefined
  if (!Array.isArray(rule.value) && !['number', 'boolean', 'string'].includes(typeof rule.value))
    return undefined
  try {
    const value = convert(input, rule.value)
    return typeof value === 'number' && !Number.isFinite(value) ? undefined : { [rule.op]: value }
  } catch {
    return undefined
  }
}
export function validFilters(c: Collection, v: Row, all: Collection[], depth = 0): boolean {
  return (
    depth <= maxFilterDepth &&
    Array.isArray(v?.filters) &&
    (!depth || v.filters.length > 0) &&
    ['and', 'or'].includes(v.combine) &&
    v.filters.every((rule: Row) => {
      if (rule?.filters !== undefined) {
        const target = filterTarget(c, rule, all)
        return (
          !!target &&
          (rule.negate === undefined || typeof rule.negate === 'boolean') &&
          validFilters(target, rule, all, depth + groupDepth(!!rule.relation))
        )
      }
      if (rule?.relation !== undefined) return false
      const field = c.fields.find((f) => f.name === rule?.key)
      return (
        !!field && filterOperators(field).includes(rule.op) && filterTest(field, rule) !== undefined
      )
    })
  )
}
export function filterCondition(
  c: Collection,
  filters: Row[],
  combine: string,
  all: Collection[],
): Row | undefined {
  const rules: Row[] = []
  for (const rule of filters) {
    if (rule.filters) {
      const target = filterTarget(c, rule, all)!
      const nested = filterCondition(target, rule.filters, rule.combine, all)
      if (nested) {
        let group = nested
        if (rule.relation) {
          const [field, branch] = rule.relation.split('.')
          group = {
            [field]: rule.direction
              ? { direction: rule.direction, depth: rule.depth, where: nested }
              : branch
                ? { [branch]: nested }
                : nested,
          }
        }
        rules.push(rule.negate ? { not: group } : group)
      }
      continue
    }
    const field = c.fields.find((f) => f.name === rule.key)!
    const test = filterTest(field, rule)
    if (test) rules.push(criterion(field, test))
  }
  return rules.length ? { [combine]: rules } : undefined
}

export interface RelatedDraft {
  rows: Row[]
  more: boolean
  target: Collection
  back: Field
  fields: Field[]
  selected: Map<string, { row: Row; values?: Row }>
  values: Row
  children: RelatedDraft[]
}

// A local override that excludes this field even when a shared value exists.
export const keepLatest = Symbol('keepLatest')

export function relatedValue(group: RelatedDraft, individual: Row | undefined, f: Field) {
  const own = individual?.[f.name]
  if (own === keepLatest) return undefined
  const value = own === undefined ? group.values[f.name] : own
  return value === undefined ? undefined : convert(f, value)
}

export function relatedInput(groups: RelatedDraft[]): Row | undefined {
  if (!groups.length) return
  const result: Row = {}
  for (const group of groups) {
    const { target, back, fields, selected, children } = group
    if (!selected.size) throw Error('relatedPatch')
    const encode = writeInput(target, 'update')
    const related = relatedInput(children)
    const changes = []
    for (const [id, item] of selected) {
      const patch: Row = {}
      const expected: Row = { [back.name]: { eq: item.row[back.name] } }
      for (const f of fields) {
        const next = relatedValue(group, item.values, f)
        if (next === undefined) continue
        patch[f.name] = next
        const prev = item.row[f.name]
        criterion(f, prev === null ? { isNull: true } : { eq: prev }, expected)
      }
      if (!Object.keys(patch).length) {
        if (!item.values || !Object.values(item.values).includes(keepLatest))
          throw Error('relatedPatch')
        if (!related) continue
      }
      changes.push({ id, patch: encode(patch), expected })
    }
    if (changes.length) result[back.reverse] = { changes, related }
  }
  return Object.keys(result).length ? result : undefined
}
