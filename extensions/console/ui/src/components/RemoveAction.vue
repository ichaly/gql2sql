<script setup lang="ts">
import { computed, ref } from 'vue'
const props = defineProps<{ label: string; subject?: string }>()
const content = computed(
  () =>
    ({
      side: 'top',
      align: 'end',
      'aria-label': '确认移除' + props.label,
    }) as const,
)
const emit = defineEmits<{ confirm: [] }>()
const open = ref(false)
function confirm() {
  open.value = false
  emit('confirm')
}
</script>

<template>
  <div class="remove shrink-0">
    <UPopover v-model:open="open" arrow :content="content">
      <UTooltip text="移除" :disabled="open">
        <UButton
          variant="ghost"
          color="error"
          icon="i-lucide-trash-2"
          class="text-red-400 hover:text-red-600 size-8 justify-center"
          size="sm"
          :aria-label="'移除' + label" />
      </UTooltip>
      <template #content>
        <div class="p-4">
          <p class="flex items-center gap-2 text-sm font-medium">
            <UIcon name="i-lucide-circle-alert" class="size-4 text-red-400" />
            确认移除此{{ subject ?? '关系' }}？
          </p>
          <div class="mt-3 flex justify-end gap-2">
            <UButton variant="ghost" color="neutral" size="sm" label="取消" @click="open = false" />
            <UButton color="error" size="sm" label="确认" @click="confirm" />
          </div>
        </div>
      </template>
    </UPopover>
  </div>
</template>
