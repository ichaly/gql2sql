<script setup lang="ts">
import { computed, ref } from 'vue'
import { request, type Collection, type Field, type Row } from './api'
import { type ChoicePage } from './data'
import RelationInput from './RelationInput.vue'
import { tr, label } from './locale'
const { c, parent, row, choices, disabled } = defineProps<{
  c: Collection
  parent: Field
  row: Row
  choices: ChoicePage
  disabled: boolean
}>()
const emit = defineEmits<{ moved: [] }>()
const target = ref(row[parent.name]),
  busy = ref(false),
  error = ref(false)
const path = computed(() => {
  const byId = new Map<string, Row>(row.ancestors.map((a: Row) => [String(a[c.key]), a]))
  const list: Row[] = []
  let next = row[parent.name]
  while (next != null && byId.has(String(next))) {
    const node = byId.get(String(next))!
    list.push(node)
    byId.delete(String(next))
    next = node[parent.name]
  }
  return { list: list.reverse(), partial: next != null }
})
const link = (id: string) => '/' + c.name + '/' + encodeURIComponent(id)
async function move() {
  if (busy.value) return
  busy.value = true
  error.value = false
  try {
    await request(
      'mutation Move($id:ID!,$parent:ID,$previous:ID){moveFolder(id:$id,parent:$parent,previous:$previous)}',
      { id: row[c.key], parent: target.value, previous: row[parent.name] },
    )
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
    <div class="line flex-wrap" :aria-label="tr('文件夹路径', 'Folder path')">
      <UIcon name="i-lucide-folder-open" />
      <span v-if="path.partial">…</span>
      <template v-for="node in path.list" :key="node[c.key]">
        <RouterLink v-if="!disabled" :to="link(node[c.key])" class="text-primary">
          {{ node[c.display] }}
        </RouterLink>
        <span v-else>{{ node[c.display] }}</span>
        <UIcon name="i-lucide-chevron-right" />
      </template>
      <strong>{{ row[c.display] }}</strong>
    </div>
    <div v-if="row.subfolders.length" class="line flex-wrap">
      <span>{{ tr('下级文件夹', 'Subfolders') }}</span>
      <UButton
        v-for="node in row.subfolders"
        :key="node[c.key]"
        :disabled="disabled"
        :to="link(node[c.key])"
        variant="soft">
        {{ node[c.display] }}
      </UButton>
    </div>
    <template v-if="parent.creatable">
      <RelationInput
        v-model="target"
        :page="choices"
        :title="label(parent)"
        :pinned="row[parent.relation] ? [row[parent.relation]] : []" />
      <div class="line">
        <UButton
          variant="outline"
          icon="i-lucide-folder-input"
          :disabled="disabled || target === row[parent.name]"
          :loading="busy"
          @click="move">
          {{ tr('移动文件夹', 'Move folder') }}
        </UButton>
        <UButton
          variant="ghost"
          :disabled="disabled || busy"
          :to="{ path: link('~new'), query: { parent: row[c.key] } }">
          {{ tr('新建下级文件夹', 'Add subfolder') }}
        </UButton>
      </div>
      <p v-if="error" class="warning" role="alert">
        {{
          tr(
            '移动失败，请刷新后选择当前目录和下级以外的位置。',
            'Refresh and select a location outside this folder and its descendants.',
          )
        }}
      </p>
    </template>
  </section>
</template>
