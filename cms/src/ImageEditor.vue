<script setup lang="ts">
import Cropper from 'cropperjs'
import { maxFileBytes } from './upload'
import { onMounted, onUnmounted, ref, useTemplateRef } from 'vue'
import { message, tr } from './locale'
const { src, original } = defineProps<{ src: string; original: string | Blob }>()
const emit = defineEmits<{ apply: [blob: Blob]; cancel: [] }>()
const host = useTemplateRef('host')
const ready = ref(false),
  error = ref(''),
  aspect = ref(0)
let cropper: Cropper

function fit() {
  const image = cropper.getCropperImage()!
  const canvas = cropper.getCropperCanvas()!.getBoundingClientRect()
  const bounds = image.$center('contain').getBoundingClientRect()
  const selection = cropper.getCropperSelection()!
  selection.precise = true
  selection.aspectRatio = aspect.value || NaN
  const width = aspect.value ? Math.min(bounds.width, bounds.height * aspect.value) : bounds.width
  const height = aspect.value ? width / aspect.value : bounds.height
  selection.$change((canvas.width - width) / 2, (canvas.height - height) / 2, width, height)
}
function transform(action: string) {
  const image = cropper.getCropperImage()!
  if (action === 'reset') {
    image.$resetTransform()
    aspect.value = 0
  } else if (action === 'rotate') image.$rotate('90deg')
  else {
    const [a, b] = image.$getTransform()
    const upright = Math.abs(a) > Math.abs(b)
    const x = (action === 'flipX') === upright
    image.$scale(x ? -1 : 1, x ? 1 : -1)
    return
  }
  fit()
}
onMounted(async () => {
  const element = new Image()
  element.src = src
  cropper = new Cropper(element, { container: host.value! })
  try {
    await cropper.getCropperImage()!.$ready()
    if (host.value) {
      fit()
      ready.value = true
    }
  } catch {
    error.value = message(Error('image'))
  }
})
onUnmounted(() => cropper.destroy())
async function apply() {
  try {
    const image = cropper.getCropperImage()!
    const selection = cropper.getCropperSelection()!
    const [a, b] = image.$getTransform()
    const scale = Math.hypot(a, b)
    const width = Math.round(selection.width / scale)
    const height = Math.round(selection.height / scale)
    if (!(width > 0 && height > 0 && width <= 8192 && height <= 8192 && width * height <= 12000000))
      throw Error('image')
    const canvas = await selection.$toCanvas({ width })
    const type = original instanceof Blob ? original.type : src.substring(5, src.indexOf(';'))
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, type, 0.92))
    if (!blob || blob.size > maxFileBytes) throw Error('image')
    emit('apply', blob)
  } catch {
    error.value = tr('无法应用，请缩小裁剪区域后重试。', 'Cannot apply. Try a smaller crop.')
  }
}
</script>
<template>
  <div class="body">
    <div ref="host" class="w-full shrink-0"></div>
    <div v-if="ready" class="flex items-center flex-wrap gap-2">
      <UTooltip
        v-for="(tool, name) in {
          rotate: ['i-lucide-rotate-cw', tr('向右旋转', 'Rotate right')],
          flipX: ['i-lucide-flip-horizontal', tr('水平翻转', 'Flip horizontally')],
          flipY: ['i-lucide-flip-vertical', tr('垂直翻转', 'Flip vertically')],
          reset: ['i-lucide-undo-2', tr('重置', 'Reset')],
        }"
        :key="name"
        :text="tool[1]">
        <UButton
          color="neutral"
          variant="outline"
          :icon="tool[0]"
          :aria-label="tool[1]"
          @click="transform(name)" />
      </UTooltip>
      <select v-model="aspect" :aria-label="tr('裁剪比例', 'Crop ratio')" @change="fit">
        <option :value="0">{{ tr('自由裁剪', 'Free crop') }}</option>
        <option
          v-for="[w, h] in [
            [1, 1],
            [4, 3],
            [3, 4],
            [16, 9],
            [9, 16],
          ]"
          :key="w"
          :value="w / h">
          {{ w }}:{{ h }}
        </option>
      </select>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
  </div>
  <div class="actions">
    <UButton color="neutral" variant="ghost" @click="emit('cancel')">
      {{ tr('取消', 'Cancel') }}
    </UButton>
    <UButton :disabled="!ready" @click="apply">{{ tr('应用编辑', 'Apply edits') }}</UButton>
  </div>
</template>
<style scoped>
:deep(cropper-canvas) {
  height: min(50dvh, 420px);
}
</style>
