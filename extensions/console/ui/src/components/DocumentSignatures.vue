<script setup lang="ts">
import type { State } from '../api'
defineProps<{ documents: State['loadedDocuments'] }>()
</script>
<template>
  <div v-for="item in documents" :key="item.sourceHash" class="grid gap-1 py-2">
    <code v-for="op in item.operations" :key="op.name">
      {{ op.operation }} {{ op.name || '匿名操作'
      }}{{ op.variables.length ? '(' + op.variables.join(', ') + ')' : '' }}
    </code>
    <code v-for="fragment in item.fragments" :key="fragment.name">
      fragment {{ fragment.name }} on {{ fragment.typeCondition }}
    </code>
    <small class="break-all text-muted">SHA-256 · {{ item.sourceHash }}</small>
  </div>
</template>
