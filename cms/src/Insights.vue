<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { change, request, type Collection, type Row } from './api'
import { condition } from './data'
import { display, label, message, tr } from './locale'
const { boards, panels, collections } = defineProps<{
  boards: Collection
  panels: Collection
  collections: Collection[]
}>()
const parent = panels.fields.find((f) => f.control === 'dashboard')!
const list = ref<Row[]>([]),
  active = ref(''),
  cards = ref<Row[]>([]),
  values = ref<Row>({}),
  error = ref(''),
  busy = ref(false)
const current = computed(() => list.value.find((r) => r[boards.key] === active.value))
const sources = collections.filter((c) => c.count)
const form = ref<Row>({}),
  action = ref(''),
  entry = ref<Row>(),
  deleting = ref(false)
const source = computed(() => sources.find((c) => c.name === form.value.source))
const writable = (c: Collection) => c.fields.some((f) => f.writable)
function groups(c: Collection) {
  return c.fields.filter((f) => f.groupable && !['file', 'textarea'].includes(f.control))
}
function metrics(c: Collection) {
  const names: Row = {
    count: tr('非空数', 'Count'),
    sum: tr('总和', 'Sum'),
    avg: tr('平均值', 'Average'),
    min: tr('最小值', 'Minimum'),
    max: tr('最大值', 'Maximum'),
  }
  return [
    { key: 'countRows', text: tr('记录数', 'Rows') },
    ...c.fields.flatMap((f) =>
      f.metrics.map((key) => ({ key, text: label(f) + ' · ' + names[key.match(/^[a-z]+/)![0]] })),
    ),
  ]
}
let seq = 0
async function load() {
  const n = ++seq
  error.value = ''
  cards.value = []
  values.value = {}
  if (!active.value) return
  try {
    const data = await request(
      'query Panels($where:' +
        panels.args.where +
        '!){rows:' +
        panels.name +
        '(where:$where,limit:50){' +
        panels.key +
        ' title source metric dimension}}',
      { where: { [parent.name]: { eq: active.value } } },
    )
    if (n !== seq) return
    cards.value = data.rows
    const queries: string[] = []
    for (const [i, p] of cards.value.entries()) {
      const c = sources.find((t) => t.name === p.source)
      if (!c || !metrics(c).some((m) => m.key === p.metric)) continue
      const field = groups(c).find((f) => f.name === p.dimension)
      if (p.dimension && !field) continue
      const args = field
        ? '(distinct:[' + field.name + '],orderBy:{' + p.metric + ':desc},limit:20)'
        : ''
      queries.push(
        'p' +
          i +
          ':' +
          c.name +
          args +
          '{' +
          (field ? 'bucket:' + field.name : '') +
          ' value:' +
          p.metric +
          '}',
      )
    }
    if (!queries.length) return
    const result = await request('query Indicators{' + queries.join(' ') + '}')
    if (n !== seq) return
    for (const rows of Object.values(result) as Row[][]) {
      const max = Math.max(1, ...rows.map((r) => Math.abs(Number(r.value))))
      for (const row of rows) row.width = (Math.abs(Number(row.value)) / max) * 100
    }
    values.value = result
  } catch (e) {
    if (n === seq) error.value = message(e)
  }
}
async function init() {
  try {
    list.value = (
      await request(
        '{rows:' + boards.name + '(limit:200){' + boards.key + ' ' + boards.display + '}}',
      )
    ).rows
    if (!current.value) active.value = list.value[0]?.[boards.key] ?? ''
    await load()
  } catch (e) {
    error.value = message(e)
  }
}
onMounted(init)
function open(kind: string, row?: Row, remove = false) {
  error.value = ''
  action.value = kind
  entry.value = row
  deleting.value = remove
  form.value =
    kind === 'board'
      ? { [boards.display]: row?.[boards.display] ?? '' }
      : {
          title: row?.title ?? '',
          source: row?.source ?? sources[0]?.name,
          metric: row?.metric ?? 'countRows',
          dimension: row?.dimension ?? '',
        }
}
async function save() {
  if (busy.value) return
  busy.value = true
  try {
    const board = action.value === 'board',
      c = board ? boards : panels
    const row = entry.value,
      patch = { ...form.value }
    if (!board) {
      if (!row) patch[parent.name] = active.value
      if (!patch.dimension) patch.dimension = null
    }
    const result = await change(
      c,
      deleting.value ? 'delete' : row ? 'update' : 'insert',
      patch,
      row ? condition(c, [row]) : undefined,
    )
    if (board && !deleting.value) active.value = result[0][c.key]
    action.value = ''
    if (board) await init()
    else await load()
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <section class="page">
    <div class="line flex-wrap">
      <h1>{{ label(boards) }}</h1>
      <select
        v-if="list.length"
        v-model="active"
        :aria-label="tr('选择仪表盘', 'Select dashboard')"
        @change="load">
        <option v-for="r in list" :key="r[boards.key]" :value="r[boards.key]">
          {{ r[boards.display] }}
        </option>
      </select>
      <UButton
        v-if="current && writable(boards)"
        variant="ghost"
        icon="i-lucide-pencil"
        :aria-label="tr('重命名仪表盘', 'Rename dashboard')"
        @click="open('board', current)" />
      <UButton
        v-if="current && boards.canDelete"
        variant="ghost"
        icon="i-lucide-trash"
        color="error"
        :aria-label="tr('删除仪表盘', 'Delete dashboard')"
        @click="open('board', current, true)" />
      <UButton
        class="ml-auto"
        variant="ghost"
        icon="i-lucide-refresh-cw"
        :aria-label="tr('刷新', 'Refresh')"
        @click="init" />
      <UButton v-if="boards.canCreate" variant="outline" @click="open('board')">
        {{ tr('新建仪表盘', 'New dashboard') }}
      </UButton>
      <UButton v-if="current && panels.canCreate && cards.length < 50" @click="open('panel')">
        {{ tr('添加面板', 'Add panel') }}
      </UButton>
    </div>
    <p v-if="error && !action" role="alert" class="warning">{{ error }}</p>
    <div v-if="!cards.length" class="empty">{{ tr('暂无面板', 'No panels') }}</div>
    <div class="grid gap-4 md:grid-cols-2 mt-6">
      <section
        v-for="(card, i) in cards"
        :key="card[panels.key]"
        class="border border-muted rounded-xl p-5">
        <div class="line mb-3">
          <h2>{{ card.title }}</h2>
          <UButton
            v-if="writable(panels)"
            class="ml-auto"
            variant="ghost"
            icon="i-lucide-pencil"
            :aria-label="tr('编辑面板', 'Edit panel')"
            @click="open('panel', card)" />
          <UButton
            v-if="panels.canDelete"
            variant="ghost"
            icon="i-lucide-trash"
            :aria-label="tr('删除面板', 'Delete panel')"
            @click="open('panel', card, true)" />
        </div>
        <p v-if="!values['p' + i]?.length">{{ tr('暂无可用数据', 'No data available') }}</p>
        <div v-for="(row, j) in values['p' + i]" :key="j">
          <template v-if="card.dimension">
            <div class="line my-2">
              <span class="truncate">{{ display(row.bucket) || '—' }}</span>
              <strong class="ml-auto">{{ row.value ?? '—' }}</strong>
            </div>
            <div class="rounded bg-muted h-2">
              <div class="bg-primary rounded h-full" :style="{ width: row.width + '%' }" />
            </div>
          </template>
          <strong v-else class="text-3xl">{{ row.value ?? '—' }}</strong>
        </div>
      </section>
    </div>
    <dialog :open="!!action" @keydown.esc="action = ''">
      <form v-if="action" class="panel" @submit.prevent="save">
        <div class="body">
          <h2>
            {{
              deleting
                ? tr('确认删除？', 'Confirm deletion?')
                : action === 'board'
                  ? label(boards)
                  : label(panels)
            }}
          </h2>
          <p v-if="error" role="alert" class="warning">{{ error }}</p>
          <p v-if="deleting">{{ entry?.[action === 'board' ? boards.display : panels.display] }}</p>
          <label v-else-if="action === 'board'" class="control">
            {{ tr('仪表盘名称', 'Dashboard name') }}
            <input v-model.trim="form[boards.display]" required maxlength="100" />
          </label>
          <template v-else>
            <label class="control">
              {{ tr('面板标题', 'Panel title') }}
              <input v-model.trim="form.title" maxlength="100" required />
            </label>
            <label class="control">
              {{ tr('数据源', 'Source') }}
              <select
                v-model="form.source"
                @change="Object.assign(form, { metric: 'countRows', dimension: '' })">
                <option v-for="c in sources" :key="c.name" :value="c.name">{{ label(c) }}</option>
              </select>
            </label>
            <template v-if="source">
              <label class="control">
                {{ tr('指标', 'Metric') }}
                <select v-model="form.metric">
                  <option v-for="m in metrics(source)" :key="m.key" :value="m.key">
                    {{ m.text }}
                  </option>
                </select>
              </label>
              <label class="control">
                {{ tr('分组', 'Group by') }}
                <select v-model="form.dimension">
                  <option value="">{{ tr('不分组', 'None') }}</option>
                  <option v-for="f in groups(source)" :key="f.name" :value="f.name">
                    {{ label(f) }}
                  </option>
                </select>
              </label>
            </template>
          </template>
        </div>
        <div class="actions">
          <UButton variant="ghost" color="neutral" @click="action = ''">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton type="submit" :loading="busy" :color="deleting ? 'error' : 'primary'">
            {{ deleting ? tr('确认删除', 'Delete') : tr('保存', 'Save') }}
          </UButton>
        </div>
      </form>
    </dialog>
  </section>
</template>
