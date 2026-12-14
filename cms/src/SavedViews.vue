<script setup lang="ts">
import { ref, onUnmounted } from 'vue'
import { request, watchRows, type Row } from './api'
import { tr, display, message } from './locale'
const { collection, settings } = defineProps<{ collection: string; settings: Row }>()
const emit = defineEmits<{ close: []; apply: [Row]; defaults: [] }>()
const editing = ref<Row>(),
  isDefault = ref(false),
  replaceSettings = ref(false),
  name = ref(''),
  audience = ref('private'),
  error = ref(''),
  pending = ref(false)
const page = ref<{ items: Row[]; canShare: boolean; canSetSharedDefault: boolean }>({
  items: [],
  canShare: false,
  canSetSharedDefault: false,
})
const stop = watchRows<typeof page.value>(
  'subscription Views($collection:String!){rows:bookmarks(collection:$collection){canShare canSetSharedDefault items{id isDefault revision name settings audience mine}}}',
  { collection },
  (data) => (page.value = data),
  () => (error.value = message(Error('connection'))),
)
onUnmounted(stop)
function edit(v?: Row) {
  isDefault.value = !!v?.isDefault
  editing.value = v
  name.value = v?.name ?? ''
  audience.value = page.value.canShare ? (v?.audience ?? 'private') : 'private'
  replaceSettings.value = false
}
async function save(id?: string) {
  if (pending.value) return
  pending.value = true
  error.value = ''
  try {
    const changed = id
      ? page.value.items.find((v) => v.id === id)?.isDefault
      : isDefault.value || editing.value?.isDefault
    if (id) {
      await request('mutation Remove($id:ID!){deleteBookmark(id:$id)}', { id })
      if (editing.value?.id === id) edit()
    } else {
      await request(
        'mutation Save($isDefault:Boolean,$id:ID,$revision:Int,$collection:String!,$name:String!,$audience:String!,$settings:String!){saveBookmark(isDefault:$isDefault,id:$id,revision:$revision,collection:$collection,name:$name,audience:$audience,settings:$settings)}',
        {
          isDefault:
            isDefault.value && (audience.value === 'private' || page.value.canSetSharedDefault),
          id: editing.value?.id,
          revision: editing.value?.revision,
          collection,
          name: name.value,
          audience: audience.value,
          settings:
            editing.value && !replaceSettings.value
              ? editing.value.settings
              : JSON.stringify(settings),
        },
      )
      emit('close')
    }
    if (changed) emit('defaults')
  } catch (e) {
    error.value = message(e)
  } finally {
    pending.value = false
  }
}
</script>
<template>
  <form @submit.prevent="save()">
    <div class="body">
      <p v-if="error" class="warning" role="alert">{{ error }}</p>
      <div v-for="v in page.items" :key="v.id" class="line">
        <UButton variant="link" @click="emit('apply', JSON.parse(v.settings))">
          {{ v.name }}
        </UButton>
        <small>{{ display(v.audience) }}</small>
        <small v-if="v.isDefault" class="text-primary">{{ tr('默认', 'Default') }}</small>
        <UButton
          v-if="v.mine"
          class="ml-auto"
          :aria-label="tr('编辑视图', 'Edit view') + ' ' + v.name"
          :disabled="pending"
          color="neutral"
          variant="ghost"
          icon="i-lucide-pencil"
          @click="edit(v)" />
        <UButton
          v-if="v.mine"
          :aria-label="tr('删除视图', 'Delete view') + ' ' + v.name"
          :disabled="pending"
          color="error"
          variant="ghost"
          icon="i-lucide-trash"
          @click="save(v.id)" />
      </div>
      <label v-if="editing">
        <input v-model="replaceSettings" type="checkbox" />
        {{ tr('用当前布局和筛选覆盖原配置', 'Replace settings with current layout and filters') }}
      </label>
      <input v-model.trim="name" maxlength="100" :placeholder="tr('视图名称', 'View name')" />
      <select v-if="page.canShare" v-model="audience" :aria-label="tr('共享范围', 'Share with')">
        <option
          v-for="role in ['private', 'team', 'editor', 'reader', 'publisher']"
          :key="role"
          :value="role">
          {{ display(role) }}
        </option>
      </select>
      <label v-if="audience === 'private' || page.canSetSharedDefault">
        <input v-model="isDefault" type="checkbox" />
        {{ tr('设为该范围的默认视图', 'Use as default for this audience') }}
      </label>
    </div>
    <div class="actions">
      <UButton color="neutral" variant="ghost" @click="emit('close')">
        {{ tr('取消', 'Cancel') }}
      </UButton>
      <UButton type="submit" :loading="pending" :disabled="!name">
        {{ editing ? tr('更新视图', 'Update view') : tr('保存当前视图', 'Save current view') }}
      </UButton>
    </div>
  </form>
</template>
