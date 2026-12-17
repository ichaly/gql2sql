import { computed, ref } from 'vue'
import { coverThumbnail, type Collection, type Field, type Row } from './api'
import { label } from './locale'

export const cardIcons = ['i-lucide-file', 'i-lucide-image', 'i-lucide-package', 'i-lucide-user']
export const minCardWidth = 120,
  maxCardWidth = 600
export const templateLimit = 512

type Slot = { field: Field; child?: Field }
type Part = string | Slot

export function useCards(columns: Field[], all: Collection[], displayName: string) {
  const images = new Map<string, (row: Row) => string | undefined>()
  const slots = new Map<string, Slot>()
  for (const field of columns) {
    if (field.control === 'thumbnail') {
      images.set(field.name, (row) => row[field.name])
      continue
    }
    slots.set(field.name, { field })
    if (!field.relation || !field.target) continue
    const target = all.find((t) => t.name === field.target && t.canRead)
    if (!target) continue
    const key = coverThumbnail(field, target)
    if (key) images.set(field.name, (row) => row[field.relation]?.[key])
    for (const child of target.fields) {
      if (
        child.target ||
        child.targets?.length ||
        ['file', 'fileVersion', 'thumbnail', 'commentAnchor'].includes(child.control)
      )
        continue
      slots.set(field.relation + '.' + child.name, { field, child })
    }
  }
  const options = computed(() =>
    Array.from(slots, ([name, { field, child }]) => ({
      name,
      label: child ? label(field) + ' / ' + label(child) : label(field),
    })),
  )
  const covers = columns.filter((f) => images.has(f.name))
  const defaults = {
    image: covers[0]?.name ?? '',
    title: slots.has(displayName) ? '{{' + displayName + '}}' : '',
    subtitle: '',
    width: 235,
    fit: 'contain' as 'contain' | 'cover',
    icon: cardIcons[0],
  }
  const card = ref({ ...defaults })
  const draft = ref({ ...defaults })
  const picture = computed(() => images.get(card.value.image))

  // Resolve placeholders once per template change. Only schema fields reach projection.
  function compile(value: Row) {
    const fields = new Set<string>()
    const relations = new Map<string, Set<string>>()
    function parse(text: string) {
      if (typeof text !== 'string' || text.length > templateLimit) return
      const parts: Part[] = []
      let offset = 0
      for (const match of text.matchAll(/\{\{([^{}]*)\}\}/g)) {
        const literal = text.slice(offset, match.index)
        const slot = slots.get(match[1].trim())
        if (!slot || /\{\{|\}\}/.test(literal)) return
        if (literal) parts.push(literal)
        parts.push(slot)
        const { field, child } = slot
        fields.add(field.name)
        if (child) {
          let names = relations.get(field.name)
          if (!names) {
            names = new Set()
            relations.set(field.name, names)
          }
          names.add(child.name)
        }
        offset = match.index + match[0].length
      }
      const tail = text.slice(offset)
      if (/\{\{|\}\}/.test(tail)) return
      if (tail) parts.push(tail)
      return parts
    }
    const title = parse(value.title)
    const subtitle = parse(value.subtitle)
    if (title && subtitle) return { title, subtitle, fields, relations }
  }
  const template = computed(() => compile(card.value)!)
  const validDraft = computed(() => !!compile(draft.value))
  function render(
    parts: Part[],
    row: Row,
    show: (row: Row, field: Field, child?: Field) => string,
  ) {
    let text = ''
    for (const part of parts) {
      if (typeof part === 'string') text += part
      else text += show(row, part.field, part.child)
    }
    return text
  }
  function validCard(value: Row | undefined) {
    return (
      value === undefined ||
      (value &&
        (value.image === '' || images.has(value.image)) &&
        Number.isInteger(value.width) &&
        value.width >= minCardWidth &&
        value.width <= maxCardWidth &&
        ['contain', 'cover'].includes(value.fit) &&
        cardIcons.includes(value.icon) &&
        !!compile(value))
    )
  }
  function applyCard(value?: typeof defaults) {
    card.value = { ...(value ?? defaults) }
  }
  return {
    card,
    draft,
    validDraft,
    covers,
    options,
    template,
    render,
    picture,
    validCard,
    applyCard,
  }
}
