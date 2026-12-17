<script setup lang="ts">
import { computed } from 'vue'
import { tr } from './locale'

import { periodIndex } from './period'

const { rows, unit } = defineProps<{
  unit: string
  rows: { bucket: string | null; value: number | string | null }[]
}>()

const series = computed(() => {
  const data = rows.flatMap(({ bucket, value }) => {
    if (!bucket || value == null) return []
    const t = periodIndex(unit, bucket),
      n = Number(value)
    return Number.isFinite(t) && Number.isFinite(n) ? [{ t, n, bucket, value }] : []
  })
  if (!data.length) return
  const first = data[0]!,
    last = data.at(-1)!
  const low = Math.min(0, ...data.map((d) => d.n)),
    high = Math.max(0, ...data.map((d) => d.n))
  const y = (n: number) => (high === low ? 42 : 76 - 68 * ((n - low) / (high - low)))
  const points = data.map((d) => ({
    ...d,
    x: first === last ? 150 : 8 + (284 * (d.t - first.t)) / (last.t - first.t),
    y: y(d.n),
  }))
  return { points, zero: y(0), first: first.bucket, last: last.bucket }
})
</script>
<template>
  <figure v-if="series" class="mb-4">
    <svg
      viewBox="0 0 300 84"
      class="w-full max-h-36 text-primary"
      role="img"
      :aria-label="tr('时间趋势', 'Time trend')">
      <path
        :d="'M8 ' + series.zero + ' H292'"
        stroke="currentColor"
        stroke-opacity=".3"
        stroke-dasharray="3 3" />
      <g v-for="(p, i) in series.points" :key="p.bucket">
        <line
          v-if="i && p.t - series.points[i - 1]!.t === 1"
          :x1="series.points[i - 1]!.x"
          :y1="series.points[i - 1]!.y"
          :x2="p.x"
          :y2="p.y"
          stroke="currentColor"
          stroke-width="2" />
        <circle :cx="p.x" :cy="p.y" r="3" fill="currentColor">
          <title>{{ p.bucket }} · {{ p.value }}</title>
        </circle>
      </g>
    </svg>
    <figcaption class="flex justify-between text-xs text-muted">
      <span>{{ series.first }}</span>
      <span v-if="series.last !== series.first">{{ series.last }}</span>
    </figcaption>
  </figure>
</template>
