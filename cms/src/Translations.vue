<script setup lang="ts">
import { ref } from 'vue'
import { request, type Field, type Collection, type Row } from './api'
import { display, label, message, tr } from './locale'
const { c, parent, id, disabled } = defineProps<{
  c: Collection
  parent: Field
  id: string
  disabled: boolean
}>()
const locales = c.fields.find((f) => f.control === 'locale')!
const visible = ref(false),
  error = ref(''),
  rows = ref<Row[]>([])
async function toggle() {
  if (visible.value) {
    visible.value = false
    return
  }
  error.value = ''
  try {
    const data = await request(
      'query Languages($where:' +
        c.args.where +
        '!){rows:' +
        c.name +
        '(where:$where,limit:200){' +
        [c.key, c.display, locales.name, c.stateField].join(' ') +
        '}}',
      { where: { [parent.name]: { eq: id } } },
    )
    rows.value = data.rows
    visible.value = true
  } catch (e) {
    error.value = message(e)
  }
}
</script>
<template>
  <section>
    <UButton variant="soft" icon="i-lucide-languages" :disabled="disabled" @click="toggle">
      {{ label(c) }}
    </UButton>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="visible && !disabled" class="grid gap-2 mt-3">
      <template v-for="lang in locales.options" :key="lang">
        <RouterLink
          v-if="c.canCreate && !rows.some((r) => r[locales.name] === lang)"
          :to="{ path: '/' + c.name + '/~new', query: { source: id, locale: lang } }"
          class="text-primary">
          {{ tr('新增翻译', 'New translation') }} · {{ lang }}
        </RouterLink>
      </template>
      <RouterLink
        v-for="r in rows"
        :key="r[c.key]"
        :to="'/' + c.name + '/' + encodeURIComponent(r[c.key])"
        class="text-primary">
        {{ r[locales.name] }} · {{ r[c.display] }} · {{ display(r[c.stateField]) }}
      </RouterLink>
    </div>
  </section>
</template>
