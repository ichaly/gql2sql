<script setup lang="ts">
import { computed } from 'vue'
import { type Row } from './api'
import { tr } from './locale'

const { depth = 1 } = defineProps<{ depth?: number }>()
const rule = defineModel<Row>({ required: true })
const op = computed(() => Object.keys(rule.value)[0] ?? '')
const child = () => ({ endsWith: '' })
function change(event: Event) {
  const key = (event.target as HTMLSelectElement).value
  const current = rule.value[op.value]
  const group = op.value === 'and' || op.value === 'or'
  const leaf = group || !op.value ? child() : rule.value
  if (key === 'and' || key === 'or') rule.value = { [key]: group ? current : [leaf] }
  else if (key === 'in') rule.value = { in: [typeof current === 'string' ? current : ''] }
  else if (key === 'not') rule.value = { not: leaf }
  else rule.value = key ? { [key]: typeof current === 'string' ? current : '' } : {}
}
</script>
<template>
  <div class="grid gap-2">
    <select :aria-label="tr('匹配方式', 'Match rule')" :value="op" @change="change">
      <option v-if="depth === 1" value="">{{ tr('不限', 'Any address') }}</option>
      <option value="eq">{{ tr('等于', 'Equals') }}</option>
      <option value="contains">{{ tr('包含', 'Contains') }}</option>
      <option value="startsWith">{{ tr('开头是', 'Starts with') }}</option>
      <option value="endsWith">{{ tr('结尾是', 'Ends with') }}</option>
      <option value="in">{{ tr('属于列表', 'Is one of') }}</option>
      <option value="iContains">
        {{ tr('包含（忽略大小写）', 'Contains (case insensitive)') }}
      </option>
      <option value="iStartsWith">
        {{ tr('开头是（忽略大小写）', 'Starts with (case insensitive)') }}
      </option>
      <option value="iEndsWith">
        {{ tr('结尾是（忽略大小写）', 'Ends with (case insensitive)') }}
      </option>
      <option value="regex">{{ tr('完整正则匹配', 'Full regular expression') }}</option>
      <template v-if="depth < 8">
        <option value="and">{{ tr('满足全部条件', 'Match all') }}</option>
        <option value="or">{{ tr('满足任一条件', 'Match any') }}</option>
        <option value="not">{{ tr('排除', 'Exclude') }}</option>
      </template>
    </select>
    <div v-if="op === 'and' || op === 'or'" class="grid gap-2 border-s ps-3">
      <div v-for="(_, i) in rule[op]" :key="i" class="flex items-start gap-1">
        <TextFilter class="min-w-0 flex-1" v-model="rule[op][i]" :depth="depth + 1" />
        <UButton
          v-if="rule[op].length > 1"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          :aria-label="tr('移除条件', 'Remove rule')"
          @click="rule[op].splice(i, 1)" />
      </div>
      <UButton variant="soft" icon="i-lucide-plus" @click="rule[op].push(child())">
        {{ tr('添加条件', 'Add rule') }}
      </UButton>
    </div>
    <TextFilter
      v-else-if="op === 'not'"
      class="border-s ps-3"
      v-model="rule.not"
      :depth="depth + 1" />
    <label v-else-if="op === 'in'" class="grid gap-1">
      {{ tr('每行一个值', 'One value per line') }}
      <textarea
        required
        rows="3"
        :value="rule.in.join('\n')"
        @input="rule.in = ($event.target as HTMLTextAreaElement).value.split('\n')" />
    </label>
    <input v-else-if="op" v-model="rule[op]" required :aria-label="tr('匹配内容', 'Match value')" />
  </div>
</template>
