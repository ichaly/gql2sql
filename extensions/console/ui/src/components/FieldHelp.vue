<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  label: string
  icon?: string
  usage: string
  example?: string
  note?: string
}>()
const content = computed(() => ({
  collisionPadding: 12,
  'aria-label': props.label + '说明',
}))
</script>

<template>
  <UPopover arrow :content="content">
    <button
      type="button"
      :aria-label="label + '说明'"
      class="group flex w-fit cursor-help items-center gap-2.5 rounded-md font-medium hover:text-primary focus-visible:outline-2 focus-visible:outline-primary aria-expanded:text-primary">
      <UIcon
        v-if="icon"
        :name="icon"
        class="size-4.5 shrink-0 text-muted group-hover:text-primary group-aria-expanded:text-primary" />
      <span class="underline decoration-dotted decoration-muted underline-offset-4">
        {{ label }}
      </span>
    </button>
    <template #content>
      <div class="w-80 max-w-[calc(100vw-24px)] space-y-2 p-4 text-sm leading-6 wrap-anywhere">
        <p class="font-semibold text-highlighted">{{ label }}</p>
        <p>{{ usage }}</p>
        <p v-if="example" class="rounded-md bg-elevated px-3 py-2">
          <span class="me-1 font-medium text-primary">示例</span>
          {{ example }}
        </p>
        <p v-if="note" class="text-xs leading-5 text-muted">{{ note }}</p>
      </div>
    </template>
  </UPopover>
</template>
