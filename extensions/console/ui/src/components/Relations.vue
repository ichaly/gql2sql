<script setup lang="ts">
import { computed, ref } from 'vue'
import FieldHelp from './FieldHelp.vue'
import RemoveAction from './RemoveAction.vue'
import type { Table, Resource, Many, Config } from '../api'
const props = defineProps<{
  table: Table
  tables: Table[]
  config: Config
  resource: Resource | undefined
}>()
const emit = defineEmits<{ resource: [value: Partial<Resource>]; many: [value: Many[]] }>()
const modes = {
  对象关联: {
    usage: '用当前表的一列关联另一张表的主键，适合没有物理外键的情况。',
    example: '商品关联分类时，目标表选 categories，来源列选 category_id，公开字段名填 category。',
  },
  多对多: {
    usage: '通过中间表关联两张表，一条记录可对应多条目标记录。',
    example:
      '从 products 关联 tags 时，中间表选 product_tags，来源列选 product_id，目标列选 tag_id，公开字段名填 tags。',
  },
  外键别名: {
    usage: '为已有的单列外键指定 GraphQL 关联名称，目标表由外键确定。',
    example: '如果 category_id 已指向 categories.id，来源列选 category_id，公开字段名填 category。',
  },
  跨模块引用: {
    usage: '把本表中的编号作为跨模块关联键，还需在网关组合中配置目标字段。',
    example:
      '订单关联客户时，来源列选 customer_id，公开字段名填 customer，引擎会生成 customerKey。',
  },
}
const mode = ref<keyof typeof modes>('对象关联'),
  name = ref(''),
  column = ref(''),
  target = ref(''),
  bridge = ref(''),
  dst = ref(''),
  reverse = ref(''),
  set = ref(''),
  tenant = ref('')
const modeNames = Object.keys(modes) as (keyof typeof modes)[]
const names = computed(() => props.tables.map((t) => t.name))
const cols = computed(
  () =>
    (mode.value === '多对多'
      ? props.tables.find((t) => t.name === bridge.value)
      : props.table
    )?.columns.map((c) => c.name) ?? [],
)
const many = computed(() => props.config.many ?? [])
const declared = computed(() =>
  many.value.filter((r) => [r.table, r.from.table, r.to.table].includes(props.table.name)),
)
const relationTypes = { joins: '对象关联', relations: '外键别名', references: '跨模块引用' }
const incoming = computed(() =>
  props.tables.flatMap((source) =>
    (source.foreignKeys ?? [])
      .filter((key) => key.table === props.table.name && source.name !== props.table.name)
      .map((key) => ({ ...key, source: source.name })),
  ),
)
function add() {
  if (mode.value === '多对多') {
    emit('many', [
      ...many.value,
      {
        table: bridge.value,
        from: { table: props.table.name, column: column.value, field: name.value },
        to: { table: target.value, column: dst.value, field: reverse.value },
        set: set.value,
        tenant: tenant.value,
      },
    ])
  } else if (mode.value === '对象关联') {
    emit('resource', {
      joins: [
        ...(props.resource?.joins ?? []),
        { name: name.value, column: column.value, table: target.value },
      ],
    })
  } else {
    const key = mode.value === '外键别名' ? 'relations' : 'references'
    emit('resource', {
      [key]: [...(props.resource?.[key] ?? []), { name: name.value, column: column.value }],
    })
  }
  name.value =
    column.value =
    dst.value =
    set.value =
    reverse.value =
    tenant.value =
    target.value =
    bridge.value =
      ''
}
</script>
<template>
  <section class="relation-summary" aria-label="关系概览">
    <div class="relation-row" v-if="!table.foreignKeys?.length">
      <span class="kind">
        <UIcon name="i-lucide-key-round" />
        本表外键
      </span>
      <span class="muted">暂无外键</span>
    </div>
    <div class="relation-row" v-for="r in table.foreignKeys" :key="r.column + '.' + r.table">
      <span class="kind">
        <UIcon name="i-lucide-key-round" />
        本表外键
      </span>
      <div class="path">
        <code>{{ r.column }}</code>
        <UIcon name="i-lucide-move-right" class="direction" role="img" aria-label="指向" />
        <code>{{ r.table }}.{{ r.target }}</code>
      </div>
    </div>
    <div class="relation-row" v-for="r in incoming" :key="r.source + '.' + r.column">
      <span class="kind">
        <UIcon name="i-lucide-link-2" />
        外部引用
      </span>
      <div class="path">
        <code>{{ r.source }}.{{ r.column }}</code>
        <UIcon name="i-lucide-move-right" class="direction" role="img" aria-label="指向" />
        <code>{{ r.target }}</code>
      </div>
    </div>
    <template v-for="key in ['joins', 'relations', 'references'] as const" :key="key">
      <div v-for="(r, i) in resource?.[key]" :key="r.name" class="relation-row declared">
        <span class="kind">
          <UIcon name="i-lucide-git-branch" />
          {{ relationTypes[key] }}
        </span>
        <div class="path">
          <code>{{ r.column }}</code>
          <template v-if="'table' in r">
            <UIcon name="i-lucide-move-right" class="direction" role="img" aria-label="指向" />
            <code>{{ r.table }}</code>
          </template>
        </div>
        <span class="detail">
          公开字段
          <code>{{ r.name }}</code>
        </span>
        <RemoveAction
          :label="relationTypes[key] + '「' + r.name + '」'"
          @confirm="emit('resource', { [key]: resource?.[key]?.filter((_, j) => i !== j) })" />
      </div>
    </template>
    <div
      v-for="r in declared"
      :key="r.table + ':' + r.from.column + ':' + r.to.column"
      class="relation-row declared">
      <span class="kind">
        <UIcon name="i-lucide-workflow" />
        <span class="many-label">多对多</span>
      </span>
      <div class="path">
        <code>{{ r.from.table }}</code>
        <UIcon name="i-lucide-move-horizontal" class="direction" role="img" aria-label="双向关联" />
        <code>{{ r.to.table }}</code>
      </div>
      <span class="detail">
        中间表名
        <code>{{ r.table }}</code>
      </span>
      <RemoveAction
        :label="'多对多关系「' + r.from.table + ' ↔ ' + r.to.table + '」（中间表 ' + r.table + '）'"
        @confirm="
          emit(
            'many',
            many.filter((x) => x !== r),
          )
        " />
    </div>
  </section>
  <form
    aria-label="关系声明"
    class="form-grid relation-form"
    :class="{ 'object-form': mode === '对象关联' }"
    @submit.prevent="add">
    <div class="help-field">
      <FieldHelp label="关系类型" :usage="modes[mode].usage" :example="modes[mode].example" />
      <USelect
        v-model="mode"
        aria-label="关系类型"
        :items="modeNames"
        @update:model-value="column = ''" />
    </div>
    <div class="help-field">
      <FieldHelp
        label="公开字段名"
        usage="填写客户端查询时使用的名称，以英文字母开头，可包含数字和下划线。"
        :example="modes[mode].example" />
      <UInput
        v-model="name"
        aria-label="公开字段名"
        placeholder="输入公开字段名"
        required
        pattern="[A-Za-z][A-Za-z0-9_]*" />
    </div>
    <div class="help-field" v-if="mode === '对象关联' || mode === '多对多'">
      <FieldHelp label="目标表" usage="选择要关联的数据所在的表。" :example="modes[mode].example" />
      <USelect
        v-model="target"
        aria-label="目标表"
        placeholder="选择目标表"
        :items="names"
        required />
    </div>
    <label v-if="mode === '多对多'">
      中间表
      <USelect
        v-model="bridge"
        aria-label="中间表"
        placeholder="选择中间表"
        :items="names"
        required
        @update:model-value="column = dst = tenant = ''" />
    </label>
    <div class="help-field">
      <FieldHelp
        :label="mode === '多对多' ? '中间表来源列' : '来源列'"
        :usage="
          mode === '多对多' ? '选择中间表中指向当前表的列。' : '选择当前表中保存关联编号的列。'
        "
        :example="modes[mode].example" />
      <USelect
        v-model="column"
        :aria-label="mode === '多对多' ? '中间表来源列' : '来源列'"
        :placeholder="mode === '多对多' && !bridge ? '请先选择中间表' : '选择来源列'"
        :disabled="mode === '多对多' && !bridge"
        :items="cols"
        required />
    </div>
    <template v-if="mode === '多对多'">
      <label>
        中间表目标列
        <USelect
          v-model="dst"
          aria-label="中间表目标列"
          :placeholder="bridge ? '选择目标列' : '请先选择中间表'"
          :disabled="!bridge"
          :items="cols.filter((c) => c !== column)"
          required />
      </label>
      <label>
        反向字段名
        <UInput v-model="reverse" placeholder="输入反向字段名" />
      </label>
      <label>
        集合写入动作（可选）
        <UInput v-model="set" placeholder="输入动作名" />
      </label>
      <label>
        中间表租户列
        <USelect
          aria-label="中间表租户列"
          :disabled="!bridge"
          :model-value="tenant || 0"
          :items="[{ label: '自动', value: 0 }, ...cols.map((c) => ({ label: c, value: c }))]"
          @update:model-value="tenant = typeof $event === 'string' ? $event : ''" />
      </label>
    </template>
    <div class="action-bar submit-row">
      <UButton
        type="submit"
        icon="i-lucide-plus"
        variant="outline"
        color="neutral"
        label="添加关系" />
    </div>
  </form>
</template>

<style scoped>
.relation-summary {
  background: var(--canvas);
  border-radius: 8px;
  padding: 4px 16px;
}
.relation-form {
  border-block-start: 1px solid var(--line);
  padding-block-start: 16px;
}
.relation-row {
  display: grid;
  grid-template-columns: 7rem minmax(0, 1.5fr) minmax(0, 1fr) 3rem;
  align-items: center;
  gap: 6px 16px;
  min-height: 44px;
  padding-block: 6px;
  font-size: 0.875rem;
}
.relation-row + .relation-row {
  border-top: 1px solid var(--line);
}
.kind,
.detail {
  display: flex;
  align-items: center;
  gap: 8px;
}
.kind {
  font-weight: 600;
}
.many-label {
  width: 4em;
  text-align-last: justify;
}
.declared .remove {
  justify-self: end;
}
.kind :deep(.iconify) {
  font-size: 1rem;
  flex-shrink: 0;
}
.declared .kind {
  color: var(--ui-primary);
}
.path {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 1rem minmax(0, 1fr);
  gap: 12px;
  align-items: center;
}
.direction {
  flex-shrink: 0;
  font-size: 1rem;
}
.direction,
.detail {
  color: var(--ui-text-muted);
}
.detail {
  flex-wrap: wrap;
  font-size: 0.8125rem;
}
code {
  color: var(--ui-text-highlighted);
  font-size: 0.8125rem;
}
@container (max-width: 48rem) {
  .relation-row {
    grid-template-columns: 7rem minmax(0, 1fr) 3rem;
    padding-block: 10px;
  }
  .detail {
    grid-column: 2;
  }
  .declared .remove {
    grid-area: 1 / 3;
  }
}
@container (max-width: 38rem) {
  .relation-summary {
    padding-inline: 12px;
  }
  .relation-row {
    grid-template-columns: minmax(0, 1fr) auto;
  }
  .path,
  .detail {
    grid-column: 1 / -1;
  }
  .path {
    display: flex;
    flex-wrap: wrap;
    gap: 4px 8px;
  }
  .declared .remove {
    grid-area: 1 / 2;
  }
}
.submit-row {
  align-items: flex-end;
  grid-column-end: -1;
}
@container (min-width: 56rem) {
  .relation-form:not(.object-form) {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@container (min-width: 70rem) {
  .object-form {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}
</style>
