<script lang="ts">
import MarkdownIt from 'markdown-it'

// Market descriptions are untrusted. Render HTML as text and let readers
// choose whether to open external images, just like other external links.
const md = new MarkdownIt({ html: false })
md.validateLink = (url) => /^https?:\/\//i.test(url)
md.renderer.rules.link_open = (tokens, i, options, _env, renderer) => {
  tokens[i]!.attrSet('target', '_blank')
  tokens[i]!.attrSet('rel', 'noopener noreferrer')
  return renderer.renderToken(tokens, i, options)
}
md.renderer.rules.image = (tokens, i) => {
  const token = tokens[i]!
  const url = md.utils.escapeHtml(token.attrGet('src')!)
  const label = md.utils.escapeHtml(token.content) || url
  return `<a href="${url}" target="_blank" rel="noopener noreferrer">${label}</a>`
}
</script>
<script setup lang="ts">
import { computed } from 'vue'
const props = defineProps<{ text: string }>()
const body = computed(() => md.render(props.text))
</script>
<template>
  <article class="markdown min-w-0 space-y-3 text-sm" v-html="body"></article>
</template>
<style scoped>
.markdown :deep(:is(h1, h2, h3, h4, h5, h6)) {
  font-weight: 600;
}
.markdown :deep(h1) {
  font-size: 1.5rem;
}
.markdown :deep(h2) {
  font-size: 1.25rem;
}
.markdown :deep(h3) {
  font-size: 1.125rem;
}
.markdown :deep(a) {
  color: var(--ui-primary);
  text-decoration: underline;
}
.markdown :deep(ul) {
  list-style: disc;
  padding-inline-start: 1.5rem;
}
.markdown :deep(ol) {
  list-style: decimal;
  padding-inline-start: 1.5rem;
}
.markdown :deep(pre) {
  overflow: auto;
  padding: 0.75rem;
  background: var(--ui-bg-muted);
  border-radius: var(--ui-radius);
}
.markdown :deep(blockquote) {
  border-inline-start: 3px solid var(--ui-border);
  padding-inline-start: 1rem;
}
.markdown :deep(table) {
  display: block;
  overflow: auto;
}
.markdown :deep(:is(th, td)) {
  border: 1px solid var(--ui-border);
  padding: 0.4rem;
}
</style>
