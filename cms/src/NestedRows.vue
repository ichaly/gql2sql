<script setup lang="ts">
import { ref } from 'vue'
import type { Collection } from './api'
import { type childForm, relationChoices, type ChildDraft } from './data'
import { childLabel, message, tr } from './locale'
import FieldInput from './FieldInput.vue'

const { form, groups, all, depth, disabled } = defineProps<{
  form: ReturnType<typeof childForm>
  groups: ChildDraft[]
  all: Collection[]
  depth: number
  disabled: boolean
}>()
const error = ref('')
let key = 0
async function add(group: ChildDraft) {
  const active = form
  if (active.pending || disabled || group.rows.length >= 200) return
  active.pending = group
  const { relation } = group
  error.value = ''
  try {
    relation.choices ??= await relationChoices(relation.fields, all)
    group.rows.push({
      key: ++key,
      values: {},
      children: depth < 8 ? active.groups(relation.target) : [],
    })
  } catch (e) {
    error.value = message(e)
  } finally {
    active.pending = undefined
  }
}
</script>
<template>
  <div class="grid min-w-0 gap-3">
    <p v-if="error" class="warning" role="alert">{{ error }}</p>
    <div
      v-for="group in groups"
      :key="group.relation.name"
      class="grid min-w-0 gap-3 border-t border-default pt-3">
      <fieldset
        v-for="(item, index) in group.rows"
        :key="item.key"
        :data-relation="group.relation.name"
        :data-index="index"
        :disabled="disabled"
        :aria-invalid="form.invalid === item.values || undefined"
        :class="form.invalid === item.values ? 'border-error' : 'border-default'"
        class="grid min-w-0 gap-3 rounded-lg border p-3">
        <legend class="px-1 text-sm font-medium">
          {{ childLabel(group.relation) }} {{ index + 1 }}
        </legend>
        <FieldInput
          v-for="field in group.relation.fields"
          :key="field.name"
          v-model="item.values[field.name]"
          :field="field"
          :collections="all"
          :row="item.values"
          :required="field.required"
          :choices="group.relation.choices?.[field.name]" />
        <NestedRows
          v-if="item.children.length"
          :form="form"
          :groups="item.children"
          :all="all"
          :depth="depth + 1"
          :disabled="disabled" />
        <UButton
          type="button"
          color="error"
          variant="ghost"
          class="justify-self-end"
          :disabled="!!form.pending"
          @click="group.rows.splice(index, 1)">
          {{ tr('移除', 'Remove') }} {{ childLabel(group.relation) }} {{ index + 1 }}
        </UButton>
      </fieldset>
      <UButton
        type="button"
        color="neutral"
        variant="outline"
        icon="i-lucide-plus"
        class="justify-self-start"
        :disabled="disabled || !!form.pending || group.rows.length >= 200"
        :loading="form.pending === group"
        @click="add(group)">
        {{ tr('添加', 'Add ') }}{{ childLabel(group.relation) }}
      </UButton>
    </div>
  </div>
</template>
