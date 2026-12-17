<script setup lang="ts">
import { ref } from 'vue'
import { request } from './api'
import { english, tr } from './locale'

const enabled = ref<boolean>()
const busy = ref(false)
const failed = ref(false)
async function preference(value?: boolean) {
  if (busy.value) return
  busy.value = true
  failed.value = false
  try {
    enabled.value = value === undefined
      ? (await request('{accountPreferences{emailNotifications}}')).accountPreferences.emailNotifications
      : (await request(
          'mutation Delivery($value:Boolean!){setEmailNotifications(emailNotifications:$value)}',
          { value },
        )).setEmailNotifications
  } catch {
    failed.value = true
  } finally {
    busy.value = false
  }
}
void preference()
</script>
<template>
  <USwitch
    v-if="enabled !== undefined"
    :key="String(english)"
    :label="tr('邮件通知', 'Email notifications')"
    :model-value="enabled"
    :disabled="busy"
    @update:model-value="preference" />
  <UButton v-if="failed" variant="ghost" :disabled="busy" @click="preference()">
    {{ tr('邮件偏好同步失败，重新读取', 'Reload email preference') }}
  </UButton>
</template>
