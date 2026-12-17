<script setup lang="ts">
import { computed, ref } from 'vue'
import { request, queryArguments, type QueryBatch, type Row } from './api'
import { type ChoicePage } from './data'
import { tr } from './locale'
import RelationInput from './RelationInput.vue'

const { batch, rows, choices, busy, perform } = defineProps<{
  batch?: QueryBatch
  rows: Row[]
  choices: Record<string, ChoicePage>
  busy: boolean
  perform: (run: () => Promise<unknown>) => Promise<void>
}>()
defineEmits<{ close: [] }>()
const creating = !batch && !rows.length
const bulk = !!batch || rows.length > 1
const original = bulk ? undefined : rows[0]
const owners = {
  accountId: tr('账号', 'Account'),
  roleId: tr('角色', 'Role'),
  public: tr('公开访问', 'Public access'),
}
type Owner = keyof typeof owners
const kind = ref<Owner | ''>(
  bulk
    ? ''
    : original?.roleId != null
      ? 'roleId'
      : original && original.accountId == null
        ? 'public'
        : 'accountId',
)
const owner = ref(original?.accountId ?? (original?.roleId != null ? String(original.roleId) : ''))
const policy = ref(original ? String(original.policyId) : null)
const setSort = ref(!bulk)
const sorts = ref<(number | '')[]>(creating || batch ? [''] : rows.map((r) => r.sort ?? ''))
const patch = computed(() => {
  const data: Row = {}
  if (kind.value === 'public') {
    data.roleId = null
    data.accountId = null
  } else if (kind.value) data[kind.value] = owner.value
  if (policy.value != null) data.policyId = policy.value
  return data
})
function save() {
  const change = (i: number) =>
    setSort.value
      ? { ...patch.value, sort: sorts.value[i] === '' ? null : sorts.value[i] }
      : patch.value
  if (batch) {
    const { defs, args } = queryArguments('AccessRulesWhere!', batch)
    return perform(() =>
      request(
        `mutation EditMatching(${defs},$expectedCount:Int!,$patch:AccessRulePatch!){
      updateAccessRules(${args},expectedCount:$expectedCount,patch:$patch,returnRows:false){id}
    }`,
        { ...batch, patch: change(0) },
      ),
    )
  }
  if (creating) {
    return perform(() =>
      request(
        `mutation CreateRules($items:[AccessRuleInput!]!){createAccessRules(items:$items,returnRows:false){id}}`,
        {
          items: [change(0)],
        },
      ),
    )
  }
  const changes = rows.map(({ id, accountId, roleId, policyId, sort }, i) => ({
    id,
    patch: change(i),
    expected: { accountId, roleId, policyId, sort },
  }))
  return perform(() =>
    request(
      `mutation UpdateRules($changes:[AccessRuleChange!]!){
 updateAccessRules(changes:$changes,returnRows:false){id}
 }`,
      { changes },
    ),
  )
}
</script>
<template>
  <form @submit.prevent="save">
    <div class="body">
      <p v-if="batch">
        {{ tr('将修改全部筛选结果', 'Apply to all matches') }} ({{ batch.expectedCount }})
      </p>
      <label class="control">
        {{ tr('主体类型', 'Assign to') }}
        <select v-model="kind" @change="owner = ''">
          <option v-if="bulk" value="">{{ tr('保持不变', 'Keep unchanged') }}</option>
          <option v-for="(name, key) in owners" :key="key" :value="key">{{ name }}</option>
        </select>
      </label>
      <p v-if="kind === 'public'">
        {{
          tr(
            '未登录访客和无角色账号将获得该策略明确授予的权限，包括写入。',
            'Visitors and accounts without a role receive explicit permissions, including writes.',
          )
        }}
      </p>
      <RelationInput
        v-else-if="kind && choices[kind]"
        :key="kind"
        :page="choices[kind]!"
        :title="owners[kind]"
        v-model="owner"
        required />
      <RelationInput
        v-if="choices.policyId"
        :page="choices.policyId"
        :title="tr('访问策略', 'Policy')"
        v-model="policy"
        :required="!bulk"
        :empty-label="tr('保持不变', 'Keep unchanged')" />
      <label v-if="bulk" class="line">
        <input type="checkbox" v-model="setSort" />
        {{ tr('修改排序值', 'Change sort order') }}
      </label>
      <template v-if="setSort">
        <label v-for="(_, i) in sorts" :key="i" class="control">
          {{ tr('排序值', 'Sort order') }}
          <span v-if="bulk && !batch">
            {{ rows[i].policyName }} ·
            {{
              rows[i].accountId != null
                ? owners.accountId + ' ' + rows[i].accountId
                : rows[i].roleId != null
                  ? owners.roleId + ' ' + rows[i].roleId
                  : owners.public
            }}
          </span>
          <input
            type="number"
            min="-2147483648"
            max="2147483647"
            step="1"
            v-model="sorts[i]"
            :placeholder="tr('留空清除排序值', 'Leave blank to clear')" />
        </label>
      </template>
    </div>
    <div class="actions">
      <UButton color="neutral" variant="ghost" @click="$emit('close')">
        {{ tr('取消', 'Cancel') }}
      </UButton>
      <UButton
        type="submit"
        :loading="busy"
        :disabled="
          (!setSort && !Object.keys(patch).length) ||
          (!!kind && kind !== 'public' && !owner) ||
          (!bulk && !policy)
        ">
        {{ tr('保存', 'Save') }}
      </UButton>
    </div>
  </form>
</template>
