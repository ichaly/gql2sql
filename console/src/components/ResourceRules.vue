<script setup lang="ts">
import type { Lists, Resource, Table } from '../api'
const props = defineProps<{ current: Table; resource?: Resource }>()
function operations(table: Table) {
  const reads = ['list', 'count', 'stats']
  if (table.viewKey !== '') reads.unshift('get')
  if (table.viewKey == null) reads.push('create', 'update', 'delete')
  return reads
}
const emit = defineEmits<{ patch: [value: Partial<Resource>] }>()
const caps: Record<Lists, string> = {
  fields: '公开字段',
  writable: '可写字段',
  groups: '可分组字段',
  sums: '可求和字段',
  operations: '开放操作',
  loaders: '计算字段绑定',
}
</script>
<template>
  <div class="form-grid">
    <label>
      资源名称
      <UInput
        :model-value="resource?.name"
        placeholder="自动命名"
        @change="emit('patch', { name: ($event.target as HTMLInputElement).value })" />
    </label>
    <label>
      租户列
      <USelect
        aria-label="租户列"
        :model-value="resource?.tenant || 0"
        :items="[
          { label: '跟随推断', value: 0 },
          ...current.columns.map((c) => ({ label: c.name, value: c.name })),
        ]"
        @update:model-value="emit('patch', { tenant: typeof $event === 'string' ? $event : '' })" />
    </label>
    <label v-for="(label, k) in caps" :key="k" v-show="k !== 'writable' || current.viewKey == null">
      {{ label }}
      <USelect
        :aria-label="label + '模式'"
        :model-value="Array.isArray(resource?.[k]) ? 'custom' : 'auto'"
        :items="[
          { label: '继承', value: 'auto' },
          { label: '指定范围', value: 'custom' },
        ]"
        @update:model-value="emit('patch', { [k]: $event === 'auto' ? undefined : [] })" />
      <USelectMenu
        v-if="Array.isArray(resource?.[k])"
        :aria-label="label + '选项'"
        multiple
        :model-value="resource?.[k] ?? []"
        :items="
          k === 'operations'
            ? operations(props.current)
            : k === 'loaders'
              ? current.loaders
              : current.columns.map((c) => c.name)
        "
        @update:model-value="emit('patch', { [k]: $event })" />
    </label>
  </div>
</template>
