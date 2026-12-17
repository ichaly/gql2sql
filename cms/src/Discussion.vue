<script setup lang="ts">
import { useMentions } from './mentions'
import { ref, shallowRef, watch, useTemplateRef, nextTick } from 'vue'
import { request, change, watchRows, type Collection, type Field, type Row } from './api'
import { tr, label, message } from './locale'
import RelationInput from './RelationInput.vue'
import { listChoices, type ChoicePage } from './data'
const { c, parent, id, directory, focus } = defineProps<{
  c: Collection
  parent: Field
  id: string
  focus?: string
  directory?: Collection
}>()
const choices = shallowRef<ChoicePage>()
async function pick() {
  if (!directory || loading.value) return
  if (choices.value) {
    choices.value = undefined
    return
  }
  loading.value = true
  error.value = ''
  try {
    choices.value = { target: directory, rows: await listChoices(directory) }
  } catch (e) {
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
const input = useTemplateRef('comment')
function mention(account: string) {
  const el = input.value
  if (!account || !el) return
  const { selectionStart: start, selectionEnd: end, value } = el
  const left = start && !/\s/.test(value[start - 1]) ? ' ' : ''
  const right = /\s/.test(value[end] ?? '') ? '' : ' '
  const insert = left + '@' + account + right
  if (value.length + insert.length - (end - start) > el.maxLength) {
    error.value = tr('评论过长，请缩短后再提及。', 'Shorten your comment before adding a mention.')
    return
  }
  error.value = ''
  el.setRangeText(insert, start, end, 'end')
  text.value = el.value
  el.focus()
  choices.value = undefined
}
const owner = c.fields.find((f) => f.control === 'owner')!
const rows = ref<Row[]>([]),
  user = ref(''),
  text = ref(''),
  editing = ref<Row>(),
  loading = ref(false),
  error = ref(''),
  visible = ref(!!focus)
const renderMention = useMentions(directory, () =>
  rows.value.map((row) => row[c.display]),
)
const thread = useTemplateRef('thread')
const received = ref(false)
watch(() => focus, () => {
  visible.value = true
  edit()
})
watch([visible, () => focus], async ([open, target], _, cleanup) => {
  received.value = false
  rows.value = []
  choices.value = undefined
  if (!open) return
  error.value = ''
  const controller = new AbortController()
  let stop: (() => void) | undefined
  cleanup(() => {
    controller.abort()
    stop?.()
  })
  try {
    const data = await request('{currentAccount}', {}, controller.signal)
    if (controller.signal.aborted) return
    user.value = data.currentAccount
    stop = watchRows(
      'subscription Discussion($where:' +
        c.args.where +
        '!){rows:' +
        c.name +
        '(where:$where,limit:50,orderBy:{' +
        c.key +
        ':desc}){' +
        [c.key, owner.name, c.display].join(' ') +
        '}}',
      { where: { [parent.name]: { eq: id }, ...(target && { [c.key]: { eq: target } }) } },
      (data) => {
        if (controller.signal.aborted) return
        rows.value = data
        if (target && !data.length && editing.value) edit()
        if (target && !received.value) void nextTick(() => thread.value?.focus())
        received.value = true
      },
      () => {
        if (controller.signal.aborted) return
        rows.value = []
        received.value = false
        error.value = message(Error('connection'))
      },
    )
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  }
}, { immediate: true })
function edit(row?: Row) {
  choices.value = undefined
  editing.value = row
  text.value = row?.[c.display] ?? ''
}
async function save(remove?: Row) {
  error.value = ''
  loading.value = true
  try {
    const row = remove || editing.value
    const patch = { [c.display]: text.value.trim() }
    if (row)
      await change(c, remove ? 'delete' : 'update', patch, {
        [c.key]: { eq: row[c.key] },
        [c.display]: { eq: row[c.display] },
      })
    else await change(c, 'insert', { ...patch, [parent.name]: id })
    edit()
  } catch (e) {
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
</script>
<template>
  <section>
    <UButton variant="soft" icon="i-lucide-message-circle" @click="visible = !visible">{{ label(c) }}</UButton>
    <div v-if="visible" ref="thread" tabindex="-1" class="grid gap-3 mt-3">
      <template v-if="focus">
        <RouterLink class="text-primary hover:underline" :to="{ query: {} }" replace>
          {{ tr('查看最近评论', 'View recent comments') }}
        </RouterLink>
        <p v-if="received && !rows.length" role="status">
          {{ tr('评论不可用', 'Comment unavailable') }}
        </p>
      </template>
      <p v-if="error" role="alert">{{ error }}</p>
      <template v-if="c.canCreate && (!focus || editing)">
        <textarea
          ref="comment"
          v-model="text"
          :aria-label="tr('评论内容', 'Comment')"
          rows="2"
          maxlength="4000"
          @keydown.ctrl.enter.prevent="text.trim() && save()" />
        <RelationInput
          v-if="choices"
          :page="choices"
          :title="tr('提及账号', 'Mention account')"
          @update:model-value="mention" />
        <div class="line justify-end">
          <UButton
            v-if="directory"
            variant="ghost"
            class="mr-auto"
            :disabled="loading"
            @click="pick">
            {{ tr('@ 提及', '@ Mention') }}
          </UButton>
          <UButton variant="ghost" v-if="editing" @click="edit()">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton :loading="loading" :disabled="!text.trim()" @click="save()">
            {{ editing ? tr('更新评论', 'Update comment') : tr('发表评论', 'Post comment') }}
          </UButton>
        </div>
      </template>
      <div v-for="r in rows" :key="r[c.key]" class="border-t border-muted pt-2">
        <div class="line">
          <strong>{{ r[owner.name] }}</strong>
          <template v-if="r[owner.name] === user">
            <UButton
              v-if="c.fields.find((f) => f.name === c.display)?.writable"
              class="ml-auto"
              :aria-label="tr('编辑评论', 'Edit comment')"
              icon="i-lucide-pencil"
              variant="ghost"
              @click="edit(r)" />
            <UButton
              v-if="c.canDelete"
              color="error"
              :aria-label="tr('删除评论', 'Delete comment')"
              icon="i-lucide-trash"
              variant="ghost"
              :disabled="loading"
              @click="save(r)" />
          </template>
        </div>
        <p class="whitespace-pre-wrap break-words">{{ renderMention(r[c.display]) }}</p>
      </div>
    </div>
  </section>
</template>
