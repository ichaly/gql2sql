<script setup lang="ts">
import { ref, watch, onUnmounted, computed, defineAsyncComponent, nextTick } from 'vue'
import { listChoices, type ChoicePage } from './data'
import RelationInput from './RelationInput.vue'
import { chatFiles, request, type Row, type Collection } from './api'
import { tr } from './locale'
import { cancelRun, followRun } from './generation'
import AiContext from './AiContext.vue'
const { collections } = defineProps<{ collections: Collection[] }>()
const media = computed(() =>
  chatFiles.value && collections.find((c) =>
    c.name === 'assets' && ['fileData', 'fileVersion', 'mimeType', c.display].every((key) =>
      c.fields.some((f) => f.name === key && f.readable),
    ),
  ),
)
const files = ref<ChoicePage>()
const attachments = ref(new Map<string, { version: string; token?: string }>())
const upload = ref<AbortController>()
function togglePDF(id: string, row: Row) {
  if (!attachments.value.delete(id)) attachments.value.set(id, { version: row.fileVersion })
}
async function choosePDF() {
  if (loading.value || !media.value) return
  const ticket = version
  const target = media.value
  const where = { mimeType: { eq: 'application/pdf' } }
  const owner = target.fields.find((f) => f.name === 'fileVersion')
  loading.value = true
  try {
    const rows = await listChoices(target, where, undefined, undefined, owner)
    if (ticket === version) files.value = { target, rows, where, owner }
  } catch {
    if (ticket === version) failed.value = true
  } finally {
    if (ticket === version) loading.value = false
  }
}
const context = ref<Row>()
const MarkdownText = defineAsyncComponent(() => import('./MarkdownText.vue'))
const open = ref(false),
  loading = ref(false),
  failed = ref(false),
  confirming = ref(false)
const pending = ref<Row[]>([])
const threads = ref<Row[]>([]),
  messages = ref<Row[]>([])
const prompt = ref(''),
  partial = ref(''),
  selected = ref(''),
  active = ref('')
const stockTool = ref('disabled')
const question = ref<{ cursor: string; body: string }>()
const end = ref<HTMLElement>()
const more = computed(() => messages.value[0]?.turn > 1)
let close: (() => void) | undefined
let version = 0
function clear() {
  version++
  close?.()
  close = undefined
  active.value = partial.value = ''
  question.value = undefined
  context.value = undefined
  upload.value?.abort()
  upload.value = files.value = undefined
  attachments.value.clear()
  pending.value = []
  stockTool.value = 'disabled'
  confirming.value = failed.value = false
}
onUnmounted(clear)
const unavailable = ref(false)
let requested = ''
defineExpose({
  review(run: string) {
    requested = run
    open.value = true
  },
})
watch(open, (value) => {
  if (value) {
    void load(selected.value, requested)
    requested = ''
  } else clear()
})
async function bottom() {
  await nextTick()
  end.value?.scrollIntoView({ block: 'nearest' })
}
const history = `query History($id:ID!,$before:Int){aiMessages(threadId:$id,before:$before,limit:20){role body status runId turn}}`
async function load(id: string, run = '') {
  clear()
  unavailable.value = false
  const ticket = version
  loading.value = true
  messages.value = []
  try {
    const { aiThreads } = await request('{aiThreads{id title activeRunId}}')
    if (ticket !== version) return
    threads.value = aiThreads
    const thread = threads.value.find((t) => run ? t.activeRunId === run : t.id === id)
    if (selected.value !== (thread?.id ?? '')) prompt.value = ''
    selected.value = thread?.id ?? ''
    if (run && !thread) {
      unavailable.value = true
      return
    }
    if (!thread) {
      if (threads.value.some((t) => t.activeRunId)) {
        const { aiPendingTools } = await request('{aiPendingTools(limit:3){runId}}')
        if (ticket === version) {
          const ids = new Set(aiPendingTools.map((item: Row) => item.runId))
          pending.value = threads.value.filter((t) => ids.has(t.activeRunId))
        }
      }
      return
    }
    id = thread.id
    const { aiMessages } = await request(history, { id })
    if (ticket !== version) return
    messages.value = aiMessages
    void bottom()
    if (thread.activeRunId) {
      active.value = thread.activeRunId
      close = followRun(
        active.value,
        (text, pending) => {
          question.value = pending
          partial.value = text
          void bottom()
        },
        (_, lost) => {
          if (version !== ticket) return
          if (lost) failed.value = true
          else void load(id)
        },
      )
    }
  } catch {
    if (ticket === version) failed.value = true
  } finally {
    if (ticket === version) loading.value = false
  }
}
async function act(action: 'send' | 'older' | 'remove' | 'cancel' | 'allow' | 'deny') {
  if (loading.value) return
  const id = selected.value,
    ticket = version
  loading.value = true
  failed.value = false
  try {
    if (action === 'allow' || action === 'deny') {
      const current = question.value
      if (!current) return
      await request(
        `mutation Review($run:ID!,$cursor:String!,$allow:Boolean!){reviewAiTool(runId:$run,cursor:$cursor,allow:$allow){runId}}`,
        { run: active.value, cursor: current.cursor, allow: action === 'allow' },
      )
      if (question.value === current) question.value = undefined
      return
    }
    if (action === 'older') {
      const data = await request(history, { id, before: messages.value[0]!.turn })
      if (ticket === version) messages.value.unshift(...data.aiMessages)
      return
    }
    if (action === 'cancel') {
      await cancelRun(active.value)
      return
    }
    if (action === 'remove') {
      await request('mutation Remove($id:ID!){deleteAiThread(threadId:$id){threadId}}', { id })
      if (ticket === version) await load('')
      return
    }
    const refs: string[] = []
    if (attachments.value.size) {
      upload.value = new AbortController()
      for (const [asset, pdf] of attachments.value) {
        if (!pdf.token) {
          const { aiFileUpload } = await request(
            'mutation Upload($asset:ID!,$version:String!){aiFileUpload(asset:$asset,version:$version){id}}',
            { asset, version: pdf.version },
            upload.value.signal,
          )
          if (ticket !== version) return
          pdf.token = aiFileUpload.id
        }
        refs.push(pdf.token!)
      }
      upload.value = undefined
    }
    const { aiChat } = await request(
      `mutation Chat($id:ID,$prompt:String!,$tool:AiToolApproval!,$context:AiContext${refs.length ? ',$files:[ID!]!' : ''}){aiChat(threadId:$id,prompt:$prompt,stockTool:$tool,context:$context${refs.length ? ',files:$files' : ''}){threadId runId}}`,
      { id: id || undefined, prompt: prompt.value, tool: stockTool.value, context: context.value, files: refs.length ? refs : undefined },
    )
    if (ticket !== version) return
    prompt.value = ''
    await load(aiChat.threadId)
  } catch {
    if (ticket === version) failed.value = true
  } finally {
    if (ticket === version) loading.value = false
  }
}
</script>

<template>
  <UButton
    variant="ghost"
    color="neutral"
    icon="i-lucide-sparkles"
    :aria-label="tr('AI 助手', 'AI assistant')"
    @click="open = true" />
  <USlideover
    v-model:open="open"
    :title="tr('AI 助手', 'AI assistant')"
    :description="
      tr(
        '对话仅自己可见。消息和最近 20 轮成功问答将发送给模型。',
        'Private to you. Your prompt and the last 20 completed turns are sent to the model.',
      )
    ">
    <template #body>
      <div class="flex items-center gap-2">
        <select
          class="min-w-0 grow rounded-md border border-default p-2"
          :value="selected"
          :disabled="loading"
          :aria-label="tr('选择对话', 'Choose conversation')"
          @change="load(($event.target as HTMLSelectElement).value)">
          <option value="">{{ tr('新对话', 'New conversation') }}</option>
          <option v-for="item in threads" :key="item.id" :value="item.id">{{ item.title }}</option>
        </select>
        <UButton
          v-if="selected"
          icon="i-lucide-trash-2"
          variant="ghost"
          color="error"
          :aria-label="tr('删除对话', 'Delete conversation')"
          :disabled="!!active || loading"
          @click="confirming = true" />
      </div>
      <UButton
        v-for="item in pending"
        :key="item.id"
        class="mt-2 max-w-full"
        variant="soft"
        color="warning"
        icon="i-lucide-clock"
        :disabled="loading"
        @click="load(item.id)">
        <span class="truncate">{{ tr('待确认', 'Awaiting approval') }} · {{ item.title }}</span>
      </UButton>
      <div v-if="confirming" class="mt-3 grid gap-2 rounded-md bg-muted p-3">
        <p>{{ tr('确认删除这段对话和全部回复？', 'Delete this conversation and all replies?') }}</p>
        <div class="flex justify-end gap-2">
          <UButton variant="ghost" @click="confirming = false">{{ tr('取消', 'Cancel') }}</UButton>
          <UButton color="error" :loading="loading" @click="act('remove')">
            {{ tr('确认删除', 'Confirm deletion') }}
          </UButton>
        </div>
      </div>
      <p v-if="unavailable" role="status" class="my-3">
        {{ tr('此审批已结束或不可用。', 'This approval has ended or is unavailable.') }}
      </p>
      <div v-if="failed" role="alert" class="my-3">
        {{
          upload
            ? tr('附件上传失败，请重试。', 'Attachment upload failed. Try again.')
            : tr('对话操作未完成，请刷新。', 'Could not complete the action. Refresh the conversation.')
        }}
        <UButton variant="link" @click="load(selected)">{{ tr('刷新', 'Refresh') }}</UButton>
      </div>
      <p v-if="!selected && threads.length >= 3" class="mt-4 text-muted">
        {{
          tr(
            '最多保留三个对话，请选择或删除已有对话。',
            'Choose or delete one of your three conversations.',
          )
        }}
      </p>
      <UButton v-if="more" variant="link" :disabled="loading" @click="act('older')">
        {{ tr('更早的消息', 'Earlier messages') }}
      </UButton>
      <div class="mt-5 grid gap-5 break-words">
        <template v-for="message in messages" :key="message.runId + message.role">
          <p
            v-if="message.role === 'user'"
            class="max-w-[90%] justify-self-end whitespace-pre-wrap rounded-xl bg-muted px-4 py-2">
            {{ message.body }}
          </p>
          <MarkdownText v-else-if="message.status === 'result'" :text="message.body" />
          <p v-else class="text-muted">
            {{
              message.status === 'cancelled'
                ? tr('已停止生成', 'Stopped')
                : tr('生成失败', 'Generation failed')
            }}
          </p>
        </template>
        <p v-if="active" role="status" class="whitespace-pre-wrap">
          {{ partial || tr('正在回复…', 'Responding…') }}
        </p>
      </div>
      <div ref="end" />
    </template>
    <template #footer>
      <form class="grid w-full gap-2" @submit.prevent="act('send')">
        <div v-if="question" class="grid gap-2 rounded-md bg-muted p-3">
          <p>
            {{
              tr(
                '允许查询以下商品的库存并把结果发送给模型？',
                'Look up stock for this product and send the result to the model?',
              )
            }}
          </p>
          <code class="break-all">{{ question.body }}</code>
          <div class="flex justify-end gap-2">
            <UButton variant="ghost" :disabled="loading" @click="act('deny')">
              {{ tr('拒绝', 'Deny') }}
            </UButton>
            <UButton :disabled="loading" @click="act('allow')">
              {{ tr('允许一次', 'Allow once') }}
            </UButton>
          </div>
        </div>
        <fieldset v-if="media && !active" :disabled="loading" class="text-sm">
          <UButton v-if="!files" type="button" variant="ghost" icon="i-lucide-paperclip" @click="choosePDF">
            {{ tr('附上媒体库 PDF', 'Attach a PDF from media') }}
          </UButton>
          <RelationInput
            v-else
            :page="files"
            :title="tr('发送时将原件上传至 OpenAI', 'Upload originals to OpenAI when sending') + ' (' + attachments.size + '/10)'"
            multiple
            :max="10"
            :model-value="[...attachments.keys()]"
            @toggle="togglePDF" />
        </fieldset>
        <AiContext v-if="!active" :key="selected" v-model="context" :collections="collections" />
        <label v-if="!active" class="flex items-center justify-between gap-2 text-sm">
          {{ tr('本次向模型提供库存', 'Share stock for this prompt') }}
          <select
            v-model="stockTool"
            :disabled="loading"
            class="rounded-md border border-default p-1">
            <option value="disabled">{{ tr('禁用', 'Disabled') }}</option>
            <option value="ask">{{ tr('每次询问', 'Ask every time') }}</option>
            <option value="always">{{ tr('本轮自动允许', 'Allow for this turn') }}</option>
          </select>
        </label>
        <textarea
          v-model="prompt"
          class="w-full resize-y rounded-lg border border-default p-3"
          :placeholder="tr('输入消息', 'Message')"
          rows="3"
          :disabled="loading || !!active || confirming" />
        <div class="flex justify-end">
          <UButton
            v-if="active"
            color="neutral"
            variant="outline"
            icon="i-lucide-square"
            :disabled="loading"
            @click="act('cancel')">
            {{ tr('停止生成', 'Stop generating') }}
          </UButton>
          <UButton
            v-else
            type="submit"
            :loading="loading"
            icon="i-lucide-arrow-up"
            :disabled="!prompt.trim() || confirming || (!selected && threads.length >= 3)">
            {{ tr('发送', 'Send') }}
          </UButton>
        </div>
      </form>
    </template>
  </USlideover>
</template>
