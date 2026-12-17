<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { request, watchRows, windowRows, type Collection, type Row } from './api'
import { tr, message, label } from './locale'

import ExtensionMarket from './ExtensionMarket.vue'
const market = ref(false)
const { c } = defineProps<{ c: Collection }>()
const rows = ref<Row[]>([])
const error = ref('')
const saving = ref(false)
const operations = {
  remove: {
    title: () => tr('移除缺失扩展的配置？', 'Remove missing extension settings?'),
    confirm: () => tr('确认移除', 'Remove'),
    query: 'mutation Remove($id:ID!){deleteExtension(id:$id)}',
  },
  install: {
    title: () => tr('安装扩展包？', 'Install package?'),
    confirm: () => tr('确认安装', 'Install'),
    query:
      'mutation Install($id:ID!,$version:ID!){installRegistryExtension(extension:$id,version:$version)}',
  },
  reinstall: {
    title: () => tr('重新安装当前版本？', 'Reinstall current version?'),
    confirm: () => tr('确认重装', 'Reinstall'),
    query: 'mutation Reinstall($id:ID!){reinstallRegistryExtension(id:$id)}',
  },
  uninstall: {
    title: () => tr('卸载扩展包及全部子项？', 'Uninstall package and all entries?'),
    confirm: () => tr('确认卸载', 'Uninstall'),
    query: 'mutation Uninstall($id:ID!){uninstallRegistryExtension(id:$id)}',
  },
}
const pending = ref<{ op: keyof typeof operations; item: Row }>()
function confirm(op: keyof typeof operations, item: Row) {
  error.value = ''
  pending.value = { op, item }
}
const fields = 'name kind source releaseTag enabled partialFlag bundle operationKey'
const groups = computed(() => {
  const grouped = new Map<string, Row[]>()
  const children = new Map<string, Row[]>()
  for (const row of rows.value) {
    const map = row.bundle ? children : grouped
    const key = row.bundle ?? row.kind ?? 'missing'
    if (!map.has(key)) map.set(key, [])
    map.get(key)!.push(row)
  }
  return Array.from(grouped, ([kind, items]) => ({ kind, items, children }))
})
const types: Record<string, () => string> = {
  operation: () => tr('流程操作', 'Operations'),
  bundle: () => tr('扩展包', 'Bundles'),
  missing: () => tr('已缺失', 'Missing'),
}
let revision = 0
async function refresh() {
  error.value = ''
  const key = ++revision
  try {
    const items = await windowRows(c, fields)
    if (key === revision) rows.value = items
  } catch (e) {
    if (key === revision) error.value = message(e)
  }
}
watch(
  () => c,
  (_, __, cleanup) => {
    rows.value = []
    error.value = ''
    pending.value = undefined
    if (!c.live) return void refresh()
    const stop = watchRows(
      `subscription Installed{rows:extensions(limit:${c.maxLimit}){id ${fields}}}`,
      {},
      (items) => {
        if (items.length === c.maxLimit) return void refresh()
        revision++
        rows.value = items
      },
      () => {
        error.value = message(Error('connection'))
      },
    )
    cleanup(() => {
      revision++
      stop()
    })
  },
  { immediate: true },
)
async function change(item: Row, enabled?: boolean) {
  if (saving.value) return
  saving.value = true
  error.value = ''
  try {
    const op = pending.value?.op
    await request(
      op
        ? operations[op].query
        : 'mutation Toggle($id:ID!,$enabled:Boolean!){updateExtension(id:$id,enabled:$enabled)}',
      { id: item.id, enabled, version: item.version },
    )
    if (op === 'install') market.value = false
    pending.value = undefined
    await refresh()
  } catch (e) {
    error.value = message(e)
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <section class="page">
    <div class="line">
      <h1>{{ label(c) }}</h1>
      <UButton
        v-if="c.marketplace"
        class="ml-auto"
        variant="outline"
        :disabled="saving"
        @click="market = !market">
        {{ market ? tr('已安装', 'Installed') : tr('扩展市场', 'Marketplace') }}
      </UButton>
      <UButton
        v-if="!market"
        variant="ghost"
        icon="i-lucide-refresh-cw"
        :disabled="saving"
        @click="refresh">
        {{ tr('刷新', 'Refresh') }}
      </UButton>
    </div>
    <ExtensionMarket
      v-if="market"
      :allow-all="c.marketplace === 'all'"
      :installed="c.packageActions ? rows : undefined"
      @install="confirm('install', $event)" />
    <template v-else>
      <p v-if="error && !pending" role="alert">{{ error }}</p>
      <section v-for="{ items, kind, children } in groups" :key="kind" class="mt-5">
        <h2 class="mb-2 text-sm font-medium text-muted">{{ types[kind]?.() ?? kind }}</h2>
        <div class="divide-y divide-default rounded-lg border border-default">
          <div v-for="item in items" :key="item.id" class="p-4">
            <div class="line">
              <strong>{{ item.name }}</strong>
              <UBadge color="neutral" variant="subtle">
                {{ item.source === 'local' ? tr('本地', 'Local') : item.source }}
              </UBadge>
              <span class="text-sm text-muted">v{{ item.releaseTag }}</span>
              <USwitch
                v-if="item.kind"
                class="ml-auto"
                :aria-label="item.name"
                :model-value="!!item.enabled"
                :disabled="saving"
                @update:model-value="change(item, $event)" />
              <UButton
                v-else
                class="ml-auto"
                color="error"
                variant="ghost"
                :disabled="saving"
                @click="confirm('remove', item)">
                {{ tr('移除配置', 'Remove settings') }}
              </UButton>
            </div>
            <div
              v-if="c.packageActions && item.source === 'registry' && item.kind"
              class="line mt-2">
              <span v-if="item.operationKey" class="text-sm text-muted">
                {{ tr('沙箱操作', 'Sandboxed operation') }} · {{ item.operationKey }}
              </span>
              <span v-else class="text-sm text-muted">
                {{
                  tr(
                    '已保存扩展包，未加载第三方代码',
                    'Package stored. Third-party code is not loaded.',
                  )
                }}
              </span>
              <UButton
                class="ml-auto"
                variant="ghost"
                :disabled="saving"
                @click="confirm('reinstall', item)">
                {{ tr('重新安装', 'Reinstall') }}
              </UButton>
              <UButton
                color="error"
                variant="ghost"
                :disabled="saving"
                @click="confirm('uninstall', item)">
                {{ tr('卸载', 'Uninstall') }}
              </UButton>
            </div>
            <div
              v-for="child in item.kind === 'bundle' ? children.get(item.id) : []"
              :key="child.id"
              class="line mt-4 pl-6">
              <span>{{ child.name }}</span>
              <USwitch
                class="ml-auto"
                :aria-label="child.name"
                :model-value="!!child.enabled"
                :disabled="saving || !item.partialFlag"
                @update:model-value="change(child, $event)" />
            </div>
          </div>
        </div>
      </section>
    </template>
    <dialog :open="!!pending" @keydown.esc="!saving && (pending = undefined)">
      <form v-if="pending" @submit.prevent="change(pending.item)">
        <h2>{{ operations[pending.op].title() }}</h2>
        <p>{{ pending.item.name }} · {{ pending.item.releaseTag }}</p>
        <p v-if="pending.op === 'install' || pending.op === 'reinstall'">
          {{
            tr(
              '下载并保存此版本。未申请权限的沙箱操作将加载到流程中。',
              'Download and store this version. Sandboxed operations requesting no permissions will load in flows.',
            )
          }}
        </p>
        <p v-if="error" role="alert">{{ error }}</p>
        <div class="actions">
          <UButton color="neutral" variant="ghost" :disabled="saving" @click="pending = undefined">
            {{ tr('取消', 'Cancel') }}
          </UButton>
          <UButton
            :color="pending.op === 'remove' || pending.op === 'uninstall' ? 'error' : 'primary'"
            type="submit"
            :loading="saving">
            {{ operations[pending.op].confirm() }}
          </UButton>
        </div>
      </form>
    </dialog>
  </section>
</template>
