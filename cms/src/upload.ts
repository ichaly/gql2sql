import { onUnmounted, ref, watchEffect } from 'vue'
import { request, change, type Collection, type Row } from './api'

export function download(source: Blob | string, filename: string) {
  const link = document.createElement('a')
  link.href = typeof source === 'string' ? source : URL.createObjectURL(source)
  link.download = filename
  link.click()
  if (source instanceof Blob) setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
export const isImage = (src?: string | Blob) =>
  src instanceof Blob
    ? /^image\/(png|jpeg|webp)$/.test(src.type)
    : /^data:image\/(png|jpeg|webp);base64,/.test(src ?? '')

export function useImageURL(source: () => string | Blob | undefined) {
  const url = ref('')
  watchEffect((cleanup) => {
    const value = source()
    if (value instanceof Blob && isImage(value)) {
      const path = URL.createObjectURL(value)
      cleanup(() => URL.revokeObjectURL(path))
      url.value = path
    } else url.value = typeof value === 'string' && isImage(value) ? value : ''
  })
  return url
}
export const fileTitle = (name: string) => name.replace(/\.[^.]+$/, '') || name
export const maxFileMiB = 50
export const maxFileBytes = maxFileMiB * 1024 * 1024
// The resume key is needed before the first request. Stream the digest, then
// encode only the requested slices, including when resuming a queued file.
async function checksum(blob: Blob, signal: AbortSignal) {
  const { createSHA256 } = await import('hash-wasm')
  const hash = await createSHA256()
  const reader = blob.stream().getReader()
  try {
    while (true) {
      signal.throwIfAborted()
      const { value, done } = await reader.read()
      if (done) return hash.digest()
      hash.update(value)
    }
  } finally {
    await reader.cancel()
  }
}
function encodePart(blob: Blob) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result).split(',')[1])
    reader.onerror = () => reject(Error('file'))
    reader.readAsDataURL(blob)
  })
}

// Re-selecting identical bytes resumes even after the browser has lost a response or reloaded.
export function useUpload(c: Collection) {
  const key = c.uploadId
  const prefix = 'cms:' + c.name + ':receipt:'
  const receipt = ref<{ id: string; checking: boolean; row?: Row; failed?: boolean }>()
  async function lookup(id: string) {
    const token = sessionStorage.cmsToken
    const { rows } = await request(
      `query UploadReceipt($where:${c.args.where}!){rows:${c.name}(where:$where,limit:1){${c.key} ${c.display}}}`,
      { where: { [key!]: { eq: id } } },
    )
    if (token !== sessionStorage.cmsToken) throw Error('401')
    return rows[0] as Row | undefined
  }
  // Only the request UUID survives a reload. Logout clears all cms: keys.
  async function recover() {
    if (!key || receipt.value?.checking) return
    const stored = Object.keys(sessionStorage).find((k) => k.startsWith(prefix))
    if (!stored) return
    const id = stored.slice(prefix.length)
    receipt.value = { id, checking: true }
    try {
      const row = await lookup(id)
      receipt.value = { id, checking: false, row }
    } catch {
      receipt.value = { id, checking: false, failed: true }
    }
  }
  function dismiss() {
    if (!receipt.value || receipt.value.checking) return
    sessionStorage.removeItem(prefix + receipt.value.id)
    receipt.value = undefined
    void recover()
  }
  // Identity follows a form or queue entry, never the bytes. An intentional copy is a new save.
  const pending = new WeakMap<object, { id: string; data: Row }>()
  async function create(entry: object, values: Row, field: string) {
    const previous = pending.get(entry)
    if (previous && key) {
      if (await lookup(previous.id)) {
        sessionStorage.removeItem(prefix + previous.id)
        if (
          values[field] !== previous.data[field] ||
          JSON.stringify({ ...values, [field]: null }) !==
            JSON.stringify({ ...previous.data, [field]: null })
        )
          throw Error('stale')
        pending.delete(entry)
        return
      }
    }
    const data = { ...values, [field]: await stage(values[field]) }
    const id = key && (previous?.id ?? crypto.randomUUID())
    if (key && id) {
      sessionStorage.setItem(prefix + id, '1')
      pending.set(entry, { id, data: values })
      data[key] = id
    }
    try {
      await change(c, 'insert', data)
      if (id) sessionStorage.removeItem(prefix + id)
      pending.delete(entry)
    } catch (e) {
      if (
        key &&
        (e instanceof TypeError ||
          e instanceof SyntaxError ||
          (e instanceof Error && e.message === 'connection'))
      )
        throw Error('receipt')
      if (id) sessionStorage.removeItem(prefix + id)
      throw e
    }
  }

  const progress = ref<number>()
  let active: AbortController | undefined
  onUnmounted(() => active?.abort())

  async function stage(url: string | Blob, previous: number | null = 0) {
    const token = sessionStorage.cmsToken
    const controller = (active = new AbortController())
    const { signal } = controller
    const remote = typeof url === 'string'
    let sha256 = '',
      size = 0
    try {
      progress.value = 0
      if (remote) {
        const { importFile } = await request(
          'mutation ImportFile($url:String!){importFile(url:$url){sha256 size}}',
          { url },
          signal,
          token,
        )
        sha256 = importFile.sha256
        size = importFile.size
      } else {
        size = url.size
        if (!size || size > maxFileBytes) throw Error('file')
        sha256 = await checksum(url, signal)
      }
      const { uploadStatus } = await request(
        'query Upload($sha256:String!){uploadStatus(sha256:$sha256){offset chunkSize maxSize usedBytes limitBytes}}',
        { sha256 },
        signal,
        token,
      )
      const { chunkSize, maxSize } = uploadStatus
      if (size > maxSize) throw Error('file')
      if (previous !== null && size - previous + uploadStatus.usedBytes > uploadStatus.limitBytes)
        throw Error('quota')
      let offset = uploadStatus.offset
      if (remote && offset !== size) throw Error('importFile')
      while (!remote && offset < size) {
        progress.value = Math.floor((100 * offset) / size)
        const end = Math.min(offset + chunkSize, size)
        const part = await encodePart(url.slice(offset, end))
        const { uploadChunk } = await request(
          'mutation Chunk($sha256:String!,$size:Int!,$offset:Int!,$data:String!){uploadChunk(sha256:$sha256,size:$size,offset:$offset,data:$data)}',
          { sha256, size, offset, data: part },
          signal,
          token,
        )
        if (uploadChunk !== end) throw Error('upload')
        offset = end
      }
      signal.throwIfAborted()
      if (token !== sessionStorage.cmsToken) throw Error('401')
      return sha256
    } catch (e) {
      if (signal.reason === 'cancel' && token === sessionStorage.cmsToken) {
        if (sha256)
          await request(
            'mutation Cancel($sha256:String!){cancelUpload(sha256:$sha256)}',
            { sha256 },
            undefined,
            token,
          )
        throw Error('cancelled')
      }
      if (remote && e instanceof Error && !['401', 'quota', 'access denied'].includes(e.message))
        throw Error('importFile')
      if (e instanceof TypeError || (e instanceof Error && e.message === 'connection'))
        throw Error('upload')
      throw e
    } finally {
      active = undefined
      progress.value = undefined
    }
  }
  return {
    create,
    receipt,
    recover,
    dismiss,
    stage,
    progress,
    cancelUpload: () => active?.abort('cancel'),
  }
}
