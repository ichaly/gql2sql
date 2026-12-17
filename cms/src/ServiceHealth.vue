<script setup lang="ts">
import { ref, onUnmounted } from 'vue'
import { request, type Row } from './api'
import { message, tr } from './locale'

const result = ref<Row>()
const info = ref<Row>()
const error = ref('')
const loading = ref(false)
const controller = new AbortController()
onUnmounted(() => controller.abort())
function state(status: string) {
  if (status === 'ok') return tr('正常', 'Healthy')
  if (status === 'warn') return tr('响应较慢', 'Slow response')
  return tr('异常', 'Unavailable')
}
async function check() {
  loading.value = true
  error.value = ''
  result.value = undefined
  info.value = undefined
  try {
    const data = await request(
      '{serverInfo{version readOnly queryLimit{default max}} serverHealth{status serviceId checks{name componentType status responseTimeMs}}}',
      {},
      controller.signal,
    )
    info.value = data.serverInfo
    result.value = data.serverHealth
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <section class="mt-3" :aria-label="tr('服务状态', 'Service health')">
    <div class="line">
      <UButton
        color="neutral"
        variant="outline"
        icon="i-lucide-activity"
        :loading="loading"
        @click="check">
        {{ tr('检查服务状态', 'Check service health') }}
      </UButton>
      <UBadge
        v-if="result"
        :color="
          result.status === 'ok' ? 'success' : result.status === 'warn' ? 'warning' : 'error'
        ">
        {{ state(result.status) }}
      </UBadge>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-if="info" class="mt-2 text-sm text-muted">
      {{ info.version }} · {{ tr('默认条数', 'Default page size') }}
      {{ info.queryLimit.default ?? tr('不限', 'Unlimited') }} ·
      {{ tr('每页上限', 'Maximum page size') }} {{ info.queryLimit.max }}
      <span v-if="info.readOnly"> · {{ tr('只读', 'Read only') }}</span>
    </p>
    <div v-if="result?.checks" class="mt-2 text-sm text-muted">
      <p>{{ result.serviceId }}</p>
      <p v-for="item in result.checks" :key="item.name">
        {{
          item.componentType === 'datastore'
            ? tr('数据库', 'Database')
            : tr('对象存储', 'Object storage')
        }}
        · {{ state(item.status) }} · {{ item.responseTimeMs.toFixed(2) }} ms
      </p>
    </div>
  </section>
</template>
