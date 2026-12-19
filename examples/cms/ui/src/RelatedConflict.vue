<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { windowRows, type Row } from './api'
import { keepLatest, relatedValue, type RelatedDraft } from './data'
import { relatedDisplay, label, message, tr } from './locale'
const { group, ids, disabled } = defineProps<{
  group: RelatedDraft
  ids: string[]
  disabled: boolean
}>()
const emit = defineEmits<{ resolve: [] }>()
const { target, back, fields } = group
const latest = ref<Map<string, Row>>()
const adopted = ref(new Set<string>())
const pending = ref(false)
const error = ref('')
const controller = new AbortController()
onUnmounted(() => controller.abort())
async function load() {
  pending.value = true
  adopted.value.clear()
  latest.value = undefined
  error.value = ''
  try {
    const or = ids.map((key) => ({
      [target.key]: { eq: key },
      [back.name]: { eq: group.selected.get(key)!.row[back.name] },
    }))
    const rows = await windowRows(
      target,
      fields.map((f) => f.name).join(' '),
      ids.length,
      controller.signal,
      { or },
    )
    const byKey = new Map(rows.map((r) => [String(r[target.key]), r]))
    if (ids.every((key) => byKey.has(key))) latest.value = byKey
    else
      error.value = tr(
        '原关联已不可用，请重新打开记录。',
        'Reference unavailable. Reopen the record.',
      )
  } catch (e) {
    error.value = message(e)
  } finally {
    pending.value = false
  }
}
const changes = computed(() =>
  ids.flatMap((key) => {
    const fresh = latest.value?.get(key)
    const item = group.selected.get(key)
    if (!fresh || !item) return []
    return fields.flatMap((f) => {
      if (fresh[f.name] === item.row[f.name]) return []
      const draft = relatedValue(group, item.values, f)
      return draft === undefined
        ? []
        : [{ key, item, f, draft, current: fresh[f.name], token: key + ':' + f.name }]
    })
  }),
)
function accept() {
  for (const { item, f, current, token } of changes.value) {
    item.row[f.name] = current
    if (adopted.value.has(token)) {
      item.values ??= {}
      item.values[f.name] = keepLatest
    }
  }
  emit('resolve')
}
</script>
<template>
  <section class="grid gap-2 p-3" :aria-label="tr('对比关联记录', 'Compare related record')">
    <UButton type="button" variant="outline" :loading="pending" :disabled="disabled" @click="load">
      {{ tr('查看最新值', 'Check current values') }} · {{ label(target) }}
      {{ ids.length === 1 ? '#' + ids[0] : tr(ids.length + ' 条', ids.length + ' records') }}
    </UButton>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="latest">
      <p v-if="changes.length" class="text-muted">
        {{
          tr(
            '勾选的字段不再提交，其余改动按最新值校验。',
            'Checked fields will be omitted. Other edits will be checked against current values.',
          )
        }}
      </p>
      <dl
        v-for="{ key, item, f, current, draft, token } in changes"
        :key="token"
        class="grid grid-cols-[auto_1fr] gap-2 whitespace-pre-wrap wrap-anywhere">
        <dt class="col-span-2 flex flex-wrap justify-between gap-2 font-medium">
          {{ label(target) }} #{{ key }} · {{ label(f) }}
          <UCheckbox
            :label="tr('采用最新值', 'Use current value')"
            :aria-label="tr('采用最新值', 'Use current value') + ' #' + key + ' · ' + label(f)"
            :disabled="disabled"
            :model-value="adopted.has(token)"
            @update:model-value="(on) => (on ? adopted.add(token) : adopted.delete(token))" />
        </dt>
        <dt>{{ tr('原值', 'Original') }}</dt>
        <dd>{{ relatedDisplay(item.row[f.name]) }}</dd>
        <dt>{{ tr('最新值', 'Current') }}</dt>
        <dd>{{ relatedDisplay(current) }}</dd>
        <dt>{{ tr('草稿', 'Draft') }}</dt>
        <dd>{{ relatedDisplay(draft) }}</dd>
      </dl>
      <UButton v-if="changes.length" type="button" :disabled="disabled" @click="accept">
        {{
          adopted.size
            ? tr('应用所选值，其他字段保留草稿', 'Use selected values and keep other edits')
            : tr('以最新值为基准，保留草稿', 'Keep draft against current values')
        }}
      </UButton>
      <p v-else>
        {{ tr('所改字段与原值一致，可重新保存。', 'Original values match. Retry saving.') }}
      </p>
    </template>
  </section>
</template>
