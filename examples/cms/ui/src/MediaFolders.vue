<script setup lang="ts">
import type { DropdownMenuItem } from '@nuxt/ui'
import { computed, ref, shallowRef } from 'vue'
import { useRouter } from 'vue-router'
import { change, type Collection, type Field, type Row } from './api'
import { options, moveNodes, removeFolders, type ChoicePage } from './data'
import { tr, label, message } from './locale'
import FolderRemoval from './FolderRemoval.vue'
import FolderTree from './FolderTree.vue'
import RelationInput from './RelationInput.vue'

const { c, parent, changes, mine, recent, directory } = defineProps<{
  c: Collection
  parent: Field
  changes: Map<string, string>
  directory?: string
  mine: boolean
  recent: boolean
}>()
const emit = defineEmits<{ identity: [value: string]; archive: [id: string]; changed: [] }>()
const router = useRouter()
const titles = computed(() => ({
  rename: tr('重命名文件夹', 'Rename folder'),
  move: tr('移动文件夹', 'Move folder'),
  remove: tr('删除文件夹', 'Delete folder'),
}))
type Operation = keyof typeof titles.value
const active = shallowRef<{ op: Operation; id: string; name: string; previous: string | null }>()
const target = ref<string | null>(null)
const name = ref('')
const recursive = ref(false)
const choices = shallowRef<ChoicePage>()
const busy = ref(false)
const error = ref('')
const version = ref(0)
let fallback: string | undefined
function missing() {
  if (fallback !== undefined) router.replace({ query: { folder: fallback } })
}
const rename = c.fields.some(
  (f) => f.name === c.display && f.writable && f.operators.includes('eq'),
)
function menu(node: Row, previous: string | null) {
  const id = node[c.key]
  const items: DropdownMenuItem[] = []
  const action = (op: Operation, icon: string) =>
    items.push({
      label: titles.value[op],
      icon,
      color: op === 'remove' ? 'error' : undefined,
      onSelect: () => open(op, id, node[c.display], previous),
    })
  if (rename) action('rename', 'i-lucide-pencil')
  if (parent.creatable && c.moveAction) action('move', 'i-lucide-folder-input')
  if (c.archives)
    items.push({
      label: tr('下载文件夹', 'Download folder'),
      icon: 'i-lucide-file-archive',
      onSelect: () => emit('archive', id),
    })
  if (c.canDelete && c.removeFolders) action('remove', 'i-lucide-trash-2')
  return items
}
async function open(op: Operation, id: string, current: string, previous: string | null) {
  const task = (active.value = { op, id, name: current, previous })
  name.value = current
  target.value = previous
  recursive.value = false
  error.value = ''
  choices.value = undefined
  if (op !== 'move') return
  try {
    const pages = await options(c, [c], { [parent.name]: previous })
    if (task === active.value) choices.value = pages[parent.name]
  } catch (e) {
    if (task === active.value) error.value = message(e)
  }
}
async function save() {
  if (!active.value || busy.value) return
  const { op, id, name: before, previous } = active.value
  busy.value = true
  error.value = ''
  try {
    if (op === 'rename')
      await change(
        c,
        'update',
        { [c.display]: name.value.trim() },
        { [c.key]: { eq: id }, [c.display]: { eq: before } },
      )
    else if (op === 'move') await moveNodes(c, [{ id, previous }], target.value)
    else {
      await removeFolders([{ id, name: before, previous }], recursive.value)
      fallback = recursive.value ? (previous ?? '') : undefined
      if (directory === id) await router.replace({ query: { folder: previous ?? '' } })
    }
    active.value = undefined
    version.value++
    emit('changed')
  } catch (e) {
    error.value =
      op === 'move'
        ? tr(
            '移动失败，请刷新后选择当前目录和下级以外的位置。',
            'Refresh and select a location outside this folder and its descendants.',
          )
        : op === 'remove'
          ? tr(
              '删除失败，请刷新目录并检查文件引用。',
              'Could not delete. Refresh the folder and check file references.',
            )
          : message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <FolderTree
    :key="version"
    :directory="directory"
    :c="c"
    :parent="parent"
    :changes="changes"
    :mine="mine"
    :recent="recent"
    :menu="menu"
    @missing="missing"
    @identity="emit('identity', $event)" />
  <UModal
    :open="!!active"
    :dismissible="!busy"
    :close="false"
    :title="active && titles[active.op]"
    :description="active?.name"
    @update:open="!$event && !busy && (active = undefined)">
    <template #body>
      <form v-if="active" class="grid gap-4" @submit.prevent="save">
        <label v-if="active.op === 'rename'" class="control">
          {{ tr('文件夹名称', 'Folder name') }}
          <input v-model="name" required maxlength="255" autofocus />
        </label>
        <template v-else-if="active.op === 'move'">
          <RelationInput v-if="choices" v-model="target" :page="choices" :title="label(parent)" />
          <UIcon v-else-if="!error" name="i-lucide-loader-circle" class="animate-spin" />
        </template>
        <FolderRemoval v-else v-model="recursive" />
        <p v-if="error" class="warning" role="alert">{{ error }}</p>
        <div class="flex gap-2 justify-end">
          <UButton variant="ghost" color="neutral" :disabled="busy" @click="active = undefined">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            type="submit"
            :color="active.op === 'remove' ? 'error' : 'primary'"
            :loading="busy"
            :disabled="
              active.op === 'rename'
                ? !name.trim() || name.trim() === active.name
                : active.op === 'move' &&
                  (!choices || target === active.previous || target === active.id)
            ">
            {{ active.op === 'remove' ? tr('删除', 'Delete') : tr('保存', 'Save') }}
          </UButton>
        </div>
      </form>
    </template>
  </UModal>
</template>
