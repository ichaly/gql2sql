<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { request, type Collection, type Row } from './api'
import { listChoices, type ChoicePage } from './data'
import { label, tr } from './locale'
import RelationInput from './RelationInput.vue'
const { collections } = defineProps<{ collections: Collection[] }>()
const value = defineModel<Row>()
const route = useRoute()
const open = ref(false),
  failed = ref(false),
  includePage = ref(false)
const sources = ref<Record<string, string[]>>()
const source = ref(''),
  id = ref(''),
  element = ref(''),
  prompt = ref('')
const selected = ref<string[]>([])
const choices = ref<ChoicePage>()
const items = computed<Row[]>(() => value.value?.attachments ?? [])
const available = computed(() => collections.filter((c) => sources.value?.[c.name]?.length))
const target = computed(() => available.value.find((c) => c.name === source.value))
const fields = computed(
  () =>
    target.value?.fields.filter(
      (f) => f.readable && sources.value?.[source.value]?.includes(f.name),
    ) ?? [],
)
const current = computed(() => available.value.find((c) => c.name === route.params.resource))
const pageItem = computed(() =>
  route.params.id === '~new' ? undefined : route.params.id || undefined,
)
const ready = computed(() =>
  source.value ? !!id.value && selected.value.length > 0 : !!prompt.value.trim(),
)
watch(open, async (show) => {
  if (!show) return
  failed.value = false
  includePage.value = !!value.value?.page
  prompt.value = element.value = id.value = ''
  selected.value = []
  if (!sources.value) {
    try {
      const { __type } = await request(`query AttachmentTypes{
    __type(name:"AiAttachment"){inputFields{name type{inputFields{name type{ofType{ofType{ofType{enumValues{name}}}}}}}}}
   }`)
      const options: Record<string, string[]> = {}
      for (const item of __type.inputFields) {
        const field = item.type.inputFields?.find((f: Row) => f.name === 'fields')
        if (field)
          options[item.name] = field.type.ofType.ofType.ofType.enumValues.map((v: Row) => v.name)
      }
      sources.value = options
    } catch {
      failed.value = true
      return
    }
  }
  source.value = current.value?.name ?? available.value[0]?.name ?? ''
})
watch([open, target], async ([show, c], _, cleanup) => {
  choices.value = undefined
  id.value = element.value = ''
  selected.value = []
  if (!show || !c) return
  failed.value = false
  const controller = new AbortController()
  cleanup(() => controller.abort())
  try {
    const rows = await listChoices(c, undefined, undefined, controller.signal)
    if (controller.signal.aborted) return
    choices.value = { target: c, rows }
    if (c === current.value && rows.some((r) => r[c.key] === route.params.id))
      id.value = String(route.params.id)
  } catch {
    if (!controller.signal.aborted) failed.value = true
  }
})
function save() {
  const attachments = [...items.value]
  if (ready.value && attachments.length < 10) {
    attachments.push(
      source.value
        ? {
            [source.value]: {
              id: id.value,
              fields: selected.value,
              element: element.value.trim() || undefined,
            },
          }
        : { prompt: prompt.value.trim() },
    )
  }
  const page =
    includePage.value && current.value
      ? { collection: current.value.name, item: pageItem.value }
      : undefined
  value.value = page || attachments.length ? { page, attachments } : undefined
  open.value = false
}
function remove(index: number) {
  const attachments = items.value.filter((_, i) => i !== index)
  const page = index < 0 ? undefined : value.value?.page
  value.value = page || attachments.length ? { page, attachments } : undefined
}
function summary(item: Row) {
  if (item.prompt) return item.prompt
  const key = Object.keys(item)[0]!
  const c = collections.find((c) => c.name === key)
  const record = item[key]
  return [
    c ? label(c) : key,
    '#' + record.id,
    record.element,
    ...record.fields
      .map((f: string) => c?.fields.find((field) => field.name === f))
      .filter(Boolean)
      .map(label),
  ]
    .filter(Boolean)
    .join(' · ')
}
</script>
<template>
  <div class="grid gap-1 max-h-36 overflow-auto text-sm">
    <UButton
      variant="ghost"
      size="sm"
      icon="i-lucide-paperclip"
      class="justify-self-start"
      @click="open = true">
      {{ tr('添加上下文', 'Add context') }} ({{ items.length }}/10)
    </UButton>
    <UButton
      v-if="value?.page"
      size="xs"
      variant="soft"
      trailing-icon="i-lucide-x"
      @click="remove(-1)">
      {{ tr('页面', 'Page') }} · {{ value.page.collection }} {{ value.page.item }}
    </UButton>
    <UButton
      v-for="(item, i) in items"
      :key="i"
      size="xs"
      variant="soft"
      trailing-icon="i-lucide-x"
      :aria-label="tr('移除 ', 'Remove ') + summary(item)"
      @click="remove(i)">
      <span class="truncate">{{ summary(item) }}</span>
    </UButton>
  </div>
  <UModal
    v-model:open="open"
    :title="tr('添加上下文', 'Add context')"
    :description="
      tr(
        '仅本轮向模型提供所选页面、记录字段或提示。回复可能引用这些内容。',
        'The model receives this context for one turn. Replies may quote it.',
      )
    ">
    <template #body>
      <div class="grid gap-4">
        <label v-if="current" class="flex gap-2">
          <input type="checkbox" v-model="includePage" />
          {{ tr('附上当前页面', 'Include current page') }} · {{ label(current) }}
          {{ pageItem }}
        </label>
        <p v-if="failed" role="alert">
          {{ tr('无法加载上下文，请重新打开。', 'Reopen to load the context.') }}
        </p>
        <p v-else-if="items.length >= 10">
          {{ tr('最多添加十项，请先移除一项。', 'Remove an attachment before adding more.') }}
        </p>
        <template v-else-if="sources">
          <label class="grid gap-1">
            {{ tr('上下文来源', 'Context source') }}
            <select v-model="source" class="rounded-md border border-default p-2">
              <option value="">{{ tr('提示', 'Prompt') }}</option>
              <option v-for="c in available" :key="c.name" :value="c.name">{{ label(c) }}</option>
            </select>
          </label>
          <textarea
            v-if="!source"
            v-model="prompt"
            class="rounded-md border border-default p-2"
            :placeholder="tr('补充提示', 'Additional prompt')" />
          <template v-else-if="choices">
            <RelationInput
              v-model="id"
              :page="choices"
              :title="tr('引用记录', 'Referenced item')" />
            <div class="flex flex-wrap gap-3">
              <label v-for="f in fields" :key="f.name" class="flex gap-1">
                <input type="checkbox" v-model="selected" :value="f.name" />
                {{ label(f) }}
              </label>
            </div>
            <UInput
              v-model="element"
              :maxlength="128"
              :placeholder="tr('可视元素标识（可选）', 'Visual element key (optional)')" />
          </template>
        </template>
      </div>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton variant="ghost" @click="open = false">{{ tr('取消', 'Cancel') }}</UButton>
        <UButton :disabled="(!ready || items.length >= 10) && !includePage" @click="save">
          {{ tr('添加', 'Add') }}
        </UButton>
      </div>
    </template>
  </UModal>
</template>
