<script lang="ts">
export type Confirmation = {
  description?: string
  fields?: { field: string; name?: string; type: string; required?: boolean }[]
}
</script>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { tr } from './locale'
const value = defineModel<string | null>()
const enabled = computed({
  get: () => !!value.value,
  set: (on: boolean) => {
    value.value = on ? '{}' : null
  },
})
const form = ref<Confirmation>({})
watch(
  value,
  (v) => {
    if (v && JSON.stringify(form.value) === v) return
    form.value = v ? JSON.parse(v) : {}
  },
  { immediate: true },
)
watch(
  form,
  (v) => {
    if (enabled.value) value.value = JSON.stringify(v)
  },
  { deep: true },
)
function add() {
  const fields = (form.value.fields ??= [])
  fields.push({ field: '', name: '', type: 'string', required: false })
}
</script>
<template>
  <label>
    <input v-model="enabled" type="checkbox" :aria-label="tr('执行前确认', 'Confirm before running')" />
    {{ tr('执行前确认', 'Confirm before running') }}
  </label>
  <div v-if="enabled" class="grid gap-2">
    <input
      v-model="form.description"
      :placeholder="tr('确认说明', 'Confirmation description')"
      :aria-label="tr('确认说明', 'Confirmation description')" />
    <div v-for="(f, i) in form.fields" :key="i" class="flex gap-2 flex-wrap">
      <input
        v-model="f.field"
        required
        pattern="[A-Za-z_][A-Za-z0-9_]{0,63}"
        :placeholder="tr('参数名', 'Key')"
        :aria-label="tr('参数名', 'Key')" />
      <input
        v-model="f.name"
        :placeholder="tr('显示名称', 'Label')"
        :aria-label="tr('显示名称', 'Label')" />
      <select v-model="f.type" :aria-label="tr('参数类型', 'Type')">
        <option value="string">{{ tr('单行文本', 'String') }}</option>
        <option value="text">{{ tr('多行文本', 'Text') }}</option>
        <option value="integer">{{ tr('整数', 'Integer') }}</option>
        <option value="float">{{ tr('小数', 'Decimal') }}</option>
        <option value="date">{{ tr('日期', 'Date') }}</option>
        <option value="time">{{ tr('时间', 'Time') }}</option>
        <option value="dateTime">{{ tr('日期时间', 'Date and time') }}</option>
        <option value="boolean">{{ tr('布尔值', 'Boolean') }}</option>
      </select>
      <label>
        <input type="checkbox" v-model="f.required" />
        {{ tr('必填', 'Required') }}
      </label>
      <UButton type="button" variant="ghost" color="error" @click="form.fields!.splice(i, 1)">
        {{ tr('删除参数', 'Remove parameter') }}
      </UButton>
    </div>
    <UButton type="button" variant="outline" :disabled="form.fields?.length === 64" @click="add">
      {{ tr('添加参数', 'Add parameter') }}
    </UButton>
  </div>
</template>
