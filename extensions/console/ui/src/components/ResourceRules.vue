<script setup lang="ts">
import FieldHelp from './FieldHelp.vue'
import SelectionTags from './SelectionTags.vue'
import type { Lists, Resource, Table } from '../api'
const props = defineProps<{ current: Table; resource?: Resource }>()
function operations(table: Table) {
  const reads = ['list', 'count', 'stats']
  if (table.viewKey !== '') reads.unshift('get')
  if (table.viewKey == null) reads.push('create', 'update', 'delete')
  return reads
}
const emit = defineEmits<{ patch: [value: Partial<Resource>] }>()
const caps: Record<Lists, { label: string; icon: string; usage: string; example: string }> = {
  fields: {
    label: '公开字段',
    icon: 'i-lucide-eye',
    usage: '选择客户端可以查询的字段。实际可读范围还受服务端权限限制。',
    example: '只选 id 和 name，客户端就不能直接查询 price。',
  },
  writable: {
    label: '可写字段',
    icon: 'i-lucide-pencil-line',
    usage: '选择新增或修改记录时允许客户端提交的字段。还需要开放相应的写入操作。',
    example: '允许修改商品名称和价格，就选 name 和 price。',
  },
  conditional: {
    label: '条件投影',
    icon: 'i-lucide-filter',
    usage:
      '允许查询时给字段加 where 条件。条件不满足时保留记录，字段返回 null。客户端可省略条件，不能用它控制权限。',
    example: '选中 price 后，查询 price(where: { stock: { gt: 0 } }) 只在有库存时返回价格。',
  },
  search: {
    label: '搜索字段',
    icon: 'i-lucide-search',
    usage: '选择用同一个关键词搜索的字段，任一字段匹配就会返回该记录。',
    example: '选中 name 和 id 后，search: "42" 能找到名称包含 42 或编号等于 42 的商品。',
  },
  groups: {
    label: '分组字段',
    icon: 'i-lucide-layers',
    usage: '选择可以用来分组统计的字段。查询时将分组字段和统计指标一起返回。',
    example: '选中 category_id 后，查询 products { categoryId countRows } 可统计每个分类的商品数。',
  },
  sums: {
    label: '求和字段',
    icon: 'i-lucide-sigma',
    usage: '选择允许求和的数值字段。可以统计总和，也可以配合分组字段分别求和。',
    example: '选中 stock 后，查询 products { sumStock } 可统计商品总库存。',
  },
  operations: {
    label: '开放操作',
    icon: 'i-lucide-zap',
    usage: '选择允许客户端对这张表执行的操作。服务端仍会检查调用权限。',
    example: '只需查询单条记录和列表时，选择 get 和 list，不开放新增、修改或删除。',
  },
  loaders: {
    label: '计算字段',
    icon: 'i-lucide-calculator',
    usage: '选择由服务端批量计算的额外字段。没有可选项时，需要先在服务端为这张表注册加载器。',
    example: '服务端注册了折后价 discountedPrice 后，选中它就可以在查询中读取折后价。',
  },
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
  <div v-if="current.viewKey == null" class="rule">
    <FieldHelp
      label="缓存有效期（秒）"
      icon="i-lucide-clock"
      usage="未配置版本源时，正数允许在期限内读取旧数据，零表示直读。租户和行权限查询必须有版本源。"
      note="已配置版本源时，每次仍检查版本，有效期只控制回收。留空沿用宿主配置。" />
    <UInputNumber
      aria-label="缓存有效期（秒）"
      :min="0"
      :max="2147483647"
      :format-options="{ useGrouping: false }"
      disable-wheel-change
      :model-value="resource?.cacheSeconds ?? null"
      placeholder="默认"
      @update:model-value="emit('patch', { cacheSeconds: $event ?? undefined })" />
  </div>
  <div role="group" aria-label="资源规则">
    <div
      v-for="({ label, icon, usage, example }, k) in caps"
      :key="k"
      v-show="k !== 'writable' || current.viewKey == null"
      class="rule">
      <FieldHelp
        class="min-h-9"
        :label="label"
        :icon="icon"
        :usage="usage"
        :example="example"
        note="「默认」沿用引擎配置，「指定」手动勾选。" />
      <div class="modes" role="radiogroup" :aria-label="label + '模式'">
        <label v-for="custom in [false, true]" :key="String(custom)">
          <input
            type="radio"
            class="sr-only"
            :name="k"
            :checked="Array.isArray(resource?.[k]) === custom"
            @change="emit('patch', { [k]: custom ? [] : undefined })" />
          {{ custom ? '指定' : '默认' }}
        </label>
      </div>
      <USelectMenu
        v-if="Array.isArray(resource?.[k])"
        :aria-label="label + '选项'"
        class="options"
        variant="ghost"
        trailing-icon="i-lucide-chevron-down"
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
        <SelectionTags v-if="resource?.[k]?.length" :items="resource[k]" />
        <span v-else class="text-primary">选择{{ label }}</span>
      </USelectMenu>
      <span v-else class="inherited muted">使用默认配置</span>
    </div>
  </div>
</template>

<style scoped>
.basics {
  margin-block: 0 8px;
  padding-bottom: 20px;
  border-bottom: 1px solid var(--line);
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
@container (max-width: 600px) {
  .basics {
    padding-block: 12px;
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
