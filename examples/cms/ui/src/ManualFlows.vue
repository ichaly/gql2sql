<script setup lang="ts">
import { useToast } from '@nuxt/ui/composables'
import type { Confirmation } from './ConfirmationForm.vue'
import { computed, ref, watch } from 'vue'
import { request } from './api'
import { tr, message } from './locale'

const inputTypes: Record<string, string> = {
  string: 'text',
  integer: 'number',
  float: 'number',
  date: 'date',
  time: 'time',
  dateTime: 'datetime-local',
}
const props = defineProps<{ target: string; ids: string[]; item?: boolean; disabled?: boolean }>()
const emit = defineEmits<{ done: [] }>()
const toast = useToast()
type Flow = { location: 'both' | 'collection' | 'item'; optional: boolean; id: string; name: string; description: string | null; tags: string[] | null; confirmation: Confirmation | null }
const choices = ref<Flow[]>([])
const term = ref('')
const matches = computed(() => {
  const text = term.value.trim().toLowerCase()
  return text
    ? choices.value.filter((flow) =>
        [flow.name, flow.description, ...(flow.tags ?? [])].some((s) => s?.toLowerCase().includes(text)),
      )
    : choices.value
})
const selected = ref<Flow>()
const form = computed(() => selected.value?.confirmation)
const values = ref<Record<string, string | number | boolean>>({})
function reset() {
  term.value = ''
  choices.value = []
  selected.value = undefined
  values.value = {}
}
const missing = computed(() =>
  form.value?.fields?.some((f) => f.required && !String(values.value[f.field] ?? '').trim()),
)
const busy = ref(false)
const selection = computed(() => [props.target, ...props.ids].join(','))
watch(selection, reset)

async function run(flow?: Flow) {
  if (busy.value || props.disabled || missing.value) return
  if (flow?.confirmation && !selected.value) {
    selected.value = flow
    return
  }
  busy.value = true
  try {
    if (!flow) {
      const ids = selection.value
      const { manualFlows } = await request(
        `query ManualFlows { manualFlows:manualFlowsOn${props.target} { id name description tags location optional confirmation } }`,
      )
      if (ids !== selection.value) return
      const location = props.item ? 'item' : 'collection'
      choices.value = manualFlows.filter((f: Flow) => f.location === 'both' || f.location === location)
      if (!choices.value.length) toast.add({ title: tr('暂无可用流程', 'No flows available') })
      return
    }
    const { triggerFlow } = await request(
      `mutation TriggerFlow($id:ID!,$keys:[ID!]!,$values:JSON){triggerFlow:triggerFlowOn${props.target}(id:$id,keys:$keys,values:$values)}`,
      {
        id: flow.id,
        keys: props.ids,
        values: Object.fromEntries(Object.entries(values.value).filter(([, v]) => v !== '')),
      },
    )
    reset()
    emit('done')
    toast.add({
      title: tr('流程执行成功', 'Flow completed'),
      description: triggerFlow ?? undefined,
      color: 'success',
    })
  } catch (error) {
    toast.add({ title: message(error), color: 'error' })
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <template v-if="choices.length">
    <template v-if="!selected">
      <UInput
        v-if="choices.length > 1"
        v-model="term"
        type="search"
        :placeholder="tr('搜索流程、说明或标签', 'Search flows, descriptions or tags')"
        @keydown.enter.prevent />
      <span v-if="!matches.length">{{ tr('没有匹配的流程', 'No matching flows') }}</span>
      <div v-for="flow in matches" :key="flow.id" class="grid gap-1 max-w-sm">
        <UTooltip :text="!flow.optional && !ids.length ? tr('请先选择记录', 'Select items first') : undefined">
          <span class="grid">
            <UButton
              type="button"
              :disabled="busy || disabled || (!flow.optional && !ids.length)"
              @click="run(flow)">
              {{ flow.confirmation ? flow.name + '…' : tr('执行', 'Run') + ' ' + flow.name }}
            </UButton>
          </span>
        </UTooltip>
        <div v-if="flow.tags?.length" class="flex flex-wrap gap-1">
          <UBadge v-for="(tag, i) in flow.tags" :key="i" color="neutral" variant="subtle">{{ tag }}</UBadge>
        </div>
        <small v-if="flow.description" class="text-muted wrap-anywhere">{{ flow.description }}</small>
      </div>
    </template>
    <div v-else-if="form" class="grid gap-2">
      <strong>{{ selected.name }}</strong>
      <p v-if="form.description">{{ form.description }}</p>
      <label v-for="f in form.fields" :key="f.field">
        {{ f.name || f.field }}{{ f.required ? ' *' : '' }}
        <select v-if="f.type === 'boolean'" v-model="values[f.field]" :disabled="busy">
          <option :value="undefined">—</option>
          <option :value="true">{{ tr('是', 'Yes') }}</option>
          <option :value="false">{{ tr('否', 'No') }}</option>
        </select>
        <textarea v-else-if="f.type === 'text'" v-model="values[f.field] as string" :disabled="busy" />
        <input
          v-else
          v-model="values[f.field]"
          :disabled="busy"
          :type="inputTypes[f.type]"
          :step="f.type === 'float' ? 'any' : undefined" />
      </label>
    </div>
    <UButton type="button" variant="ghost" color="neutral" :aria-label="tr('取消执行', 'Cancel run')" :disabled="busy" @click="reset">
      {{ tr('取消', 'Cancel') }}
    </UButton>
  </template>
  <UButton
    v-if="!choices.length || selected"
    type="button"
    icon="i-lucide-play"
    :variant="selected ? 'solid' : 'outline'"
    :loading="busy"
    :disabled="disabled || ids.length > 200 || missing"
    @click="run(selected)">
    {{ selected ? tr('确认执行', 'Confirm run') : tr('手动触发', 'Run flow') }}
  </UButton>
</template>
