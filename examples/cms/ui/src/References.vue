<script setup lang="ts">
import { computed, ref, watch, onUnmounted } from 'vue'
import { request, type Collection, type Field, type Row } from './api'
import { folderLabels, referenceLimit, referenceSelection } from './data'
import { label, message, tr } from './locale'
const { c, parent, field, id, disabled, initial } = defineProps<{
  c: Collection
  parent: Collection
  field: Field
  id: string
  disabled: boolean
  initial?: Row[]
}>()
const emit = defineEmits<{ manage: [] }>()
const movable =
  !initial &&
  c.name !== parent.name &&
  c.args.changes &&
  field.writable &&
  field.binding &&
  ['eq', 'neq', ...(field.nullable ? ['isNull'] : [])].every((op) => field.operators.includes(op))
const limit = referenceLimit(c)
const rows = ref<Row[]>([]),
  visible = ref(false),
  previous = ref(false),
  next = ref(false),
  loading = ref(false),
  error = ref('')
const title = computed(() => folderLabels(c, rows.value))
function show(page: Row[], direction?: 'before' | 'after') {
  const extra = page.length > limit || (c.maxLimit === 1 && page.length === 1)
  previous.value = direction === 'after' || (direction === 'before' && extra)
  next.value = direction === 'before' || extra
  rows.value = direction === 'before' ? page.slice(-limit) : page.slice(0, limit)
  visible.value = true
}
let pending: AbortController | undefined
onUnmounted(() => pending?.abort())
watch(
  () => initial,
  (page) => {
    if (page) {
      pending?.abort()
      error.value = ''
      show(page)
    }
  },
  { immediate: true },
)
async function load(direction?: 'before' | 'after') {
  if (!direction && visible.value) {
    visible.value = false
    return
  }
  if (loading.value) return
  const controller = (pending = new AbortController())
  loading.value = true
  error.value = ''
  try {
    const { source } = await request(
      `query References($id:ID!,$after:ID,$before:ID){
        source:${parent.name}(where:{${parent.key}:{eq:$id}}){
          items:${referenceSelection(c, field, true)}
        }
      }`,
      {
        id,
        after: direction === 'after' ? rows.value.at(-1)?.cursor : undefined,
        before: direction === 'before' ? rows.value[0]?.cursor : undefined,
      },
      controller.signal,
    )
    if (controller.signal.aborted) return
    if (!source.length) {
      visible.value = false
      rows.value = []
      throw Error('stale')
    }
    const page: Row[] = source[0].items
    if (direction && !page.length) {
      if (direction === 'before') previous.value = false
      else next.value = false
      return
    }
    show(page, direction)
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  } finally {
    loading.value = false
  }
}
</script>
<template>
  <section v-if="!initial || rows.length || error" class="grid gap-2 justify-items-start">
    <UButton
      v-if="!initial"
      variant="soft"
      icon="i-lucide-link"
      :aria-expanded="visible"
      :disabled="disabled || loading"
      @click="load()">
      {{ tr('查看引用', 'References') }} · {{ label(c) }} / {{ label(field) }}
    </UButton>
    <small v-if="error" role="alert">{{ error }}</small>
    <template v-if="visible && (initial || !disabled)">
      <UButton v-if="movable" variant="outline" @click="emit('manage')">
        {{ tr('调整归属', 'Reassign') }} · {{ label(c) }} / {{ label(field) }}
      </UButton>
      <slot :rows="rows" :title="title">
        <small v-if="!rows.length">{{ tr('暂无可见引用', 'No visible references') }}</small>
        <RouterLink
          v-for="row in rows"
          :key="row[c.key]"
          class="text-primary"
          :to="'/' + c.name + '/' + encodeURIComponent(row[c.key])">
          {{ title(row) }}
        </RouterLink>
      </slot>
      <div v-if="previous || next" class="flex gap-2">
        <UButton
          variant="ghost"
          :disabled="disabled || loading || !previous"
          @click="load('before')">
          {{ tr('上一页', 'Previous') }}
        </UButton>
        <UButton variant="ghost" :disabled="disabled || loading || !next" @click="load('after')">
          {{ tr('下一页', 'Next') }}
        </UButton>
      </div>
    </template>
  </section>
</template>
