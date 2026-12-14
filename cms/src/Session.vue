<script setup lang="ts">
import { ref } from 'vue'
import { request, factors, type Row } from './api'
import { tr } from './locale'
const emit = defineEmits<{ renewed: [] }>()
const open = ref(false),
  busy = ref(false),
  current = ref(''),
  password = ref(''),
  error = ref(''),
  enabled = ref<boolean>(),
  enroll = ref<Row>(),
  otp = ref(''),
  factor = ref(false)
function close() {
  open.value = factor.value = false
  enroll.value = enabled.value = undefined
  otp.value = current.value = password.value = error.value = ''
}
async function security() {
  open.value = true
  if (!factors.value) return
  try {
    enabled.value = (await request('{twoFactorEnabled}')).twoFactorEnabled
  } catch {
    error.value = tr('无法读取双因素认证状态。', 'Cannot load two-factor status.')
  }
}
async function save(renew = false) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  const token = sessionStorage.cmsToken
  try {
    let result: Row
    if (renew) result = await request('mutation Renew{token:refreshSession}')
    else if (!factor.value)
      result = await request(
        'mutation ChangePassword($current:String!,$password:String!){token:changePassword(current:$current,password:$password)}',
        { current: current.value, password: password.value },
      )
    else if (enabled.value)
      result = await request('mutation Disable($otp:String!){token:disableTwoFactor(otp:$otp)}', {
        otp: otp.value,
      })
    else if (enroll.value)
      result = await request(
        'mutation Enable($otp:String!,$ticket:String!){token:enableTwoFactor(otp:$otp,ticket:$ticket)}',
        { otp: otp.value, ticket: enroll.value.ticket },
      )
    else {
      enroll.value = (
        await request(
          'mutation Setup($password:String!){generateTwoFactorSecret(password:$password){secret qr ticket}}',
          { password: current.value },
        )
      ).generateTwoFactorSecret
      current.value = ''
      return
    }
    if (token !== sessionStorage.cmsToken) return
    sessionStorage.cmsToken = result.token
    close()
    emit('renewed')
  } catch {
    error.value = renew
      ? tr('续期失败，请重新登录。', 'Sign in again to renew your session.')
      : factor.value
        ? tr('请核对密码或使用新的动态码。', 'Check your password or enter a fresh code.')
        : tr('修改失败，请核对当前密码和新密码。', 'Check the current and new passwords.')
    otp.value = ''
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <button @click="security">
    <UIcon name="i-lucide-key-round" />
    {{ tr('账号安全', 'Account security') }}
  </button>
  <Teleport to="body">
    <dialog :open="open" @keydown.esc="!busy && close()">
      <div class="panel">
        <form v-if="open" @submit.prevent="save()">
          <div class="body">
            <h2>
              {{
                factor
                  ? tr('双因素认证', 'Two-factor authentication')
                  : tr('账号安全', 'Account security')
              }}
            </h2>
            <p v-if="error" role="alert" class="warning">{{ error }}</p>
            <template v-if="!factor">
              <UButton variant="outline" :disabled="busy" @click="save(true)">
                {{ tr('续期当前会话', 'Renew session') }}
              </UButton>
              <UButton
                v-if="enabled !== undefined"
                variant="outline"
                :disabled="busy"
                @click="factor = true">
                {{
                  enabled
                    ? tr('关闭双因素认证', 'Disable two-factor authentication')
                    : tr('启用双因素认证', 'Enable two-factor authentication')
                }}
              </UButton>
            </template>
            <label v-if="!factor || (!enabled && !enroll)" class="control">
              {{ tr('当前密码', 'Current password') }}
              <input v-model="current" type="password" required autocomplete="current-password" />
            </label>
            <template v-if="!factor">
              <label class="control">
                {{ tr('新密码', 'New password') }}
                <input v-model="password" type="password" required autocomplete="new-password" />
              </label>
              <p>
                {{
                  tr(
                    '新密码需为 12 至 72 字节。修改后，其他设备需要重新登录。',
                    'Use 12–72 bytes. Other devices will be signed out.',
                  )
                }}
              </p>
            </template>
            <template v-if="enroll">
              <p>
                {{
                  tr(
                    '用验证器扫码或手动录入密钥，10 分钟内完成验证。',
                    'Scan or enter this key in your authenticator within 10 minutes.',
                  )
                }}
              </p>
              <img
                :src="enroll.qr"
                width="192"
                height="192"
                :alt="tr('验证器二维码', 'Authenticator QR code')"
                class="mx-auto" />
              <input readonly :aria-label="tr('手动密钥', 'Setup key')" :value="enroll.secret" />
            </template>
            <label v-if="factor && (enabled || enroll)" class="control">
              {{ tr('动态码', 'One-time code') }}
              <input
                v-model.trim="otp"
                required
                inputmode="numeric"
                autocomplete="one-time-code"
                pattern="[0-9]{6}" />
            </label>
          </div>
          <div class="actions">
            <UButton variant="ghost" color="neutral" :disabled="busy" @click="close">
              {{ tr('取消', 'Cancel') }}
            </UButton>
            <UButton type="submit" :loading="busy">
              {{
                !factor
                  ? tr('修改密码', 'Change password')
                  : enabled
                    ? tr('确认关闭', 'Disable')
                    : enroll
                      ? tr('确认启用', 'Enable')
                      : tr('生成密钥', 'Generate key')
              }}
            </UButton>
          </div>
        </form>
      </div>
    </dialog>
  </Teleport>
</template>
