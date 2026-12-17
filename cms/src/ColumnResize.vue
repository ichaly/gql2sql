<script setup lang="ts">
import { ref } from 'vue'
import { tr } from './locale'
import { minWidth, maxWidth } from './useColumns'

const { label, index, width } = defineProps<{ label: string; index: number; width?: number }>()
const emit = defineEmits<{ resize: [width?: number] }>()
const offset = ref(0)
let start = 0,
  initial = 0
const clamp = (value: number) => Math.max(minWidth, Math.min(maxWidth, value))
function begin(event: PointerEvent) {
  if (!event.isPrimary || event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  start = event.clientX
  initial = handle.parentElement!.offsetWidth
}
function drag(event: PointerEvent) {
  if (!(event.currentTarget as HTMLElement).hasPointerCapture(event.pointerId)) return
  const next = clamp(initial + Math.round(event.clientX - start))
  if (event.type === 'pointerup') {
    if (next !== initial) emit('resize', next)
    offset.value = 0
  } else offset.value = next - initial
}
function step(event: KeyboardEvent, delta: number) {
  emit('resize', clamp((event.currentTarget as HTMLElement).parentElement!.offsetWidth + delta))
}
</script>
<template>
  <UTooltip :text="
      tr(
        '拖动或按左右键调整列宽，双击或按 Delete 恢复自动宽度',
        'Drag or use arrow keys to resize. Double-click or press Delete to reset.',
      )
    ">
    <span
      role="separator"
      tabindex="0"
      aria-orientation="vertical"
      :aria-label="tr('列宽 ', 'Column width ') + (index + 1)"
      :aria-description="label"
      :aria-valuemin="minWidth"
      :aria-valuemax="maxWidth"
      :aria-valuenow="width"
      class="resize-column"
      :style="{ transform: 'translateX(' + offset + 'px)' }"
      @pointerdown.prevent="begin"
      @pointermove="drag"
      @pointerup="drag"
      @lostpointercapture="offset = 0"
      @dblclick="emit('resize')"
      @keydown.left.prevent="step($event, -10)"
      @keydown.right.prevent="step($event, 10)"
      @keydown.delete.prevent="emit('resize')" />
  </UTooltip>
</template>
<style scoped>
.resize-column {
  position: absolute;
  right: 0;
  top: 0;
  width: 10px;
  height: 100%;
  cursor: col-resize;
  touch-action: none;
  user-select: none;
  z-index: 1;
}
.resize-column::after {
  content: '';
  position: absolute;
  inset: 24% 4px;
  background: var(--line);
}
.resize-column:is(:hover, :focus-visible, :active)::after {
  inset-block: 0;
  background: var(--ui-primary);
}
</style>
