<script setup lang="ts">
import { TableIcon, SettingsIcon, HistoryIcon, SearchIcon, TableSimpleIcon } from './icons'
import { computed, ref } from 'vue'
import type { Table } from './api'
const props = defineProps<{ tables: Table[]; selected: string; section: string; exclude: string[] }>()
const emit = defineEmits<{ pick: [name: string]; navigate: [name: string] }>()
const search = ref('')
const visible = computed(() =>
  props.tables.filter((t) => t.name.toLowerCase().includes(search.value.toLowerCase())),
)
const nav = [
  { name: '资源配置', icon: TableIcon },
  { name: '引擎设置', icon: SettingsIcon },
  { name: '版本历史', icon: HistoryIcon },
]
</script>
<template>
  <div class="nav-content">
    <nav>
      <UButton color="neutral" variant="ghost"
        v-for="n in nav"
        :key="n.name"
        :active="section === n.name"
        active-color="primary" active-variant="soft"
        @click="emit('navigate', n.name)"
      >
        <component :is="n.icon" class="rail-icon" aria-hidden="true" />{{ n.name }}
      </UButton>
    </nav>
    <template v-if="section === '资源配置'"
      ><div class="rail-title">
        数据表 <span>{{ tables.length }}</span>
      </div>
      <UInput
        class="search"
        :ui="{ leading: 'ps-3', base: 'ps-11' }"
        aria-label="筛选数据表"
        placeholder="筛选数据表"
        v-model="search"
      >
        <template #leading><SearchIcon class="rail-icon" aria-hidden="true" /></template>
      </UInput>
      <UButton color="neutral" variant="ghost"
        v-for="t in visible"
        :key="t.name"
        class="table-link"
        :active="selected === t.name"
        active-color="primary" active-variant="soft"
        @click="emit('pick', t.name)"
      >
        <TableSimpleIcon class="rail-icon" aria-hidden="true" />{{ t.name
        }}<small v-if="exclude.includes(t.name)">隐藏</small>
      </UButton></template
    >
  </div>
</template>
