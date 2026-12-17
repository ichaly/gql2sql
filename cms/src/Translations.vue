<script setup lang="ts">
import { computed, ref } from 'vue'
import { windowRows, type PrepareEdit, type Field, type Collection, type Row } from './api'
import TranslationPair from './TranslationPair.vue'
import { display, label, message, tr } from './locale'
const { c, parent, source, current, dirty, staged, disabled, settings } = defineProps<{
  c: Collection
  parent: Field
  source: Collection
  current: Row
  disabled: boolean
  dirty: boolean
  staged: boolean
  settings?: Collection
}>()
const emit = defineEmits<{ stage: [prepare?: PrepareEdit] }>()
const id = current[source.key]
const locales = c.fields.find((f) => f.control === 'locale')!
const defaults = ref<Row>()
const loaded = ref(false)
const loading = ref(false)
const visible = ref(false),
  error = ref(''),
  rows = ref<Row[]>([])
const existing = computed(() => new Set(rows.value.map((r) => r[locales.name] as string)))
const languageName = (code: string) => {
  const row = locales.language?.rows.get(code)
  const field = defaults.value?.languageField ?? locales.language?.primary
  return (field && row && Object.hasOwn(row, field) && String(row[field] ?? '').trim()) || code
}
const missing = computed(() =>
  c.canCreate ? (locales.options?.filter((lang) => !existing.value.has(lang)) ?? []) : [],
)
const available = computed(() => {
  const codes = new Set(locales.options?.filter((code) => c.canCreate || existing.value.has(code)))
  for (const code of existing.value) codes.add(code)
  return Array.from(codes)
})
async function toggle() {
  if (visible.value || staged) {
    visible.value = !visible.value
    return
  }
  await refresh()
}
async function refresh() {
  emit('stage')
  loaded.value = false
  loading.value = true
  error.value = ''
  try {
    const [items, config] = await Promise.all([
      windowRows(c, [c.display, locales.name, c.stateField].join(' '), undefined, undefined, {
        [parent.name]: { eq: id },
      }),
      settings?.canRead
        ? windowRows(
            settings,
            'locale languagePriority initialLayout languageField languageDirectionField',
            1,
            undefined,
            {
              fieldName: { eq: c.name + '.' + parent.name },
            },
          )
        : [],
    ])
    rows.value = items
    defaults.value = config[0]
    loaded.value = true
    visible.value = true
  } catch (e) {
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
</script>
<template>
  <section>
    <UButton
      variant="soft"
      icon="i-lucide-languages"
      :disabled="disabled"
      :loading="loading"
      :aria-expanded="visible"
      @click="toggle">
      {{ label(c) }}
    </UButton>
    <p v-if="error" role="alert">{{ error }}</p>
    <fieldset
      v-if="loaded"
      v-show="visible"
      :disabled="disabled"
      class="grid gap-2 mt-3 min-w-0"
      :class="{ 'translations-open': visible }">
      <TranslationPair
        v-if="(available.length || staged) && c.args.changes"
        :c="c"
        :parent="parent"
        :source="source"
        :current="current"
        :settings="defaults"
        :languages="available"
        :existing="existing"
        :locale="locales"
        :language-name="languageName"
        @reveal="visible = true"
        @stage="(prepare) => emit('stage', prepare)" />
      <UButton v-if="staged" class="justify-self-start" variant="ghost" @click="refresh">
        {{ tr('放弃译文修改', 'Discard translation edits') }}
      </UButton>
      <template v-if="!dirty">
        <RouterLink
          v-for="lang in missing"
          :key="lang"
          :to="{ path: '/' + c.name + '/~new', query: { source: id, locale: lang } }"
          class="text-primary">
          {{ tr('新增翻译', 'New translation') }} · {{ languageName(lang) }}
        </RouterLink>
        <RouterLink
          v-for="r in rows"
          :key="r[c.key]"
          :to="'/' + c.name + '/' + encodeURIComponent(r[c.key])"
          class="text-primary">
          {{ languageName(r[locales.name]) }} · {{ r[c.display] }} · {{ display(r[c.stateField]) }}
        </RouterLink>
      </template>
    </fieldset>
  </section>
</template>
