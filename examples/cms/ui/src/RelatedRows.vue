<script setup lang="ts">
import { computed, ref, onUnmounted } from 'vue'
import { request, type Collection, type Row } from './api'
import { keepLatest, referenceLimit, type RelatedDraft } from './data'
import { relatedDisplay, label, message, tr } from './locale'
import FieldInput from './FieldInput.vue'
const { parent, all, ids, depth, disabled } = defineProps<{
  parent: Collection
  all: Collection[]
  ids: string[]
  depth: number
  disabled: boolean
}>()
const groups = defineModel<RelatedDraft[]>({ required: true })
const links = computed(() =>
  all.flatMap((target) => {
    if (!target.args.update || !target.canRead) return []
    const fields = target.fields.filter(
      (f) =>
        f.writable &&
        !f.target &&
        (!f.jsonColumn || f.mergeField) &&
        ['text', 'textarea', 'date'].includes(f.control) &&
        ['String', 'Int', 'Float', 'Boolean'].includes(f.type) &&
        f.operators.includes('eq') &&
        (!f.nullable || f.operators.includes('isNull')),
    )
    return fields.length
      ? target.fields
          .filter(
            (f) =>
              f.target === parent.name &&
              parent.updateLists.includes(f.reverse) &&
              f.operators.includes('eq'),
          )
          .map((back) => ({ target, back, fields }))
      : []
  }),
)
const pending = ref(false),
  error = ref('')
const controller = new AbortController()
onUnmounted(() => controller.abort())
async function load(group: RelatedDraft) {
  const { target: t, back, fields } = group
  const first = !group.rows.length
  const limit = referenceLimit(t)
  pending.value = true
  error.value = ''
  try {
    const columns = [t.key, t.display, back.name, ...fields.map((f) => f.name)]
    const { rows } = await request(
      `query RelatedRows($where:${t.args.where}!,$after:ID){rows:${t.name}(where:$where,after:$after,limit:${Math.min(limit + 1, t.maxLimit)}){${[...new Set(columns)].join(' ')} cursor}}`,
      {
        where: { or: ids.map((id) => ({ [back.name]: { eq: id } })) },
        after: group.rows.at(-1)?.cursor,
      },
      controller.signal,
    )
    if (controller.signal.aborted) return
    group.rows.push(...rows.slice(0, limit))
    group.more = rows.length > limit || (t.maxLimit === 1 && rows.length === 1)
    if (first && rows.length) groups.value.push(group)
    if (!first || rows.length) return
    error.value = tr('暂无可见引用', 'No visible references')
  } catch (e) {
    if (!controller.signal.aborted) error.value = message(e)
  } finally {
    pending.value = false
  }
}
function remove(group: RelatedDraft) {
  groups.value.splice(groups.value.indexOf(group), 1)
}
</script>
<template>
  <p v-if="error" role="alert">{{ error }}</p>
  <template v-for="link in links" :key="link.back.reverse">
    <UButton
      v-if="!groups.some((g) => g.back.reverse === link.back.reverse)"
      type="button"
      variant="outline"
      :disabled="disabled || pending"
      @click="
        load({ ...link, rows: [], more: false, selected: new Map(), values: {}, children: [] })
      ">
      {{ tr('联合编辑', 'Edit together') }} · {{ label(link.target) }} / {{ label(link.back) }}
    </UButton>
  </template>
  <fieldset
    v-for="group in groups"
    :key="group.back.reverse"
    :data-edit="group.back.reverse"
    :disabled="disabled"
    class="grid min-w-0 gap-3 rounded-lg border border-default p-3">
    <legend>{{ label(group.target) }} / {{ label(group.back) }}</legend>
    <small>
      {{
        tr(
          '下方修改应用到所选记录，单独填写的字段优先。',
          'Changes apply to all selected records. Individual values take priority.',
        )
      }}
    </small>
    <label v-for="row in group.rows" :key="row[group.target.key]" class="flex items-center gap-2">
      <UCheckbox
        :model-value="group.selected.has(row[group.target.key])"
        :disabled="
          !!group.children.length ||
          (group.selected.size >= 200 && !group.selected.has(row[group.target.key]))
        "
        @update:model-value="
          (on) =>
            on
              ? group.selected.set(row[group.target.key], { row })
              : group.selected.delete(row[group.target.key])
        " />
      {{ row[group.target.display] }} #{{ row[group.target.key] }}
    </label>
    <UButton
      v-if="group.more"
      type="button"
      variant="ghost"
      :disabled="pending"
      @click="load(group)">
      {{ tr('加载更多', 'Load more') }}
    </UButton>
    <template v-if="group.selected.size">
      <FieldInput
        v-for="f in group.fields"
        :key="f.name"
        v-model="group.values[f.name]"
        :fallback="tr('不修改', 'No change')"
        :field="f" />
      <template v-for="[id, item] in group.selected" :key="id">
        <UButton v-if="!item.values" type="button" variant="ghost" @click="item.values = {}">
          {{ tr('单独填写', 'Customize') }} · {{ item.row[group.target.display] }} #{{ id }}
        </UButton>
        <fieldset v-else class="grid gap-2 min-w-0 border border-default rounded-lg p-3">
          <legend>{{ item.row[group.target.display] }} #{{ id }}</legend>
          <template v-for="f in group.fields" :key="f.name">
            <div v-if="item.values[f.name] === keepLatest" class="grid gap-1">
              <span class="wrap-anywhere">
                {{ label(f) }} · {{ tr('已采用最新值', 'Using current value') }} ·
                {{ relatedDisplay(item.row[f.name]) }}
              </span>
              <UButton type="button" variant="ghost" size="xs" @click="delete item.values[f.name]">
                {{ tr('重新编辑', 'Edit again') }} · {{ label(f) }}
              </UButton>
            </div>
            <FieldInput
              v-else
              v-model="item.values[f.name]"
              :fallback="tr('使用共用值', 'Use shared value')"
              :field="f"
              :current="item.row" />
          </template>
          <UButton type="button" variant="ghost" @click="item.values = undefined">
            {{ tr('恢复共用值', 'Use shared values') }}
          </UButton>
        </fieldset>
      </template>
      <RelatedRows
        v-if="depth < 8 && group.target.updateLists.length"
        :key="JSON.stringify([...group.selected.keys()])"
        v-model="group.children"
        :parent="group.target"
        :all="all"
        :ids="[...group.selected.keys()]"
        :depth="depth + 1"
        :disabled="disabled" />
    </template>
    <UButton type="button" variant="ghost" :disabled="pending" @click="remove(group)">
      {{ tr('移除联合编辑', 'Remove related edits') }} · {{ label(group.target) }}
    </UButton>
  </fieldset>
</template>
