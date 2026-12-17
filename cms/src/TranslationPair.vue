<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import {
  windowRows,
  type Collection,
  type Field,
  type GuardedEdit,
  type Row,
  type PrepareEdit,
} from './api'
import { convert, createValues, criterion } from './data'
import { display, label, message, tr } from './locale'
import FieldInput from './FieldInput.vue'

const { c, parent, source, current, settings, languages, existing, locale, languageName } =
  defineProps<{
    c: Collection
    parent: Field
    source: Collection
    current: Row
    settings?: Row
    languages: string[]
    existing: Set<string>
    locale: Field
    languageName: (code: string) => string
  }>()
const emit = defineEmits<{ stage: [prepare?: PrepareEdit]; reveal: [] }>()
const grid = ref<HTMLElement>()
const wide = ref<boolean>()
const resize = new ResizeObserver(([entry]) => {
  wide.value = entry.contentRect.width > 960
})
onMounted(() => resize.observe(grid.value!))
onUnmounted(() => resize.disconnect())
const fields = c.fields.filter(
  (f) =>
    f.name !== c.key &&
    f.name !== c.stateField &&
    f.name !== parent.name &&
    f.name !== locale.name &&
    (f.creatable || f.writable) &&
    f.operators.includes('eq'),
)
const create = fields.filter((f) => f.creatable)
const update = fields.filter((f) => f.writable)
const id = current[source.key]
const shared = source.fields.filter(
  (f) => fields.some((t) => t.name === f.name) && Object.hasOwn(current, f.name),
)
const options = computed(() => {
  const codes = new Set(languages)
  for (const [code] of pending.value) codes.add(code)
  if (shared.length) codes.add('')
  return [...codes]
})
const activeFields = (code: string, original?: Row) =>
  code ? (original ? update : create) : shared
const writable = (f: Field) => f.writable && f.operators.includes('eq')
// Follow late language metadata only until the first manual selection or edit.
const chosen = ref<string[]>()
const split = ref(settings?.initialLayout === 'split')
const available = computed(() => wide.value && languages.length > 1)
const divided = computed(() => available.value && split.value)
const selection = computed(() => {
  if (chosen.value?.length === 2) return chosen.value
  const user = settings?.languagePriority === 'user'
  const initial = (code?: string) => (code && languages.includes(code) ? code : languages[0])
  const first = chosen.value?.[0] ?? initial(user ? tr('zh-CN', 'en-US') : settings?.locale)
  if (languages.length < 2) return [first]
  const second = initial(user ? settings?.locale : undefined)
  return [first, second !== first ? second : (languages.find((code) => code !== first) ?? '')]
})
function select(i: number, code: string) {
  const next = selection.value.slice()
  if (next[1 - i] === code) next[1 - i] = next[i]
  next[i] = code
  chosen.value = next
}
const visible = computed(() => {
  if ((!languages.length && !chosen.value) || wide.value === undefined) return []
  return selection.value.slice(0, divided.value ? 2 : 1)
})
const name = (code: string) => (code ? languageName(code) : tr('原文', 'Source'))
const drafts = ref(new Map<string, { original?: Row; values: Row }>())
drafts.value.set('', { original: current, values: current })
const error = ref('')

watch(
  visible,
  async (codes, _, cleanup) => {
    const missing = codes.filter((code) => !drafts.value.has(code))
    error.value = ''
    if (!missing.length) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const rows = await windowRows(
        c,
        [locale.name, c.stateField, ...fields.map((f) => f.name)].join(' '),
        missing.length,
        controller.signal,
        { [parent.name]: { eq: id }, [locale.name]: { in: missing } },
      )
      if (controller.signal.aborted) return
      for (const code of missing) {
        const original = rows.find((r) => r[locale.name] === code)
        drafts.value.set(code, { original, values: { [locale.name]: code, ...original } })
      }
    } catch (e) {
      if (!controller.signal.aborted) error.value = message(e)
    }
  },
  { immediate: true },
)

// Only fetch payloads for languages opened in the editor. A single grouped
// selection supplies the non-null field counts for the other languages.
const counts = ref(new Map<string, number>())
const metrics = update.map((f) => 'count' + f.name[0].toUpperCase() + f.name.slice(1))
if (
  existing.size > 2 &&
  locale.groupable &&
  metrics.length &&
  metrics.every((metric, i) => update[i].metrics.includes(metric))
) {
  const abort = new AbortController()
  onUnmounted(() => abort.abort())
  windowRows(c, [locale.name, ...metrics, 'cursor'].join(' '), undefined, abort.signal, {
    [parent.name]: { eq: id },
  })
    .then((rows) => {
      for (const r of rows)
        counts.value.set(
          r[locale.name],
          metrics.reduce((n, key) => n + Number(r[key]), 0),
        )
    })
    .catch((e) => {
      if (!abort.signal.aborted) error.value = message(e)
    })
}
const progress = computed(() => {
  const result = new Map<string, string>()
  for (const code of languages) {
    const draft = drafts.value.get(code)
    const saved = draft ? !!draft.original : existing.has(code)
    const total = (saved ? update : create).length
    const filled = draft
      ? completed(saved ? update : create, draft.values, draft.original)
      : saved
        ? counts.value.get(code)
        : 0
    if (total && filled != null) result.set(code, ' · ' + filled + '/' + total)
  }
  return result
})
function completed(active: Field[], values: Row, original?: Row) {
  // Match COUNT(column) for stored values, including a stored empty string.
  return active.filter(({ name }) =>
    values[name] === original?.[name] ? values[name] != null : String(values[name] ?? '').trim(),
  ).length
}

const panes = computed(() =>
  visible.value.map((code) => {
    const draft = drafts.value.get(code)
    if (!draft) return
    const { original, values } = draft
    const active = activeFields(code, original)
    const filled = completed(active, values, original)
    const target = code ? c : source
    const editable = original
      ? !!target.args.changes && original[target.stateField] === target.editableState
      : target.canCreate
    return { values, active, filled, editable, state: original?.[target.stateField] }
  }),
)
const pending = computed(() =>
  Array.from(drafts.value).filter(
    ([code, { original, values }]) =>
      code &&
      activeFields(code, original).some(
        (f) => (values[f.name] ?? '') !== (original?.[f.name] ?? ''),
      ),
  ),
)
watch(
  () => pending.value.length > 0,
  (dirty) => {
    if (dirty) chosen.value ??= selection.value
    emit('stage', dirty ? prepare : undefined)
  },
  { flush: 'sync' },
)
const submitted = ref(false)
const invalid = computed(() => {
  const missing = new Map<string, Field[]>()
  if (submitted.value) {
    for (const [code, { original, values }] of pending.value) {
      const fields = (original ? update : create).filter(
        (f) => (original ? !f.nullable : f.required) && !String(values[f.name] ?? '').trim(),
      )
      if (fields.length) missing.set(code, fields)
    }
  }
  return missing
})
function reveal(code: string) {
  emit('reveal')
  const i = Math.max(visible.value.indexOf(code), 0)
  select(i, code)
  nextTick(() => {
    const pane = grid.value?.children[i]
    const field =
      pane?.querySelector<HTMLElement>('[aria-invalid="true"]') ?? pane?.querySelector('select')
    field?.focus()
  })
}
const prepare: PrepareEdit = () => {
  submitted.value = true
  for (const code of invalid.value.keys()) {
    reveal(code)
    return
  }
  const edits: GuardedEdit[] = []
  const inserts: Row[] = []
  for (const [code, { original, values }] of pending.value) {
    if (!original) {
      const data = createValues(create, values, [])
      if (Object.keys(data).length) {
        inserts.push({ ...data, [parent.name]: id, [locale.name]: code })
      }
      continue
    }
    const patch: Row = {}
    const expected: Row = { [parent.name]: { eq: id }, [locale.name]: { eq: code } }
    for (const f of update) {
      const prev = original[f.name]
      if (prev === values[f.name]) continue
      const next = convert(f, values[f.name])
      if (prev === next) continue
      criterion(f, prev === null ? { isNull: true } : { eq: prev }, expected)
      patch[f.name] = next
    }
    if (Object.keys(patch).length) {
      edits.push({ id: original[c.key], patch, expected })
    }
  }
  return {
    c,
    edits,
    inserts,
    onRejected(row) {
      const code = row[locale.name] ?? row.expected?.[locale.name]?.eq
      if (code && drafts.value.has(code)) reveal(code)
    },
  }
}
</script>
<template>
  <section
    role="group"
    :aria-label="tr('译文编辑', 'Translation editor')"
    class="translation-editor grid gap-3">
    <div class="flex items-center gap-3 flex-wrap">
      <UButton
        v-if="available"
        variant="outline"
        :aria-pressed="split"
        icon="i-lucide-columns-2"
        @click="split = !split">
        {{ tr('双栏', 'Split view') }}
      </UButton>
      <span v-if="pending.length" class="break-all text-sm">
        {{ tr('待保存', 'Unsaved') }} · {{ pending.map(([code]) => name(code)).join(', ') }}
      </span>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="invalid.size" role="alert" class="flex flex-wrap gap-2">
      <UButton
        v-for="[code, fields] in invalid"
        :key="code"
        variant="soft"
        color="error"
        @click="reveal(code)">
        {{ name(code) }} · {{ tr('请填写', 'Required fields') }}
        {{ fields.map(label).join(tr('、', ', ')) }}
      </UButton>
    </div>
    <div ref="grid" class="grid gap-6" :class="divided ? 'grid-cols-2' : 'grid-cols-1'">
      <fieldset v-for="(pane, i) in panes" :key="i" class="min-w-0 flex flex-col gap-4">
        <select
          :value="visible[i]"
          @change="select(i, ($event.target as HTMLSelectElement).value)"
          class="w-full"
          :aria-label="tr('语言', 'Language') + ' ' + (i + 1)">
          <option
            v-for="code in options"
            :value="code"
            :key="code"
            :disabled="visible[1 - i] === code">
            {{ name(code) }}{{ progress.get(code) }}
          </option>
        </select>
        <span v-if="!pane && !error" role="status">{{ tr('加载中', 'Loading') }}</span>
        <template v-if="pane">
          <div class="flex items-center gap-3">
            <span v-if="pane.state">{{ display(pane.state) }}</span>
            <progress
              v-if="pane.active.length"
              class="flex-1 min-w-0"
              :value="pane.filled"
              :max="pane.active.length" />
            <span>{{ pane.filled }} / {{ pane.active.length }}</span>
          </div>
          <fieldset :key="visible[i]" :disabled="!pane.editable" class="grid gap-4">
            <fieldset
              v-for="f in pane.active"
              :key="f.name"
              :disabled="!visible[i] && !writable(f)">
              <FieldInput
                :field="f"
                :invalid="invalid.get(visible[i])?.includes(f)"
                :direction-field="settings?.languageDirectionField"
                :row="pane.values"
                v-model="pane.values[f.name]" />
            </fieldset>
          </fieldset>
        </template>
      </fieldset>
    </div>
  </section>
</template>
