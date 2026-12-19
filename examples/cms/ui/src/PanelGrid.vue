<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { GridItem, GridLayout, type Layout, type LayoutItem } from 'grid-layout-plus'
import { getFirstCollision } from 'grid-layout-plus/es/helpers/common.mjs'
import { ChangeError, confirmSignOut, guardedEdit, type Collection, type Row } from './api'
import { message, tr } from './locale'

const { cards, panels, scope, readLayout } = defineProps<{
  cards: Row[]
  panels: Collection
  scope: Row
  readLayout: (signal: AbortSignal) => Promise<Row[]>
}>()
const editing = defineModel<boolean>('editing', { required: true })
const saving = ref(false),
  error = ref<unknown>()
const grid = ref<InstanceType<typeof GridLayout>>()
const columns = ['positionX', 'positionY', 'width', 'height']
const allowed =
  panels.args.changes &&
  columns.every((name) => panels.fields.some((f) => f.name === name && f.writable))
function positions(rows = cards): Layout {
  const bottom = rows.reduce((n, c) => Math.max(n, Number(c.positionY) + Number(c.height) || 0), 0)
  let count = 0
  return rows.map((row, i) => {
    if (row.positionX != null)
      return { i, x: +row.positionX, y: +row.positionY, w: +row.width, h: +row.height }
    const slot = count++
    return { i, x: (slot % 2) * 6, y: bottom + Math.floor(slot / 2) * 5, w: 6, h: 5 }
  })
}
const layout = ref(positions())
const router = useRouter()
const comparing = ref(false)
const original = computed(() => positions())
function different(a: LayoutItem, b?: LayoutItem) {
  return !b || a.x !== b.x || a.y !== b.y || a.w !== b.w || a.h !== b.h
}
const moved = computed(() =>
  layout.value.filter((item) => different(item, original.value[Number(item.i)])),
)
const latest = ref<Row[]>()
const loading = ref<AbortController>()
const comparisonError = ref('')
const choices = ref<Record<string, 'current' | 'draft'>>({})
function clearLatest() {
  loading.value?.abort()
  loading.value = undefined
  comparisonError.value = ''
  latest.value = undefined
  choices.value = {}
}
async function compareLatest() {
  clearLatest()
  const controller = (loading.value = new AbortController())
  try {
    const rows = await readLayout(controller.signal)
    if (!controller.signal.aborted) latest.value = rows
  } catch (e) {
    if (!controller.signal.aborted) comparisonError.value = message(e)
  } finally {
    if (!controller.signal.aborted) loading.value = undefined
  }
}
watch(comparing, (open, _, cleanup) => {
  if (open) cleanup(clearLatest)
})
function view(title: string, rows: Row[], items: Layout) {
  return {
    title,
    items: new Map(
      items.map((item) => {
        const row = rows[Number(item.i)]!
        return [String(row[panels.key]), { ...item, row }] as const
      }),
    ),
  }
}
const before = computed(() => view(tr('原布局', 'Original'), cards, original.value))
const draft = computed(() => view(tr('当前草稿', 'Draft'), cards, layout.value))
// A choice is valid only for the two versions the editor compared.
watch(
  () => latest.value && draft.value,
  (current) => {
    if (current) {
      choices.value = {}
      comparisonError.value = ''
    }
  },
)
const remote = computed(
  () => latest.value && view(tr('最新布局', 'Current'), latest.value, positions(latest.value)),
)
const views = computed(() =>
  remote.value ? [before.value, draft.value, remote.value] : [before.value, draft.value],
)
function changedPosition(a: LayoutItem & { row: Row }, b?: LayoutItem & { row: Row }) {
  return !b || different(a, b) || columns.some((key) => a.row[key] !== b.row[key])
}
const changed = computed(() => {
  const ids = new Set(moved.value.map((item) => String(cards[Number(item.i)]![panels.key])))
  if (remote.value) {
    for (const [id, item] of before.value.items)
      if (changedPosition(item, remote.value.items.get(id))) ids.add(id)
    for (const id of remote.value.items.keys()) if (!before.value.items.has(id)) ids.add(id)
  }
  return ids
})
const merge = computed(() => {
  const current = remote.value?.items
  if (!current) return
  const base = before.value.items
  if (current.size !== base.size || [...base.keys()].some((id) => !current.has(id)))
    return {
      error: tr(
        '面板列表已变化，请取消编辑并刷新。',
        'Panel list changed. Cancel editing and refresh.',
      ),
    }
  const conflicts = new Set<string>()
  const next = layout.value.map((item) => {
    const id = String(cards[Number(item.i)]![panels.key])
    const saved = base.get(id)!
    const fresh = current.get(id)!
    if (different(item, saved) && different(item, fresh)) {
      if (!changedPosition(saved, fresh)) return item
      conflicts.add(id)
      if (choices.value[id] !== 'current') return item
    }
    return { i: item.i, x: fresh.x, y: fresh.y, w: fresh.w, h: fresh.h }
  })
  return { conflicts, next, current, ready: [...conflicts].every((id) => choices.value[id]) }
})
function applyMerge() {
  const plan = merge.value
  if (!plan?.ready || saving.value) return
  for (const item of plan.next) {
    const overlap = getFirstCollision(plan.next, item)
    if (overlap) {
      const title = (i: LayoutItem) => {
        const row = cards[Number(i.i)]!
        return row.title + ' #' + row[panels.key]
      }
      comparisonError.value = tr(
        `合并后“${title(item)}”与“${title(overlap)}”重叠，请先调整草稿。`,
        `Merging would overlap “${title(item)}” and “${title(overlap)}”. Adjust the draft first.`,
      )
      return
    }
  }
  for (const row of cards) {
    const fresh = plan.current.get(String(row[panels.key]))!.row
    for (const key of columns) row[key] = fresh[key]
  }
  layout.value = plan.next
  error.value = undefined
  clearLatest()
}
const extent = computed(() => {
  let bottom = 1
  for (const { items } of views.value)
    for (const item of items.values()) bottom = Math.max(bottom, item.y + item.h)
  return bottom
})
function describe(item?: LayoutItem) {
  if (!item) return tr('不可见', 'Not visible')
  return (
    tr(`第 ${item.x + 1} 列，第 ${item.y + 1} 行`, `Column ${item.x + 1}, row ${item.y + 1}`) +
    ` · ${item.w} × ${item.h}`
  )
}
watch(editing, (active, _, cleanup) => {
  comparing.value = false
  if (!active) return
  const canLeave = () =>
    !saving.value &&
    (!moved.value.length ||
      window.confirm(
        tr('离开将丢弃未保存的布局，确定离开？', 'Discard unsaved layout changes and leave?'),
      ))
  confirmSignOut.value = canLeave
  const remove = router.beforeEach(
    (to, from) => to.path === '/' || to.path === from.path || canLeave(),
  )
  const warn = (event: BeforeUnloadEvent) => {
    if (moved.value.length) event.preventDefault()
  }
  window.addEventListener('beforeunload', warn)
  cleanup(() => {
    if (confirmSignOut.value === canLeave) confirmSignOut.value = undefined
    remove()
    window.removeEventListener('beforeunload', warn)
  })
})
function cancel() {
  layout.value = positions()
  error.value = undefined
  editing.value = false
}
async function save() {
  if (saving.value) return
  if (!moved.value.length) return cancel()
  const changes = layout.value.flatMap(({ i, x, y, w, h }) => {
    const row = cards[Number(i)]!
    const patch: Row = { positionX: x, positionY: y, width: w, height: h }
    if (!columns.some((key) => Number(row[key]) !== patch[key])) return []
    const expected = { ...scope }
    for (const key of columns)
      expected[key] = row[key] == null ? { isNull: true } : { eq: row[key] }
    return [{ id: row[panels.key], patch, expected }]
  })
  saving.value = true
  clearLatest()
  error.value = undefined
  try {
    if (changes.length) {
      await guardedEdit({ c: panels, edits: changes })
      const saved = new Map(changes.map(({ id, patch }) => [id, patch]))
      for (const row of cards) Object.assign(row, saved.get(row[panels.key]))
    }
    editing.value = false
  } catch (e) {
    error.value = e
    if (e instanceof Error && ['panel overlap', 'change target unavailable'].includes(e.message))
      comparing.value = true
  } finally {
    saving.value = false
  }
}
function adjust(event: KeyboardEvent, item: LayoutItem) {
  const dx = Number(event.key === 'ArrowRight') - Number(event.key === 'ArrowLeft')
  const dy = Number(event.key === 'ArrowDown') - Number(event.key === 'ArrowUp')
  if (saving.value || (!dx && !dy)) return
  event.preventDefault()
  const { i, x, y, w, h } = item
  if (event.shiftKey)
    grid.value?.resizeEvent(
      'resizeend',
      i,
      x,
      y,
      Math.min(30, Math.max(3, h + dy)),
      Math.min(12 - x, Math.max(3, w + dx)),
    )
  else
    grid.value?.dragEvent(
      'dragend',
      i,
      Math.max(0, Math.min(12 - w, x + dx)),
      Math.min(30000, Math.max(0, y + dy)),
      h,
      w,
    )
}
</script>

<template>
  <div class="mt-3">
    <div v-if="allowed" class="line flex-wrap justify-end">
      <template v-if="editing">
        <span class="mr-auto text-sm text-muted">
          {{
            tr(
              '拖动标题移动，拖动右下角缩放。也可用方向键移动，按住 Shift 调整大小。',
              'Drag a title to move or a corner to resize. Use arrow keys to move, Shift + arrows to resize.',
            )
          }}
        </span>
        <UButton variant="outline" :aria-expanded="comparing" @click="comparing = !comparing">
          {{ tr('对比布局', 'Compare layouts') }} ({{ moved.length }})
        </UButton>
        <UButton variant="ghost" :disabled="saving" @click="cancel">
          {{ tr('取消', 'Cancel') }}
        </UButton>
        <UButton :loading="saving" @click="save">{{ tr('保存布局', 'Save layout') }}</UButton>
      </template>
      <UButton
        v-else
        variant="outline"
        icon="i-lucide-layout-grid"
        class="hidden md:inline-flex"
        @click="editing = true">
        {{ tr('编辑布局', 'Edit layout') }}
      </UButton>
    </div>
    <p v-if="error" role="alert" class="warning">
      {{
        error instanceof Error && error.message === 'change target unavailable'
          ? tr(
              '面板已变更或不可用，请查看最新布局。',
              'A panel changed or is unavailable. Check the current layout.',
            )
          : message(error)
      }}
    </p>
    <section
      v-if="editing && comparing"
      :aria-label="tr('布局变更', 'Layout changes')"
      class="my-3 grid gap-3 rounded-xl border border-default p-3 text-sm">
      <UButton
        variant="outline"
        class="justify-self-start"
        :disabled="saving"
        :loading="!!loading"
        @click="compareLatest">
        {{ tr('查看最新布局', 'Check current layout') }}
      </UButton>
      <p v-if="comparisonError" role="alert">{{ comparisonError }}</p>
      <p v-if="!changed.size">
        {{ tr('位置和尺寸没有变化。', 'Positions and sizes are unchanged.') }}
      </p>
      <template v-else>
        <div class="grid gap-3" :class="remote ? 'md:grid-cols-3' : 'md:grid-cols-2'">
          <figure v-for="v in views" :key="v.title">
            <figcaption class="mb-1 text-muted">
              {{ v.title }}
            </figcaption>
            <div class="relative h-36 rounded bg-muted" aria-hidden="true">
              <UTooltip v-for="[id, item] in v.items" :key="id" :text="item.row.title">
                <div
                  class="absolute overflow-hidden truncate rounded border-2 border-default bg-elevated px-1 text-xs"
                  :class="{
                    'border-primary! bg-primary/15!': changed.has(id),
                  }"
                  :style="{
                    left: (item.x / 12) * 100 + '%',
                    top: (item.y / extent) * 100 + '%',
                    width: (item.w / 12) * 100 + '%',
                    height: (item.h / extent) * 100 + '%',
                  }">
                  {{ item.row.title }}
                </div>
              </UTooltip>
            </div>
          </figure>
        </div>
        <ul class="max-h-40 overflow-auto">
          <li v-for="id in changed" :key="id" class="flex flex-wrap gap-2">
            <strong>
              {{ before.items.get(id)?.row.title ?? remote?.items.get(id)?.row.title }} #{{ id }}
            </strong>
            <span>{{ describe(before.items.get(id)) }}</span>
            <span>→ {{ describe(draft.items.get(id)) }}</span>
            <span v-if="remote">{{ remote.title }} · {{ describe(remote.items.get(id)) }}</span>
            <select
              v-if="merge?.conflicts?.has(id)"
              v-model="choices[id]"
              :aria-label="tr('选择布局', 'Choose layout') + ' #' + id"
              @change="comparisonError = ''">
              <option disabled :value="undefined">{{ tr('请选择布局', 'Choose layout') }}</option>
              <option value="draft">{{ tr('保留草稿', 'Keep draft') }}</option>
              <option value="current">{{ tr('采用最新布局', 'Use current layout') }}</option>
            </select>
          </li>
        </ul>
        <p v-if="merge?.error" role="alert">{{ merge.error }}</p>
        <div v-else-if="merge" class="line flex-wrap justify-end">
          <p class="mr-auto text-muted">
            {{
              tr(
                '单方改动自动保留。合并后请检查并保存布局。',
                'One-sided edits are kept. Review and save after merging.',
              )
            }}
          </p>
          <UButton :disabled="!merge.ready || saving" @click="applyMerge">
            {{ tr('合并到草稿', 'Merge into draft') }}
          </UButton>
        </div>
      </template>
    </section>
    <GridLayout
      ref="grid"
      v-model:layout="layout"
      :class="{ reading: !editing }"
      :is-draggable="editing && !saving"
      :is-resizable="editing && !saving"
      :vertical-compact="false"
      :max-rows="30000"
      :row-height="38"
      :margin="[12, 12]">
      <GridItem
        v-for="item in layout"
        :key="item.i"
        v-bind="item"
        :min-w="3"
        :min-h="3"
        :max-h="30"
        drag-allow-from=".panel-handle"
        :style="{ order: item.y * 12 + item.x }">
        <section
          class="h-full overflow-auto border border-muted rounded-xl p-4 bg-default"
          :aria-invalid="
            (error instanceof ChangeError && error.id === cards[Number(item.i)]![panels.key]) ||
            undefined
          "
          :class="{ 'ring-1 ring-primary aria-invalid:ring-error': editing }">
          <div
            v-if="editing"
            tabindex="0"
            class="panel-handle line mb-3 cursor-move select-none touch-none"
            :aria-label="cards[Number(item.i)]!.title"
            @keydown="adjust($event, item)">
            <UIcon name="i-lucide-grip" class="shrink-0" />
            <h2 class="truncate">{{ cards[Number(item.i)]!.title }}</h2>
          </div>
          <slot :index="Number(item.i)" :card="cards[Number(item.i)]!" />
        </section>
      </GridItem>
    </GridLayout>
  </div>
</template>
<style scoped>
.vgl-layout {
  --vgl-placeholder-bg: var(--ui-primary);
  --vgl-resizer-size: 20px;
  --vgl-resizer-border-color: var(--ui-primary);
}
@media (max-width: 767px) {
  .reading {
    transition: none !important;
    display: flex;
    flex-direction: column;
    gap: 1rem;
    height: auto !important;
  }
  .reading :deep(.vgl-item:not(.vgl-item--placeholder)) {
    position: static !important;
    transition: none !important;
    width: auto !important;
    height: auto !important;
    transform: none !important;
  }
}
</style>
