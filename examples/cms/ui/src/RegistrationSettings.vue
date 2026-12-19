<script setup lang="ts">
import TextFilter from './TextFilter.vue'
import { ref } from 'vue'
import { request, registrationSettings, type Field, type Row } from './api'
import { roleLabel, tr } from './locale'

defineProps<{ role: Field }>()
const selected = ref<string | null>(null)
const open = ref(false)
const enabled = ref(false)
const verifyEmail = ref(true)
const pattern = ref<Row>({})
const busy = ref(false)
const issue = ref('')
const original = ref<Row>()

async function edit() {
  if (busy.value) return
  open.value = busy.value = true
  original.value = undefined
  issue.value = ''
  try {
    const row = await registrationSettings(true)
    verifyEmail.value = row.verifyEmail === 1
    selected.value = row.defaultRole
    enabled.value = row.enabled === 1
    pattern.value = JSON.parse(row.emailFilter)
    original.value = row
  } catch {
    issue.value = tr(
      '无法读取注册设置，请重试。',
      'Could not load registration settings. Try again.',
    )
  } finally {
    busy.value = false
  }
}
async function save() {
  if (!original.value || busy.value) return
  busy.value = true
  issue.value = ''
  try {
    const old = original.value
    const { registrationSettings } = await request(
      `mutation Settings($where:RegistrationSettingsWhere!,$patch:RegistrationSettingsPatch!){
        registrationSettings(where:$where,update:$patch){enabled}
      }`,
      {
        where: {
          id: { eq: 1 },
          enabled: { eq: old.enabled },
          emailFilter: { eq: old.emailFilter },
          defaultRole: old.defaultRole === null ? { isNull: true } : { eq: old.defaultRole },
          verifyEmail: old.verifyEmail === undefined ? undefined : { eq: old.verifyEmail },
        },
        patch: {
          enabled: Number(enabled.value),
          emailFilter: pattern.value,
          defaultRole: selected.value,
          verifyEmail: old.verifyEmail === undefined ? undefined : Number(verifyEmail.value),
        },
      },
    )
    if (registrationSettings.length) open.value = false
    else issue.value = tr('设置已变更，请重新打开。', 'Settings changed. Reopen this dialog.')
  } catch {
    issue.value = tr(
      '保存失败，请检查角色、邮箱规则和权限。',
      'Check the role, email filter and permissions.',
    )
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <UButton color="neutral" variant="outline" @click="edit">
    {{ tr('注册设置', 'Registration settings') }}
  </UButton>
  <Teleport to="body">
    <dialog :open="open" @keydown.esc="!busy && (open = false)">
      <div class="panel">
        <form v-if="open" @submit.prevent="save">
          <div class="body">
            <h2>{{ tr('注册设置', 'Registration settings') }}</h2>
            <p v-if="issue" role="alert">{{ issue }}</p>
            <p v-if="busy && !original" role="status">{{ tr('正在加载…', 'Loading…') }}</p>
            <template v-if="original">
              <UCheckbox
                v-model="enabled"
                :disabled="busy"
                :label="tr('允许自助注册', 'Allow public registration')" />
              <UCheckbox
                v-if="original.verifyEmail !== undefined"
                v-model="verifyEmail"
                :disabled="busy"
                :label="tr('注册时验证邮箱', 'Require email verification')"
                :description="
                  tr(
                    '关闭后，新账号无需验证邮箱即可登录。',
                    'When off, new accounts can sign in without verifying their email.',
                  )
                " />
              <label class="control">
                {{ tr('默认注册角色', 'Default registration role') }}
                <select v-model="selected" :disabled="busy">
                  <option :value="null">{{ tr('不分配角色', 'No role') }}</option>
                  <option v-for="v in role.options" :key="v" :value="v">{{ roleLabel(v) }}</option>
                </select>
              </label>
              <p class="text-muted text-sm">
                {{
                  tr(
                    '仅应用于新账号，待验证账号保留原角色。',
                    'Applies only to new accounts. Pending accounts keep their role.',
                  )
                }}
              </p>
              <fieldset :disabled="busy">
                <legend>{{ tr('邮箱规则', 'Email filter') }}</legend>
                <TextFilter v-model="pattern" />
              </fieldset>
              <p class="text-muted text-sm">
                {{ tr('匹配转为小写后的完整邮箱。', 'Matches the full lowercase email address.') }}
              </p>
            </template>
          </div>
          <div class="actions">
            <UButton color="neutral" variant="ghost" :disabled="busy" @click="open = false">
              {{ tr('取消', 'Cancel') }}
            </UButton>
            <UButton type="submit" :disabled="!original" :loading="busy">
              {{ tr('保存', 'Save') }}
            </UButton>
          </div>
        </form>
      </div>
    </dialog>
  </Teleport>
</template>
