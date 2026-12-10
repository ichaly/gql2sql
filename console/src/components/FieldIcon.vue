<script setup lang="ts">
import { computed } from 'vue'
import type { Column } from '../api'

const props = defineProps<{ column: Column }>()
const marker = computed(() => {
  const { primary, required } = props.column
  if (primary) return { icon: 'i-lucide-key', label: required ? '主键 · 非空' : '主键' }
  if (required) return { icon: 'i-lucide-asterisk', label: '非空' }
  return { icon: 'i-lucide-brackets', label: '可为空' }
})
</script>

<template>
  <UTooltip :text="marker.label">
    <span
      role="img"
      :aria-label="marker.label"
      tabindex="0"
      class="inline-flex size-6 shrink-0 items-center justify-center"
      :class="column.primary ? 'text-amber-700' : 'text-muted'">
      <UIcon :name="marker.icon" aria-hidden="true" class="size-full" />
    </span>
  </UTooltip>
</template>
