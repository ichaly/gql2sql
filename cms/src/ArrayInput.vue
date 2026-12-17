<script setup lang="ts">
import { ref } from 'vue'
import { type Field } from './api'
import { convert } from './data'
import { label, tr } from './locale'

const { field } = defineProps<{ field: Field }>()
const value = defineModel<(number | string)[] | null>()
const invalid = ref(false)
function update(items: string[]) {
  try {
    value.value = convert(field, items)
    invalid.value = false
  } catch {
    invalid.value = true
  }
}
</script>
<template>
  <div>
    <UInputTags
      :model-value="value?.map(String) ?? []"
      @update:model-value="update"
      add-on-blur
      :aria-label="label(field)"
      :placeholder="tr('输入后按回车添加', 'Press Enter to add')" />
    <small v-if="invalid" role="alert">
      {{
        field.type === '[Float!]'
          ? tr('请输入数字。', 'Enter a number.')
          : tr('请输入 32 位整数。', 'Enter a 32-bit integer.')
      }}
    </small>
  </div>
</template>
