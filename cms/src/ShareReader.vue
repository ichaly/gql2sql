<script setup lang="ts">
import { isImage } from './upload'
import { onMounted, onUnmounted, ref } from 'vue'
import { request, watchRows, type Collection, type Row } from './api'
import { tr, label, english } from './locale'
const { id } = defineProps<{ id: string }>()
const info = ref<Row>(),
  collection = ref<Collection>(),
  record = ref<Row>(),
  password = ref(''),
  failed = ref(false),
  busy = ref(false),
  denied = ref(false)
const controller = new AbortController()
let stop: (() => void) | undefined
function unavailable() {
  record.value = undefined
  failed.value = true
}
onMounted(async () => {
  try {
    info.value = (
      await request(
        'query Info($id:ID!){shareInfo(id:$id){name protected}}',
        { id },
        controller.signal,
        '',
      )
    ).shareInfo
    if (!info.value) unavailable()
  } catch {
    unavailable()
  }
})
onUnmounted(() => {
  controller.abort()
  stop?.()
})
async function read() {
  if (busy.value) return
  busy.value = true
  denied.value = false
  try {
    const { accessShare: token } = await request(
      'mutation Read($id:ID!,$password:String){accessShare(id:$id,password:$password)}',
      { id, password: password.value },
      controller.signal,
      '',
    )
    const { cms } = await request(
      '{cms{name zh en display fields{name zh en control}}}',
      {},
      controller.signal,
      token,
    )
    if (cms.length !== 1 || controller.signal.aborted) return unavailable()
    const c: Collection = cms[0]
    collection.value = c
    const fields = c.fields.filter((f) => f.control !== 'thumbnail').map((f) => f.name)
    stop = watchRows(
      'subscription SharedItem{rows:' + c.name + '(limit:1){' + fields.join(' ') + '}}',
      {},
      (rows) => {
        if (!rows?.length) return unavailable()
        record.value = rows[0]
      },
      unavailable,
      token,
    )
  } catch {
    denied.value = true
  } finally {
    busy.value = false
    password.value = ''
  }
}
</script>
<template>
  <section class="mx-auto max-w-2xl p-6">
    <div class="line mb-8">
      <UIcon name="i-lucide-link" class="text-primary" />
      {{ tr('共享内容', 'Shared content') }}
      <UButton class="ml-auto" variant="ghost" @click="english = !english">
        {{ english ? '中文' : 'English' }}
      </UButton>
    </div>
    <p v-if="failed" role="alert">
      {{ tr('链接不可用，请联系分享人。', 'Link unavailable. Contact the sender.') }}
    </p>
    <article v-else-if="record && collection">
      <h1>{{ record[collection.display] }}</h1>
      <template v-for="field in collection.fields" :key="field.name">
        <div v-if="field.name !== collection.display && record[field.name] != null" class="mt-4">
          <h3 class="text-sm text-muted">{{ label(field) }}</h3>
          <img
            v-if="field.control === 'file' && isImage(record[field.name])"
            :src="record[field.name]"
            :alt="record[collection.display]" />
          <a
            v-else-if="field.control === 'file'"
            class="text-primary"
            :href="record[field.name]"
            :download="
              record[collection.fields.find((f) => f.control === 'downloadName')?.name || ''] ||
              record[collection.display]
            ">
            {{ tr('下载文件', 'Download file') }}
          </a>
          <p v-else class="whitespace-pre-wrap break-words">{{ record[field.name] }}</p>
        </div>
      </template>
    </article>
    <form v-else-if="info" class="grid gap-4" @submit.prevent="read">
      <h1>{{ info.name }}</h1>
      <input
        v-if="info.protected"
        v-model="password"
        type="password"
        required
        autocomplete="off"
        :placeholder="tr('分享密码', 'Share password')" />
      <p v-if="denied" role="alert">
        {{ tr('无法打开，请检查密码或链接。', 'Check the password or link.') }}
      </p>
      <UButton type="submit" :loading="busy" block>{{ tr('查看内容', 'View item') }}</UButton>
    </form>
  </section>
</template>
