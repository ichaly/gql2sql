<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { guardedEdit, type Collection, type Field, type Row } from './api'
import { criterion, referenceChoices } from './data'
import { tr, label, message } from './locale'
import RelationInput from './RelationInput.vue'

const { c, field, id, busy, perform } = defineProps<{
  c: Collection
  field: Field
  id: string
  busy: boolean
  perform: (run: () => Promise<unknown>) => Promise<void>
}>()
const emit = defineEmits<{ cancel: [] }>()
const pages = ref<Awaited<ReturnType<typeof referenceChoices>>>()
const error = ref('')
const abort = new AbortController()
onUnmounted(() => abort.abort())
referenceChoices(c, field, id, abort.signal)
  .then((data) => (pages.value = data))
  .catch((e) => (error.value = message(e)))
const add = ref<string[]>([])
const remove = ref<string[]>([])
const count = computed(() => add.value.length + remove.value.length)
const original = new Map<string, string | null>()
function remember(key: string, row: Row) {
  if (add.value.includes(key)) original.set(key, row[field.name])
  else original.delete(key)
}
function save() {
  if (!count.value || count.value > 200 || busy) return
  const change = (key: string, from: string | null | undefined, to: string | null) => {
    if (from === undefined) throw Error('stale')
    return {
      id: key,
      patch: { [field.name]: to },
      expected: criterion(field, from === null ? { isNull: true } : { eq: from }),
    }
  }
  perform(() =>
    guardedEdit({
      c,
      edits: [
        ...add.value.map((key) => change(key, original.get(key), id)),
        ...remove.value.map((key) => change(key, id, null)),
      ],
    }),
  )
}
</script>
<template>
  <form @submit.prevent="save">
    <div class="body">
      <strong>{{ tr('调整归属', 'Reassign') }} · {{ label(c) }} / {{ label(field) }}</strong>
      <p v-if="error" class="warning" role="alert">{{ error }}</p>
      <template v-else-if="pages">
        <p class="text-sm text-muted">
          {{ tr('移入会替换原归属。', 'Moving in replaces the previous link.') }}
          {{ pages.remove ? tr('移出只解除关联，保留记录。', 'Moving out keeps the record.') : '' }}
        </p>
        <RelationInput
          v-model="add"
          multiple
          :page="pages.add"
          :title="tr('移入', 'Move in')"
          @toggle="remember" />
        <RelationInput
          v-if="pages.remove"
          v-model="remove"
          multiple
          :page="pages.remove"
          :title="tr('移出', 'Move out')" />
      </template>
      <p v-else>{{ tr('加载中', 'Loading') }}</p>
    </div>
    <div class="actions">
      <span class="mr-auto" :class="{ 'text-error': count > 200 }">{{ count }} / 200</span>
      <UButton variant="ghost" color="neutral" :disabled="busy" @click="emit('cancel')">
        {{ tr('取消', 'Cancel') }}
      </UButton>
      <UButton type="submit" :loading="busy" :disabled="!count || count > 200">
        {{ tr('保存', 'Save') }}
      </UButton>
    </div>
  </form>
</template>
