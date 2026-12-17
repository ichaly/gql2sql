<script setup lang="ts">
import type { DropdownMenuItem } from '@nuxt/ui'
import { computed, onUnmounted, ref, shallowRef } from 'vue'
import { request, type Collection, type Field, type Row } from './api'
import { referenceLimit, criterion, folderLabels, folderRoute } from './data'
import { tr, message } from './locale'

const emit = defineEmits<{ identity: [value: string]; missing: [] }>()
const { c, parent, id, changes, mine, recent, menu, directory, path } = defineProps<{
  c: Collection
  parent: Field
  id?: string
  directory?: string
  path?: Map<string, Row>
  changes: Map<string, string>
  menu: (node: Row, previous: string | null) => DropdownMenuItem[]
  mine?: boolean
  recent?: boolean
}>()
const expanded = ref(new Set<string>())
const trail = shallowRef(path)
const pinned = computed(() => trail.value?.get(id ?? ''))
function reveal() {
  const key = pinned.value?.[c.key]
  if (key != null && trail.value?.has(key)) expanded.value.add(key)
}
function hasChildren(node: Row) {
  return node.children?.length || trail.value?.has(node[c.key]) || changes.has(node[c.key])
}
const rows = shallowRef<Row[]>([])
const visible = computed(() => {
  const item = pinned.value
  return item && !rows.value.some((row) => row[c.key] === item[c.key])
    ? [item, ...rows.value]
    : rows.value
})
const title = computed(() => folderLabels(c, visible.value))
const loading = ref(false)
const error = ref('')
const more = ref(false)
const limit = referenceLimit(c)
const controller = new AbortController()
onUnmounted(() => controller.abort())
function toggle(key: string) {
  if (!expanded.value.delete(key)) expanded.value.add(key)
}
async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    if (directory && !rows.value.length && !trail.value) {
      trail.value = await folderRoute(c, parent, directory, controller.signal)
      if (!trail.value.size) emit('missing')
      reveal()
    }
    const { page, currentAccount } = await request(
      `query FolderTree($where:${c.args.where},$after:ID){
        ${mine && !rows.value.length ? 'currentAccount' : ''}
        page:${c.name}(where:$where,after:$after,limit:${Math.min(limit + 1, c.maxLimit)}){
          ${c.key} ${c.display} cursor children:${parent.reverse}(limit:1){${c.key}}
        }
      }`,
      {
        where: criterion(parent, id == null ? { isNull: true } : { eq: id }),
        after: rows.value.at(-1)?.cursor,
      },
      controller.signal,
    )
    if (currentAccount) emit('identity', currentAccount)
    more.value = page.length > limit || (limit === c.maxLimit && page.length === limit)
    rows.value = rows.value.concat(page.slice(0, limit))
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  } finally {
    loading.value = false
  }
}
if (pinned.value) {
  reveal()
  more.value = true
} else load()
</script>
<template>
  <ul class="ms-2 border-s border-default ps-1">
    <li v-if="id == null">
      <ULink raw exact-query active-class="active" :to="{ query: {} }">
        <UIcon name="i-lucide-files" />
        {{ tr('全部文件', 'All files') }}
      </ULink>
      <ULink v-if="mine" raw exact-query active-class="active" :to="{ query: { folder: '~mine' } }">
        <UIcon name="i-lucide-folder-user" />
        {{ tr('我的文件', 'My files') }}
      </ULink>
      <ULink
        v-if="recent"
        raw
        exact-query
        active-class="active"
        :to="{ query: { folder: '~recent' } }">
        <UIcon name="i-lucide-history" />
        {{ tr('最近上传', 'Recent files') }}
      </ULink>
      <ULink raw exact-query active-class="active" :to="{ query: { folder: '' } }">
        <UIcon name="i-lucide-inbox" />
        {{ tr('未归档', 'Unfiled') }}
      </ULink>
    </li>
    <li v-for="node in visible" :key="node[c.key]">
      <div class="flex items-center">
        <UButton
          v-if="hasChildren(node)"
          size="xs"
          color="neutral"
          variant="ghost"
          :icon="expanded.has(node[c.key]) ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'"
          :aria-expanded="expanded.has(node[c.key])"
          :aria-label="tr('展开或收起', 'Toggle') + ' ' + title(node)"
          @click="toggle(node[c.key])" />
        <ULink
          raw
          exact-query
          active-class="active"
          :to="{ query: { folder: node[c.key] } }"
          class="min-w-0 flex-1"
          :class="{
            'ms-6': !hasChildren(node),
          }">
          <UIcon name="i-lucide-folder" class="shrink-0" />
          <UTooltip :text="title(node)">
            <span class="truncate">{{ title(node) }}</span>
          </UTooltip>
        </ULink>
        <UDropdownMenu
          v-if="c.canDelete || parent.creatable || c.archives || c.args.update"
          :items="menu(node, id ?? null)">
          <UButton
            icon="i-lucide-ellipsis"
            variant="ghost"
            color="neutral"
            size="xs"
            :aria-label="tr('文件夹操作', 'Folder actions') + ' ' + title(node)" />
        </UDropdownMenu>
      </div>
      <FolderTree
        v-if="expanded.has(node[c.key])"
        :changes="changes"
        :menu="menu"
        :path="trail"
        :key="changes.get(node[c.key])"
        :c="c"
        :parent="parent"
        :id="node[c.key]" />
    </li>
    <li v-if="loading || more || error">
      <small v-if="error" role="alert">{{ error }}</small>
      <UButton variant="ghost" size="sm" :loading="loading" @click="load">
        {{ error ? tr('重试', 'Retry') : tr('更多文件夹', 'More folders') }}
      </UButton>
    </li>
  </ul>
</template>
<style scoped>
ul a {
  padding: 6px 8px;
  gap: 6px;
  font-size: 14px;
}
ul a > .truncate {
  font-size: inherit;
}
</style>
