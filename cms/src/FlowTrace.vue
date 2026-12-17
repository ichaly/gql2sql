<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import { request, type Row } from './api'
import { display, message, tr } from './locale'
const { id, limit } = defineProps<{ id: string; limit: number }>()
const controller = new AbortController()
onUnmounted(() => controller.abort())
const steps = ref<Row[]>([])
const error = ref('')
async function load() {
  error.value = ''
  try {
    for (;;) {
      const { runs } = await request(
        `query FlowTrace($id:ID!,$offset:Int!,$limit:Int!){
        runs(id:$id){trace(orderBy:{position:ascNullsLast},offset:$offset,limit:$limit){position step kind status outputKey result}}
      }`,
        { id, offset: steps.value.length, limit },
        controller.signal,
      )
      const batch = runs[0]?.trace ?? []
      steps.value.push(...batch)
      if (batch.length < limit) break
    }
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  }
}
void load()
</script>
<template>
  <section class="space-y-2">
    <h3 class="font-medium">{{ tr('执行路径', 'Execution path') }}</h3>
    <ol class="space-y-1">
      <li v-for="item in steps" :key="item.position" class="flex items-center gap-2">
        <span>{{ item.step }} · {{ display(item.kind) }}</span>
        <code v-if="item.outputKey">{{ item.outputKey }}</code>
        <UBadge :color="item.status === 'resolve' ? 'success' : 'warning'" variant="subtle">
          {{ item.status === 'resolve' ? tr('成功', 'Resolved') : tr('条件不满足', 'Rejected') }}
        </UBadge>
        <pre v-if="item.result" class="whitespace-pre-wrap break-all">{{ item.result }}</pre>
      </li>
    </ol>
    <div v-if="error" role="alert">
      {{ error }}
      <UButton variant="ghost" @click="load">{{ tr('重试', 'Retry') }}</UButton>
    </div>
  </section>
</template>
