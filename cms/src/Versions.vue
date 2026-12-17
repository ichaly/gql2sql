<script setup lang="ts">
import { ref } from 'vue'
import { request, revisionPage, type Collection, type Field, type Row } from './api'
import { label, tr, message } from './locale'
const { c, parent, id, disabled, editable, current } = defineProps<{
  c: Collection
  parent: Field
  id: string
  disabled: boolean
  editable: boolean
  current: Row
}>()
const emit = defineEmits<{ promoted: [] }>()
const rows = ref<Row[]>([]),
  name = ref(''),
  visible = ref(false),
  more = ref(false),
  pending = ref(false),
  error = ref('')
const canWrite = c.fields.some((f) => f.writable)
async function run(op: 'load' | 'more' | 'fork' | 'promote', v?: Row) {
  pending.value = true
  error.value = ''
  try {
    if (op === 'promote' && v) {
      await request(
        'mutation Promote($id:ID!,$title:String!,$body:String){promoteVersion(id:$id,title:$title,body:$body)}',
        { id: v[c.key], title: v.title, body: v.body },
      )
      emit('promoted')
      return
    }
    if (op === 'fork') {
      await request('mutation Fork($id:ID!,$name:String!){forkVersion(id:$id,name:$name)}', {
        id,
        name: name.value,
      })
      name.value = ''
    }
    const page = await revisionPage(
      c,
      ['title', 'body', 'baseTitle', 'baseBody'],
      { [parent.name]: { eq: id } },
      op === 'more' ? rows.value.at(-1)?.cursor : undefined,
    )
    if (op === 'more') rows.value.push(...page.rows)
    else rows.value = page.rows
    more.value = page.more
    visible.value = true
  } catch (e) {
    error.value = message(e)
  } finally {
    pending.value = false
  }
}
</script>
<template>
  <section>
    <UButton
      icon="i-lucide-git-branch"
      variant="soft"
      :disabled="disabled"
      :loading="pending"
      @click="visible ? (visible = false) : run('load')">
      {{ label(c) }}
    </UButton>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="visible && !disabled" class="grid gap-2 mt-3">
      <div v-if="canWrite" class="line">
        <input
          v-model.trim="name"
          :aria-label="tr('版本名称', 'Version name')"
          maxlength="80"
          @keydown.enter.prevent="name && run('fork')" />
        <UButton :disabled="pending || !name" @click="run('fork')">
          {{ tr('创建版本', 'Create version') }}
        </UButton>
      </div>
      <details v-for="r in rows" :key="r[c.key]" class="border-b border-muted py-2">
        <summary class="cursor-pointer">{{ r[c.display] }}</summary>
        <p v-for="key in ['title', 'body']" :key="key" class="my-2 break-words">
          {{ current[key] ?? '—' }} → {{ r[key] ?? '—' }}
        </p>
        <div class="line">
          <RouterLink class="text-primary" :to="'/' + c.name + '/' + encodeURIComponent(r[c.key])">
            {{ canWrite ? tr('编辑版本', 'Edit version') : tr('查看版本', 'View version') }}
          </RouterLink>
          <template v-if="canWrite && editable">
            <small v-if="current.title !== r.baseTitle || current.body !== r.baseBody">
              {{ tr('原文已修改，请重新创建版本。', 'Source changed. Create a new version.') }}
            </small>
            <UButton v-else :disabled="pending" @click="run('promote', r)">
              {{ tr('合并到草稿', 'Promote to draft') }}
            </UButton>
          </template>
        </div>
      </details>
      <UButton v-if="more" variant="ghost" :disabled="pending" @click="run('more')">
        {{ tr('加载更早版本', 'Load older revisions') }}
      </UButton>
    </div>
  </section>
</template>
