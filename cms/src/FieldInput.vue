<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { maxFileBytes, useImageURL } from './upload'
import { coverThumbnail, labelTargets, type Collection, type Field, type Row } from './api'
import { roleField } from './useRoles'
import { tr, display, roleLabel, label, message } from './locale'
import ConfirmationForm from './ConfirmationForm.vue'
import ArrayInput from './ArrayInput.vue'
import RelationInput from './RelationInput.vue'
import { permissionField, permissionFields, type ChoicePage } from './data'
const props = defineProps<{
  field: Field
  collections?: Collection[]
  row?: Row
  current?: Row
  choices?: ChoicePage
  required?: boolean
  invalid?: boolean
  fallback?: string
  fileImport?: boolean
  filePreview?: string
  directionField?: string | null
}>()
const writing = computed(() => {
  const language = props.field.language
  if (!language) return
  const lang = props.row?.[language.key]
  const row = language.rows.get(lang)
  if (!row) return
  const key = props.directionField === undefined ? 'direction' : props.directionField
  const dir = key && row[key]
  return { lang, dir: dir === 'ltr' || dir === 'rtl' ? dir : 'auto' }
})
const listID = useId()
const suggestions = computed(() =>
  ['translationKey', 'translationLocale'].includes(props.field.control) ? listID : undefined,
)
const labels = computed(() => labelTargets(props.collections ?? []))
const permitted = computed(() =>
  permissionField(props.field) && props.collections && props.row
    ? permissionFields(props.collections, props.field, props.row)
    : [],
)
function option(value: unknown) {
  if (props.field.control === 'flowLocation') {
    if (value === 'collection') return tr('仅列表', 'List only')
    if (value === 'item') return tr('仅详情', 'Item only')
    return tr('列表和详情', 'List and item')
  }
  if (props.field.control === 'flowSelection')
    return value === 'optional' ? tr('可不选择', 'Optional') : tr('必须选择', 'Required')
  if (props.field.control === 'languageField') {
    const field = props.collections
      ?.find((c) => c.name === 'languages')
      ?.fields.find((f) => f.name === value)
    return field ? label(field) : String(value)
  }
  if (props.field.control === 'collection' || props.field.control === 'flowTargets') {
    const collection = props.collections?.find((c) => c.name === value)
    if (collection) return label(collection)
  }
  return roleField(props.field) ? roleLabel(String(value)) : display(value, props.field.control)
}
const emit = defineEmits<{ file: [name: string] }>()
const value = defineModel<any>({
  set(v) {
    if (props.fallback && v === '' && ['Int', 'Float'].includes(props.field.type))
      return props.field.nullable ? null : undefined
    return v
  },
})
const flowTargets = computed<string[]>({
  get: () => value.value ?? ['articles'],
  set: (targets) => { value.value = targets },
})
const operationFieldVisible = computed(() => {
  if (!props.row) return true
  if (props.field.control === 'flowSelection' && props.row.location === 'item') return false
  if (['flowConfirmation', 'flowTargets', 'flowSelection', 'flowLocation'].includes(props.field.control)) return props.row.event === 'manual'
  if (['operationOptions', 'operationOutputKey'].includes(props.field.control))
    return !!props.row.kind && !['notify', 'requireBody', 'requireDate'].includes(props.row.kind)
  if (props.field.control === 'notificationRole') return props.row.kind === 'notify'
  if (props.field.control === 'flowReject') return !!props.row.kind && props.row.kind !== 'notify'
  return true
})
const grantRelation = ['grantCategory', 'grantAuthor'].includes(props.field.control)
const scopeActive = computed(() =>
  grantRelation
    ? props.collections
        ?.find((c) => c.name === props.row?.collection)
        ?.fields.some((f) => f.name === props.field.name && f.target === props.field.target)
    : props.row?.collection === 'products' && props.row.operation === 'scope',
)
const scopeAvailable = computed(() => ['products', 'comments'].includes(props.row?.collection))
const singleField = ['validationField', 'defaultField'].includes(props.field.control)
const defaultInput = ['defaultInteger', 'defaultText', 'defaultCategory'].includes(
  props.field.control,
)
const showDefault = computed(() => {
  if (!defaultInput || !props.row) return true
  const selected = props.collections
    ?.find((c) => c.name === props.row?.collection)
    ?.fields.find((f) => f.name === props.row?.fieldName)
  if (!selected) return false
  const control = selected.target
    ? 'defaultCategory'
    : selected.type === 'Int'
      ? 'defaultInteger'
      : 'defaultText'
  return props.field.control === control
})
if (props.row) {
  switch (props.field.control) {
    case 'defaultCategory':
    case 'defaultInteger':
    case 'defaultText':
      watch(showDefault, (active) => {
        if (!active) value.value = null
      })
      break
    case 'defaultField':
    case 'validationField':
    case 'grantField':
    case 'permissionField':
      watch(permitted, (fields) => {
        if (props.row?.operation === 'scope') value.value = '*'
        else if (value.value && value.value !== '*' && !fields.some((f) => f.name === value.value))
          value.value = ''
      })
      break
    case 'threshold':
      watch(
        () => props.row?.rule,
        (rule) => {
          if (rule === 'required') value.value = null
        },
      )
      break
    case 'flowLocation':
    case 'flowSelection':
    case 'flowTargets':
    case 'flowConfirmation':
    case 'operationOutputKey':
    case 'operationOptions':
    case 'notificationRole':
    case 'flowReject':
      watch(operationFieldVisible, (visible) => {
        if (!visible) value.value = null
      })
      break
    case 'grantAuthor':
    case 'grantCategory':
    case 'scopeCategory':
      watch(scopeActive, (active) => {
        if (!active) value.value = null
      })
      break
    case 'restrictionType':
      watch(scopeAvailable, (active) => {
        if (!active && value.value === 'scope') value.value = null
      })
  }
}
const cover = computed(() => {
  const target = props.choices?.target
  if (!target || props.current?.[target.key] !== value.value) return
  const thumbnail = coverThumbnail(props.field, target)
  return thumbnail && props.current?.[thumbnail]
})
const preview =
  props.field.control === 'file' ? useImageURL(() => value.value ?? props.filePreview) : undefined
const error = ref('')
const remote = ref(false)
let local: string | Blob | undefined
function switchSource() {
  error.value = ''
  remote.value = !remote.value
  if (remote.value) {
    local = value.value
    value.value = ''
  } else value.value = local
}
function importedName() {
  const url = URL.parse(value.value)
  if (!url) return
  const name = url.pathname.split('/').at(-1)
  if (!name) return
  try {
    emit('file', decodeURIComponent(name).replace(/[\\/]/g, '_'))
  } catch {
    emit('file', name)
  }
}
function upload(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  error.value = ''
  if (!file) return
  if (!file.size || file.size > maxFileBytes) {
    input.value = ''
    error.value = message(Error('file'))
    return
  }
  value.value = file
  emit('file', file.name)
}
</script>
<template>
  <p v-if="field.control === 'permissionField' && row?.operation === 'scope'" class="text-muted">
    {{
      scopeActive
        ? tr(
            '仅可访问所选分类的商品，新增时自动填写分类。',
            'Only products in this category are accessible. New products inherit it.',
          )
        : tr('仅可访问自己发表的评论。', 'Only your own comments are accessible.')
    }}
  </p>
  <template
    v-else-if="(field.control === 'scopeCategory' || grantRelation) && row && !scopeActive" />
  <template v-else-if="!showDefault" />
  <template v-else-if="field.control === 'threshold' && row?.rule === 'required'" />
  <template v-else-if="!operationFieldVisible" />
  <template v-else-if="choices">
    <img v-if="cover" class="preview" :src="cover" :alt="label(field)" />
    <RelationInput
      :key="field.name"
      v-model="value"
      :page="choices"
      :empty-label="
        field.control === 'grantAuthor'
          ? tr('全部作者', 'All authors')
          : field.control === 'grantCategory'
            ? tr('全部分类', 'All categories')
            : undefined
      "
      :pinned="current ? [current] : []"
      :required="required || defaultInput || (field.control === 'scopeCategory' && scopeActive)"
      :title="label(field)" />
  </template>
  <div v-else-if="field.control === 'file'" class="control">
    <div class="flex items-center justify-between">
      <span>
        {{ label(field) }}
        <em v-if="required">*</em>
      </span>
      <UButton
        v-if="fileImport"
        variant="ghost"
        color="neutral"
        size="sm"
        :icon="remote ? 'i-lucide-upload' : 'i-lucide-link'"
        @click="switchSource">
        {{ remote ? tr('本地上传', 'Local upload') : tr('从网址导入', 'Import from URL') }}
      </UButton>
    </div>
    <input
      v-if="remote"
      v-model.trim="value"
      type="url"
      required
      maxlength="4096"
      pattern="https?://.+"
      autocomplete="off"
      :aria-label="tr('文件网址', 'File URL')"
      placeholder="https://"
      @change="importedName" />
    <template v-else>
      <img v-if="preview" class="preview" :src="preview" alt="" />
      <input
        type="file"
        :aria-label="label(field)"
        :required="required && !value"
        data-asset
        @change="upload" />
      <small v-if="error">{{ error }}</small>
    </template>
  </div>
  <label v-else class="control">
    <span>
      {{ label(props.field) }}
      <em v-if="required">*</em>
    </span>
    <select v-if="field.control === 'flowTargets'" v-model="flowTargets" multiple required :aria-label="label(field)">
      <option v-for="name in field.options" :key="name" :value="name">{{ option(name) }}</option>
    </select>
    <ArrayInput v-else-if="field.type.startsWith('[')" :field="field" v-model="value" />
    <select
      v-else-if="permissionField(field) && row"
      :value="value ?? (singleField ? '' : '*')"
      required
      @change="value = ($event.target as HTMLSelectElement).value">
      <option value="" disabled>{{ tr('请重新选择字段', 'Choose a field') }}</option>
      <option v-if="!singleField" value="*">
        {{ tr('全部字段', 'All fields') }}
      </option>
      <option v-for="f in permitted" :key="f.name" :value="f.name">{{ label(f) }}</option>
    </select>
    <select
      v-else-if="
        field.control === 'operationType' ||
        roleField(field) ||
        field.control === 'locale' ||
        field.control === 'defaultLanguage' ||
        field.options?.length ||
        field.type === 'Boolean'
      "
      v-model="value"
      :required="required || field.control === 'notificationRole'">
      <option v-if="fallback" :value="undefined">{{ fallback }}</option>
      <option v-if="!fallback || field.nullable" :value="null" :disabled="required">
        {{ fallback ? tr('清空', 'Clear') : '—' }}
      </option>

      <option
        v-for="o in field.type === 'Boolean' ? [true, false] : field.options || []"
        :key="String(o)"
        :disabled="field.control === 'restrictionType' && o === 'scope' && !scopeAvailable"
        :value="o">
        {{ option(o) }}
      </option>
    </select>
    <ConfirmationForm v-else-if="field.control === 'flowConfirmation'" v-model="value" />
    <textarea
      v-else-if="field.control === 'textarea' || field.type === 'JSON'"
      v-bind="writing"
      :aria-invalid="invalid"
      v-model="value"
      :placeholder="fallback && value === null ? tr('（空值）', '(null)') : fallback"
      rows="6"
      :required="required" />
    <input
      v-else
      v-bind="writing"
      :aria-invalid="invalid"
      v-model="value"
      :list="suggestions"
      :pattern="field.control === 'operationOutputKey' ? '[A-Za-z_][A-Za-z0-9_]{0,63}' : undefined"
      :type="
        field.control === 'date'
          ? 'date'
          : ['Int', 'Float'].includes(field.type)
            ? 'number'
            : 'text'
      "
      :placeholder="fallback && value === null ? tr('（空值）', '(null)') : fallback"
      :step="field.type === 'Float' ? 'any' : 1"
      :required="
        required ||
        defaultInput ||
        (field.control === 'threshold' && !!row?.rule && row.rule !== 'required')
      " />
    <datalist v-if="suggestions" :id="suggestions">
      <template v-if="field.control === 'translationKey'">
        <option v-for="[key, item] in labels" :key="key" :value="key" :label="label(item)" />
      </template>
      <template v-else>
        <option value="zh-CN" label="简体中文" />
        <option value="en-US" label="English" />
      </template>
    </datalist>
  </label>
  <UButton
    v-if="
      fallback &&
      (value !== undefined || field.nullable) &&
      field.type !== 'Boolean' &&
      !field.options?.length
    "
    type="button"
    variant="ghost"
    size="xs"
    class="justify-self-end"
    @click="value = value === undefined ? null : undefined">
    {{ value === undefined ? tr('清空', 'Clear') : fallback }} · {{ label(field) }}
  </UButton>
</template>
