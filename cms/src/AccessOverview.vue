<script setup lang="ts">
import { computed, ref } from 'vue'
import { label, tr } from './locale'
import { membershipLinks } from './data'
import type { Collection } from './api'

const { collections } = defineProps<{ collections: Collection[] }>()
defineEmits<{ refresh: [] }>()
const filter = ref('')
const visible = computed(() =>
  collections.filter((c) =>
    [c.name, c.zh, c.en].some((name) => name.toLowerCase().includes(filter.value.toLowerCase())),
  ),
)
function actions(c: Collection) {
  return [
    c.canRead && tr('查看', 'Read'),
    c.count && tr('计数', 'Count'),
    c.canCreate && tr('新增', 'Create'),
    c.fields.some((f) => f.writable) && tr('修改', 'Update'),
    c.canDelete && tr('删除', 'Delete'),
    ...c.transitions.map(label),
  ].filter(Boolean)
}
</script>
<template>
  <section class="page">
    <div class="line">
      <h1>{{ tr('权限概览', 'Permissions') }}</h1>
      <UButton class="ml-auto" icon="i-lucide-refresh-cw" variant="ghost" @click="$emit('refresh')">
        {{ tr('刷新权限', 'Refresh permissions') }}
      </UButton>
    </div>
    <p class="mt-2 text-sm text-muted">
      {{
        tr(
          '这里显示当前账号的集合权限。打开记录中的「我的权限」可查看这条记录的限制。',
          'These are collection permissions for your account. Open My permissions on an item to see its restrictions.',
        )
      }}
    </p>
    <UInput
      v-model.trim="filter"
      class="my-4 w-full max-w-md"
      icon="i-lucide-search"
      :placeholder="tr('搜索集合', 'Find a collection')"
      :aria-label="tr('搜索集合', 'Find a collection')" />
    <p v-if="!visible.length">{{ tr('没有匹配的集合', 'No matching collections') }}</p>
    <details
      v-for="c in visible"
      :key="c.name"
      class="mb-3 rounded-lg border border-default bg-default p-4">
      <summary class="cursor-pointer">
        <strong>{{ label(c) }}</strong>
        <span class="ml-2 text-xs text-muted">{{ c.name }}</span>
        <span class="mt-2 flex flex-wrap gap-1">
          <span v-for="action in actions(c)" :key="String(action)" class="badge">{{ action }}</span>
        </span>
      </summary>
      <dl class="mt-4 grid grid-cols-[auto_1fr] gap-3 text-sm">
        <template
          v-for="(fields, title) in {
            [tr('可读字段', 'Readable fields')]: c.fields,
            [tr('新增时可填', 'Create fields')]: c.canCreate ? c.createFields : [],
            [tr('可修改字段', 'Editable fields')]: c.fields.filter((f) => f.writable),
            [tr('可分组字段', 'Group by')]: c.fields.filter((f) => f.groupable),
            [tr('可修改关联', 'Editable relationships')]: membershipLinks(c, collections).map(
              ({ target }) => target,
            ),
          }"
          :key="title">
          <dt class="text-muted">{{ title }}</dt>
          <dd class="break-words">
            {{ fields.map(label).join(tr('、', ', ')) || tr('无', 'None') }}
          </dd>
        </template>
      </dl>
    </details>
  </section>
</template>
