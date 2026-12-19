<script setup lang="ts">
import { ref, shallowRef } from 'vue'
import { useToast } from '@nuxt/ui/composables'
import { request, type Collection } from './api'
import { listChoices, type ChoicePage } from './data'
import { tr, message } from './locale'
import RelationInput from './RelationInput.vue'

const { directory } = defineProps<{ directory: Collection }>()
const emit = defineEmits<{ done: [] }>()
const toast = useToast()
const choices = shallowRef<ChoicePage>()
const recipients = ref<string[]>([])
const subject = ref('')
const body = ref('')
const busy = ref(false)
const error = ref('')
let requestId = ''

async function compose() {
  busy.value = true
  try {
    choices.value = { target: directory, rows: await listChoices(directory) }
    requestId = crypto.randomUUID()
    recipients.value = []
    subject.value = body.value = error.value = ''
  } catch (e) {
    toast.add({ title: message(e), color: 'error' })
  } finally {
    busy.value = false
  }
}
async function send() {
  if (busy.value || !recipients.value.length || !subject.value.trim()) return
  busy.value = true
  error.value = ''
  try {
    await request(
      'mutation Send($requestId:ID!,$ids:[ID!]!,$subject:String!,$message:String){sendNotification(requestId:$requestId,recipients:$ids,subject:$subject,message:$message)}',
      { requestId, ids: recipients.value, subject: subject.value, message: body.value },
    )
    choices.value = undefined
    toast.add({ title: tr('通知已发送', 'Notification sent') })
    emit('done')
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <UButton icon="i-lucide-send" :loading="busy" @click="compose">
    {{ tr('发送通知', 'Send notification') }}
  </UButton>
  <UModal
    :open="!!choices"
    :dismissible="!busy"
    :close="false"
    :title="tr('发送通知', 'Send notification')"
    :description="tr('最多选择 100 位活跃账号', 'Select up to 100 active accounts')"
    @update:open="!$event && !busy && (choices = undefined)">
    <template #body>
      <form v-if="choices" class="grid gap-4" @submit.prevent="send">
        <RelationInput
          v-model="recipients"
          :page="choices"
          multiple
          required
          :title="tr('接收人', 'Recipients')"
          class="max-h-48 overflow-auto" />
        <label class="control">
          {{ tr('主题', 'Subject') }}
          <input v-model="subject" maxlength="120" required />
        </label>
        <label class="control">
          {{ tr('正文', 'Message') }}
          <textarea v-model="body" maxlength="4000" rows="4" />
        </label>
        <p v-if="error" role="alert" class="warning">{{ error }}</p>
        <div class="flex gap-2 justify-end">
          <UButton variant="ghost" color="neutral" :disabled="busy" @click="choices = undefined">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            type="submit"
            :disabled="!subject.trim() || !recipients.length || recipients.length > 100"
            :loading="busy">
            {{ tr('发送', 'Send') }}
          </UButton>
        </div>
      </form>
    </template>
  </UModal>
</template>
