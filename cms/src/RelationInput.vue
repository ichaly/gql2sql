<script setup lang="ts">
import { ref, computed, onUnmounted, watch } from 'vue'
import { type Row } from './api'
import { type ChoicePage, choiceLimit, listChoices, criterion, folderLabels } from './data'
import { tr, message, label } from './locale'
const {
  page,
  title,
  emptyLabel = '—',
  pinned = [],
  multiple,
  max,
  mixed,
  required,
} = defineProps<{
  page: ChoicePage
  title: string
  emptyLabel?: string
  pinned?: Row[]
  multiple?: boolean
  max?: number
  mixed?: Set<string>
  required?: boolean
}>()
const emit = defineEmits<{ toggle: [id: string, row: Row]; select: [row?: Row] }>()
// Show the empty option without writing null into an untouched create form.
const value = defineModel<any>({
  get: (v) => v ?? (multiple ? [] : required ? '' : null),
})
const { target: t, rows, where, owner: pageOwner } = page
const limit = choiceLimit(t)
const search = ref(''),
  options = ref(rows),
  loading = ref(false),
  error = ref(''),
  more = ref(rows.length === limit)
const display = t.fields.find((f) => f.name === t.display)
const searchable = rows.length === limit && display?.operators.includes('contains')
const retained = new Map([...pinned, ...(page.selected ?? [])].map((r) => [r[t.key], r]))
const shown = computed(() => {
  const entries = new Map(options.value.map((r) => [r[t.key], r]))
  // Keep original members available for undo even outside the first choice page.
  if (multiple && !search.value.trim()) {
    for (const row of pinned) if (!entries.has(row[t.key])) entries.set(row[t.key], row)
  }
  for (const id of multiple ? value.value : [value.value]) {
    const row = entries.get(id) ?? retained.get(id)
    if (row) {
      retained.set(id, row)
      entries.set(id, row)
    }
  }
  return [...entries.values()]
})
const optionLabel = computed(() => folderLabels(t, shown.value))
let seq = 0,
  timer: number
async function load(append: boolean) {
  const n = ++seq
  const term = search.value.trim()
  error.value = ''
  if (!append && !term) {
    options.value = rows
    more.value = rows.length === limit
    loading.value = false
    return
  }
  loading.value = true
  try {
    const page = await listChoices(
      t,
      term && display ? criterion(display, { contains: term }, { ...where }) : where,
      append ? options.value.at(-1)?.[t.key] : undefined,
      undefined,
      pageOwner,
    )
    if (n !== seq) return
    more.value = page.length === limit
    options.value = append ? [...options.value, ...page] : page
  } catch (e) {
    if (n === seq) error.value = message(e)
  } finally {
    if (n === seq) loading.value = false
  }
}
watch(search, () => {
  ++seq
  clearTimeout(timer)
  loading.value = true
  timer = window.setTimeout(() => load(false), 240)
})
onUnmounted(() => {
  ++seq
  clearTimeout(timer)
})
</script>
<template>
  <div class="control">
    <span>
      {{ title }}
      <em v-if="required">*</em>
    </span>
    <input
      v-if="searchable"
      v-model="search"
      type="search"
      :placeholder="tr('搜索 ', 'Search ') + title" />
    <template v-if="multiple">
      <label v-for="item in shown" :key="item[t.key]" class="line">
        <input
          v-model="value"
          type="checkbox"
          :value="item[t.key]"
          :disabled="max != null && value.length >= max && !value.includes(item[t.key])"
          :indeterminate="mixed?.has(item[t.key])"
          @change="emit('toggle', item[t.key], item)" />
        {{ optionLabel(item) }}
        <small v-if="pageOwner && pageOwner.control !== 'fileVersion'" class="text-muted">
          {{
            item[pageOwner.name] == null
              ? tr('未关联', 'Unassigned')
              : label(pageOwner) + ' #' + item[pageOwner.name]
          }}
        </small>
      </label>
    </template>
    <select
      v-else
      v-model="value"
      :aria-label="title"
      :required="required"
      @change="emit('select', shown.find((row) => row[t.key] === value))">
      <option :value="required ? '' : null" :disabled="required">{{ emptyLabel }}</option>
      <option v-for="item in shown" :key="item[t.key]" :value="item[t.key]">
        {{ optionLabel(item) }}
      </option>
    </select>
    <small v-if="error">{{ error }}</small>
    <UButton v-if="more" variant="ghost" :loading="loading" @click="load(true)">
      {{ tr('加载更多', 'Load more') }}
    </UButton>
  </div>
</template>
