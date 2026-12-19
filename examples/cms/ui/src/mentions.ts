import { shallowRef, watch } from 'vue'
import { request, type Collection } from './api'
import { tr } from './locale'

// Keep token boundaries in sync with mentionToken in the sample host.
const token = /(?<![\p{L}\p{N}_@.-])@([A-Za-z0-9_-]+)/gu

export function useMentions(directory: Collection | undefined, texts: () => string[]) {
  const names = shallowRef(new Map<string, string>())
  if (directory) {
    const { name, key, display, args, maxLimit } = directory
    const query = `query MentionNames($where:${args.where}!,$limit:Int!){
      rows:${name}(where:$where,limit:$limit){${key} ${display}}
    }`
    watch(
      () => {
        const ids = new Set<string>()
        for (const text of texts())
          for (const [, id] of text.matchAll(token)) if (id.length <= 32) ids.add(id)
        return [...ids].sort().join(',')
      },
      async (keys, _, cleanup) => {
        names.value = new Map()
        if (!keys) return
        const controller = new AbortController()
        cleanup(() => controller.abort())
        const ids = keys.split(',')
        const result = new Map<string, string>()
        try {
          for (let i = 0; i < ids.length; i += maxLimit) {
            const batch = ids.slice(i, i + maxLimit)
            const vars = { where: { [key]: { in: batch } }, limit: batch.length }
            const { rows } = await request(query, vars, controller.signal)
            if (controller.signal.aborted) return
            for (const row of rows) result.set(row[key], row[display])
          }
          names.value = result
        } catch {
          // Unavailable directory entries stay masked.
        }
      },
      { immediate: true },
    )
  }
  return (text: string) =>
    text.replace(token, (raw, id) =>
      id.length > 32 ? raw : '@' + (names.value.get(id) || tr('未知用户', 'Unknown User')),
    )
}
