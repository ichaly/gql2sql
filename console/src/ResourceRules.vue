<script setup lang="ts">
import type { Lists, Resource, Table } from './api'
defineProps<{ current: Table; resource?: Resource }>()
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
    <label
      >资源名称<input
        :value="resource?.name"
        placeholder="自动命名"
        @change="emit('patch', { name: ($event.target as HTMLInputElement).value })"
    /></label>
    <label
      >租户列<select
        :value="resource?.tenant ?? ''"
        @change="emit('patch', { tenant: ($event.target as HTMLSelectElement).value })"
      >
        <option value="">跟随推断</option>
        <option v-for="c in current.columns">{{ c.name }}</option>
      </select></label
    >
    <label v-for="(label, k) in caps" :key="k"
      >{{ label
      }}<select
        :aria-label="label + '模式'"
        :value="Array.isArray(resource?.[k]) ? 'custom' : 'auto'"
        @change="
          emit('patch', {
            [k]: ($event.target as HTMLSelectElement).value === 'auto' ? undefined : [],
          })
        "
      >
        <option value="auto">继承</option>
        <option value="custom">指定范围</option>
      </select>
      <USelectMenu
        v-if="Array.isArray(resource?.[k])"
        :aria-label="label + '选项'"
        multiple
        :model-value="resource?.[k] ?? []"
        :items="
          k === 'operations'
            ? ['get', 'list', 'count', 'stats', 'create', 'update', 'delete']
            : k === 'loaders'
              ? current.loaders
              : current.columns.map((c) => c.name)
        "
        @update:model-value="emit('patch', { [k]: $event })"
    /></label>
  </div>
</template>
