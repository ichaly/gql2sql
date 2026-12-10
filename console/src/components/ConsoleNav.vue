<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Table } from '../api'
const props = defineProps<{
  tables: Table[]
  selected: string
  section: string
  exclude: string[]
}>()
const emit = defineEmits<{ pick: [name: string]; navigate: [name: string] }>()
const search = ref('')
const visible = computed(() =>
  props.tables.filter((t) => t.name.toLowerCase().includes(search.value.toLowerCase())),
)
const nav = [
  { name: '资源配置', icon: 'i-lucide-layout-grid' },
  { name: '引擎设置', icon: 'i-lucide-settings' },
  { name: '版本历史', icon: 'i-lucide-history' },
]
</script>
<template>
  <div class="nav-content">
    <nav>
      <UButton
        color="neutral"
        variant="ghost"
        v-for="n in nav"
        :key="n.name"
        :icon="n.icon"
        :ui="{ leadingIcon: 'size-6' }"
        :active="section === n.name"
        active-color="primary"
        active-variant="soft"
        @click="emit('navigate', n.name)">
        {{ n.name }}
      </UButton>
    </nav>
    <template v-if="section === '资源配置'">
      <div class="rail-title">
        数据表
        <span>{{ tables.length }}</span>
      </div>
      <UInput
        class="search"
        icon="i-lucide-search"
        :ui="{ leading: 'ps-3', leadingIcon: 'size-6', base: 'ps-11' }"
        aria-label="筛选数据表"
        placeholder="筛选数据表"
        v-model="search" />
      <UButton
        color="neutral"
        variant="ghost"
        v-for="t in visible"
        :key="t.name"
        :aria-description="t.comment || undefined"
        :title="t.comment ? t.name + ' · ' + t.comment : t.name"
        class="table-link"
        icon="i-lucide-sheet"
        :ui="{ leadingIcon: 'size-6' }"
        :active="selected === t.name"
        active-color="primary"
        active-variant="soft"
        @click="emit('pick', t.name)">
        <span class="min-w-0 text-left">
          <span class="block truncate">{{ t.name }}</span>
          <span
            aria-hidden="true"
            v-if="t.comment"
            class="block truncate font-sans text-xs text-muted">
            {{ t.comment }}
          </span>
        </span>
        <small v-if="exclude.includes(t.name)">隐藏</small>
      </UButton>
    </template>
  </div>
</template>
