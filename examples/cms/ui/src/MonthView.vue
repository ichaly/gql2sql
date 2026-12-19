<script setup lang="ts">
import { computed } from 'vue'
import {
  getDayOfWeek,
  getLocalTimeZone,
  parseDate,
  startOfMonth,
  today,
} from '@internationalized/date'
import { tr } from './locale'
import { groupRows } from './data'
import type { Field, Collection, Row } from './api'
const { c, rows, field } = defineProps<{ c: Collection; rows: Row[]; field: Field }>()
const month = defineModel<string>({ required: true })
const emit = defineEmits<{ open: [string]; create: [string] }>()
const start = computed(() => parseDate(month.value + '-01'))
const current = today(getLocalTimeZone())
const days = computed(() => {
  const d = start.value
  return Array.from({ length: d.calendar.getDaysInMonth(d) }, (_, i) => d.add({ days: i }))
})
const groups = computed(() => groupRows(rows, field))
function move(delta: number) {
  month.value = (delta ? start.value.add({ months: delta }) : startOfMonth(current))
    .toString()
    .slice(0, 7)
}
function select(event: Event) {
  const value = (event.target as HTMLInputElement).value
  if (/^\d{4}-(0[1-9]|1[0-2])$/.test(value) && !value.startsWith('0000')) month.value = value
}
</script>
<template>
  <section class="mt-4">
    <div class="line">
      <UButton
        icon="i-lucide-chevron-left"
        variant="ghost"
        :aria-label="tr('上个月', 'Previous month')"
        @click="move(-1)" />
      <input type="month" :aria-label="tr('月份', 'Month')" :value="month" @change="select" />
      <UButton
        icon="i-lucide-chevron-right"
        variant="ghost"
        :aria-label="tr('下个月', 'Next month')"
        @click="move(1)" />
      <UButton variant="soft" @click="move(0)">{{ tr('本月', 'This month') }}</UButton>
    </div>
    <div class="overflow-x-auto mt-4">
      <div class="grid grid-cols-7 min-w-[630px] gap-px bg-muted border border-muted">
        <strong
          class="p-2 bg-default"
          v-for="d in tr('一 二 三 四 五 六 日', 'Mon Tue Wed Thu Fri Sat Sun').split(' ')"
          :key="d">
          {{ d }}
        </strong>
        <div
          v-for="d in days"
          :key="d.day"
          class="p-2 min-h-24 bg-default"
          :style="d.day === 1 ? { gridColumnStart: getDayOfWeek(d, 'en-GB') + 1 } : {}">
          <button
            :aria-label="tr('新增于 ', 'Create on ') + d"
            :disabled="!c.canCreate"
            class="rounded-full size-7"
            :class="d.compare(current) === 0 ? 'bg-primary text-white' : 'hover:bg-muted'"
            @click="emit('create', d.toString())">
            {{ d.day }}
          </button>
          <UTooltip
            v-for="r in groups.get(d.toString())"
            :key="r[c.key]"
            :text="String(r[c.display] ?? r[c.key])"
            :ui="{
              content: 'h-auto max-w-[min(24rem,90vw)] py-1',
              text: 'whitespace-normal wrap-anywhere',
            }">
            <button
              class="block w-full text-left truncate px-1 my-1 bg-primary/10 rounded text-primary text-sm"
              @click="emit('open', r[c.key])">
              {{ r[c.display] ?? r[c.key] }}
            </button>
          </UTooltip>
        </div>
      </div>
    </div>
  </section>
</template>
