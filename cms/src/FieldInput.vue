<script setup lang="ts">
import { ref } from 'vue'
import { maxFileBytes, useImageURL } from './upload'
import { type Field, type Row } from './api'
import { tr, display, label, message } from './locale'
import ArrayInput from './ArrayInput.vue'
import RelationInput from './RelationInput.vue'
import { type ChoicePage } from './data'
const props = defineProps<{
  field: Field
  current?: Row
  choices?: ChoicePage
  required?: boolean
  fileImport?: boolean
}>()
const emit = defineEmits<{ file: [name: string] }>()
const value = defineModel<any>()
const preview = props.field.control === 'file' ? useImageURL(() => value.value) : undefined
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
  <RelationInput
    v-if="choices"
    :key="field.name"
    v-model="value"
    :page="choices"
    :pinned="current ? [current] : []"
    :required="required"
    :title="label(field)" />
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
    <ArrayInput v-if="field.type.startsWith('[')" :field="field" v-model="value" />
    <select
      v-else-if="field.options?.length || field.type === 'Boolean'"
      v-model="value"
      :required="required">
      <option :value="null" :disabled="required">—</option>

      <option
        v-for="o in field.type === 'Boolean' ? [true, false] : field.options || []"
        :key="String(o)"
        :value="o">
        {{ display(o) }}
      </option>
    </select>
    <textarea
      v-else-if="field.control === 'textarea' || field.type === 'JSON'"
      v-model="value"
      rows="6"
      :required="required" />
    <input
      v-else
      v-model="value"
      :type="
        field.control === 'date'
          ? 'date'
          : ['Int', 'Float'].includes(field.type)
            ? 'number'
            : 'text'
      "
      :step="field.type === 'Float' ? 'any' : 1"
      :required="required" />
  </label>
</template>
