import type { Config } from './api'

// 旧配置允许同时指定表清单和整表排除项，排除优先。
export function tableScope(doc: Config, names: string[]) {
  const { tables } = doc
  const specified = Array.isArray(tables)
  const excluded = new Set(doc.exclude?.filter((key) => !key.includes('.')))
  const included = new Set(tables)
  const hidden = names.filter((name) => excluded.has(name) || (specified && !included.has(name)))
  const selected = specified
    ? tables.filter((name) => !excluded.has(name))
    : [...excluded]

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
    hidden,
    update: (values: string[]) => patch(specified, values),
    switchMode(useList: boolean) {
      if (useList === specified) return {}
      return useList ? patch(true, names.filter((name) => !excluded.has(name))) : patch(false, hidden)
    },
  }
}
