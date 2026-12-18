import { setCustomIconLoader } from '@iconify/vue'

const drawings = import.meta.glob<string>('./*.svg', { query: '?raw', import: 'default' })

setCustomIconLoader(async (name) => {
  const load = drawings[`./${name}.svg`]
  return load ? { body: await load(), width: 24, height: 24 } : null
}, 'local')
