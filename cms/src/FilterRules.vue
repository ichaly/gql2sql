<script setup lang="ts">
import { ref, watch } from 'vue'
import { type Row, type Collection } from './api'
import { tr, label, display, message } from './locale'
import {
  filterInput,
  groupDepth,
  filterOperators,
  membership,
  maxFilterDepth,
  options,
  type ChoicePage,
} from './data'
import RelationInput from './RelationInput.vue'
import ArrayInput from './ArrayInput.vue'
type Choices = Record<string, ChoicePage>
const {
  c,
  all,
  depth = 0,
  cache = new Map<string, Promise<Choices>>(),
} = defineProps<{
  c: Collection
  all: Collection[]
  depth?: number
  cache?: Map<string, Promise<Choices>>
}>()
const filters = defineModel<Row[]>('filters', { required: true })
const combine = defineModel<string>('combine', { required: true })
const getField = (name: string) => c.fields.find((f) => f.name === name)!
const filterable = c.fields.filter((f) => f.operators.length)
const available = new Map(filterable.map((f) => [f.name, filterOperators(f)]))
const choices = ref<Choices>({})
const error = ref('')
const targets = new Map(
  c.filterRelations.flatMap(({ name, target: id }) => {
    const target = all.find((t) => t.name === id)
    return target?.fields.some((f) => f.operators.length) ? [[name, target] as const] : []
  }),
)
const maxDepth = (name?: string) => c.filterRelations.find((r) => r.name === name)?.maxDepth
function relationLabel(name: string) {
  if (maxDepth(name)) return tr('祖先或后代', 'Ancestors or descendants')
  const target = targets.get(name)!
  const [path, branch] = name.split('.')
  const field = c.fields.find((f) => f.relation === path)
  if (branch) return (field ? label(field) : path) + ' · ' + label(target)
  const title = label(field ?? target)
  return c.filterRelations.some((r) => r.name !== name && r.target === target.name)
    ? title + ' · ' + name
    : title
}
watch(
  () =>
    filters.value.some(
      (rule) => !rule.filters && rule.op !== 'isNull' && getField(rule.key)?.target,
    ),
  async (needed) => {
    if (!needed) return
    try {
      error.value = ''
      let page = cache.get(c.name)
      if (!page) {
        page = options(c, all)
        cache.set(c.name, page)
      }
      choices.value = await page
    } catch (e) {
      cache.delete(c.name)
      error.value = message(e)
    }
  },
  { immediate: true },
)
function add(group = false, relation?: string) {
  const source = relation ? targets.get(relation)! : c
  const field =
    source.fields.find((f) => f.name === source.display && f.operators.length) ??
    source.fields.find((f) => f.operators.length)!
  const rule: Row = { key: field.name }
  resetRule(rule, field)
  if (field.operators.includes('eq')) rule.op = 'eq'
  filters.value.push(
    group
      ? {
          relation,
          ...(maxDepth(relation) ? { direction: 'children', depth: maxDepth(relation) } : {}),
          filters: [rule],
          combine: relation || combine.value === 'or' ? 'and' : 'or',
        }
      : rule,
  )
}
function addRelation(event: Event) {
  const select = event.target as HTMLSelectElement
  add(true, select.value)
  select.value = ''
}
function resetRule(rule: Row, field = getField(rule.key)) {
  rule.op = field.operators.includes('overlaps') ? 'overlaps' : field.operators[0]
  rule.value = rule.op === 'overlaps' ? null : ''
}
function changeOperator(rule: Row, op: string) {
  if (op === 'isNull' || op === 'isEmpty') rule.value = true
  else if (op === 'between') rule.value = ['', '']
  else if (
    membership(op) !== membership(rule.op) ||
    ['isNull', 'isEmpty', 'between'].includes(rule.op)
  )
    rule.value = membership(op) ? [] : getField(rule.key).type.startsWith('[') ? null : ''
  rule.op = op
}
function operatorLabel(op: string) {
  return (
    {
      eq: '=',
      neq: '≠',
      gt: '>',
      gte: '≥',
      lt: '<',
      lte: '≤',
      overlaps: tr('包含任一项', 'Contains any'),
      containsAll: tr('包含全部项', 'Contains all'),
      containedIn: tr('全部属于', 'Contained in'),
      iLike: tr('匹配模式（忽略大小写）', 'Like (case-insensitive)'),
      regex: tr('正则匹配', 'Regular expression'),
      iRegex: tr('正则匹配（忽略大小写）', 'Regex (case-insensitive)'),
      contains: tr('包含', 'Contains'),
      startsWith: tr('开头是', 'Starts with'),
      endsWith: tr('结尾是', 'Ends with'),
      iContains: tr('包含（忽略大小写）', 'Contains (case insensitive)'),
      iStartsWith: tr('开头是（忽略大小写）', 'Starts with (case insensitive)'),
      iEndsWith: tr('结尾是（忽略大小写）', 'Ends with (case insensitive)'),
      like: tr('匹配模式', 'Like'),
      in: tr('属于', 'One of'),
      notIn: tr('不属于', 'Not one of'),
      isNull: tr('空值判断', 'Null check'),
      isEmpty: tr('空文本判断', 'Empty text'),
      between: tr('闭区间', 'Between'),
    } as Row
  )[op]
}
</script>
<template>
  <p v-if="error" role="alert" class="warning">{{ error }}</p>
  <select v-model="combine" :aria-label="tr('匹配方式', 'Match rules')">
    <option value="and">{{ tr('满足所有条件', 'Match all') }}</option>
    <option value="or">{{ tr('满足任一条件', 'Match any') }}</option>
  </select>
  <template v-for="(rule, i) in filters" :key="i">
    <fieldset v-if="rule.filters" class="filter-group">
      <legend>
        {{ rule.relation ? relationLabel(rule.relation) : tr('条件组', 'Rule group') }}
      </legend>
      <div class="line">
        <template v-if="rule.direction">
          <select v-model="rule.direction" :aria-label="tr('遍历方向', 'Direction')">
            <option value="children">{{ tr('后代', 'Descendants') }}</option>
            <option value="parents">{{ tr('祖先', 'Ancestors') }}</option>
          </select>
          <label>
            {{ tr('最多层数', 'Max depth') }}
            <select v-model="rule.depth" :aria-label="tr('最多层数', 'Max depth')">
              <option v-for="n in maxDepth(rule.relation)" :key="n" :value="n">{{ n }}</option>
            </select>
          </label>
        </template>
        <UCheckbox
          v-model="rule.negate"
          :label="
            rule.relation
              ? tr('没有匹配的关联记录', 'No matching records')
              : tr('排除此组', 'Exclude matches')
          " />
        <UButton
          class="ml-auto"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          :aria-label="tr('移除条件组', 'Remove group')"
          @click="filters.splice(i, 1)" />
      </div>
      <FilterRules
        :key="rule.relation"
        :c="rule.relation ? targets.get(rule.relation)! : c"
        :all="all"
        :depth="depth + groupDepth(!!rule.relation)"
        :cache="cache"
        v-model:filters="rule.filters"
        v-model:combine="rule.combine" />
    </fieldset>
    <div v-else class="rule">
      <select v-model="rule.key" @change="resetRule(rule)">
        <option v-for="f in filterable" :key="f.name" :value="f.name">
          {{ label(f) }}
        </option>
      </select>
      <select
        :value="rule.op"
        @change="changeOperator(rule, ($event.target as HTMLSelectElement).value)">
        <option v-for="op in available.get(rule.key)" :key="op" :value="op">
          {{ operatorLabel(op) }}
        </option>
      </select>
      <div v-if="rule.op === 'between'" class="grid gap-1">
        <input
          v-for="(name, j) in [tr('下限', 'From'), tr('上限', 'To')]"
          :key="j"
          :aria-label="name"
          :placeholder="name"
          :type="getField(rule.key).control === 'date' ? 'date' : 'text'"
          v-model="rule.value[j]" />
      </div>
      <select
        v-else-if="rule.op === 'isNull' || rule.op === 'isEmpty'"
        :value="String(rule.value !== false)"
        @change="rule.value = ($event.target as HTMLSelectElement).value === 'true'">
        <option value="true">
          {{
            rule.op === 'isEmpty' ? tr('空值或空字符串', 'Null or empty') : tr('为空', 'Is null')
          }}
        </option>
        <option value="false">
          {{
            rule.op === 'isEmpty' ? tr('非空文本', 'Nonempty text') : tr('不为空', 'Is not null')
          }}
        </option>
      </select>
      <select
        v-else-if="getField(rule.key).options?.length || getField(rule.key).type === 'Boolean'"
        :key="rule.key + membership(rule.op)"
        :multiple="membership(rule.op)"
        v-model="rule.value">
        <option
          v-for="v in getField(rule.key).type === 'Boolean'
            ? [true, false]
            : getField(rule.key).options"
          :key="String(v)"
          :value="v">
          {{ display(v) }}
        </option>
      </select>
      <RelationInput
        v-else-if="choices[rule.key]"
        :key="rule.key + membership(rule.op)"
        :page="choices[rule.key]"
        :multiple="membership(rule.op)"
        :title="label(getField(rule.key))"
        v-model="rule.value" />
      <ArrayInput
        v-else-if="
          !getField(rule.key).target &&
          (membership(rule.op) || getField(rule.key).type.startsWith('['))
        "
        :key="rule.key"
        :field="filterInput(getField(rule.key), rule.op)"
        v-model="rule.value" />
      <input
        v-else-if="!getField(rule.key).target"
        v-model="rule.value"
        :placeholder="tr('输入值', 'Value')" />
      <span v-else />
      <UButton
        color="neutral"
        variant="ghost"
        :aria-label="tr('移除条件', 'Remove rule')"
        icon="i-lucide-x"
        @click="filters.splice(i, 1)" />
    </div>
  </template>
  <div v-if="filterable.length" class="flex flex-wrap gap-2">
    <UButton icon="i-lucide-plus" variant="soft" @click="add()">
      {{ tr('添加条件', 'Add rule') }}
    </UButton>
    <UButton
      v-if="depth + groupDepth() <= maxFilterDepth"
      icon="i-lucide-list-tree"
      variant="ghost"
      @click="add(true)">
      {{ tr('添加条件组', 'Add group') }}
    </UButton>
    <select
      v-if="targets.size && depth + groupDepth(true) <= maxFilterDepth"
      :aria-label="tr('添加关联条件', 'Add related filter')"
      @change="addRelation">
      <option value="" disabled selected>{{ tr('添加关联条件', 'Add related filter') }}</option>
      <option v-for="[name] in targets" :key="name" :value="name">{{ relationLabel(name) }}</option>
    </select>
  </div>
</template>
