<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { request, watchRows, type Field, type Row } from './api'
import { label, tr } from './locale'

const props = defineProps<{ fields: Field[]; creating: boolean }>()
const emit = defineEmits<{ apply: [data: Row] }>()
const fields = computed(() =>
  props.fields.filter(
    (f) =>
      (props.creating ? f.creatable : f.writable) &&
      f.type === 'String' &&
      ['text', 'textarea'].includes(f.control) &&
      !f.target &&
      !f.options?.length,
  ),
)
const open = ref(false),
  busy = ref(false),
  failed = ref(false)
const prompt = ref(''),
  preview = ref<Row>(),
  size = ref(0)
type Job = { id?: string; close?: () => void }
let active: Job | undefined
async function cancel(id: string) {
  await request('mutation Cancel($id:ID!){cancelAiRun(runId:$id){runId}}', { id })
}
function stop() {
  const job = active
  active = undefined
  busy.value = false
  job?.close?.()
  if (job?.id)
    void cancel(job.id).catch(() => {
      failed.value = true
    })
}
onUnmounted(stop)
async function generate() {
  if (active || !prompt.value.trim()) return
  const job: Job = {}
  active = job
  busy.value = true
  failed.value = false
  preview.value = undefined
  size.value = 0
  const required = fields.value.map((f) => f.name)
  const properties = Object.fromEntries(
    fields.value.map((f) => [f.name, { type: 'string', description: label(f) }]),
  )
  function finish(result?: Row) {
    if (active !== job) return
    active = undefined
    job.close?.()
    busy.value = false
    failed.value = !result
    preview.value = result
  }
  try {
    const { aiObject } = await request(
      `mutation Generate($prompt:String!,$schema:JSON!){
      aiObject(prompt:$prompt,outputSchema:$schema){runId}}`,
      {
        prompt: prompt.value,
        schema: { type: 'object', properties, required, additionalProperties: false },
      },
    )
    const id: string = aiObject.runId
    if (active !== job) return void cancel(id).catch(() => {})
    job.id = id
    job.close = watchRows(
      `subscription GenerateEvents($id:ID!){
      rows:aiEvents(runId:$id,follow:true){kind body}}`,
      { id },
      (rows) => {
        if (active !== job) return
        for (const row of rows) {
          if (row.kind === 'run') size.value = 0
          if (row.kind === 'action') size.value += row.body.length
          if (row.kind === 'failed' || row.kind === 'cancelled') return finish()
          if (row.kind === 'result') {
            try {
              const result = JSON.parse(row.body)
              if (required.every((k) => typeof result[k] === 'string')) return finish(result)
            } catch {}
            return finish()
          }
        }
      },
      () => finish(),
    )
  } catch {
    finish()
  }
}
function show() {
  open.value = true
  prompt.value = ''
  preview.value = undefined
  failed.value = false
}
function apply() {
  const result = preview.value
  if (!result) return
  emit(
    'apply',
    Object.fromEntries(
      fields.value
        .filter((f) => Object.hasOwn(result, f.name))
        .map((f) => [f.name, result[f.name]]),
    ),
  )
  open.value = false
}
</script>
<template>
  <UButton
    v-if="fields.length"
    type="button"
    class="justify-self-start"
    variant="soft"
    icon="i-lucide-sparkles"
    @click="show">
    {{ tr('AI 填写', 'Fill with AI') }}
  </UButton>
  <UModal
    v-model:open="open"
    :title="tr('AI 填写', 'Fill with AI')"
    :close="false"
    :dismissible="!busy"
    :description="
      tr(
        '仅发送提示和字段定义。应用后仍需保存。',
        'Only the prompt and field definitions are sent. Save after applying.',
      )
    ">
    <template #body>
      <div class="grid gap-4">
        <label class="control">
          {{ tr('生成提示', 'Prompt') }}
          <textarea v-model="prompt" rows="3" :disabled="busy" @input="preview = undefined" />
        </label>
        <p v-if="busy" role="status">
          {{ tr('正在生成', 'Generating') }} · {{ size }} {{ tr('字符', 'characters') }}
        </p>
        <p v-if="failed" role="alert" class="warning">
          {{
            tr('无法确认生成结果，请稍后重试。', 'Could not confirm the result. Try again later.')
          }}
        </p>
        <dl v-if="preview" class="grid gap-2">
          <div v-for="field in fields" :key="field.name">
            <dt class="text-muted">{{ label(field) }}</dt>
            <dd class="whitespace-pre-wrap break-words">{{ preview[field.name] }}</dd>
          </div>
        </dl>
      </div>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton v-if="busy" variant="ghost" @click="stop">
          {{ tr('停止生成', 'Stop generating') }}
        </UButton>
        <template v-else>
          <UButton variant="ghost" @click="open = false">{{ tr('取消', 'Cancel') }}</UButton>
          <UButton
            :disabled="!prompt.trim()"
            :variant="preview ? 'outline' : 'solid'"
            @click="generate">
            {{ preview ? tr('重新生成', 'Regenerate') : tr('生成', 'Generate') }}
          </UButton>
          <UButton v-if="preview" @click="apply">{{ tr('应用到表单', 'Apply to form') }}</UButton>
        </template>
      </div>
    </template>
  </UModal>
</template>
