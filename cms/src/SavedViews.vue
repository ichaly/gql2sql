<script setup lang="ts">
import { ref, watch } from 'vue'
import { validFilters } from './data'
import { request, watchRows, type Collection, type Row } from './api'
import { useRoles } from './useRoles'
import { tr, roleLabel, message } from './locale'
const { collection, settings, all } = defineProps<{
  collection: Collection
  settings: Row
  all: Collection[]
}>()
const emit = defineEmits<{ close: []; apply: [Row]; defaults: [] }>()
const editing = ref<Row>(),
  isDefault = ref(false),
  replaceSettings = ref(false),
  name = ref(''),
  audience = ref('private'),
  error = ref(''),
  pending = ref(false)
const page = ref<{ items: Row[]; hasMore: boolean; canShare: boolean; canSetSharedDefault: boolean }>({
  items: [],
  hasMore: false,
  canShare: false,
  canSetSharedDefault: false,
})
const roles = useRoles(() => page.value.canShare, error)
const offset = ref(0)
const refresh = ref(0)
const limit = 25
watch([offset, refresh], ([start, version], _, cleanup) => {
  page.value.items = []
  page.value.hasMore = false
  cleanup(watchRows<typeof page.value>(
    'subscription Views($collection:String!,$limit:Int!,$offset:Int!){rows:bookmarks(collection:$collection,limit:$limit,offset:$offset){hasMore canShare canSetSharedDefault items{id isDefault revision name settings audience mine}}}',
    { collection: collection.name, limit, offset: start },
    (data) => {
      if (offset.value !== start || refresh.value !== version) return
      if (start && !data.items.length) offset.value -= limit
      else page.value = data
    },
    () => (error.value = message(Error('connection'))),
  ))
}, { immediate: true })
function edit(v?: Row) {
  isDefault.value = !!v?.isDefault
  editing.value = v
  name.value = v?.name ?? ''
  audience.value = page.value.canShare ? (v?.audience ?? 'private') : 'private'
  replaceSettings.value = false
}
const selected = ref(new Map<string, Row>())
const confirmDelete = ref(false)
function toggle(row: Row) {
  confirmDelete.value = false
  if (selected.value.has(row.id)) selected.value.delete(row.id)
  else selected.value.set(row.id, row)
}
async function save(mode: 'save' | 'copy' | 'share' | 'remove' = 'save', single?: Row) {
  if (pending.value) return
  const rows = single ? [single] : [...selected.value.values()]
  const remove = mode === 'remove'
  if (remove && !single && !confirmDelete.value) {
    confirmDelete.value = true
    return
  }
  pending.value = true
  error.value = ''
  try {
    let items: Row[]
    let changed = mode !== 'copy' && rows.some((v) => v.isDefault)
    if (mode === 'save') {
      const keep = editing.value && !replaceSettings.value
      if (!keep && !validFilters(collection, settings, all)) {
        error.value = tr('请补全或移除无效的筛选条件。', 'Complete or remove invalid filters.')
        return
      }
      changed = isDefault.value || !!editing.value?.isDefault
      items = [{
        isDefault: isDefault.value && (audience.value === 'private' || page.value.canSetSharedDefault),
        id: editing.value?.id,
        revision: editing.value?.revision,
        name: name.value,
        audience: audience.value,
        settings: keep ? editing.value!.settings : JSON.stringify(settings),
      }]
    } else {
      items = rows.map(({ id, revision, name, settings }) => {
        if (remove) return { id, revision }
        if (mode === 'copy') return {
          name: [...name].slice(0, 90).join('') + tr(' 副本', ' Copy'), audience: 'private', settings,
        }
        return { id, revision, name, settings, audience: audience.value }
      })
    }
    await request(remove
      ? 'mutation Remove($collection:String!,$items:[BookmarkKey!]!){deleteBookmarks(collection:$collection,items:$items)}'
      : 'mutation Save($collection:String!,$items:[BookmarkInput!]!){saveBookmarks(collection:$collection,items:$items)}',
      { collection: collection.name, items })
    if (changed) emit('defaults')
    if (mode === 'save') emit('close')
    else {
      if (!single || editing.value?.id === single.id) edit()
      selected.value.clear()
      // A new selection must not snapshot the revision from before this write.
      refresh.value++
    }
  } catch (e) {
    error.value = message(e)
  } finally {
    confirmDelete.value = false
    pending.value = false
  }
}
</script>
<template>
  <form @submit.prevent="!selected.size && save()">
    <div class="body">
      <p v-if="error" class="warning" role="alert">{{ error }}</p>
      <div v-for="v in page.items" :key="v.id" class="line">
        <input v-if="v.mine" type="checkbox" :aria-label="tr('选择视图', 'Select view') + ' ' + v.name"
          :checked="selected.has(v.id)" :disabled="pending || !!editing || (selected.size >= 200 && !selected.has(v.id))"
          @change="toggle(v)" />
        <UButton variant="link" @click="emit('apply', JSON.parse(v.settings))">
          {{ v.name }}
        </UButton>
        <small>{{ roleLabel(v.audience) }}</small>
        <small v-if="v.isDefault" class="text-primary">{{ tr('默认', 'Default') }}</small>
        <UButton
          v-if="v.mine"
          class="ml-auto"
          :aria-label="tr('编辑视图', 'Edit view') + ' ' + v.name"
          :disabled="pending || !!selected.size"
          color="neutral"
          variant="ghost"
          icon="i-lucide-pencil"
          @click="edit(v)" />
        <UButton
          v-if="v.mine"
          :aria-label="tr('删除视图', 'Delete view') + ' ' + v.name"
          :disabled="pending || !!selected.size"
          color="error"
          variant="ghost"
          icon="i-lucide-trash"
          @click="save('remove', v)" />
      </div>
      <div v-if="offset || page.hasMore" class="line justify-end">
        <UButton variant="ghost" :disabled="!offset || pending" @click="offset -= limit">
          {{ tr('上一页', 'Previous') }}
        </UButton>
        <span>{{ offset / limit + 1 }}</span>
        <UButton variant="ghost" :disabled="!page.hasMore || pending" @click="offset += limit">
          {{ tr('下一页', 'Next') }}
        </UButton>
      </div>
      <label v-if="editing">
        <input v-model="replaceSettings" type="checkbox" />
        {{ tr('用当前布局和筛选覆盖原配置', 'Replace settings with current layout and filters') }}
      </label>
      <input v-if="!selected.size" v-model.trim="name" maxlength="100" :placeholder="tr('视图名称', 'View name')" />
      <select v-if="page.canShare" v-model="audience" :aria-label="tr('共享范围', 'Share with')">
        <option v-for="role in ['private', 'team', ...roles]" :key="role" :value="role">
          {{ roleLabel(role) }}
        </option>
      </select>
      <p v-if="selected.size" class="text-sm">
        {{ tr('已选', 'Selected') }} {{ selected.size }} ·
        {{ confirmDelete ? tr('确认删除所选视图？', 'Delete selected views?') :
          tr('副本仅自己可见。更改共享范围会取消默认设置。', 'Copies are private. Changing access clears defaults.') }}
      </p>
      <label v-else-if="audience === 'private' || page.canSetSharedDefault">
        <input v-model="isDefault" type="checkbox" />
        {{ tr('设为该范围的默认视图', 'Use as default for this audience') }}
      </label>
    </div>
    <div class="actions">
      <UButton color="neutral" variant="ghost" @click="emit('close')">
        {{ tr('取消', 'Cancel') }}
      </UButton>
      <template v-if="selected.size">
        <UButton v-if="!confirmDelete" color="neutral" variant="outline" :disabled="pending" @click="save('copy')">
          {{ tr('复制所选', 'Duplicate selected') }}
        </UButton>
        <UButton v-if="page.canShare && !confirmDelete" :disabled="pending" @click="save('share')">
          {{ tr('应用共享范围', 'Apply access') }}
        </UButton>
        <UButton color="error" :disabled="pending" @click="save('remove')">
          {{ confirmDelete ? tr('确认删除', 'Confirm deletion') : tr('删除所选', 'Delete selected') }}
        </UButton>
      </template>
      <UButton v-else type="submit" :loading="pending" :disabled="!name">
        {{ editing ? tr('更新视图', 'Update view') : tr('保存当前视图', 'Save current view') }}
      </UButton>
    </div>
  </form>
</template>
