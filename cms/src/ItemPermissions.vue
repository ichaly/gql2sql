<script setup lang="ts">
import { computed, ref } from 'vue'
import { request, type Collection } from './api'
import type { membershipLinks } from './data'
import { label, message, tr } from './locale'

const { c, id } = defineProps<{
  c: Collection
  id: string
  links: ReturnType<typeof membershipLinks>
}>()
const rights = ref<{
  update: string[]
  delete: boolean
  memberships: string[]
  transitions: string[]
}>()
const error = ref('')
const fields = computed(() =>
  c.fields.filter((f) => rights.value?.update.includes(f.name)).map(label),
)
let version = 0
async function check(event: Event) {
  const seq = ++version
  rights.value = undefined
  error.value = ''
  if (!(event.target as HTMLDetailsElement).open) return
  try {
    const { cmsItemPermissions } = await request(
      'query ItemPermissions($collection:CmsCollectionName!,$id:ID!){cmsItemPermissions(collection:$collection,id:$id){update delete memberships transitions}}',
      { collection: c.name, id },
    )
    if (!cmsItemPermissions) throw Error('stale')
    if (seq === version) rights.value = cmsItemPermissions
  } catch (e) {
    if (seq === version) error.value = message(e)
  }
}
</script>
<template>
  <details @toggle="check" class="rounded-lg border border-default p-3">
    <summary class="cursor-pointer">{{ tr('我的权限', 'My permissions') }}</summary>
    <p v-if="error" role="alert">{{ error }}</p>
    <dl v-else-if="rights" class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
      <dt>{{ tr('可修改字段', 'Editable fields') }}</dt>
      <dd>{{ fields.join(tr('、', ', ')) || tr('无', 'None') }}</dd>
      <dt>{{ tr('删除此记录', 'Delete this item') }}</dt>
      <dd>{{ rights.delete ? tr('允许', 'Allowed') : tr('不允许', 'Not allowed') }}</dd>
      <dt>{{ tr('集合内新增', 'Create in collection') }}</dt>
      <dd>{{ c.canCreate ? tr('允许', 'Allowed') : tr('不允许', 'Not allowed') }}</dd>
      <template v-if="c.transitions.length">
        <dt>{{ tr('可执行操作', 'Available actions') }}</dt>
        <dd>
          {{
            c.transitions
              .filter((t) => rights?.transitions.includes(t.name))
              .map(label)
              .join(tr('、', ', ')) || tr('无', 'None')
          }}
        </dd>
      </template>
      <template v-if="links.length">
        <dt>{{ tr('可修改关联', 'Editable relationships') }}</dt>
        <dd>
          {{
            links
              .filter(({ link }) => rights?.memberships.includes(link.name))
              .map(({ target }) => label(target))
              .join(tr('、', ', ')) || tr('无', 'None')
          }}
        </dd>
      </template>
    </dl>
    <p v-else>{{ tr('加载中', 'Loading') }}</p>
  </details>
</template>
