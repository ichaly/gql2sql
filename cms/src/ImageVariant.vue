<script setup lang="ts">
import { ref, watch, onUnmounted } from 'vue'
import { request, type Collection } from './api'
import { listChoices, type ChoicePage } from './data'
import RelationInput from './RelationInput.vue'
import { message, tr } from './locale'
const { id, src, writable, disabled, presets } = defineProps<{
  id?: string
  presets?: Collection
  src: string
  writable: boolean
  disabled: boolean
}>()
const x = defineModel<number>('x', { default: 5000 }),
  y = defineModel<number>('y', { default: 5000 })
const width = ref(256),
  height = ref(256),
  output = ref(''),
  error = ref(''),
  loading = ref(false)
const preset = ref<string | null>(null),
  options = ref<ChoicePage>()
async function loadPresets(event: Event) {
  if (!(event.currentTarget as HTMLDetailsElement).open || !presets || options.value || !id) return
  try {
    options.value = { target: presets, rows: await listChoices(presets) }
  } catch (e) {
    error.value = message(e)
  }
}
let pending: AbortController | undefined
function clear() {
  pending?.abort()
  pending = undefined
  output.value = error.value = ''
  loading.value = false
}
watch([preset, width, height, x, y, () => id, () => src, () => disabled], clear)
onUnmounted(clear)
function place(e: MouseEvent) {
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const percent = (v: number) => Math.round(Math.min(1, Math.max(0, v)) * 10000)
  x.value = e.detail ? percent((e.clientX - rect.left) / rect.width) : 5000
  y.value = e.detail ? percent((e.clientY - rect.top) / rect.height) : 5000
}
async function generate() {
  clear()
  if (
    !preset.value &&
    (!Number.isInteger(width.value) ||
      !Number.isInteger(height.value) ||
      Math.min(width.value, height.value) < 1 ||
      Math.max(width.value, height.value) > 1024)
  ) {
    error.value = tr('宽高请输入 1 到 1024 的整数。', 'Use whole dimensions from 1 to 1024.')
    return
  }
  pending = new AbortController()
  const { signal } = pending
  loading.value = true
  try {
    const result = await request(
      'query Variant($id:ID!,$w:Int,$h:Int,$preset:ID){assetVariant(id:$id,width:$w,height:$h,preset:$preset)}',
      preset.value ? { id, preset: preset.value } : { id, w: width.value, h: height.value },
      signal,
    )
    if (!result.assetVariant) throw Error('variant')
    if (!signal.aborted) output.value = result.assetVariant
  } catch (e) {
    if (!signal.aborted) error.value = message(e)
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
</script>
<template>
  <details @toggle="loadPresets" class="rounded-lg border border-default p-3">
    <summary class="cursor-pointer">{{ tr('图片焦点与变体', 'Focal point and variants') }}</summary>
    <div class="mt-3 flex flex-col items-start gap-3">
      <button
        type="button"
        :aria-label="tr('设置图片焦点', 'Set focal point')"
        :disabled="!writable"
        class="relative max-w-full overflow-hidden rounded-md enabled:cursor-crosshair"
        @click="place"
        @keydown.left.prevent="x = Math.max(0, x - 100)"
        @keydown.right.prevent="x = Math.min(10000, x + 100)"
        @keydown.up.prevent="y = Math.max(0, y - 100)"
        @keydown.down.prevent="y = Math.min(10000, y + 100)">
        <img :src="src" alt="" class="block max-h-64 max-w-full" />
        <span
          class="pointer-events-none absolute size-4 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-white bg-primary ring-1 ring-black"
          :style="{ left: x / 100 + '%', top: y / 100 + '%' }"></span>
      </button>
      <div class="flex items-center gap-3">
        <span>{{ x / 100 }}% × {{ y / 100 }}%</span>
        <UButton v-if="writable" variant="ghost" @click="x = y = 5000">
          {{ tr('焦点居中', 'Center focal point') }}
        </UButton>
      </div>
      <span v-if="!id || disabled" class="text-muted">
        {{ tr('保存后可生成图片变体。', 'Save to generate image variants.') }}
      </span>
      <template v-else>
        <div class="flex flex-wrap items-center gap-2">
          <RelationInput
            v-if="options"
            v-model="preset"
            :page="options"
            :title="tr('使用预设', 'Preset')" />
          <template v-if="!preset">
            <label>
              {{ tr('变体宽度', 'Variant width') }}
              <input type="number" v-model.number="width" class="w-20" />
            </label>
            <label>
              {{ tr('变体高度', 'Variant height') }}
              <input type="number" v-model.number="height" class="w-20" />
            </label>
          </template>
          <UButton variant="soft" :loading="loading" @click="generate">
            {{ tr('生成变体', 'Generate variant') }}
          </UButton>
        </div>
        <p v-if="error" role="alert">{{ error }}</p>
        <template v-if="output">
          <img class="max-h-64 max-w-full" :alt="tr('裁剪预览', 'Crop preview')" :src="output" />
          <a
            class="text-primary"
            :href="output"
            :download="`asset-${id}-${preset ? 'preset-' + preset : width + 'x' + height}.${output.startsWith('data:image/jpeg;') ? 'jpg' : 'png'}`">
            {{ tr('下载变体', 'Download variant') }}
          </a>
        </template>
      </template>
    </div>
  </details>
</template>
