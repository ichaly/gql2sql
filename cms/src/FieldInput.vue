<script setup lang="ts">
import { ref } from 'vue'
import { type Field, type Row } from './api'
import { tr, display, label, message } from './locale'
import RelationInput from './RelationInput.vue'
import { type ChoicePage } from './data'
const props = defineProps<{
  field: Field
  current?: Row
  choices?: ChoicePage
  required?: boolean
}>()
const value = defineModel<any>()
const error = ref('')
function upload(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  error.value = ''
  if (!file) return
  if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type) || file.size > 500000) {
    input.value = ''
    error.value = message(Error('image'))
    return
  }
  const reader = new FileReader()
  reader.onload = () => (value.value = reader.result)
  reader.readAsDataURL(file)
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
  <label v-else class="control">
    <span>
      {{ label(props.field) }}
      <em v-if="required">*</em>
    </span>
    <template v-if="field.control === 'image'">
      <img v-if="value" class="preview" :src="value" alt="" />
      <input
        type="file"
        :required="required && !value"
        accept="image/png,image/jpeg,image/webp"
        @change="upload" />
      <small v-if="error">{{ error }}</small>
    </template>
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
