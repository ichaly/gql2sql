<script setup lang="ts">
import { ref } from 'vue'
import { request, type Field } from './api'
import { tr, display } from './locale'
defineProps<{ role: Field }>()
const emit = defineEmits<{ done: [] }>()
const open = ref(false),
  name = ref(''),
  email = ref(''),
  selected = ref('reader'),
  code = ref(''),
  busy = ref(false),
  error = ref(false)
function close() {
  open.value = false
  if (code.value) emit('done')
  name.value = email.value = code.value = ''
  error.value = false
  selected.value = 'reader'
}
async function invite() {
  if (busy.value) return
  busy.value = true
  error.value = false
  try {
    const data = await request(
      'mutation Invite($name:String!,$email:String!,$role:String!){inviteUser(name:$name,email:$email,role:$role)}',
      { name: name.value, email: email.value, role: selected.value },
    )
    code.value = data.inviteUser
  } catch {
    error.value = true
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <UButton icon="i-lucide-user-plus" @click="open = true">
    {{ tr('邀请用户', 'Invite user') }}
  </UButton>
  <Teleport to="body">
    <dialog :open="open" @keydown.esc="close">
      <div class="panel">
        <form v-if="open" @submit.prevent="code ? close() : invite()">
          <div class="body">
            <h2>{{ tr('邀请用户', 'Invite user') }}</h2>
            <template v-if="code">
              <p>
                {{
                  tr(
                    '请私下交付激活码，有效期 12 小时，只显示一次。',
                    'Share privately. This code expires in 12 hours and is shown once.',
                  )
                }}
              </p>
              <input readonly :value="code" :aria-label="tr('激活码', 'Invitation code')" />
            </template>
            <template v-else>
              <p v-if="error" role="alert">
                {{
                  tr(
                    '邀请失败，请检查姓名和邮箱是否可用。',
                    'Invitation failed. Check name and email.',
                  )
                }}
              </p>
              <label class="control">
                {{ tr('姓名', 'Name') }}
                <input v-model.trim="name" required maxlength="80" />
              </label>
              <label class="control">
                {{ tr('邮箱', 'Email') }}
                <input v-model.trim="email" type="email" required maxlength="254" />
              </label>
              <label class="control">
                {{ tr('角色', 'Role') }}
                <select v-model="selected">
                  <option v-for="v in role.options" :key="v" :value="v">{{ display(v) }}</option>
                </select>
              </label>
            </template>
          </div>
          <div class="actions">
            <UButton v-if="!code" color="neutral" variant="ghost" :disabled="busy" @click="close">
              {{ tr('取消', 'Cancel') }}
            </UButton>
            <UButton type="submit" :loading="busy">
              {{ code ? tr('完成', 'Done') : tr('生成激活码', 'Generate code') }}
            </UButton>
          </div>
        </form>
      </div>
    </dialog>
  </Teleport>
</template>
