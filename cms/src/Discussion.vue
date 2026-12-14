<script setup lang="ts">
import { ref, onUnmounted } from 'vue'
import { request, change, watchRows, type Collection, type Field, type Row } from './api'
import { tr, label, message } from './locale'
const { c, parent, id } = defineProps<{ c: Collection; parent: Field; id: string }>()
const owner = c.fields.find((f) => f.control === 'owner')!
const rows = ref<Row[]>([]),
  user = ref(''),
  text = ref(''),
  editing = ref<Row>(),
  loading = ref(false),
  error = ref(''),
  visible = ref(false)
let stop: (() => void) | undefined
onUnmounted(() => {
  visible.value = false
  stop?.()
})
async function toggle() {
  visible.value = !visible.value
  if (!visible.value) {
    stop?.()
    return
  }
  error.value = ''
  try {
    const data = await request('{currentAccount}')
    if (!visible.value) return
    user.value = data.currentAccount
    stop?.()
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
      { where: { [parent.name]: { eq: id } } },
      (data) => (rows.value = data),
      () => (error.value = message(Error('connection'))),
    )
  } catch (e) {
    error.value = message(e)
  }
}
function edit(row?: Row) {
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
    <UButton variant="soft" icon="i-lucide-message-circle" @click="toggle">{{ label(c) }}</UButton>
    <div v-if="visible" class="grid gap-3 mt-3">
      <p v-if="error" role="alert">{{ error }}</p>
      <template v-if="c.canCreate">
        <textarea
          v-model="text"
          :aria-label="tr('评论内容', 'Comment')"
          rows="2"
          maxlength="1000"
          @keydown.ctrl.enter.prevent="text.trim() && save()" />
        <div class="line justify-end">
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
        <p class="whitespace-pre-wrap break-words">{{ r[c.display] }}</p>
      </div>
    </div>
  </section>
</template>
