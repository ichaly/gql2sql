<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import type { Collection, Field, Row } from './api'
import { choiceLimit, criterion, folderLabels, listChoices } from './data'
import { message, tr } from './locale'

const { c, parent, directory, disabled, selectable, picking } = defineProps<{
  c: Collection
  parent: Field
  directory: string
  disabled: boolean
  selectable: boolean
  picking: boolean
}>()
const selected = defineModel<Row[]>({ required: true })
const rows = ref<Row[]>([])
const title = computed(() => folderLabels(c, rows.value))
const controller = new AbortController()
onUnmounted(() => controller.abort())
const more = ref(false),
  loading = ref(false),
  error = ref('')
async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const page = await listChoices(
      c,
      criterion(parent, directory ? { eq: directory } : { isNull: true }),
      rows.value.at(-1)?.[c.key],
      controller.signal,
    )
    rows.value = rows.value.concat(page)
    more.value = page.length === choiceLimit(c)
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  } finally {
    loading.value = false
  }
}
load()
defineExpose({ rows })
</script>
<template>
  <section
    v-if="rows.length || loading || error"
    :aria-label="tr('下级文件夹', 'Subfolders')"
    class="grid gap-2">
    <div class="grid gap-2 grid-cols-[repeat(auto-fill,minmax(160px,1fr))]">
      <component
        :is="selectable && picking ? 'label' : 'div'"
        v-for="row in rows"
        :key="row[c.key]"
        class="flex items-center gap-2 rounded-lg border px-3 py-2"
        :class="
          selected.includes(row) ? 'border-primary bg-primary/10' : 'border-default bg-elevated'
        ">
        <input
          v-if="selectable"
          v-model="selected"
          type="checkbox"
          :value="row"
          :aria-label="title(row)"
          :disabled="disabled || (selected.length >= 200 && !selected.includes(row))" />
        <component
          :is="selectable && picking ? 'span' : 'RouterLink'"
          class="flex flex-1 min-w-0 items-center gap-2 text-left"
          :to="{ query: { folder: row[c.key] } }">
          <UIcon name="i-lucide-folder" class="shrink-0 text-primary" />
          <UTooltip :text="title(row)">
            <span class="truncate">{{ title(row) }}</span>
          </UTooltip>
        </component>
      </component>
    </div>
    <small v-if="error" role="alert">{{ error }}</small>
    <UButton
      v-if="more || error || loading"
      class="justify-self-start"
      variant="ghost"
      :loading="loading"
      @click="load">
      {{ error ? tr('重试', 'Retry') : tr('更多文件夹', 'More folders') }}
    </UButton>
  </section>
</template>
