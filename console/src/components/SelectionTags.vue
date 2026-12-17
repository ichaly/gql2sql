<script setup lang="ts">
defineProps<{ items: string[] }>()
</script>

<template>
  <span class="flex min-w-0 flex-wrap gap-1.5">
    <code v-for="item in items" :key="item">{{ item }}</code>
  </span>
</template>

<style scoped>
code {
  padding: 2px 8px;
  background: var(--accent-soft);
  color: var(--ui-primary);
  border-radius: 5px;
  font-size: 0.8125rem;
  white-space: normal;
  overflow-wrap: anywhere;
  text-align: start;
}
</style>
