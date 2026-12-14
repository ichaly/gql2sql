<script setup lang="ts">
import { ref, computed, onUnmounted, watch } from 'vue'
import { request, type Row } from './api'
import { type ChoicePage, choiceLimit } from './data'
import { tr, message } from './locale'
const {
  page,
  title,
  pinned = [],
  multiple,
  required,
} = defineProps<{
  page: ChoicePage
  title: string
  pinned?: Row[]
  multiple?: boolean
  required?: boolean
}>()
const value = defineModel<any>()
const { target: t, rows } = page
const search = ref(''),
  options = ref(rows),
  loading = ref(false),
  error = ref(''),
  more = ref(rows.length === choiceLimit)
const searchable =
  rows.length === choiceLimit &&
  t.fields.find((f) => f.name === t.display)?.operators.includes('contains')
const retained = new Map(pinned.map((r) => [r[t.key], r]))
const shown = computed(() => {
  const entries = new Map(options.value.map((r) => [r[t.key], r]))
  for (const id of multiple ? value.value : [value.value]) {
    const row = entries.get(id) ?? retained.get(id)
    if (row) {
      retained.set(id, row)
      entries.set(id, row)
    }
  }
  return [...entries.values()]
})
let seq = 0,
  timer: number
async function load(append: boolean) {
  const n = ++seq
  const term = search.value.trim()
  error.value = ''
  if (!append && !term) {
    options.value = rows
    more.value = rows.length === choiceLimit
    loading.value = false
    return
  }
  loading.value = true
  try {
    const data = await request(
      `query Choices($where:${t.args.where},$after:ID){rows:${t.name}(where:$where,after:$after,limit:${choiceLimit}){${t.key} ${t.display}}}`,
      {
        where: term ? { [t.display]: { contains: term } } : undefined,
        after: append ? options.value.at(-1)?.[t.key] : undefined,
      },
    )
    if (n !== seq) return
    more.value = data.rows.length === choiceLimit
    options.value = append ? [...options.value, ...data.rows] : data.rows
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
        <input v-model="value" type="checkbox" :value="item[t.key]" />
        {{ item[t.display] }}
      </label>
    </template>
    <select v-else v-model="value" :aria-label="title" :required="required">
      <option :value="null" :disabled="required">—</option>
      <option v-for="item in shown" :key="item[t.key]" :value="item[t.key]">
        {{ item[t.display] }}
      </option>
    </select>
    <small v-if="error">{{ error }}</small>
    <UButton v-if="more" variant="ghost" :loading="loading" @click="load(true)">
      {{ tr('加载更多', 'Load more') }}
    </UButton>
  </div>
</template>
