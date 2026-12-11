<script setup lang="ts">
import { computed } from 'vue'
import type { Column } from '../api'

const props = defineProps<{ column: Column }>()
const marker = computed(() => {
  const { primary, required } = props.column
  if (primary)
    return {
      icon: 'i-lucide-key-square',
      label: required ? '主键' : '主键',
      color: 'text-[#af8a55]',
      size: 'size-5',
    }
  if (required)
    return { icon: 'i-lucide-asterisk', label: '非空', color: 'text-[#b78085]', size: 'size-7' }
  return { icon: 'i-lucide-hash', label: '可空', color: 'text-[#8795a4]', size: 'size-[22px]' }
})
</script>

<template>
  <UTooltip :text="marker.label">
    <span
      role="img"
      :aria-label="marker.label"
      tabindex="0"
      class="inline-flex size-6 shrink-0 items-center justify-center"
      :class="marker.color">
      <UIcon
        :name="marker.icon"
        aria-hidden="true"
        class="field-icon shrink-0"
        :class="marker.size" />
    </span>
  </UTooltip>
</template>

<style scoped>
/* 图形按各自留白调整尺寸，描边保持 Lucide 的 2px。 */
.field-icon :deep(path) {
  vector-effect: non-scaling-stroke;
}
</style>
