<script lang="ts">
export const chartDefaults = {
  curveType: 'smooth',
  fillType: 'gradient',
  showXAxis: true,
  showYAxis: true,
}
</script>

<script setup lang="ts">
import { computed, useId } from 'vue'
import { area, curveLinear, curveMonotoneX, curveStepAfter } from 'd3-shape'
import { tr } from './locale'
import { periodIndex } from './period'

const {
  rows,
  unit,
  chart = chartDefaults,
} = defineProps<{
  unit: string
  rows: { bucket: string | null; value: number | string | null }[]
  chart?: typeof chartDefaults
}>()
const gradient = useId()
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
  const left = chart.showYAxis ? 48 : 8
  const y = (n: number) => (high === low ? 42 : 76 - 68 * ((n - low) / (high - low)))
  const points = data.map((d) => ({
    ...d,
    x:
      first === last
        ? (left + 292) / 2
        : left + ((292 - left) * (d.t - first.t)) / (last.t - first.t),
    y: y(d.n),
  }))
  const shape = area<(typeof points)[number]>()
    .x((p) => p.x)
    .y0(y(0))
    .y1((p) => p.y)
    .curve(
      chart.curveType === 'stepline'
        ? curveStepAfter
        : chart.curveType === 'straight'
          ? curveLinear
          : curveMonotoneX,
    )
  const stroke = shape.lineY1()
  // Split gaps without allocating placeholders for missing minutes or years.
  const paths = []
  for (let start = 0, i = 1; i <= points.length; i++) {
    if (points[i] && points[i]!.t === points[i - 1]!.t + 1) continue
    if (i - start > 1) {
      const part = points.slice(start, i)
      paths.push({ line: stroke(part)!, fill: chart.fillType === 'disabled' ? null : shape(part) })
    }
    start = i
  }
  const ticks = high === low ? [0] : [high, low]
  return { points, paths, ticks, left, zero: y(0), first: first.bucket, last: last.bucket }
})
const axis = new Intl.NumberFormat(undefined, { notation: 'compact', maximumSignificantDigits: 3 })
</script>
<template>
  <figure v-if="series" class="mb-4">
    <svg
      viewBox="0 0 300 84"
      class="w-full max-h-36 text-primary"
      role="img"
      :aria-label="tr('时间趋势', 'Time trend')">
      <defs v-if="chart.fillType === 'gradient'">
        <linearGradient :id="gradient" x1="0" x2="0" y1="0" y2="1">
          <stop stop-color="currentColor" stop-opacity=".36" />
          <stop offset="1" stop-color="currentColor" stop-opacity=".04" />
        </linearGradient>
      </defs>
      <g
        v-if="chart.showYAxis"
        class="text-muted"
        fill="currentColor"
        font-size="9"
        text-anchor="end">
        <text
          v-for="(n, i) in series.ticks"
          :key="i"
          x="42"
          :y="series.ticks.length === 1 ? 45 : 11 + 68 * i">
          {{ axis.format(n) }}
        </text>
      </g>
      <path
        :d="'M' + series.left + ' ' + series.zero + ' H292'"
        stroke="currentColor"
        stroke-opacity=".3"
        stroke-dasharray="3 3" />
      <g v-for="(path, i) in series.paths" :key="i">
        <path
          v-if="path.fill"
          :d="path.fill"
          :fill="chart.fillType === 'gradient' ? 'url(#' + gradient + ')' : 'currentColor'"
          :opacity="chart.fillType === 'solid' ? 0.22 : 1" />
        <path :d="path.line" fill="none" stroke="currentColor" stroke-width="2" />
      </g>
      <circle
        v-for="p in series.points"
        :key="p.bucket"
        :cx="p.x"
        :cy="p.y"
        r="3"
        fill="currentColor">
        <title>{{ p.bucket }} · {{ p.value }}</title>
      </circle>
    </svg>
    <figcaption v-if="chart.showXAxis" class="flex justify-between text-xs text-muted">
      <span>{{ series.first }}</span>
      <span v-if="series.last !== series.first">{{ series.last }}</span>
    </figcaption>
  </figure>
</template>
