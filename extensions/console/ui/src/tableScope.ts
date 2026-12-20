import type { Config } from './api'

export function tableScope(doc: Config, names: string[]) {
  const specified = Array.isArray(doc.tables)
  const selected = doc.tables ?? doc.exclude?.filter((key) => !key.includes('.')) ?? []
  const chosen = new Set(selected)
  const other = names.filter((name) => !chosen.has(name))

  function patch(useList: boolean, values: string[]): Partial<Config> {
    const fields = (doc.exclude ?? []).filter((key) => key.includes('.'))
    return {
      tables: useList ? values : undefined,
      exclude: useList ? fields : [...fields, ...values],
    }
  }

  return {
    specified,
    selected,
    hidden: specified ? other : selected,
    update: (values: string[]) => patch(specified, values),
    switchMode(useList: boolean) {
      if (useList === specified) return {}
      return patch(useList, other)
    },
  }
}
