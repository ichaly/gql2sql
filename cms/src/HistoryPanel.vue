<script setup lang="ts">
import { ref } from 'vue'
import { revisionPage, type Collection, type Row } from './api'
import { label, message, tr } from './locale'
import { convert, criterion } from './data'
const { history, source, row, disabled } = defineProps<{
  history: Collection
  source: Collection
  row: Row
  disabled: boolean
}>()
const emit = defineEmits<{ restore: [Row, Row] }>()
const visible = ref(false),
  error = ref(''),
  versions = ref<Row[]>([]),
  more = ref(false),
  loading = ref(false)
const key = history.fields.find((f) => f.name === source.historyKey)!
const fields = source.fields.filter(
  (f) =>
    source.historyFields.includes(f.name) &&
    history.fields.some(
      (h) =>
        h.name === f.name &&
        (h.type === f.type || (f.target && ['Int', 'String'].includes(h.type))),
    ),
)
const restorable =
  source.args.restore &&
  fields.length === source.historyFields.length &&
  fields.every((f) => f.writable && f.operators.includes('eq'))
async function load(append = false) {
  if (!append) {
    visible.value = !visible.value
    if (!visible.value) return
    versions.value = []
  }
  loading.value = true
  error.value = ''
  try {
    const page = await revisionPage(
      history,
      fields.map((f) => f.name),
      { [key.name]: { eq: convert(key, row[source.key]) } },
      versions.value.at(-1)?.cursor,
    )
    more.value = page.more
    for (const record of page.rows) {
      for (const f of fields) if (f.target) record[f.name] = convert(f, record[f.name])
      versions.value.push(record)
    }
  } catch (e) {
    versions.value = []
    more.value = false
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
function diff(version: Row) {
  return fields.filter((f) => version[f.name] !== row[f.name])
}
function restore(version: Row) {
  const expected: Row = {}
  const preview: Row = {}
  for (const f of fields) {
    const previous = row[f.name]
    criterion(f, previous === null ? { isNull: true } : { eq: previous }, expected)
    preview[f.name] = version[f.name]
  }
  emit('restore', preview, { id: row[source.key], revision: version[history.key], expected })
  visible.value = false
}
</script>
<template>
  <div>
    <UButton icon="i-lucide-history" variant="soft" :loading="loading" @click="load()">
      {{ tr('历史版本', 'Revision history') }}
    </UButton>
    <div v-if="visible" class="mt-3">
      <p v-if="error || (!loading && !versions.length)">
        {{ error || tr('暂无历史版本', 'No revisions') }}
      </p>
      <details v-for="v in versions" :key="v[history.key]" class="py-2 border-b border-muted">
        <summary class="cursor-pointer">#{{ v[history.key] }} · {{ v[history.display] }}</summary>
        <p v-for="f in diff(v)" :key="f.name" class="my-2 break-words">
          {{ label(f) }} · {{ row[f.name] ?? '—' }} → {{ v[f.name] ?? '—' }}
        </p>
        <UButton
          v-if="restorable && diff(v).length"
          :disabled="disabled"
          variant="outline"
          @click="restore(v)">
          {{ tr('载入此版本', 'Load revision') }}
        </UButton>
      </details>
      <UButton v-if="more" variant="ghost" :loading="loading" @click="load(true)">
        {{ tr('加载更早版本', 'Load older revisions') }}
      </UButton>
    </div>
  </div>
</template>
