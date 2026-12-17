import { ref, watch } from 'vue'
import { ChangeError } from './api'
import { maxFileMiB } from './upload'
import type { ChildRelation } from './data'
export const english = ref(localStorage.cmsLanguage === 'en')
export function tr(zh: string, en: string) {
  return english.value ? en : zh
}
export const metadataFailure = (source: string) =>
  source === 'languages'
    ? tr('内容语言更新失败，请刷新重试。', 'Could not load content languages. Refresh to retry.')
    : tr('译名更新失败，请刷新重试。', 'Could not load labels. Refresh to retry.')
export function childLabel({ target, via }: ChildRelation) {
  return via ? label(target) + ' / ' + label(via) : label(target)
}
export function label(item: { name: string; en: string; zh: string }) {
  return tr(item.zh, item.en) || item.name
}
export function display(v: unknown, control?: string) {
  const value = String(v ?? '')
  if (control === 'notificationSubject' && value === 'mention') return tr('有人在评论中提及你', 'You were mentioned in a comment')
  if (control === 'inboxStatus') {
    if (value === 'inbox') return tr('收件箱', 'Inbox')
    if (value === 'archived') return tr('已归档', 'Archived')
  }
  if (control === 'languagePriority')
    return value === 'user'
      ? tr('工作台语言优先', 'Workbench language first')
      : tr('默认语言优先', 'Default language first')
  if (control === 'appearance')
    return value === 'dark' ? tr('深色', 'Dark') : value === 'light' ? tr('浅色', 'Light') : tr('跟随系统', 'System')
  if (control === 'loginVisibility')
    return value === 'public'
      ? tr('公开站点信息、登录图片和外观', 'Publish site details, login images and appearance')
      : tr('不公开', 'Private')
  if (control === 'translationLayout')
    return value === 'split' ? tr('双栏', 'Split view') : tr('单栏', 'Single view')
  if (control === 'textDirection') {
    if (value === 'auto') return tr('自动', 'Automatic')
    if (value === 'ltr') return tr('从左到右', 'Left to right')
    if (value === 'rtl') return tr('从右到左', 'Right to left')
  }
  if (control === 'policyAction' && value === 'read') return tr('读取', 'Read')
  const text: Record<string, string> = {
    cover: '裁剪填满',
    contain: '等比留边',
    inside: '等比缩小',
    fill: '拉伸填满',
    role: '角色',
    account: '账号',
    public: '公开访问',
    custom: '自定义',
    paused: '暂停',
    requireBody: '检查正文非空',
    requireDate: '检查日期非空',
    notify: '发送通知',
    create: '新增',
    update: '修改',
    delete: '删除',
    access: '访问',
    scope: '行范围',
    required: '必填',
    minimum: '最小值',
    maximum: '最大值',
    aggregate: '计数与聚合',
    reader: '读者',
    editor: '编辑',
    publisher: '发布者',
    active: '正常',
    invited: '待激活',
    unverified: '未验证',
    suspended: '已停用',
    archived: '已归档',
    private: '仅自己',
    team: '全团队',
    manual: '手动触发',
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
export function relatedDisplay(value: string | number | boolean | null) {
  if (typeof value === 'boolean') return display(value)
  return value === null
    ? tr('（空值）', '(null)')
    : value === ''
      ? tr('（空字符串）', '(empty string)')
      : value
}
export function roleLabel(value: string) {
  return ['reader', 'editor', 'publisher', 'private', 'team'].includes(value)
    ? display(value)
    : value
}
export function message(e: unknown) {
  const text = describe(e)
  return e instanceof ChangeError ? tr('记录', 'Record') + ' #' + e.id + ' · ' + text : text
}
function describe(e: unknown) {
  const code = e instanceof Error ? e.message : ''
  if (code === 'invalid project color')
    return tr('请使用六位十六进制颜色，例如 #1246ab。', 'Enter a six-digit hex color such as #1246ab.')
  if (code.startsWith('invalid insert default for '))
    return tr(
      '新增默认值无效或冲突，请检查生效的策略。',
      'Invalid or conflicting create defaults. Check active policies.',
    )
  const validation = /^validation (required|minimum|maximum) (\w+)(?: (-?\d+))?$/.exec(code)
  if (validation) {
    const [, rule, name, limit] = validation
    const meta = e instanceof ChangeError && e.collection.fields.find((f) => f.name === name)
    const field = meta ? label(meta) : name
    if (rule === 'required') return tr(`${field} 不能为空。`, `${field} is required.`)
    return rule === 'minimum'
      ? tr(
          `${field} 的数值或字符数不能小于 ${limit}。`,
          `The value or length of ${field} must be at least ${limit}.`,
        )
      : tr(
          `${field} 的数值或字符数不能大于 ${limit}。`,
          `The value or length of ${field} must be at most ${limit}.`,
        )
  }
  if (code === 'invalid role name')
    return tr(
      '请移除角色名称中的控制字符和首尾空白。',
      'Remove control characters and leading or trailing spaces from the role name.',
    )
  if (code === 'partialMembership')
    return tr('关联记录超过 200 条，无法整体替换。', 'Cannot replace more than 200 related items.')
  if (code === 'parentPatch')
    return tr(
      '请同时修改当前记录，或取消关联编辑。',
      'Edit this record too or cancel related edits.',
    )
  if (code === 'relatedPatch')
    return tr(
      '请为每组关联编辑选择记录并填写要修改的字段。',
      'Select records and enter changes for each related group.',
    )
  if (code === 'change target unavailable' || code === 'snapshot unavailable')
    return tr(
      '记录已变更或不可用，请取消并刷新后重试。',
      'Records changed or are unavailable. Cancel and refresh before retrying.',
    )
  if (code === 'membership target unavailable' || code === 'membership parent unavailable')
    return tr('关联记录不可用，请刷新后检查。', 'Related items are unavailable. Refresh to check.')
  if (code === 'boardNames')
    return tr(
      '请填写仪表盘名称，每个名称最多 100 个字符。',
      'Enter dashboard names of up to 100 characters each.',
    )
  if (code === 'duplicateBoards')
    return tr('请移除重复的仪表盘名称。', 'Remove duplicate dashboard names.')
  if (code === 'panelWindow')
    return tr(
      '面板超过 50 个，无法对比完整布局。',
      'Cannot compare layouts with more than 50 panels.',
    )
  if (code === 'invalid panel range')
    return tr(
      '请为所选时区缩短日期范围或选择滚动天数。',
      'Choose a shorter date range or a rolling window for this time zone.',
    )
  if (code === 'invalid output key')
    return tr(
      '输出键限 64 个字母、数字或下划线，不能以数字开头。',
      'Use up to 64 letters, digits or underscores. Start with a letter or underscore.',
    )
  if (code === 'unknown operation')
    return tr('操作未注册，请重新选择。', 'Select a registered operation.')
  if (code === 'panel overlap')
    return tr(
      '面板位置重叠，请调整布局或取消后刷新。',
      'Panels overlap. Adjust the layout or cancel and refresh.',
    )
  if (code === 'membership changed')
    return tr(
      '关联记录已变更，请重新打开后再编辑。',
      'Related items changed. Reopen to edit again.',
    )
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
    return tr(`请选择不超过 ${maxFileMiB} MiB 的非空文件。`, `Choose a non-empty file up to ${maxFileMiB} MiB.`)
  if (code === 'image')
    return tr(
      `请选择不超过 ${maxFileMiB} MiB 的 PNG、JPEG 或 WebP 图片。`,
      `Choose a PNG, JPEG or WebP up to ${maxFileMiB} MiB.`,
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
    document.title = tr('内容工作台', 'Content studio') + ' · gql2sql'
  },
  { immediate: true },
)
