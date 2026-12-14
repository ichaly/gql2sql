import { ref, watch } from 'vue'
export const english = ref(localStorage.cmsLanguage === 'en')
export function tr(zh: string, en: string) {
  return english.value ? en : zh
}
export function label(item: { name: string; en: string; zh: string }) {
  return tr(item.zh, item.en) || item.name
}
export function display(v: unknown) {
  const value = String(v ?? '')
  const text: Record<string, string> = {
    published: '已发布',
    draft: '草稿',
    true: '是',
    false: '否',
    INSERT: '新增',
    DELETE: '删除',
    UPDATE: '修改',
  }
  return english.value ? value : text[value] || value
}
export function message(e: unknown) {
  const code = e instanceof Error ? e.message : ''
  if (code === 'stale')
    return tr(
      '记录已改变或不可用，请刷新后重试。',
      'Record changed or unavailable. Refresh and retry.',
    )
  if (code === 'access denied') return tr('无权执行此操作。', 'Permission denied.')
  if (code === 'connection') return tr('连接失败，请检查服务。', 'Cannot connect to the service.')
  if (code === '401') return tr('请输入有效的访问令牌。', 'Enter a valid access token.')
  if (code === 'image')
    return tr(
      '请选择小于 500 KB 的 PNG、JPEG 或 WebP 图片。',
      'Choose a PNG, JPEG or WebP under 500 KB.',
    )
  if (code === 'json') return tr('请检查 JSON 格式。', 'Check the JSON syntax.')
  if (code === 'csv')
    return tr('请检查 CSV 列名、必填值和主键。', 'Check CSV headers, required values and keys.')
  return tr('操作未完成，请检查数据和权限。', 'Operation failed. Check the data and permissions.')
}
watch(
  english,
  (v) => {
    document.documentElement.lang = v ? 'en' : 'zh-CN'
    localStorage.cmsLanguage = v ? 'en' : 'zh'
    document.title = tr('内容工作台', 'Content studio') + ' · gql2sql'
  },
  { immediate: true },
)
