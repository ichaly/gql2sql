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
    cover: '裁剪填满',
    contain: '等比留边',
    inside: '等比缩小',
    fill: '拉伸填满',
    paused: '暂停',
    requireBody: '检查正文非空',
    requireDate: '检查日期非空',
    notifyEditor: '通知编辑',
    notifyPublisher: '通知发布者',
    notifyReader: '通知读者',
    reader: '读者',
    editor: '编辑',
    publisher: '发布者',
    active: '正常',
    suspended: '已停用',
    private: '仅自己',
    team: '全团队',
    submitReview: '已提交审核',
    rejectReview: '审核驳回',
    publish: '已发布',
    unpublish: '已撤回',
    unread: '未读',
    read: '已读',
    published: '已发布',
    review: '待审核',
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
  if (code === 'receipt')
    return tr(
      '未收到保存确认，请重试以核对结果。',
      'Save not confirmed. Retry to check the result.',
    )
  if (code === 'connection') return tr('连接失败，请检查服务。', 'Cannot connect to the service.')
  if (code === '401') return tr('请输入有效的访问令牌。', 'Enter a valid access token.')
  if (code === 'quota')
    return tr(
      '媒体库存储空间不足，请删除文件后重试。',
      'Media storage is full. Delete files and retry.',
    )
  if (code === 'cancelled') return tr('上传已取消。', 'Upload cancelled.')
  if (code === 'importFile')
    return tr(
      '导入失败，请检查网址、允许的来源和文件大小。',
      'Import failed. Check the URL, allowed origins and file size.',
    )
  if (code === 'upload')
    return tr('上传中断，重新保存可续传。', 'Upload interrupted. Save again to resume.')
  if (code === 'variant')
    return tr('图片或预设不可用，请重新打开。', 'Image or preset unavailable. Reopen the item.')
  if (code === 'invalid value for file_data')
    return tr('文件校验失败，请重新选择。', 'File verification failed. Choose another file.')
  if (code === 'file')
    return tr('请选择不超过 8 MiB 的非空文件。', 'Choose a non-empty file up to 8 MiB.')
  if (code === 'image')
    return tr(
      '请选择不超过 8 MiB 的 PNG、JPEG 或 WebP 图片。',
      'Choose a PNG, JPEG or WebP up to 8 MiB.',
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
