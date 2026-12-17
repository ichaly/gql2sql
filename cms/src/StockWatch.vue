<script setup lang="ts">
import { computed, ref } from 'vue'
import { request, type Row } from './api'
import { tr } from './locale'

const open = ref(false)
const busy = ref(false)
const failed = ref(false)
const rule = ref<Row>()
const count = ref(1)
const selection = '{id state failureCount retryAt actionHash approvedHash flowHash approvedFlowHash flowPreview}'
const preview = computed(() => {
  const saved = JSON.parse(rule.value?.flowPreview || 'null')
  if (saved?.flowHash === rule.value?.flowHash && saved?.status === 'ok') return saved
})
const flow = computed(() => !!rule.value && rule.value.approvedFlowHash === rule.value.flowHash)
const action = computed(() => !!rule.value && rule.value.approvedHash === rule.value.actionHash)

const active = computed(() => rule.value?.state === 'active' && flow.value && action.value)
async function update(target?: 'create' | 'flow' | 'action' | 'restart' | 'pause' | 'resume', decision?: 'preview' | 'approve' | 'reject') {
  if (busy.value) return
  busy.value = true
  failed.value = false
  try {
    if (target === 'create') await request('mutation {createStockWatch}')
    if (target === 'restart' || target === 'pause' || target === 'resume') {
      rule.value = (await request(
        `mutation StockState($id:ID!){result:${target}StockWatch(keys:[$id])${selection}}`, { id: rule.value!.id },
      )).result[0]
    } else if (target === 'flow' || target === 'action') {
      const isFlow = target === 'flow'
      const data = await request(isFlow
        ? `mutation StockFlow($id:ID!,$hash:String!,$decision:WatchFlowDecision!,$samples:[StockSample!]){
            result:reviewStockFlow(keys:[$id],expectedFlowHash:$hash,decision:$decision,samples:$samples)${selection}}`
        : `mutation StockAction($id:ID!,$hash:String!,$decision:WatchActionDecision!){
            result:reviewStockAction(keys:[$id],expectedActionHash:$hash,decision:$decision)${selection}}`,
        { id: rule.value!.id, hash: isFlow ? rule.value!.flowHash : rule.value!.actionHash, decision,
          samples: decision === 'preview' ? [{ count: count.value }] : undefined },
      )
      rule.value = data.result[0]
    } else {
      rule.value = (await request(`{stockWatches${selection}}`)).stockWatches[0]
    }
    open.value = true
  } catch {
    failed.value = true
    open.value = true
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <UButton variant="outline" icon="i-lucide-package" :loading="busy && !open" @click="update()">
    {{ tr('补货提醒', 'Stock alerts') }}
  </UButton>
  <UModal v-model:open="open" :dismissible="!busy" :close="false" :title="tr('补货提醒', 'Stock alerts')"
    :description="tr('首次启用或补货清单数量变化时，如果有商品库存低于 20，向自己发送通知。数量连续 24 小时不变时再提醒一次。', 'Notify me on activation or when the list size changes if any product has fewer than 20 units. Remind me once more after 24 hours with no change in count.')">
    <template #body>
      <div class="grid gap-4">
        <p v-if="failed" role="alert" class="warning">{{ tr('无法同步提醒，请重新读取。', 'Unable to sync alerts. Reload to try again.') }}</p>
        <template v-else-if="rule">
          <div v-if="rule.state === 'error'" class="flex items-center justify-between gap-2">
            <p role="alert">{{ tr('连续失败，提醒已停止。请检查补货清单权限。', 'Alerts stopped after repeated failures. Check low stock access.') }}</p>
            <UButton :disabled="busy" @click="update('restart')">{{ tr('重新启动', 'Restart alerts') }}</UButton>
          </div>
          <div v-else-if="rule.state === 'paused'" class="flex items-center justify-between gap-2">
            <UBadge color="neutral">{{ tr('提醒已暂停', 'Alerts paused') }}</UBadge>
            <UButton :disabled="busy" @click="update('resume')">{{ tr('恢复提醒', 'Resume alerts') }}</UButton>
          </div>
          <p v-else-if="active && rule.retryAt" role="status">
            {{ tr('读取失败，等待重试', 'Read failed. Retrying at') }}
            {{ new Date(Number(rule.retryAt)).toLocaleTimeString() }}
          </p>
          <div v-else><UBadge :color="active ? 'success' : 'neutral'">
            {{ active ? tr('提醒已启用', 'Alerts active') : tr('提醒未启用', 'Alerts inactive') }}
          </UBadge></div>
          <UButton v-if="active" class="justify-self-end" variant="outline" :disabled="busy" @click="update('pause')">
            {{ tr('暂停提醒', 'Pause alerts') }}
          </UButton>
          <form class="flex items-end gap-3" @submit.prevent="update('flow', 'preview')">
            <label class="control grow">{{ tr('模拟低库存商品数', 'Sample low stock count') }}
              <input v-model.number="count" type="number" min="0" max="2147483647" required />
            </label>
            <UButton type="submit" variant="soft" :disabled="busy">{{ tr('预览流程', 'Preview flow') }}</UButton>
          </form>
          <p v-if="preview" role="status">
            {{ tr('预览结果', 'Preview') }} · {{ tr('通知', 'Notify') }} {{ preview.notifyCount }} · {{ tr('忽略', 'Discard') }} {{ preview.discardCount }}
          </p>
          <p v-else>{{ tr('请先预览流程，再分别批准流程与通知。', 'Preview the flow, then approve the flow and notification separately.') }}</p>
          <div class="flex justify-end gap-2">
            <UButton :variant="flow ? 'outline' : 'solid'" :disabled="busy || (!flow && !preview)" @click="update('flow', flow ? 'reject' : 'approve')">
              {{ flow ? tr('撤回流程批准', 'Revoke flow') : tr('批准流程', 'Approve flow') }}
            </UButton>
            <UButton :variant="action ? 'outline' : 'solid'" :disabled="busy" @click="update('action', action ? 'reject' : 'approve')">
              {{ action ? tr('撤回通知批准', 'Revoke notification') : tr('批准通知', 'Approve notification') }}
            </UButton>
          </div>
        </template>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="ghost" :disabled="busy" @click="open=false">{{ tr('关闭', 'Close') }}</UButton>
          <UButton v-if="failed" :loading="busy" @click="update()">{{ tr('重新读取', 'Reload') }}</UButton>
          <UButton v-else-if="!rule" :loading="busy" @click="update('create')">{{ tr('创建提醒', 'Create alert') }}</UButton>
        </div>
      </div>
    </template>
  </UModal>
</template>
