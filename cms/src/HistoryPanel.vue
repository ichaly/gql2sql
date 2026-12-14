<script setup lang="ts">
import { ref } from 'vue'
import { request, type Collection, type Row } from './api'
import { label, message, tr } from './locale'
import { convert } from './data'
const { history, source, row, disabled } = defineProps<{
  history: Collection
  source: Collection
  row: Row
  disabled: boolean
}>()
const emit = defineEmits<{ restore: [Row] }>()
const visible = ref(false),
  error = ref(''),
  versions = ref<Row[]>([]),
  loading = ref(false)
const key = history.fields.find((f) => f.name === source.historyKey)!
const fields = source.fields.filter(
  (f) =>
    f.writable &&
    f.type !== 'JSON' &&
    history.fields.some(
      (h) =>
        h.name === f.name &&
        (h.type === f.type || (f.target && ['Int', 'String'].includes(h.type))),
    ),
)
async function toggle() {
  visible.value = !visible.value
  if (!visible.value) return
  loading.value = true
  error.value = ''
  try {
    const selection = [
      ...new Set([history.key, history.display, ...fields.map((f) => f.name)]),
    ].join(' ')
    const data = await request(
      `query History($where:${history.args.where}!){rows:${history.name}(where:$where,orderBy:{${history.key}:desc},limit:20){${selection}}}`,
      { where: { [key.name]: { eq: convert(key, row[source.key]) } } },
    )
    for (const record of data.rows) {
      for (const f of fields) if (f.target) record[f.name] = convert(f, record[f.name])
    }
    versions.value = data.rows
  } catch (e) {
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
function diff(version: Row) {
  return fields.filter((f) => version[f.name] !== row[f.name])
}
function restore(version: Row) {
  emit('restore', Object.fromEntries(diff(version).map((f) => [f.name, version[f.name]])))
  visible.value = false
}
</script>
<template>
  <div>
    <UButton icon="i-lucide-history" variant="soft" :loading="loading" @click="toggle">
      {{ tr('历史版本', 'Revision history') }}
    </UButton>
    <div v-if="visible && !loading" class="mt-3">
      <p v-if="error || !versions.length">{{ error || tr('暂无历史版本', 'No revisions') }}</p>
      <details v-for="v in versions" :key="v[history.key]" class="py-2 border-b border-muted">
        <summary class="cursor-pointer">#{{ v[history.key] }} · {{ v[history.display] }}</summary>
        <p v-for="f in diff(v)" :key="f.name" class="my-2 break-words">
          {{ label(f) }} · {{ row[f.name] ?? '—' }} → {{ v[f.name] ?? '—' }}
        </p>
        <UButton v-if="diff(v).length" :disabled="disabled" variant="outline" @click="restore(v)">
          {{ tr('载入此版本', 'Load revision') }}
        </UButton>
      </details>
    </div>
  </div>
</template>
