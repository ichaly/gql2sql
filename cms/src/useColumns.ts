import { computed, ref, type Ref } from 'vue'
import type { Field, Row } from './api'
import { tr } from './locale'

export const minWidth = 88,
  maxWidth = 800
export const heights = [40, 54, 72]
const alignments = ['left', 'center', 'right'] as const
type Align = (typeof alignments)[number]

export function useColumns(columns: Field[], visible: Ref<string[]>, display: string) {
  const byName = new Map(columns.map((f) => [f.name, f]))
  const fields = computed(() => visible.value.map((name) => byName.get(name)).filter((f) => !!f))
  const columnOptions = computed(() => {
    const selected = new Set(visible.value)
    return [...fields.value, ...columns.filter((f) => !selected.has(f.name))]
  })
  const widths = ref<Record<string, number>>({})
  const align = ref<Record<string, Align>>({})
  const rowHeight = ref(54)
  const styles = computed(() =>
    fields.value.map(({ name }) => {
      const textAlign = typeof align.value[name] === 'string' ? align.value[name] : undefined
      if (typeof widths.value[name] !== 'number') return { textAlign }
      const width = widths.value[name] + 'px'
      return { width, minWidth: width, maxWidth: width, textAlign }
    }),
  )
  function move(from: number, to: number) {
    if (from !== to) visible.value.splice(to, 0, ...visible.value.splice(from, 1))
  }
  let dragged: number | undefined
  function startDrag(i: number) {
    dragged = i
  }
  function endDrag(i?: number) {
    if (dragged !== undefined && i !== undefined) move(dragged, i)
    dragged = undefined
  }
  function resize(name: string, width?: number) {
    if (width === undefined) delete widths.value[name]
    else widths.value[name] = width
  }
  const menus = computed(() => {
    const labels = [tr('左对齐', 'Align left'), tr('居中', 'Center'), tr('右对齐', 'Align right')]
    return fields.value.map(({ name }) => [
      alignments.map((value, i) => ({
        label: labels[i],
        type: 'checkbox' as const,
        checked: (align.value[name] ?? 'left') === value,
        onSelect: () => {
          align.value[name] = value
        },
      })),
      [
        {
          label: tr('自动列宽', 'Auto width'),
          disabled: typeof widths.value[name] !== 'number',
          onSelect: () => resize(name),
        },
        {
          label: tr('隐藏字段', 'Hide field'),
          disabled: name === display,
          onSelect: () => {
            visible.value = visible.value.filter((n) => n !== name)
          },
        },
      ],
    ])
  })
  function validMap(value: unknown, valid: (item: any) => boolean) {
    return (
      value === undefined ||
      (value !== null &&
        typeof value === 'object' &&
        !Array.isArray(value) &&
        Object.entries(value).every(([name, item]) => byName.has(name) && valid(item)))
    )
  }
  function validColumns(v: Row) {
    return (
      Array.isArray(v.visible) &&
      new Set(v.visible).size === v.visible.length &&
      v.visible.every((name: string) => byName.has(name)) &&
      validMap(v.widths, (n) => Number.isInteger(n) && n >= minWidth && n <= maxWidth) &&
      validMap(v.align, (value) => alignments.includes(value)) &&
      (v.rowHeight === undefined || heights.includes(v.rowHeight))
    )
  }
  function applyColumns(v: Row) {
    visible.value = [...v.visible]
    widths.value = { ...v.widths }
    align.value = { ...v.align }
    rowHeight.value = v.rowHeight ?? 54
  }
  return {
    fields,
    columnOptions,
    widths,
    align,
    rowHeight,
    styles,
    menus,
    move,
    startDrag,
    endDrag,
    resize,
    validColumns,
    applyColumns,
  }
}
