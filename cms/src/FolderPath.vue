<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { request, type Collection, type Field, type Row } from './api'
import { moveNodes, ancestorSelection, type ChoicePage } from './data'
import References from './References.vue'
import RelationInput from './RelationInput.vue'
import { tr, label } from './locale'
const { c, parent, row, choices, disabled } = defineProps<{
  c: Collection
  parent: Field
  row: Row
  choices: ChoicePage
  disabled: boolean
}>()
const roles = parent.control === 'roleParent'
const children = computed(() =>
  roles ? tr('下级角色', 'Child roles') : tr('下级文件夹', 'Subfolders'),
)
const emit = defineEmits<{ moved: [] }>()
const target = ref(row[parent.name]),
  busy = ref(false),
  error = ref(false)
const older = shallowRef<Row[]>([])
const expanding = ref(false)
const pathError = ref(false)
watch(
  () => row,
  () => {
    older.value = []
    pathError.value = false
  },
)
const path = computed(() => {
  const byId = new Map<string, Row>(
    [...row.ancestors, ...older.value].map((a: Row) => [String(a[c.key]), a]),
  )
  byId.delete(String(row[c.key]))
  const list: Row[] = []
  let next = row[parent.name]
  while (next != null && byId.has(String(next))) {
    const node = byId.get(String(next))!
    list.push(node)
    byId.delete(String(next))
    next = node[parent.name]
  }
  return { list: list.reverse(), next }
})
async function expand() {
  if (expanding.value) return
  const current = row
  const boundary = path.value.list[0] ?? row
  const next = path.value.next
  expanding.value = true
  pathError.value = false
  try {
    const { rows } = await request(
      `query Ancestors($id:ID!){rows:${c.name}(where:{${c.key}:{eq:$id}}){${ancestorSelection(c, parent)}}}`,
      { id: boundary[c.key] },
    )
    if (current !== row) return
    const ancestors: Row[] = rows[0]?.ancestors ?? []
    if (
      !ancestors.some((a) => a[c.key] === next) ||
      next === row[c.key] ||
      path.value.list.some((a) => a[c.key] === next)
    )
      throw Error('stale')
    older.value = older.value.concat(ancestors)
  } catch {
    if (current === row) pathError.value = true
  } finally {
    expanding.value = false
  }
}
const link = (id: string) => '/' + c.name + '/' + encodeURIComponent(id)
async function move() {
  if (busy.value) return
  busy.value = true
  error.value = false
  try {
    await moveNodes(c, [{ id: row[c.key], previous: row[parent.name] }], target.value)
    emit('moved')
  } catch {
    error.value = true
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <section class="grid gap-3">
    <div
      class="line flex-wrap"
      :aria-label="roles ? tr('角色路径', 'Role path') : tr('文件夹路径', 'Folder path')">
      <UIcon name="i-lucide-folder-open" />
      <UButton
        v-if="path.next != null"
        variant="ghost"
        icon="i-lucide-ellipsis"
        :loading="expanding"
        :disabled="disabled"
        :aria-label="tr('显示更多上级', 'Show more ancestors')"
        @click="expand" />
      <template v-for="node in path.list" :key="node[c.key]">
        <RouterLink v-if="!disabled" :to="link(node[c.key])" class="text-primary">
          {{ node[c.display] }}
        </RouterLink>
        <span v-else>{{ node[c.display] }}</span>
        <UIcon name="i-lucide-chevron-right" />
      </template>
      <strong>{{ row[c.display] }}</strong>
    </div>
    <small v-if="pathError" role="alert">
      {{
        tr(
          '无法读取上级，请重试或刷新页面。',
          'Could not load ancestors. Retry or refresh the page.',
        )
      }}
    </small>
    <References
      v-if="row.subfolders"
      :c="c"
      :parent="c"
      :field="parent"
      :id="row[c.key]"
      :initial="row.subfolders"
      :disabled="disabled"
      :aria-label="children"
      v-slot="{ rows, title }">
      <div class="line flex-wrap">
        <span>{{ children }}</span>
        <UButton
          v-for="node in rows"
          :key="node[c.key]"
          :disabled="disabled"
          :to="link(node[c.key])"
          variant="soft">
          {{ title(node) }}
        </UButton>
      </div>
    </References>
    <template v-if="parent.creatable && c.moveAction">
      <RelationInput
        v-if="!roles || !row.builtin"
        :required="roles"
        v-model="target"
        :page="choices"
        :title="label(parent)"
        :pinned="row[parent.relation] ? [row[parent.relation]] : []" />
      <div class="line">
        <UButton
          v-if="!roles || !row.builtin"
          variant="outline"
          icon="i-lucide-folder-input"
          :disabled="disabled || (roles && !target) || target === row[parent.name]"
          :loading="busy"
          @click="move">
          {{ roles ? tr('更换上级', 'Change parent') : tr('移动文件夹', 'Move folder') }}
        </UButton>
        <UButton
          variant="ghost"
          :disabled="disabled || busy"
          :to="{ path: link('~new'), query: { parent: row[c.key] } }">
          {{ roles ? tr('新建下级角色', 'Add child role') : tr('新建下级文件夹', 'Add subfolder') }}
        </UButton>
      </div>
      <p v-if="error" class="warning" role="alert">
        {{
          roles
            ? tr(
                '更换失败，请刷新后选择当前角色和下级以外的角色。',
                'Refresh and choose a role outside this branch.',
              )
            : tr(
                '移动失败，请刷新后选择当前目录和下级以外的位置。',
                'Refresh and select a location outside this folder and its descendants.',
              )
        }}
      </p>
    </template>
  </section>
</template>
