<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { guardedEdit, watchRows, type Collection, type GuardedEdit, type Row } from './api'
import { convert, criterion } from './data'
import { label, tr } from './locale'

const { event, source, events, disabled } = defineProps<{
  event: Row
  events: Collection
  source?: Collection
  disabled: boolean
}>()
const emit = defineEmits<{
  restore: [run: () => Promise<unknown>]
}>()
type Change = {
  field: string
  before: string | null
  after: string | null
  beforePresent: boolean | null
  afterPresent: boolean | null
  reversible: boolean
}
type Detail = {
  id: string
  item?: Row | null
  operationVisible: boolean | null
  changes: Change[] | null
}
type ProductChanges = { id: string; changes: Change[] }

// Fold in event order per product and field. JSON absence differs from null.
function combine(rows: Detail[], c: Collection) {
  const products = new Map<string, Map<string, Change>>()
  for (const row of rows) {
    const id = row.item?.[c.key]
    if (id == null || !row.operationVisible || !row.changes?.length) return
    let fields = products.get(id)
    if (!fields) products.set(id, (fields = new Map()))
    for (const edit of row.changes) {
      if (!edit.reversible) return
      const first = fields.get(edit.field)
      if (!first) fields.set(edit.field, { ...edit })
      else {
        if (first.after !== edit.before || first.afterPresent !== edit.beforePresent) return
        first.after = edit.after
        first.afterPresent = edit.afterPresent
      }
    }
  }
  const result: ProductChanges[] = []
  for (const [id, fields] of products) {
    const changes = [...fields.values()].filter(
      (c) => c.before !== c.after || c.beforePresent !== c.afterPresent,
    )
    if (changes.length) result.push({ id, changes })
  }
  return result
}

const { id, operationId, collection } = event
const product = source?.name === 'products' && event.event === 'UPDATE' ? source : undefined
const item = product ? `item{...on ${product.typeName}{${product.key}}}` : ''
const details = ref<Detail[] | null>()
const single = ref(false)
watch(
  single,
  (readOnly, _, cleanup) => {
    const where =
      !readOnly && operationId && product
        ? { operationId: { eq: operationId }, collection: { eq: collection } }
        : { id: { eq: id } }
    cleanup(
      watchRows<Detail[]>(
        `subscription EventDetail($where:${events.args.where}!){rows:events(where:$where,orderBy:{id:asc},limit:${events.maxLimit}){id ${item} operationVisible changes{field before after beforePresent afterPresent reversible}}}`,
        { where },
        (rows) => {
          if (!readOnly && rows.length === events.maxLimit) {
            single.value = true
            details.value = undefined
          } else details.value = rows
        },
        () => (details.value = null),
      ),
    )
  },
  { immediate: true },
)

const selected = computed(() => details.value?.find((r) => r.id === id))
const merged = computed(() => {
  if (product && selected.value && details.value && !single.value)
    return combine(details.value, product)
})
const groups = computed(() => merged.value ?? [{ id, changes: selected.value?.changes ?? [] }])
const grouped = computed(() => merged.value && (details.value?.length ?? 0) > 1)

function revert(
  source: Collection,
  { id, changes: edits }: ProductChanges,
): GuardedEdit | undefined {
  const values: Row = {}
  const where: Row = {}
  let members: GuardedEdit['members']
  for (const entry of edits) {
    const link = source.memberships.find((m) => m.name === entry.field)
    if (link && entry.before && entry.after) {
      members = { set: link.set, expected: JSON.parse(entry.after), ids: JSON.parse(entry.before) }
      continue
    }
    const f = source.fields.find((f) => f.name === entry.field)
    if (!f?.writable || !f.operators.includes(entry.after === null ? 'isNull' : 'eq')) return
    if (f.jsonColumn) {
      if (entry.beforePresent == null || entry.afterPresent == null) return
      if (!entry.afterPresent) {
        ;(where.and ??= []).push({ not: { [f.jsonColumn]: { has: [f.name] } } })
      } else if (entry.after === null) {
        const test = (where[f.jsonColumn] ??= {})
        ;(test.has ??= []).push(f.name)
      }
    }
    const prev = entry.after === '' ? '' : convert(f, entry.after)
    criterion(f, prev === null ? { isNull: true } : { eq: prev }, where)
    if (entry.beforePresent === false) {
      const patch = (values[f.mergeField] ??= {})
      ;(patch.removeKeys ??= []).push(f.name)
    } else values[f.name] = entry.before === '' ? '' : convert(f, entry.before)
  }
  if (!Object.keys(values).length) return { id, members }
  if (source.args.changes) return { id, patch: values, expected: where, members }
}

const confirming = ref(false)
const undo = computed(() => {
  const c = product
  if (!c || !merged.value?.length) return
  const edits: GuardedEdit[] = []
  for (const group of merged.value) {
    const edit = revert(c, group)
    if (!edit) return
    edits.push(edit)
  }
  const [first] = edits
  return {
    label:
      edits.length > 1
        ? tr(`撤销 ${edits.length} 件商品的变更`, `Undo changes to ${edits.length} products`)
        : !first.members
          ? tr('撤销商品变更', 'Undo product change')
          : first.patch
            ? tr('撤销商品和标签变更', 'Undo product and tag changes')
            : tr('撤销标签变更', 'Undo tag change'),
    apply: () => emit('restore', () => guardedEdit({ c, edits })),
  }
})
watch(undo, () => (confirming.value = false))
function restore() {
  if (!undo.value || disabled) return
  confirming.value = false
  undo.value.apply()
}
function title(name: string) {
  if (source?.name === 'tags' && name === 'products') return tr('商品编号', 'Product IDs')
  if (source?.name === 'products' && name === 'tagId') return tr('变更的标签编号', 'Changed tag ID')
  if (source?.name === 'products' && name === 'tags') return tr('标签编号', 'Tag IDs')
  const field = source?.fields.find((f) => f.name === name)
  return field ? label(field) : name
}
function value(v: string | null, present: boolean | null) {
  if (present === false) return tr('未设置', 'Not set')
  if (present && v === null) return 'null'
  return v === '' ? tr('空字符串', 'Empty string') : (v ?? '—')
}
</script>

<template>
  <section class="grid gap-2" :aria-label="tr('字段变更', 'Field changes')">
    <h3 class="font-semibold">{{ tr('字段变更', 'Field changes') }}</h3>
    <p v-if="grouped" class="text-muted">
      {{ tr('已合并本次操作的商品变更', 'Combined product changes for this operation') }}
    </p>
    <p v-if="details === undefined">{{ tr('加载中', 'Loading') }}</p>
    <p v-else-if="!groups[0]?.changes.length" class="text-muted">
      {{
        grouped
          ? tr('操作前后值相同，无需恢复', 'No net changes to restore')
          : tr('没有可查看的变更', 'No visible changes')
      }}
    </p>
    <template v-else>
      <div class="grid grid-cols-2 gap-3 text-muted">
        <span>{{ tr('变更前', 'Before') }}</span>
        <span>{{ tr('变更后', 'After') }}</span>
      </div>
      <div v-for="group in groups" :key="group.id" class="grid gap-2">
        <h4 v-if="groups.length > 1" class="font-semibold">
          {{ tr('商品', 'Product') }} #{{ group.id }}
        </h4>
        <div v-for="change in group.changes" :key="change.field" class="grid grid-cols-2 gap-3">
          <strong class="col-span-2">{{ title(change.field) }}</strong>
          <span class="whitespace-pre-wrap break-all">
            {{ value(change.before, change.beforePresent) }}
          </span>
          <span class="whitespace-pre-wrap break-all text-primary">
            {{ value(change.after, change.afterPresent) }}
          </span>
        </div>
      </div>
      <div v-if="undo" class="flex flex-wrap items-center justify-end gap-2">
        <template v-if="confirming">
          <span class="mr-auto">
            {{ tr('恢复上方所有变更前的值？', 'Restore all previous values shown above?') }}
          </span>
          <UButton color="neutral" variant="ghost" @click="confirming = false">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton :disabled="disabled" @click="restore">{{ tr('确认恢复', 'Restore') }}</UButton>
        </template>
        <UButton v-else variant="soft" :disabled="disabled" @click="confirming = true">
          {{ undo.label }}
        </UButton>
      </div>
    </template>
  </section>
</template>
