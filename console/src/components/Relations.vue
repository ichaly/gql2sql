<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Table, Resource, Many, Config } from '../api'
const props = defineProps<{
  table: Table
  tables: Table[]
  config: Config
  resource: Resource | undefined
}>()
const emit = defineEmits<{ resource: [value: Partial<Resource>]; many: [value: Many[]] }>()
const mode = ref('对象关联'),
  name = ref(''),
  column = ref(''),
  target = ref(''),
  bridge = ref(''),
  dst = ref(''),
  reverse = ref(''),
  set = ref(''),
  tenant = ref('')
const names = computed(() => props.tables.map((t) => t.name))
const cols = computed(
  () =>
    (mode.value === '多对多'
      ? props.tables.find((t) => t.name === bridge.value)
      : props.table
    )?.columns.map((c) => c.name) ?? [],
)
const many = computed(() => props.config.many ?? [])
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
  <h3>已发现的外键</h3>
  <p v-if="!table.foreignKeys?.length">当前表没有物理外键。</p>
  <div v-for="r in table.foreignKeys" :key="r.column" class="entry">
    {{ r.column }} → {{ r.table }}.{{ r.target }}
  </div>
  <h3>关系声明</h3>
  <template v-for="key in ['joins', 'relations', 'references'] as const" :key="key">
    <div v-for="(r, i) in resource?.[key]" :key="r.name" class="entry">
      <span>
        <b>{{ r.name }}</b>
        · {{ r.column }}
        <template v-if="'table' in r">→ {{ r.table }}</template>
      </span>
      <UButton
        variant="ghost"
        @click="emit('resource', { [key]: resource?.[key]?.filter((_, j) => i !== j) })">
        移除
      </UButton>
    </div>
  </template>
  <div
    v-for="r in many.filter((x) => x.from.table === table.name || x.to.table === table.name)"
    :key="r.table"
    class="entry">
    <span>{{ r.from.table }} ↔ {{ r.to.table }} · {{ r.table }}</span>
    <UButton
      variant="ghost"
      @click="
        emit(
          'many',
          many.filter((x) => x !== r),
        )
      ">
      移除
    </UButton>
  </div>
  <form class="form-grid" @submit.prevent="add">
    <label>
      关系类型
      <USelect
        v-model="mode"
        aria-label="关系类型"
        :items="['对象关联', '多对多', '外键别名', '跨模块引用']"
        @update:model-value="column = ''" />
    </label>
    <label>
      公开字段名
      <UInput v-model="name" required pattern="[A-Za-z][A-Za-z0-9_]*" />
    </label>
    <label v-if="mode === '多对多'">
      中间表
      <USelect
        v-model="bridge"
        aria-label="中间表"
        placeholder="请选择"
        :items="names"
        required
        @update:model-value="column = dst = ''" />
    </label>
    <label>
      {{ mode === '多对多' ? '中间表来源列' : '来源列' }}
      <USelect
        v-model="column"
        :aria-label="mode === '多对多' ? '中间表来源列' : '来源列'"
        placeholder="请选择"
        :items="cols"
        required />
    </label>
    <label v-if="mode === '对象关联' || mode === '多对多'">
      目标表
      <USelect v-model="target" aria-label="目标表" placeholder="请选择" :items="names" required />
    </label>
    <template v-if="mode === '多对多'">
      <label>
        中间表目标列
        <USelect
          v-model="dst"
          aria-label="中间表目标列"
          placeholder="请选择"
          :items="cols.filter((c) => c !== column)"
          required />
      </label>
      <label>
        反向字段名
        <UInput v-model="reverse" />
      </label>
      <label>
        集合写入动作（可选）
        <UInput v-model="set" />
      </label>
      <label>
        中间表租户列
        <USelect
          aria-label="中间表租户列"
          :model-value="tenant || 0"
          :items="[{ label: '自动', value: 0 }, ...cols.map((c) => ({ label: c, value: c }))]"
          @update:model-value="tenant = typeof $event === 'string' ? $event : ''" />
      </label>
    </template>
    <div class="actions">
      <UButton type="submit" variant="outline" color="primary" label="添加关系" />
    </div>
  </form>
</template>
