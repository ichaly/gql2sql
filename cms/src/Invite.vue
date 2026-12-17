<script setup lang="ts">
import { ref } from 'vue'
import { request, type Field } from './api'
import { tr, roleLabel } from './locale'
defineProps<{ role: Field }>()
const emit = defineEmits<{ done: [] }>()
const open = ref(false),
  name = ref(''),
  email = ref(''),
  subject = ref(''),
  selected = ref('reader'),
  resending = ref(false),
  sent = ref(false),
  busy = ref(false),
  error = ref(false)
defineExpose({
  open,
  resend(address: string, role: string) {
    email.value = address
    selected.value = role
    resending.value = open.value = true
  },
})
function close() {
  if (busy.value) return
  if (sent.value) emit('done')
  open.value = sent.value = resending.value = false
  name.value = email.value = subject.value = ''
  error.value = false
  selected.value = 'reader'
}
async function invite() {
  if (busy.value) return
  busy.value = true
  error.value = false
  try {
    await request(
      'mutation Invite($name:String,$email:[String!]!,$role:String!,$subject:String){inviteUser(name:$name,email:$email,role:$role,subject:$subject)}',
      {
        name: email.value.includes(',') ? undefined : name.value,
        email: email.value.split(',').map((value) => value.trim()),
        role: selected.value,
        subject: subject.value || undefined,
      },
    )
    sent.value = true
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
        <form v-if="open" @submit.prevent="sent ? close() : invite()">
          <div class="body">
            <h2>
              {{ resending ? tr('重发邀请', 'Resend invitation') : tr('邀请用户', 'Invite user') }}
            </h2>
            <p v-if="sent" role="status">
              {{
                tr(
                  '邀请已提交，已激活或停用的账号会跳过。',
                  'Invitations submitted. Active and suspended accounts are skipped.',
                )
              }}
            </p>
            <template v-else>
              <p v-if="error" role="alert">
                {{
                  tr(
                    '邀请失败，请检查姓名和邮箱是否可用。',
                    'Invitation failed. Check name and email.',
                  )
                }}
              </p>
              <label v-if="!resending && !email.includes(',')" class="control">
                {{ tr('姓名', 'Name') }}
                <input v-model.trim="name" maxlength="80" />
              </label>
              <label class="control">
                {{ tr('邮箱', 'Email') }}
                <input
                  v-model.trim="email"
                  type="email"
                  multiple
                  required
                  :readonly="resending"
                  :placeholder="
                    tr('多个邮箱用逗号分隔，最多 100 个', 'Separate up to 100 emails with commas')
                  " />
              </label>
              <label class="control">
                {{ tr('邮件主题（选填）', 'Email subject (optional)') }}
                <input v-model.trim="subject" maxlength="120" />
              </label>
              <label class="control">
                {{ tr('角色', 'Role') }}
                <select v-model="selected">
                  <option v-for="v in role.options" :key="v" :value="v">{{ roleLabel(v) }}</option>
                </select>
              </label>
            </template>
          </div>
          <div class="actions">
            <UButton v-if="!sent" color="neutral" variant="ghost" :disabled="busy" @click="close">
              {{ tr('取消', 'Cancel') }}
            </UButton>
            <UButton type="submit" :loading="busy">
              {{ sent ? tr('完成', 'Done') : tr('发送邀请', 'Send invitation') }}
            </UButton>
          </div>
        </form>
      </div>
    </dialog>
  </Teleport>
</template>
