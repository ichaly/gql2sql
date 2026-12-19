import { computed, onUnmounted, shallowRef, watch, type Ref } from 'vue'
import { windowRows, type Collection, type Row } from './api'
import { message, tr } from './locale'

export function useOperations(
  c: Collection,
  all: Collection[],
  current: () => Row | undefined,
  error: Ref<string>,
) {
  const operationType = c.fields.find((f) => f.control === 'operationType')
  const extensions = operationType && all.find((item) => item.name === 'extensions')
  if (!operationType || !extensions) return computed(() => '')
  const controller = new AbortController()
  onUnmounted(() => controller.abort())
  windowRows(extensions, 'operationKey', Infinity, controller.signal)
    .then((rows) => {
      operationType.options = rows.map((row) => row.operationKey).filter(Boolean)
    })
    .catch((e) => {
      if (!controller.signal.aborted) error.value = message(e)
    })

  const keys = shallowRef(new Map<string, string>())
  watch(
    () => current()?.flowId,
    async (flow, _, cleanup) => {
      keys.value = new Map()
      if (!flow) return
      const controller = new AbortController()
      cleanup(() => controller.abort())
      try {
        const rows = await windowRows(c, 'outputKey', Infinity, controller.signal, {
          flowId: { eq: Number(flow) },
          outputKey: { isNull: false },
        })
        if (!controller.signal.aborted)
          keys.value = new Map(rows.map((row) => [row.outputKey, row[c.key]]))
      } catch (e) {
        if (!controller.signal.aborted) error.value = message(e)
      }
    },
    { immediate: true },
  )
  return computed(() => {
    const row = current()
    if (!row?.outputKey) return ''
    const owner = keys.value.get(row.outputKey)
    return owner != null && owner !== row[c.key]
      ? tr('此流程已使用该输出键。', 'This output key is already used in this flow.')
      : ''
  })
}
