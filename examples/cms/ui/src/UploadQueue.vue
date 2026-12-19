<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import type { Collection, Field, Row } from './api'
import { tr, message } from './locale'
import { maxFileBytes, fileTitle } from './upload'
import FieldInput from './FieldInput.vue'
import type { ChoicePage } from './data'

defineEmits<{ close: [] }>()
const invalidFile = () => message(Error('file'))
const props = defineProps<{
  defaults: Row
  collection: Collection
  original: Field
  filename?: Field
  choices: Record<string, ChoicePage>
  busy: boolean
  create: (entry: object, values: Row, field: string) => Promise<void>
  perform: (run: () => Promise<void>) => Promise<void>
}>()
const targets = props.collection.fields.filter((f) => f.creatable && props.choices[f.name])
const values = ref<Row>({ ...props.defaults })
const files = ref<File[]>([])
const saved = ref(0)
let disposed = false
onUnmounted(() => {
  disposed = true
})
function select(input: HTMLInputElement) {
  files.value = Array.from(input.files ?? [])
  saved.value = 0
}
function upload() {
  const token = sessionStorage.cmsToken
  props.perform(async () => {
    while (saved.value < files.value.length) {
      const file = files.value[saved.value]
      if (!file.size || file.size > maxFileBytes) throw Error('file')
      if (disposed || token !== sessionStorage.cmsToken) throw Error('401')
      const row: Row = {
        ...values.value,
        [props.collection.display]: fileTitle(file.name),
        [props.original.name]: file,
      }
      if (props.filename?.creatable) row[props.filename.name] = file.name
      await props.create(file, row, props.original.name)
      saved.value++
      if (disposed || token !== sessionStorage.cmsToken) throw Error('401')
    }
  })
}
</script>
<template>
  <form @submit.prevent="upload">
    <fieldset class="body" :disabled="busy">
      <label class="control">
        {{ tr('选择多个文件', 'Select files') }}
        <input type="file" multiple @change="select($event.target as HTMLInputElement)" />
      </label>
      <FieldInput
        v-for="f in targets"
        :key="f.name"
        v-model="values[f.name]"
        :field="f"
        :choices="choices[f.name]"
        :required="f.required" />
      <p v-if="files.length">{{ tr('已保存', 'Saved') }} {{ saved }} / {{ files.length }}</p>
      <div v-for="(file, i) in files" :key="i" class="flex items-center gap-2">
        <UIcon :name="i < saved ? 'i-lucide-circle-check' : 'i-lucide-file'" />
        <span class="truncate">{{ file.name }}</span>
        <span v-if="!file.size || file.size > maxFileBytes" class="text-error">
          {{ invalidFile() }}
        </span>
        <UButton
          v-if="i >= saved"
          class="ml-auto"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          :aria-label="tr('移除', 'Remove') + ' ' + file.name"
          @click="files.splice(i, 1)" />
      </div>
    </fieldset>
    <div class="actions">
      <UButton color="neutral" variant="ghost" :disabled="busy" @click="$emit('close')">
        {{ tr('关闭', 'Close') }}
      </UButton>
      <UButton type="submit" :loading="busy" :disabled="saved >= files.length">
        {{ tr('开始上传', 'Start upload') }}
      </UButton>
    </div>
  </form>
</template>
