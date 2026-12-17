import { shallowRef, watch, type Ref } from 'vue'
import { request, type Field, type Row } from './api'
import { tr } from './locale'

export const roleField = (f: Field) =>
  f.control === 'roleChoice' || f.control === 'notificationRole'

// Fetch the tenant's public role projection only while a selector is available.
export function useRoles(enabled: () => boolean, error: Ref<string>) {
  const names = shallowRef<string[]>([])
  watch(
    enabled,
    async (active, _, cleanup) => {
      names.value = []
      if (!active) return
      const controller = new AbortController()
      cleanup(() => controller.abort())
      const result: string[] = []
      let after: string | undefined
      try {
        for (;;) {
          const { roleChoices }: { roleChoices?: Row[] } = await request(
            'query RoleChoices($after:ID){roleChoices(after:$after,limit:50){id name}}',
            { after },
            controller.signal,
          )
          if (controller.signal.aborted || !roleChoices) return
          for (const row of roleChoices) result.push(row.name)
          if (roleChoices.length < 50) break
          after = roleChoices.at(-1)!.id
        }
        names.value = result
      } catch {
        if (!controller.signal.aborted)
          error.value = tr('无法加载角色，请刷新重试。', 'Could not load roles. Refresh to retry.')
      }
    },
    { immediate: true },
  )
  return names
}
