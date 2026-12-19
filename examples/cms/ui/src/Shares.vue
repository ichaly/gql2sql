<script setup lang="ts">
import { ref } from 'vue'
import { request, change, type Collection, type Field, type Row } from './api'
import { condition } from './data'
import { tr, message } from './locale'
const { c, parent, id } = defineProps<{ c: Collection; parent: Field; id: string }>()
const rows = ref<Row[]>(),
  form = ref<Row>({}),
  busy = ref(false),
  error = ref(''),
  confirm = ref('')
const url = (key: string) =>
  location.origin + location.pathname + '#/~share/' + encodeURIComponent(key)
function date(value: string) {
  if (!Number(value)) return ''
  const time = new Date(Number(value) * 1000)
  return new Date(time.getTime() - time.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
const seconds = (v: string) => (v ? Math.floor(Date.parse(v) / 1000) : 0)
function edit(row?: Row) {
  form.value = {
    id: row?.id,
    name: row?.name ?? '',
    limit: Number(row?.useLimit ?? 0),
    starts: date(row?.starts),
    ends: date(row?.ends),
    password: '',
  }
  confirm.value = ''
}
async function update(op: 'load' | 'save' | 'remove', row?: Row) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (op === 'remove' && row) await change(c, 'delete', {}, condition(c, [row]))
    if (op === 'save') {
      const v = form.value
      await request(
        'mutation Share($id:ID,$collection:String!,$item:ID!,$name:String!,$password:String,$starts:Int!,$ends:Int!,$limit:Int!){saveShare(id:$id,collection:$collection,item:$item,name:$name,password:$password,starts:$starts,ends:$ends,limit:$limit)}',
        {
          ...v,
          collection: parent.target,
          item: id,
          password: v.clear ? '' : v.password || undefined,
          starts: seconds(v.starts),
          ends: seconds(v.ends),
        },
      )
    }
    edit()
    rows.value = (
      await request(
        'query Shares($where:' +
          c.args.where +
          '!){rows:' +
          c.name +
          '(where:$where,limit:200){id name starts ends useLimit uses}}',
        { where: { [parent.name]: { eq: id } } },
      )
    ).rows
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <section>
    <UButton
      icon="i-lucide-link"
      variant="soft"
      :loading="busy"
      @click="rows ? (rows = undefined) : update('load')">
      {{ tr('分享链接', 'Share links') }}
    </UButton>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="rows" class="grid gap-3 my-3" @keydown.enter.prevent>
      <div v-for="row in rows" :key="row.id">
        <div class="line">
          <strong>{{ row.name }}</strong>
          <small>{{ row.uses }} / {{ Number(row.useLimit) || '∞' }}</small>
          <UButton variant="ghost" @click="edit(row)">{{ tr('编辑链接', 'Edit link') }}</UButton>
          <UButton
            color="error"
            variant="ghost"
            @click="confirm === row.id ? update('remove', row) : (confirm = row.id)">
            {{
              confirm === row.id ? tr('确认撤销', 'Confirm revoke') : tr('撤销链接', 'Revoke link')
            }}
          </UButton>
        </div>
        <input
          readonly
          :value="url(row.id)"
          :aria-label="tr('分享地址', 'Share URL')"
          @click="($event.target as HTMLInputElement).select()" />
      </div>
      <label class="control">
        {{ tr('分享名称', 'Share name') }}
        <input v-model.trim="form.name" maxlength="100" />
      </label>
      <label class="control">
        {{ tr('分享密码', 'Share password') }}
        <input
          v-model="form.password"
          :disabled="form.clear"
          autocomplete="new-password"
          type="password"
          :placeholder="
            tr('可选，编辑时留空保留原密码', 'Optional. Leave blank to keep password.')
          " />
      </label>
      <label v-if="form.id">
        <input v-model="form.clear" type="checkbox" />
        {{ tr('移除密码', 'Remove password') }}
      </label>
      <div class="grid gap-2 sm:grid-cols-2">
        <label class="control">
          {{ tr('开始时间', 'Start') }}
          <input v-model="form.starts" type="datetime-local" />
        </label>
        <label class="control">
          {{ tr('截止时间', 'End') }}
          <input v-model="form.ends" type="datetime-local" />
        </label>
      </div>
      <label class="control">
        {{ tr('次数上限（0 为不限）', 'Visit limit (0 for unlimited)') }}
        <input v-model.number="form.limit" min="0" type="number" />
      </label>
      <div class="actions">
        <UButton v-if="form.id" variant="ghost" color="neutral" @click="edit()">
          {{ tr('取消', 'Cancel') }}
        </UButton>
        <UButton :disabled="!form.name || busy" @click="update('save')">
          {{ form.id ? tr('更新链接', 'Update link') : tr('创建链接', 'Create link') }}
        </UButton>
      </div>
    </div>
  </section>
</template>
