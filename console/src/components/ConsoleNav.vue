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
        :ui="{ leadingIcon: 'size-5' }"
        :aria-current="section === n.name ? 'page' : undefined"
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
        <span class="count">{{ tables.length }}</span>
      </div>
      <UInput
        class="search"
        icon="i-lucide-search"
        :ui="{ leading: 'ps-3', leadingIcon: 'size-5', base: 'ps-10' }"
        aria-label="筛选数据表"
        placeholder="筛选数据表"
        v-model="search" />
      <UButton
        color="neutral"
        variant="ghost"
        v-for="t in visible"
        :key="t.name"
        :aria-description="t.comment || undefined"
        class="table-link"
        icon="i-lucide-sheet"
        :ui="{ leadingIcon: 'size-5' }"
        :aria-current="selected === t.name ? 'true' : undefined"
        :active="selected === t.name"
        active-color="primary"
        active-variant="soft"
        @click="emit('pick', t.name)">
        <UTooltip
          :text="t.comment ? t.name + ' · ' + t.comment : t.name"
          :ui="{
            content: 'h-auto max-w-[min(24rem,90vw)] py-1',
            text: 'whitespace-normal wrap-anywhere',
          }">
          <span class="min-w-0 flex-1 text-left">
            <span class="block truncate">{{ t.name }}</span>
            <span
              aria-hidden="true"
              v-if="t.comment"
              class="block wrap-anywhere whitespace-normal font-sans text-xs text-muted">
              {{ t.comment }}
            </span>
          </span>
        </UTooltip>
        <UTooltip v-if="exclude.includes(t.name)" text="已隐藏">
          <span class="flex shrink-0">
            <UIcon name="i-lucide-eye-off" class="size-4 text-muted" aria-hidden="true" />
            <span class="sr-only">已隐藏</span>
          </span>
        </UTooltip>
      </UButton>
      <div role="status">
        <div v-if="search && !visible.length" class="empty">
          <p>没有匹配的数据表</p>
          <UButton variant="ghost" label="清除筛选" @click="search = ''" />
        </div>
      </div>
    </template>
  </div>
</template>
