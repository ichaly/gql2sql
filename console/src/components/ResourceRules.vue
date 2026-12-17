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
const caps: Record<Lists, { label: string; icon: string }> = {
  fields: { label: '公开字段', icon: 'i-lucide-eye' },
  writable: { label: '可写字段', icon: 'i-lucide-pencil-line' },
  conditional: { label: '条件投影字段（可空）', icon: 'i-lucide-filter' },
  search: { label: '跨字段搜索列', icon: 'i-lucide-search' },
  groups: { label: '分组字段', icon: 'i-lucide-layers' },
  sums: { label: '求和字段', icon: 'i-lucide-sigma' },
  operations: { label: '开放操作', icon: 'i-lucide-zap' },
  loaders: { label: '计算字段', icon: 'i-lucide-calculator' },
}
</script>
<template>
  <div class="form-grid basics">
    <label>
      <span>资源名称</span>
      <UInput
        :model-value="resource?.name"
        placeholder="自动命名"
        @change="emit('patch', { name: ($event.target as HTMLInputElement).value })" />
    </label>
    <label>
      <span>租户字段</span>
      <USelect
        aria-label="租户字段"
        :model-value="resource?.tenant || 0"
        :items="[
          { label: '跟随推断', value: 0 },
          ...current.columns.map((c) => ({ label: c.name, value: c.name })),
        ]"
        @update:model-value="emit('patch', { tenant: typeof $event === 'string' ? $event : '' })" />
    </label>
  </div>
  <h2>
    <UIcon name="i-lucide-list-filter" />
    资源规则
  </h2>
  <div class="rules">
    <div
      v-for="({ label, icon }, k) in caps"
      :key="k"
      v-show="k !== 'writable' || current.viewKey == null"
      class="rule">
      <span class="flex items-center gap-2.5 font-medium">
        <UIcon :name="icon" class="size-4.5 text-muted" />
        {{ label }}
      </span>
      <div class="modes" role="radiogroup" :aria-label="label + '模式'">
        <label v-for="custom in [false, true]" :key="String(custom)">
          <input
            type="radio"
            class="sr-only"
            :name="k"
            :checked="Array.isArray(resource?.[k]) === custom"
            @change="emit('patch', { [k]: custom ? [] : undefined })" />
          {{ custom ? '指定' : '继承' }}
        </label>
      </div>
      <USelectMenu
        v-if="Array.isArray(resource?.[k])"
        :aria-label="label + '选项'"
        class="options"
        variant="ghost"
        trailing-icon="i-lucide-chevron-down"
        :ui="{ content: 'min-w-56 max-w-sm' }"
        multiple
        :model-value="resource?.[k] ?? []"
        :items="
          k === 'operations'
            ? operations(props.current)
            : k === 'loaders'
              ? current.loaders
              : current.columns.map((c) => c.name)
        "
        @update:model-value="emit('patch', { [k]: $event })">
        <span v-if="resource?.[k]?.length" class="flex min-w-0 flex-wrap gap-1.5">
          <code v-for="item in resource[k]" :key="item">{{ item }}</code>
        </span>
        <span v-else class="text-primary">选择{{ label }}</span>
      </USelectMenu>
      <span v-else class="inherited muted">使用默认配置</span>
    </div>
  </div>
</template>

<style scoped>
.basics {
  margin-block: 0 18px;
  padding-bottom: 20px;
  border-bottom: 1px solid var(--line);
}
.rules {
  margin-top: 8px;
}
.rule {
  display: grid;
  grid-template-columns: max-content 6rem minmax(0, 1fr);
  align-items: center;
  gap: 8px 24px;
  padding-block: 9px;
  min-height: 54px;
}
.rule + .rule {
  border-top: 1px solid var(--line);
}
.modes {
  display: grid;
  grid-template-columns: 1fr 1fr;
  padding: 2px;
  background: var(--ui-bg-elevated);
  border-radius: 6px;
}
.modes label {
  text-align: center;
  font-size: 0.75rem;
  line-height: 1.5;
  padding: 3px 0;
  cursor: pointer;
  color: var(--ui-text-muted);
  border-radius: 4px;
}
.modes label:has(:checked) {
  color: var(--ui-primary);
  font-weight: 600;
  background: white;
  box-shadow: 0 1px 3px #19343220;
}
.modes label:has(:focus-visible) {
  outline: 2px solid var(--ui-primary);
}
.rule :deep(.options) {
  min-width: 0;
  width: 100%;
  max-width: 100%;
  min-height: var(--control-height);
}
.inherited {
  padding-inline-start: 10px;
}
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
@container (max-width: 600px) {
  .basics {
    padding-block: 12px;
    margin-bottom: 18px;
  }
  .rule {
    grid-template-columns: 1fr 7rem;
    column-gap: 8px;
  }
  .modes label {
    padding-block: 6px;
  }
  .inherited {
    display: none;
  }
  .rule :deep(.options) {
    grid-column: 1 / -1;
  }
}
</style>
