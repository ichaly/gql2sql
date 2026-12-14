<script setup lang="ts">
import { ref } from 'vue'
import type { Collection, Field, Row } from './api'
import { choiceLimit, listChoices } from './data'
import { label, message, tr } from './locale'
const { c, field, id, disabled } = defineProps<{
  c: Collection
  field: Field
  id: string
  disabled: boolean
}>()
const rows = ref<Row[]>([]),
  visible = ref(false),
  more = ref(false),
  loading = ref(false),
  error = ref('')
async function load(append = false) {
  if (!append && visible.value) {
    visible.value = false
    return
  }
  loading.value = true
  error.value = ''
  try {
    const page = await listChoices(
      c,
      { [field.name]: { eq: id } },
      append ? rows.value.at(-1)?.[c.key] : undefined,
    )
    rows.value = append ? [...rows.value, ...page] : page
    more.value = page.length === choiceLimit
    visible.value = true
  } catch (e) {
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
</script>
<template>
  <section class="grid gap-2 justify-items-start">
    <UButton
      variant="soft"
      icon="i-lucide-link"
      :aria-expanded="visible"
      :disabled="disabled || loading"
      @click="load()">
      {{ tr('查看引用', 'References') }} · {{ label(c) }} / {{ label(field) }}
    </UButton>
    <small v-if="error" role="alert">{{ error }}</small>
    <template v-if="visible && !disabled">
      <small v-if="!rows.length">{{ tr('暂无可见引用', 'No visible references') }}</small>
      <RouterLink
        v-for="row in rows"
        :key="row[c.key]"
        class="text-primary"
        :to="'/' + c.name + '/' + encodeURIComponent(row[c.key])">
        {{ row[c.display] ?? row[c.key] }}
      </RouterLink>
      <UButton v-if="more" variant="ghost" :loading="loading" @click="load(true)">
        {{ tr('加载更多', 'Load more') }}
      </UButton>
    </template>
  </section>
</template>
