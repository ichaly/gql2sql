<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Table } from './api'
const props = defineProps<{ tables: Table[]; selected: string; section: string; exclude: string[] }>()
const emit = defineEmits<{ pick: [name: string]; navigate: [name: string] }>()
const search = ref('')
const visible = computed(() =>
  props.tables.filter((t) => t.name.toLowerCase().includes(search.value.toLowerCase())),
)
const nav = [
  { name: '资源配置', icon: 'i-fluent-table-24-regular' },
  { name: '引擎设置', icon: 'i-fluent-settings-24-regular' },
  { name: '版本历史', icon: 'i-fluent-history-24-regular' },
]
</script>
<template>
  <div class="nav-content">
    <nav>
      <button
        v-for="n in nav"
        :key="n.name"
        :class="{ active: section === n.name }"
        @click="emit('navigate', n.name)"
      >
        <UIcon :name="n.icon" />{{ n.name }}
      </button>
    </nav>
    <template v-if="section === '资源配置'"
      ><div class="rail-title">
        数据表 <span>{{ tables.length }}</span>
      </div>
      <UInput
        class="search"
        icon="i-fluent-search-24-regular"
        aria-label="筛选数据表"
        placeholder="筛选数据表"
        v-model="search"
      />
      <button
        v-for="t in visible"
        :key="t.name"
        class="table-link"
        :class="{ selected: selected === t.name }"
        @click="emit('pick', t.name)"
      >
        <UIcon name="i-fluent-table-simple-24-regular" />{{ t.name
        }}<small v-if="exclude.includes(t.name)">隐藏</small>
      </button></template
    >
  </div>
</template>
