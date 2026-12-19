<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { request, type Collection, type Row } from './api'
import { message, tr } from './locale'
import { download, maxFileBytes } from './upload'

const { c, row, token } = defineProps<{ c: Collection; row: Row; token?: string }>()
const field = (control: string) => c.fields.find((f) => f.control === control)?.name
const filename = field('downloadName'),
  thumbnail = field('thumbnail')
const progress = ref<number>(),
  error = ref('')
let active: AbortController | undefined
function cancel() {
  active?.abort()
  active = undefined
  progress.value = undefined
  error.value = ''
}
watch([() => row[c.key], () => c.chunkVersion && row[c.chunkVersion], () => token], cancel, {
  flush: 'sync',
})
onBeforeUnmount(cancel)

async function read() {
  if (active || !c.chunkVersion) return
  const id = row[c.key],
    version = row[c.chunkVersion]
  const auth = token ?? sessionStorage.cmsToken
  const controller = (active = new AbortController())
  const { signal } = controller
  progress.value = 0
  error.value = ''
  try {
    const hash = await (await import('hash-wasm')).createSHA256()
    const parts: Blob[] = []
    let offset = 0,
      total = 0,
      type = ''
    do {
      signal.throwIfAborted()
      const { assetChunk: part } = await request(
        'query AssetChunk($id:ID!,$version:String!,$offset:Int!){assetChunk(id:$id,version:$version,offset:$offset){data mimeType size nextOffset}}',
        { id, version, offset },
        signal,
        auth,
      )
      signal.throwIfAborted()
      if (!part) throw Error('stale')
      const { data, mimeType, size, nextOffset } = part
      if (!offset) {
        total = size
        type = mimeType
        hash.update('data:' + type + ';base64,')
      }
      if (
        size !== total ||
        size > maxFileBytes ||
        type !== mimeType ||
        nextOffset <= offset ||
        nextOffset > size
      )
        throw Error()
      const raw = atob(data)
      if (raw.length !== nextOffset - offset) throw Error()
      hash.update(data)
      const bytes = new Uint8Array(raw.length)
      for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
      parts.push(new Blob([bytes]))
      offset = nextOffset
      progress.value = Math.floor((offset * 100) / total)
    } while (offset < total)
    if (hash.digest() !== version) throw Error()
    return new Blob(parts, { type })
  } catch (e) {
    if (!signal.aborted)
      error.value =
        e instanceof Error && e.message === 'stale'
          ? message(e)
          : tr('读取文件失败，请重试。', 'Could not read the file. Try again.')
  } finally {
    if (active === controller) {
      active = undefined
      progress.value = undefined
    }
  }
}
async function save() {
  const name = (filename && row[filename]) || String(row[c.display])
  const blob = await read()
  if (blob) download(blob, name)
}
defineExpose({ read })
</script>
<template>
  <div v-if="progress != null" class="line" role="status">
    <progress
      class="grow accent-primary"
      :value="progress"
      max="100"
      :aria-label="tr('读取进度', 'Read progress')" />
    <span>{{ progress }}%</span>
    <UButton color="neutral" variant="ghost" @click="cancel">
      {{ tr('取消读取', 'Cancel read') }}
    </UButton>
  </div>
  <a v-else href="#" class="text-primary" @click.prevent="save">
    {{
      thumbnail && row[thumbnail]
        ? tr('下载原图', 'Download original')
        : tr('下载文件', 'Download file')
    }}
  </a>
  <p v-if="error" role="alert" class="warning">{{ error }}</p>
</template>
